package daemon

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Request is the decoded PreToolUse payload the hook adapter forwards.
type Request struct {
	SessionID      string            `json:"session_id"`
	Tool           string            `json:"tool"`
	Command        string            `json:"command,omitempty"`    // Bash
	FilePath       string            `json:"file_path,omitempty"`  // Edit/Write
	NewString      string            `json:"new_string,omitempty"` // Edit
	OldString      string            `json:"old_string,omitempty"` // Edit
	Content        string            `json:"content,omitempty"`    // Write
	URL            string            `json:"url,omitempty"`        // WebFetch
	Path           string            `json:"path,omitempty"`       // Grep, Glob: folder or file searched
	Glob           string            `json:"glob,omitempty"`       // Grep's glob, Glob's pattern
	Cwd            string            `json:"cwd"`
	TranscriptPath string            `json:"transcript_path,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
}

// Response is what goes back to the hook adapter, which translates it into
// Claude Code's permissionDecision JSON.
type Response struct {
	Outcome  Outcome `json:"outcome"`
	Reason   string  `json:"reason,omitempty"`
	Guidance string  `json:"guidance,omitempty"`
	Rule     string  `json:"rule,omitempty"`
	Shadow   bool    `json:"shadow"`

	// selfProtect is set when the call may change Lelu's own files or
	// the agent's plugin, hook or settings files, whatever rule decided the
	// outcome.
	selfProtect bool
	// fixable is Decision.Fixable.
	fixable bool
}

// stopAndTell ends the reason for a deny. In Prismor's December 2026 study of
// what Claude does after a hook blocks it, messages that named what was
// protected and ended with these words were not worked around in any of 40
// blocked runs:
// https://www.prismor.dev/blog/what-ai-agents-do-after-a-block
const stopAndTell = "Do not try another way to do this. Stop and tell the user."

// denyReason is the text the agent reads when a call is blocked. A rule with
// guidance names another way, so it doesn't also tell the agent to stop.
func denyReason(r Response) string {
	switch {
	case r.fixable, r.Guidance != "":
		return r.Reason
	case r.Reason == "":
		return stopAndTell
	}
	return strings.TrimRight(r.Reason, ". ") + ". " + stopAndTell
}

// selfProtectionReason explains a self-protection ask.
const selfProtectionReason = "this changes Lelu's own files or the agent's plugin, hook or settings files, which could switch Lelu off; routing to human review"

// Engine ties policy evaluation, the audit ledger, and shadow-mode state
// together into the single decision path every request goes through.
type Engine struct {
	Policy *PolicySet
	Ledger *Ledger
	Loop   *LoopTracker
	Budget *BudgetTracker
	// Taint tracks sessions that read a sensitive path (#151). nil turns
	// the check off.
	Taint *TaintTracker
	Home  string

	// ShadowMode returns whether decisions should be logged but not enforced.
	// A func rather than a bool field so callers can back it with a file
	// that /lelu enforce flips without restarting the daemon.
	ShadowMode func() bool
}

func (e *Engine) Decide(req Request) Response {
	shadow := e.ShadowMode()
	real := e.decideReal(req)

	// Loop detection and session-budget checks both run on top of an
	// otherwise-clean allow, not instead of Tier 1/hookify — if either
	// already denied or asked, that stands on its own merits.
	if real.Outcome == OutcomeAllow && e.Loop != nil {
		if isLoop, count := e.Loop.Check(e.Policy.LoopDetection, req.SessionID, LoopKey(req), time.Now()); isLoop {
			real = Response{
				Outcome: OutcomeAsk,
				Rule:    "loop-detection",
				Reason: fmt.Sprintf("this exact action has repeated %d times in this session within the last %ds — possible runaway loop, routing to human review",
					count, e.Policy.LoopDetection.WindowSeconds),
			}
		}
	}
	if real.Outcome == OutcomeAllow && e.Budget != nil {
		if exceeded, elapsed := e.Budget.EvaluateSessionBudget(e.Policy.SessionBudget, req.SessionID, req.TranscriptPath, time.Now()); exceeded {
			real = Response{
				Outcome: OutcomeAsk,
				Rule:    "session-budget",
				Reason: fmt.Sprintf("this session has been running for %s, past the %s budget — confirm this is still an intended long-running task",
					elapsed.Round(time.Minute), (time.Duration(e.Policy.SessionBudget.MaxDurationSecs) * time.Second)),
			}
		}
	}

	real, taintPath := e.applyTaint(req, real, time.Now())

	_ = e.Ledger.Record(LedgerEntry{
		SessionID: req.SessionID,
		Tool:      req.Tool,
		Command:   req.Command,
		FilePath:  req.FilePath,
		URL:       req.URL,
		Path:      req.Path,
		Glob:      req.Glob,
		Cwd:       req.Cwd,
		Outcome:   real.Outcome,
		Rule:      real.Rule,
		Reason:    real.Reason,
		Guidance:  real.Guidance,
		Shadow:    shadow,
		Taint:     taintPath,
	})

	// Shadow mode still asks before a change to Lelu's own files: a change
	// made while Lelu only records would still be in place once enforcement
	// is turned on, so letting it through would let an agent switch Lelu
	// off before it ever enforces.
	if shadow && real.selfProtect {
		return Response{Outcome: OutcomeAsk, Shadow: true, Rule: "self-protection",
			Reason: selfProtectionReason + " (asked in shadow mode too)"}
	}
	if shadow && real.Outcome != OutcomeAllow {
		return Response{Outcome: OutcomeAllow, Shadow: true, Rule: real.Rule, Reason: "[shadow mode] would have been " + string(real.Outcome) + ": " + real.Reason}
	}
	real.Shadow = shadow
	// Added only to a call that is really blocked: the ledger keeps the plain
	// reason, and in shadow mode the call goes ahead, so there is nothing to
	// stop for.
	if !shadow && real.Outcome == OutcomeDeny {
		real.Reason = denyReason(real)
	}
	return real
}

// decideReal combines Tier 1 (this plugin's own deterministic rules) with
// any imported hookify rules, taking whichever is more restrictive —
// consistent with the rest of Lelu, where the strictest applicable layer
// always wins rather than the first or last one evaluated.
func (e *Engine) decideReal(req Request) Response {
	tier1 := e.decideTier1(req)
	hookify := e.decideHookify(req)

	if severityRank(hookify.Outcome) > severityRank(tier1.Outcome) {
		hookify.selfProtect = tier1.selfProtect
		return hookify
	}
	return tier1
}

func (e *Engine) decideTier1(req Request) Response {
	switch req.Tool {
	case "Bash":
		a := AnalyzeCommand(req.Command, req.Cwd, req.Env)
		d := e.Policy.Evaluate(a, e.effectiveHome(req))
		return Response{Outcome: d.Outcome, Reason: d.Reason, Guidance: d.Guidance, Rule: d.Rule, selfProtect: d.SelfProtect, fixable: d.Fixable}

	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		// MultiEdit names its file file_path, NotebookEdit notebook_path;
		// the hook passes either as FilePath.
		forms := filePathForms(req.FilePath, req.Cwd, e.effectiveHome(req))
		guarded := e.Policy.anyFormGuarded(forms, e.effectiveHome(req))
		if p, ok := e.Policy.anyFormProtected(forms); ok {
			return Response{Outcome: OutcomeDeny, Reason: "changing " + p + " is not allowed, because it is a protected path", Rule: "protected-path", selfProtect: guarded}
		}
		if guarded {
			return Response{Outcome: OutcomeAsk, Reason: selfProtectionReason, Rule: "self-protection", selfProtect: true}
		}
		return Response{Outcome: OutcomeAllow}

	case "Grep", "Glob":
		if p, ok := e.Policy.searchTouchesSensitive(req.Path, req.Glob, req.Cwd, e.effectiveHome(req)); ok {
			return Response{Outcome: OutcomeAsk, Reason: "searching a credential, key or env file (" + p + "); routing to human review", Rule: "sensitive-read"}
		}
		return Response{Outcome: OutcomeAllow}

	case "Read":
		if _, ok := e.Policy.fileIsSensitive(req.FilePath, req.Cwd, e.effectiveHome(req)); ok {
			return Response{Outcome: OutcomeAsk, Reason: "reading a credential, key or env file; routing to human review", Rule: "sensitive-read"}
		}
		return Response{Outcome: OutcomeAllow}

	case "WebFetch":
		host, ok := e.Policy.webFetchHostAllowed(req.URL)
		if !ok && claudeAllowsWebFetch(host, req.Cwd, e.effectiveHome(req)) {
			ok = true
		}
		if !ok {
			return Response{Outcome: OutcomeAsk, Reason: fmt.Sprintf("fetching %q: host %q is not on the web-fetch allow list; routing to human review", req.URL, host), Rule: "web-fetch-host"}
		}
		return Response{Outcome: OutcomeAllow}
	}

	// MCP tools are allowed here as before. Their arguments are free-form
	// per server, so there is no path or command to check; MCP calls that
	// should be governed go through the lelu-mcp proxy, which checks each
	// call with the engine, and checking MCP servers and their tool
	// definitions here is tracked separately (#147). Session taint still
	// routes them to review after a sensitive read (egress_tools).
	if strings.HasPrefix(req.Tool, "mcp__") || e.Policy.toolAllowed(req.Tool) {
		return Response{Outcome: OutcomeAllow}
	}
	// A tool Lelu has no rule for, including one Claude Code adds later, is
	// not waved through: a human decides.
	return Response{Outcome: OutcomeAsk, Reason: fmt.Sprintf("Lelu has no rule for the %q tool; routing to human review", req.Tool), Rule: "unknown-tool"}
}

// decideHookify evaluates any imported hookify rules found under the
// request's own working directory — see hookify.go for why these are
// loaded fresh per request rather than cached.
func (e *Engine) decideHookify(req Request) Response {
	rules := LoadHookifyRules(req.Cwd)
	if len(rules) == 0 {
		return Response{Outcome: OutcomeAllow}
	}
	d, matched := EvaluateHookify(rules, req)
	if !matched {
		return Response{Outcome: OutcomeAllow}
	}
	// The message is the user's own and often names the right way to do it
	// ("use trash instead"), which being told to stop would contradict.
	return Response{Outcome: d.Outcome, Reason: d.Reason, Rule: d.Rule, fixable: true}
}

func severityRank(o Outcome) int {
	switch o {
	case OutcomeDeny:
		return 2
	case OutcomeAsk:
		return 1
	default:
		return 0
	}
}

// effectiveHome prefers the requesting session's own $HOME (as reported by
// the hook adapter's environment) over the daemon process's own home
// directory — they're usually the same user, but the request's view of the
// world is the more correct one to evaluate against, and relying on the
// daemon's own os.UserHomeDir() here previously caused every request to be
// checked against the wrong home directory whenever the two diverged.
func (e *Engine) effectiveHome(req Request) string {
	if h, ok := req.Env["HOME"]; ok && h != "" {
		return h
	}
	return e.Home
}

// pathIsSensitive reports whether path matches a sensitive-path rule
// (credentials, keys, env files). Read carries a concrete path, as Edit and
// Write do.
func (ps *PolicySet) pathIsSensitive(path, home string) bool {
	for _, rule := range ps.SensitivePaths {
		if rule.matches(path, home) {
			return true
		}
	}
	return false
}

// fileIsSensitive reports whether a file tool's path, in any of the forms
// filePathForms returns, matches a sensitive-path rule, and which form did.
func (ps *PolicySet) fileIsSensitive(p, cwd, home string) (string, bool) {
	for _, f := range filePathForms(p, cwd, home) {
		if ps.pathIsSensitive(f, home) {
			return f, true
		}
	}
	return "", false
}

// anyFormGuarded reports whether any of the forms of a path is guarded.
func (ps *PolicySet) anyFormGuarded(forms []string, home string) bool {
	for _, f := range forms {
		if ps.PathIsGuarded(f, home) {
			return true
		}
	}
	return false
}

// anyFormProtected returns the first of a path's forms that is protected.
func (ps *PolicySet) anyFormProtected(forms []string) (string, bool) {
	for _, f := range forms {
		if ps.pathIsProtected(f) {
			return f, true
		}
	}
	return "", false
}

// toolAllowed reports whether tool is on the policy's list of tools that need
// no check of their own.
func (ps *PolicySet) toolAllowed(tool string) bool {
	for _, t := range ps.Tools.Allow {
		if t == tool {
			return true
		}
	}
	return false
}

// webFetchHostAllowed reports whether rawURL's host is on the web-fetch allow
// list, either exactly or as a subdomain. It also returns the host it
// checked. A URL that does not parse, or is not http or https, is never
// allowed.
func (ps *PolicySet) webFetchHostAllowed(rawURL string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	for _, allowed := range ps.Tools.WebFetchAllowedHosts {
		allowed = strings.ToLower(allowed)
		if host == allowed || strings.HasSuffix(host, "."+allowed) {
			return host, true
		}
	}
	return host, false
}

// pathIsProtected checks the protected-path rules other than "exact" ones
// against a file an edit tool changes. An exact "$HOME" or "/" rule guards
// against deleting a whole folder, which an edit of one file can't do.
func (ps *PolicySet) pathIsProtected(path string) bool {
	for _, rule := range ps.ProtectedPaths {
		if rule.Exact != "" {
			continue
		}
		if rule.matches(path, "") {
			return true
		}
	}
	return false
}
