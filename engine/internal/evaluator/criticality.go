package evaluator

import (
	"fmt"
	"strings"
)

// CriticalityRule is one entry of the policy's top-level `criticality` block
// (#251). The engine rates each action's criticality for its risk model; by
// default from keywords in the name ("delete" is high, "read" is low), which
// guesses wrong for names like get_transfer_status (high, because of
// "transfer") or sync_accounts (the medium default). A criticality rule sets
// the level directly:
//
//	criticality:
//	  - match: "get_transfer_status"   # exact name
//	    level: low
//	  - match: "billing_*"             # glob, same syntax as rule match
//	    level: high
//	  - match: "*"                     # every tool from one MCP server
//	    server: "stripe"
//	    level: high
//
// The first matching entry wins. match uses the same wildcard syntax and name
// normalization as a rule's match. server, when set, is a glob on the MCP
// server name the call came through (mcp_tool.server), matched literally; an
// entry with a server never matches a call without one.
type CriticalityRule struct {
	Match  string `yaml:"match"`
	Server string `yaml:"server,omitempty"`
	Level  string `yaml:"level"`
}

// CriticalityLevels are the accepted values of a criticality rule's level.
var CriticalityLevels = []string{"low", "medium", "high"}

func validCriticalityLevel(level string) bool {
	for _, l := range CriticalityLevels {
		if level == l {
			return true
		}
	}
	return false
}

func validateCriticality(rules []CriticalityRule) error {
	for i, r := range rules {
		if strings.TrimSpace(r.Match) == "" {
			return fmt.Errorf("criticality[%d]: match is required", i)
		}
		if !validCriticalityLevel(r.Level) {
			return fmt.Errorf("criticality[%d]: level %q must be one of %s", i, r.Level, strings.Join(CriticalityLevels, ", "))
		}
	}
	return nil
}

// CriticalityOverride returns the level ("low", "medium" or "high") of the
// first criticality rule that matches action and server, and false when none
// does or no YAML policy is loaded.
func (e *Evaluator) CriticalityOverride(action, server string) (string, bool) {
	e.mu.RLock()
	p := e.policy
	e.mu.RUnlock()
	if p == nil || len(p.Criticality) == 0 {
		return "", false
	}
	act := newActionName(action)
	server = strings.TrimSpace(server)
	for _, r := range p.Criticality {
		if r.Server != "" && (server == "" || !matchGlob(r.Server, server)) {
			continue
		}
		if p.match(r.Match, act) {
			return r.Level, true
		}
	}
	return "", false
}
