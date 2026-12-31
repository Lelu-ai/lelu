package evaluator

import (
	"fmt"
	"sort"
	"strings"
)

// ValidToolCapabilities are the recognized capability keys in policy
// `tool_capabilities`.
var ValidToolCapabilities = map[string]bool{
	"private_read":    true,
	"untrusted_input": true,
	"egress":          true,
	"destructive":     true,
	CapabilityNone:    true,
}

// CapabilityNone is the `tool_capabilities` key for tools the built-in
// patterns classify wrongly: a tool listed there has no capability.
const CapabilityNone = "none"

func validateToolCapabilities(tc map[string][]string) error {
	if len(tc) == 0 {
		return nil
	}
	keys := make([]string, 0, len(tc))
	for k := range tc {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !ValidToolCapabilities[k] {
			return fmt.Errorf("tool_capabilities.%s: unknown capability (must be one of private_read, untrusted_input, egress, destructive, none)", k)
		}
		for i, pat := range tc[k] {
			if strings.TrimSpace(pat) == "" {
				return fmt.Errorf("tool_capabilities.%s[%d]: pattern must not be empty", k, i)
			}
		}
	}
	return nil
}

// PosturePolicy is a read-only snapshot of the active YAML policy fields used
// by static NHI posture checks (such as COMBO-01).
type PosturePolicy struct {
	Rules            []PatternRule
	Roles            map[string]Role
	AgentScopes      map[string]AgentScope
	SessionRules     SessionRules
	ToolCapabilities map[string][]string

	policy *Policy // read-only reference for normalized pattern matching
}

// PosturePolicy returns a read-only snapshot of the active YAML policy for
// static posture analysis. Returns nil if no YAML policy is loaded or if a
// non-YAML engine (Rego/Cedar) is active.
func (e *Evaluator) PosturePolicy() *PosturePolicy {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.cedar != nil || e.rego != nil || e.policy == nil {
		return nil
	}
	p := e.policy

	rules := make([]PatternRule, len(p.Rules))
	copy(rules, p.Rules)

	roles := make(map[string]Role, len(p.Roles))
	for k, r := range p.Roles {
		roles[k] = Role{
			Allow: append([]string(nil), r.Allow...),
			Deny:  append([]string(nil), r.Deny...),
		}
	}

	scopes := make(map[string]AgentScope, len(p.AgentScopes))
	for k, sc := range p.AgentScopes {
		scopes[k] = AgentScope{
			Inherits:    sc.Inherits,
			Deny:        append([]string(nil), sc.Deny...),
			Compute:     append([]ComputeRule(nil), sc.Compute...),
			Constraints: append([]Constraint(nil), sc.Constraints...),
			CanDelegate: append([]DelegationRule(nil), sc.CanDelegate...),
			MinTrust:    sc.MinTrust,
		}
	}

	sr := SessionRules{
		SensitiveRead: append([]string(nil), p.SessionRules.SensitiveRead...),
		Egress:        append([]string(nil), p.SessionRules.Egress...),
		TTLSeconds:    p.SessionRules.TTLSeconds,
	}

	var tc map[string][]string
	if len(p.ToolCapabilities) > 0 {
		tc = make(map[string][]string, len(p.ToolCapabilities))
		for k, pats := range p.ToolCapabilities {
			tc[k] = append([]string(nil), pats...)
		}
	}

	return &PosturePolicy{
		Rules:            rules,
		Roles:            roles,
		AgentScopes:      scopes,
		SessionRules:     sr,
		ToolCapabilities: tc,
		policy:           p,
	}
}

// ResolveScopeName finds the first candidate name that matches a key in
// AgentScopes, or returns "" if none match.
func (pp *PosturePolicy) ResolveScopeName(candidates ...string) string {
	if pp == nil {
		return ""
	}
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if _, ok := pp.AgentScopes[c]; ok {
			return c
		}
	}
	return ""
}

// MatchRule reports whether rule matches the given actor and action using the
// policy's normalized action matching (including `except`) and actor globbing.
func (pp *PosturePolicy) MatchRule(rule PatternRule, actor, action string) bool {
	if pp == nil || pp.policy == nil {
		return false
	}
	if !pp.policy.ruleMatches(rule, newActionName(action)) {
		return false
	}
	if rule.Actor != "" && !matchGlob(rule.Actor, actor) {
		return false
	}
	return true
}

// IsActionDenied reports whether action is unconditionally denied for actor by
// top-level rules, agent scope deny patterns, or inherited role deny patterns.
func (pp *PosturePolicy) IsActionDenied(actor, action string) bool {
	if pp == nil || pp.policy == nil {
		return false
	}
	act := newActionName(action)
	for _, rule := range pp.Rules {
		if !pp.policy.ruleMatches(rule, act) {
			continue
		}
		if rule.Actor != "" && !matchGlob(rule.Actor, actor) {
			continue
		}
		if rule.When != "" {
			// A conditional deny leaves the other calls to the rules below.
			// Any other conditional decision lets some calls past them.
			if rule.Decision == "deny" {
				continue
			}
			return false
		}
		return rule.Decision == "deny"
	}
	if scope, ok := pp.AgentScopes[actor]; ok {
		for _, d := range scope.Deny {
			if pp.policy.match(d, act) {
				return true
			}
		}
		if role, ok := pp.Roles[scope.Inherits]; ok {
			for _, d := range role.Deny {
				if pp.policy.match(d, act) {
					return true
				}
			}
		}
	}
	return false
}

// IsActionGated reports whether action is unconditionally gated for actor by
// a policy rule (human_review, deny, or compute) or by scope/role deny rules.
// Rules with a `when:` condition are not treated as unconditional gates.
func (pp *PosturePolicy) IsActionGated(actor, action string) bool {
	if pp == nil || pp.policy == nil {
		return false
	}
	act := newActionName(action)
	for _, rule := range pp.Rules {
		if !pp.policy.ruleMatches(rule, act) {
			continue
		}
		if rule.Actor != "" && !matchGlob(rule.Actor, actor) {
			continue
		}
		if rule.When != "" {
			// A conditional gate leaves the other calls to the rules below.
			// A conditional allow lets some calls out before any of them.
			if rule.Decision == "allow" {
				return false
			}
			continue
		}
		switch rule.Decision {
		case "human_review", "deny", "compute":
			return true
		case "allow":
			return false
		}
	}
	if scope, ok := pp.AgentScopes[actor]; ok {
		for _, d := range scope.Deny {
			if pp.policy.match(d, act) {
				return true
			}
		}
		for _, cr := range scope.Compute {
			if pp.policy.match(cr.Action, act) {
				return true
			}
		}
		if role, ok := pp.Roles[scope.Inherits]; ok {
			for _, d := range role.Deny {
				if pp.policy.match(d, act) {
					return true
				}
			}
		}
	}
	return false
}

// isActionPermittedByScope reports whether an action is permitted by scopeName
// (either via a top-level allow rule or the scope's inherited role allow list,
// and not hard-denied).
func (pp *PosturePolicy) isActionPermittedByScope(scopeName, action string) bool {
	if pp == nil || pp.policy == nil {
		return false
	}
	if pp.IsActionDenied(scopeName, action) {
		return false
	}
	act := newActionName(action)
	for _, rule := range pp.Rules {
		if !pp.policy.ruleMatches(rule, act) {
			continue
		}
		if rule.Actor != "" && !matchGlob(rule.Actor, scopeName) {
			continue
		}
		if rule.Decision == "allow" {
			return true // with a condition, for some calls
		}
		if rule.When != "" {
			continue
		}
		if rule.Decision == "deny" {
			return false
		}
	}
	scope, ok := pp.AgentScopes[scopeName]
	if !ok || scope.Inherits == "" {
		return false
	}
	role, ok := pp.Roles[scope.Inherits]
	if !ok {
		return false
	}
	for _, a := range role.Allow {
		if pp.policy.match(a, act) {
			return true
		}
	}
	return false
}

// AgentReachableTools collects the deduplicated, sorted list of tools an agent
// can reach from its agent_scope (inherited role allow list + top-level allow
// rules), its registered scopes, and any pinned MCP tools permitted by its
// policy scope. Tools unconditionally denied by policy are excluded.
func (pp *PosturePolicy) AgentReachableTools(scopeName string, registeredScopes, mcpTools []string) []string {
	seen := make(map[string]struct{})
	add := func(tool string) {
		tool = strings.TrimSpace(tool)
		if tool == "" || tool == "*" {
			return
		}
		if pp != nil && pp.IsActionDenied(scopeName, tool) {
			return
		}
		seen[tool] = struct{}{}
	}

	// 1. Registered agent scopes (explicitly granted to the identity).
	for _, sc := range registeredScopes {
		add(sc)
	}

	if pp != nil {
		// 2. Policy agent_scope inherited role allow patterns.
		if scope, ok := pp.AgentScopes[scopeName]; ok && scope.Inherits != "" {
			if role, ok := pp.Roles[scope.Inherits]; ok {
				for _, a := range role.Allow {
					add(a)
				}
			}
		}
		// 3. Top-level allow rules matching this actor.
		for _, rule := range pp.Rules {
			if rule.Decision != "allow" || rule.Match == "" {
				continue
			}
			if rule.Actor != "" && scopeName != "" && !matchGlob(rule.Actor, scopeName) {
				continue
			}
			if rule.Actor != "" && scopeName == "" {
				continue
			}
			add(rule.Match)
		}
		// 4. Pinned MCP tools that this policy scope permits.
		if scopeName != "" {
			for _, tool := range mcpTools {
				if pp.isActionPermittedByScope(scopeName, tool) {
					add(tool)
				}
			}
		}
	}

	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for t := range seen {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}
