package evaluator

// SessionRules is the policy's top-level `session_rules` block (#151). It
// tags actions and resource paths as sensitive reads and as egress. After a
// sensitive read in a session, the engine routes every egress action in the
// same session to human review. It does not change how rules match.
//
//	session_rules:
//	  sensitive_read: ["read_secret*", "*/.env", "*/.ssh/*", "*secrets/*"]
//	  egress: ["http_*", "send_*", "*upload*", "git_push"]
//	  ttl_seconds: 86400
//
// Patterns use the same "*" wildcard syntax and name normalization as rule
// `match`, so "send_*" also tags "SendEmail" and "send-email".
type SessionRules struct {
	SensitiveRead []string `yaml:"sensitive_read,omitempty"`
	Egress        []string `yaml:"egress,omitempty"`
	// TTLSeconds is how long a sensitive read keeps a session tainted.
	// 0 means 24 hours.
	TTLSeconds int `yaml:"ttl_seconds,omitempty"`
}

// Enabled reports whether the block tags anything.
func (s SessionRules) Enabled() bool {
	return len(s.SensitiveRead) > 0 && len(s.Egress) > 0
}

// SessionRules returns the loaded policy's session_rules block.
func (e *Evaluator) SessionRules() SessionRules {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.policy == nil {
		return SessionRules{}
	}
	return e.policy.SessionRules
}

// MatchPattern reports whether s matches a policy pattern, using the same
// wildcard rules and name normalization as a rule's `match` (case, lookalike
// characters, camelCase and separators do not matter; see normalize.go). An
// empty pattern matches nothing.
func MatchPattern(pattern, s string) bool {
	if pattern == "" {
		return false
	}
	return matchAction(pattern, s)
}

// MatchAnyPattern reports whether s matches any of patterns, normalizing s
// once. Empty patterns match nothing.
func MatchAnyPattern(patterns []string, s string) bool {
	if len(patterns) == 0 {
		return false
	}
	name := newActionName(s)
	for _, p := range patterns {
		if p != "" && newNamePattern(p).matches(name) {
			return true
		}
	}
	return false
}
