package daemon

import (
	"fmt"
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
}

func NewLoopTracker() *LoopTracker {
	return &LoopTracker{history: make(map[string][]loopEvent)}
}

// Check records this action under (sessionID, key) and reports whether it
// has now recurred cfg.RepeatThreshold times within the trailing
// cfg.WindowSeconds for that session.
//
// Reporting a loop starts the count for that key again, so a loop is reported
// once every RepeatThreshold repeats rather than on every repeat after the
// first report. It is not reported only once: the daemon doesn't learn whether
// the user approved, and a loop that keeps going should be raised again.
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
	kept = append(kept, loopEvent{key: key, ts: now})

	for _, e := range kept {
		if e.key == key {
			count++
		}
	}

	isLoop = count >= cfg.RepeatThreshold
	if isLoop {
		others := kept[:0]
		for _, e := range kept {
			if e.key != key {
				others = append(others, e)
			}
		}
		kept = others
	}
	lt.history[sessionID] = kept

	return isLoop, count
}

// LoopKey builds the identity a repeated action is tracked under — the
// exact tool + exact command, URL or edit, not a fuzzy similarity match. Exact
// repetition is the actual signature seen in the real runaway-loop and
// recursive-sub-agent issues this is meant to catch. An edit's key includes
// InputHash, so several different edits to one file are not a loop.
func LoopKey(req Request) string {
	switch req.Tool {
	case "Bash":
		return "Bash:" + req.Command
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		return req.Tool + ":" + req.FilePath + ":" + req.InputHash
	case "WebFetch":
		return "WebFetch:" + req.URL
	default:
		return ""
	}
}

// loopReason explains a loop-detection ask by what repeated.
func loopReason(req Request, count, windowSeconds int) string {
	what := "the same call has been made"
	switch req.Tool {
	case "Bash":
		what = "the same command has been run"
	case "Edit", "Write", "MultiEdit", "NotebookEdit":
		what = "the same change to " + req.FilePath + " has been made"
	case "WebFetch":
		what = "the same URL has been fetched"
	}
	return fmt.Sprintf("%s %d times in this session within %ds — possible runaway loop, routing to human review",
		what, count, windowSeconds)
}
