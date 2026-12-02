package server

import (
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/evaluator"
)

// Session taint (#151). Each authorization looks at one action, so a session
// could read a secret and then send it out with two actions that are each
// allowed. When the policy has a session_rules block and the caller sends a
// session_id, a sensitive read that was not denied taints the session, and
// every egress action later in that session is routed to human review.
//
// The session_id is chosen by the caller, so this guards an honest agent's
// session against prompt injection; it does not stop a caller that sends a
// new session_id for each call.

const (
	defaultSessionTaintTTL = 24 * time.Hour
	maxTaintedSessionKeys  = 10_000
)

type sessionTaintSource struct {
	Action string
	Path   string // the resource or argument that matched; empty when the action name did
	At     time.Time
}

// sessionTaintStore is bounded in memory: expired sessions go first, then
// the oldest. It does not survive an engine restart.
type sessionTaintStore struct {
	mu       sync.Mutex
	sessions map[string]sessionTaintSource
	max      int
}

func newSessionTaintStore() *sessionTaintStore {
	return &sessionTaintStore{sessions: make(map[string]sessionTaintSource), max: maxTaintedSessionKeys}
}

func sessionTaintKey(tenantID, sessionID string) string {
	return tenantID + "\x00" + sessionID
}

func (s *sessionTaintStore) mark(key string, src sessionTaintSource, ttl time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.sessions[key]; ok && src.At.Sub(old.At) < ttl {
		return // keep the first read, so the reason names where it started
	}
	if len(s.sessions) >= s.max {
		var oldestKey string
		var oldest time.Time
		for k, v := range s.sessions {
			if src.At.Sub(v.At) >= ttl {
				delete(s.sessions, k)
				continue
			}
			if oldestKey == "" || v.At.Before(oldest) {
				oldestKey, oldest = k, v.At
			}
		}
		if len(s.sessions) >= s.max && oldestKey != "" {
			delete(s.sessions, oldestKey)
		}
	}
	s.sessions[key] = src
}

func (s *sessionTaintStore) get(key string, ttl time.Duration, now time.Time) (sessionTaintSource, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.sessions[key]
	if !ok || now.Sub(v.At) >= ttl {
		return sessionTaintSource{}, false
	}
	return v, true
}

func sessionTaintTTL(rules evaluator.SessionRules) time.Duration {
	if rules.TTLSeconds <= 0 {
		return defaultSessionTaintTTL
	}
	return time.Duration(rules.TTLSeconds) * time.Second
}

// sessionTaintSubjects are what session_rules patterns are matched against:
// the action name, then every resource value and the path-like arguments.
func sessionTaintSubjects(req agentAuthorizeRequest) (action string, paths []string) {
	keys := make([]string, 0, len(req.Resource))
	for k := range req.Resource {
		keys = append(keys, k)
	}
	sort.Strings(keys) // a stable order, so the reason names the same path each time
	for _, k := range keys {
		if v := req.Resource[k]; v != "" {
			paths = append(paths, v)
		}
	}
	for _, k := range []string{"path", "file", "file_path", "url"} {
		if v, ok := req.Args[k].(string); ok && v != "" {
			paths = append(paths, v)
		}
	}
	return req.Action, paths
}

// sessionTaintMatch reports whether any pattern matches the action or one of
// the paths, and which path matched ("" for the action itself).
func sessionTaintMatch(patterns []string, req agentAuthorizeRequest) (string, bool) {
	action, paths := sessionTaintSubjects(req)
	for _, p := range patterns {
		if evaluator.MatchPattern(p, action) {
			return "", true
		}
	}
	for _, path := range paths {
		for _, p := range patterns {
			if evaluator.MatchPattern(p, path) {
				return path, true
			}
		}
	}
	return "", false
}

// applySessionTaint routes egress after a sensitive read to review, then
// records this action if it is a sensitive read that was not denied. It
// returns the outcome and reason to use. It only ever tightens.
func (h *Handler) applySessionTaint(req agentAuthorizeRequest, outcome decisionOutcome, reason string, now time.Time) (decisionOutcome, string, bool) {
	if h.sessionTaint == nil || h.eval == nil || req.SessionID == "" {
		return outcome, reason, false
	}
	rules := h.eval.SessionRules()
	if !rules.Enabled() {
		return outcome, reason, false
	}
	ttl := sessionTaintTTL(rules)
	key := sessionTaintKey(req.TenantID, req.SessionID)
	escalated := false

	if _, isEgress := sessionTaintMatch(rules.Egress, req); isEgress {
		if src, tainted := h.sessionTaint.get(key, ttl, now); tainted {
			if merged := moreRestrictive(outcome, outcomeReview); merged != outcome {
				what := src.Action
				if src.Path != "" {
					what = fmt.Sprintf("%s (%s)", src.Action, src.Path)
				}
				outcome = merged
				reason = fmt.Sprintf("%q sends data out, and earlier in this session %s was a sensitive read (at %s); routed to human review",
					req.Action, what, src.At.UTC().Format(time.RFC3339))
				escalated = true
			}
		}
	}

	// A denied read did not happen. A read sent to review may be approved,
	// and the engine does not track that here, so it taints too.
	if outcome != outcomeDeny {
		if path, isRead := sessionTaintMatch(rules.SensitiveRead, req); isRead {
			h.sessionTaint.mark(key, sessionTaintSource{Action: req.Action, Path: path, At: now}, ttl)
		}
	}
	return outcome, reason, escalated
}
