package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"
)

// LoopConfig controls retry-storm detection: the same exact action,
// repeated too many times too quickly within one session — the signature
// behind runaway loops and unbounded sub-agent recursion, as distinct from
// any single action being dangerous on its own.
type LoopConfig struct {
	Enabled         bool `json:"enabled"`
	RepeatThreshold int  `json:"repeat_threshold"`
	WindowSeconds   int  `json:"window_seconds"`
}

type loopEvent struct {
	key string
	ts  time.Time
}

// LoopTracker keeps a short rolling history of recent actions per session in
// memory. It's process-local and non-persistent by design — restarting the
// daemon resetting the count is an acceptable tradeoff for not needing a
// database for something this small, and a self-start right after a crash
// (see lelu-hook) is exactly the situation where forgiving a fresh count is
// the friendlier failure mode anyway.
type LoopTracker struct {
	mu      sync.Mutex
	history map[string][]loopEvent
	asked   map[string]bool
}

func NewLoopTracker() *LoopTracker {
	return &LoopTracker{
		history: make(map[string][]loopEvent),
		asked:   make(map[string]bool),
	}
}

// Check records this action under (sessionID, key) and reports whether it
// has now reached cfg.RepeatThreshold within the trailing cfg.WindowSeconds
// for that session (asking once per loop until the key ages out of the window).
func (lt *LoopTracker) Check(cfg LoopConfig, sessionID, key string, now time.Time) (isLoop bool, count int) {
	if !cfg.Enabled || sessionID == "" || key == "" {
		return false, 0
	}

	lt.mu.Lock()
	defer lt.mu.Unlock()

	cutoff := now.Add(-time.Duration(cfg.WindowSeconds) * time.Second)

	kept := lt.history[sessionID][:0]
	for _, e := range lt.history[sessionID] {
		if e.ts.After(cutoff) {
			kept = append(kept, e)
		}
	}
	// If the key had already aged out of the window before this call, allow asking again.
	stillPresent := false
	for _, e := range kept {
		if e.key == key {
			stillPresent = true
			break
		}
	}
	askKey := sessionID + "\x00" + key
	if !stillPresent {
		delete(lt.asked, askKey)
	}

	kept = append(kept, loopEvent{key: key, ts: now})
	lt.history[sessionID] = kept

	for _, e := range kept {
		if e.key == key {
			count++
		}
	}

	if count >= cfg.RepeatThreshold && !lt.asked[askKey] {
		lt.asked[askKey] = true
		return true, count
	}
	return false, count
}

// LoopKey builds the identity a repeated action is tracked under — the
// exact tool + exact command/path/content, not a fuzzy similarity match.
// Edits include a hash of old_string+new_string (or content) so distinct
// edits to the same file never trip loop detection.
func LoopKey(req Request) string {
	switch req.Tool {
	case "Bash":
		return "Bash:" + req.Command
	case "Edit", "MultiEdit", "NotebookEdit":
		if req.OldString != "" || req.NewString != "" || req.Content != "" {
			h := sha256.Sum256([]byte(req.OldString + "\x00" + req.NewString + "\x00" + req.Content))
			return req.Tool + ":" + req.FilePath + ":" + hex.EncodeToString(h[:8])
		}
		return req.Tool + ":" + req.FilePath
	case "Write":
		if req.Content != "" {
			h := sha256.Sum256([]byte(req.Content))
			return "Write:" + req.FilePath + ":" + hex.EncodeToString(h[:8])
		}
		return "Write:" + req.FilePath
	case "WebFetch":
		return "WebFetch:" + req.URL
	default:
		return ""
	}
}

func loopTargetLabel(req Request) string {
	switch req.Tool {
	case "Bash":
		if req.Command != "" {
			return "Bash command"
		}
		return "Bash"
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		if req.FilePath != "" {
			return req.Tool + " on " + req.FilePath
		}
		return req.Tool
	case "WebFetch":
		if req.URL != "" {
			return "WebFetch to " + req.URL
		}
		return "WebFetch"
	default:
		return req.Tool
	}
}
