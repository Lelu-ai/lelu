package daemon

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// TaintConfig turns on session taint (#151). Every other check looks at one
// call at a time, so a session could read a secret and then send it out with
// two calls that are each allowed. Once a session has read a sensitive path
// (any sensitive_paths rule), every egress action later in that session is
// routed to human review, with a reason naming the earlier read.
type TaintConfig struct {
	Enabled bool `json:"enabled"`
	// EgressCommands are shell commands that send data off the machine.
	EgressCommands []string `json:"egress_commands"`
	// EgressGitSubcommands are git subcommands that send data, such as push.
	EgressGitSubcommands []string `json:"egress_git_subcommands"`
	// EgressTools are tool names that send data. "prefix*" matches a prefix,
	// so "mcp__*" covers every MCP tool.
	EgressTools []string `json:"egress_tools"`
	// TTLSeconds is how long a read keeps a session tainted. 0 means 24 hours.
	TTLSeconds int `json:"ttl_seconds"`
}

const (
	defaultTaintTTL     = 24 * time.Hour
	maxTaintedSessions  = 10_000
	taintRestoreMaxRead = 8 << 20 // read at most the last 8 MiB of the ledger
)

func (c TaintConfig) ttl() time.Duration {
	if c.TTLSeconds <= 0 {
		return defaultTaintTTL
	}
	return time.Duration(c.TTLSeconds) * time.Second
}

// TaintSource is the sensitive read that tainted a session.
type TaintSource struct {
	Tool string
	Path string
	At   time.Time
}

// TaintTracker remembers which sessions have read a sensitive path. It keeps
// the first read per session, so the reason names where the taint started.
type TaintTracker struct {
	mu       sync.Mutex
	sessions map[string]TaintSource
}

func NewTaintTracker() *TaintTracker {
	return &TaintTracker{sessions: make(map[string]TaintSource)}
}

// Mark taints a session. An existing, unexpired taint is kept.
func (t *TaintTracker) Mark(sessionID string, src TaintSource, ttl time.Duration) {
	if sessionID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if old, ok := t.sessions[sessionID]; ok && src.At.Sub(old.At) < ttl {
		return
	}
	if len(t.sessions) >= maxTaintedSessions {
		t.evictLocked(src.At, ttl)
	}
	t.sessions[sessionID] = src
}

// evictLocked drops expired sessions, then the oldest one if still full.
func (t *TaintTracker) evictLocked(now time.Time, ttl time.Duration) {
	var oldestID string
	var oldest time.Time
	for id, s := range t.sessions {
		if now.Sub(s.At) >= ttl {
			delete(t.sessions, id)
			continue
		}
		if oldestID == "" || s.At.Before(oldest) {
			oldestID, oldest = id, s.At
		}
	}
	if len(t.sessions) >= maxTaintedSessions && oldestID != "" {
		delete(t.sessions, oldestID)
	}
}

// Get returns the read that tainted a session, if it is still within ttl.
func (t *TaintTracker) Get(sessionID string, ttl time.Duration, now time.Time) (TaintSource, bool) {
	if sessionID == "" {
		return TaintSource{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.sessions[sessionID]
	if !ok || now.Sub(s.At) >= ttl {
		return TaintSource{}, false
	}
	return s, true
}

// sensitiveReadOf reports the sensitive path a call reads, if any. A shell
// command that names a sensitive path counts, unless it only lists names.
func (e *Engine) sensitiveReadOf(req Request) (string, bool) {
	home := e.effectiveHome(req)
	switch req.Tool {
	case "Read":
		return e.Policy.fileIsSensitive(req.FilePath, req.Cwd, home)
	case "Grep", "Glob":
		return e.Policy.searchTouchesSensitive(req.Path, req.Glob, req.Cwd, home)
	case "Bash":
		a := AnalyzeCommand(req.Command, req.Cwd, req.Env)
		passesOn := passesNamesOn(a)
		for _, call := range a.Calls {
			// `ls ~/.ssh` shows names, not keys.
			if !passesOn && len(call.RedirectPaths) == 0 && readsNoContents(call) {
				continue
			}
			if p, ok := e.Policy.sensitivePathIn(call, home, passesOn); ok {
				return p, true
			}
		}
	}
	return "", false
}

// egressOf reports whether a call sends data off the machine, and names it.
func (e *Engine) egressOf(req Request) (string, bool) {
	cfg := e.Policy.SessionTaint
	if req.Tool == "Bash" {
		a := AnalyzeCommand(req.Command, req.Cwd, req.Env)
		for _, call := range a.Calls {
			name, args := effectiveCommand(call)
			name = baseName(name)
			if (name == "gh" && ghOnlyReads(call, args)) || (name == "curl" && !call.Dynamic && curlStaysLocal(args)) {
				continue
			}
			if containsString(cfg.EgressCommands, name) {
				return "`" + name + "`", true
			}
			if g, ok := parseGit(call); ok {
				if containsString(cfg.EgressGitSubcommands, g.sub) {
					return "`git " + g.sub + "`", true
				}
				if addr, ok := g.address(); ok {
					return "`git " + g.sub + "` to " + addr, true
				}
			}
		}
		return "", false
	}
	for _, pat := range cfg.EgressTools {
		if toolMatches(pat, req.Tool) {
			return "the " + req.Tool + " tool", true
		}
	}
	return "", false
}

func toolMatches(pattern, tool string) bool {
	if strings.HasSuffix(pattern, "*") {
		return strings.HasPrefix(tool, strings.TrimSuffix(pattern, "*"))
	}
	return pattern == tool
}

// applyTaint routes egress after a sensitive read to review, and records a
// new sensitive read. It returns the response to use and the tainting path
// to record in the ledger ("" when this call taints nothing).
func (e *Engine) applyTaint(req Request, real Response, now time.Time) (Response, string) {
	cfg := e.Policy.SessionTaint
	if e.Taint == nil || !cfg.Enabled || req.SessionID == "" {
		return real, ""
	}
	ttl := cfg.ttl()

	if what, ok := e.egressOf(req); ok && severityRank(real.Outcome) < severityRank(OutcomeAsk) {
		if src, tainted := e.Taint.Get(req.SessionID, ttl, now); tainted {
			real = Response{
				Outcome: OutcomeAsk,
				Rule:    "session-taint",
				Reason: fmt.Sprintf("%s sends data off this machine, and earlier in this session %s read %s (at %s) — routing to human review",
					what, src.Tool, src.Path, src.At.UTC().Format(time.RFC3339)),
				selfProtect: real.selfProtect,
			}
		}
	}

	// A denied read never ran. An asked one may be approved, so it counts:
	// the daemon doesn't learn the answer.
	if real.Outcome == OutcomeDeny {
		return real, ""
	}
	if p, ok := e.sensitiveReadOf(req); ok {
		e.Taint.Mark(req.SessionID, TaintSource{Tool: req.Tool, Path: p, At: now}, ttl)
		return real, p
	}
	return real, ""
}

// RestoreTaint re-marks sessions from tainting ledger entries within the TTL,
// so a daemon restart doesn't clear a session's taint. Only the last few MiB
// of the ledger are read.
func RestoreTaint(t *TaintTracker, ledgerPath string, cfg TaintConfig, now time.Time) (int, error) {
	if !cfg.Enabled {
		return 0, nil
	}
	f, err := os.Open(ledgerPath)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() > taintRestoreMaxRead {
		if _, err := f.Seek(st.Size()-taintRestoreMaxRead, io.SeekStart); err != nil {
			return 0, err
		}
	}
	ttl := cfg.ttl()
	n := 0
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		var entry LedgerEntry
		if json.Unmarshal(sc.Bytes(), &entry) != nil || entry.Taint == "" || entry.SessionID == "" {
			continue // includes a partial first line after the seek
		}
		at, err := time.Parse(time.RFC3339Nano, entry.Timestamp)
		if err != nil || now.Sub(at) >= ttl {
			continue
		}
		t.Mark(entry.SessionID, TaintSource{Tool: entry.Tool, Path: entry.Taint, At: at}, ttl)
		n++
	}
	return n, sc.Err()
}
