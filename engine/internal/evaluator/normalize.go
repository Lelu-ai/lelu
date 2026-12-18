package evaluator

import (
	"fmt"
	"sort"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/lelu-ai/lelu/engine/internal/injection"
)

// ─── Name normalization ──────────────────────────────────────────────────────
//
// Action and tool names come from agents and MCP servers, not from the policy
// author, so a deny pattern such as "*delete*" has to match "DeleteUser",
// "delete-user", "DELETE USER" and "dеlete_user" (Cyrillic е) as well as
// "delete_user". Matching compares normalized forms of both the pattern and
// the name:
//
//  1. NFKC (fullwidth and other compatibility forms become plain letters)
//  2. UTS #39 confusable folding (Cyrillic/Greek lookalikes become ASCII),
//     sharing injection.FoldRune with the prompt-injection screen
//  3. invisible runes (zero-width, bidi controls, tags, variation selectors)
//     are dropped
//  4. camelCase and PascalCase boundaries become "_" ("DeleteUser" -> "delete_user",
//     "HTTPPost" -> "http_post")
//  5. lowercase, with "-", "." and whitespace treated as "_" and runs of "_"
//     collapsed
//
// "*" is not touched by any step, so wildcards survive.
//
// Each name has two forms. The snake form applies step 4; the flat form does
// not. A pattern matches when its snake form matches the name's snake form or
// its flat form matches the name's flat form. The flat form catches odd
// casing that step 4 would split inside a word: "deLete" is "de_lete" in snake
// form, which "*delete*" does not match, but "delete" in flat form, which it does.

// actionName is a name normalized once per evaluation.
type actionName struct {
	snake string
	flat  string
}

// namePattern is a policy pattern normalized once per policy load.
type namePattern struct {
	snake string
	flat  string
	any   bool // the pattern is "*"
}

func newActionName(s string) actionName {
	return actionName{snake: normalizeName(s, true), flat: normalizeName(s, false)}
}

func newNamePattern(p string) namePattern {
	if p == "*" {
		return namePattern{snake: "*", flat: "*", any: true}
	}
	return namePattern{snake: normalizeName(p, true), flat: normalizeName(p, false)}
}

// NormalizeName returns the canonical form an action or tool name is matched
// in: NFKC, confusables folded, invisible runes dropped, camelCase split into
// snake_case, lowercased, with "-", "." and spaces as "_". Exported so other
// components (and policy tooling) can show what a name is matched as.
func NormalizeName(s string) string { return normalizeName(s, true) }

// NormalizeNameNoSplit is NormalizeName without the camelCase split:
// "fetchRecords" stays one token, "fetchrecords". Use it where splitting a
// name into more tokens could loosen a decision (see isReadOnlyAction in the
// server package).
func NormalizeNameNoSplit(s string) string { return normalizeName(s, false) }

func isNameSeparator(r rune) bool {
	return r == '_' || r == '-' || r == '.' || unicode.IsSpace(r)
}

func normalizeName(s string, splitCamel bool) string {
	if s == "" {
		return ""
	}
	s = norm.NFKC.String(s)
	runes := make([]rune, 0, len(s))
	for _, r := range s {
		if injection.IsInvisibleRune(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		runes = append(runes, r)
	}
	var b strings.Builder
	b.Grow(len(s) + 4)
	lastSep := false
	for i, r := range runes {
		if isNameSeparator(r) {
			if !lastSep {
				b.WriteByte('_')
				lastSep = true
			}
			continue
		}
		if splitCamel && i > 0 && unicode.IsUpper(r) && !lastSep {
			prev := runes[i-1]
			nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				b.WriteByte('_')
			}
		}
		b.WriteRune(injection.FoldRune(r))
		lastSep = false
	}
	return b.String()
}

// matches reports whether pattern p matches the normalized name a.
func (p namePattern) matches(a actionName) bool {
	if p.any {
		return true
	}
	return matchGlob(p.snake, a.snake) || matchGlob(p.flat, a.flat)
}

// matchGlob checks whether a pattern matches a string literally.
//
// Supported pattern syntax: "*" is a multi-character wildcard, usable any
// number of times and in any position:
//
//	"*"             — matches everything
//	"read_*"        — prefix wildcard (action must start with "read_")
//	"*_prod"        — suffix wildcard (action must end with "_prod")
//	"*_prod_*"      — contains wildcard (action must contain "_prod_")
//	"write_*_prod"  — wildcard in the middle (action must start with "write_"
//	                  and end with "_prod", in that order)
//	"read_file"     — exact match (no wildcards)
func matchGlob(pattern, action string) bool {
	if pattern == "*" {
		return true
	}
	if !strings.Contains(pattern, "*") {
		return pattern == action
	}

	segments := strings.Split(pattern, "*")
	anchoredStart := segments[0] != ""             // pattern does not start with "*"
	anchoredEnd := segments[len(segments)-1] != "" // pattern does not end with "*"

	rest := action
	for i, seg := range segments {
		if seg == "" {
			continue
		}
		if i == 0 && anchoredStart {
			if !strings.HasPrefix(rest, seg) {
				return false
			}
			rest = rest[len(seg):]
			continue
		}
		if i == len(segments)-1 && anchoredEnd {
			return strings.HasSuffix(rest, seg)
		}
		idx := strings.Index(rest, seg)
		if idx == -1 {
			return false
		}
		rest = rest[idx+len(seg):]
	}
	return true
}

// matchAction reports whether a policy pattern matches an action name after
// both are normalized. Callers that match many patterns against one action
// should normalize the action once with newActionName instead.
func matchAction(pattern, action string) bool {
	return newNamePattern(pattern).matches(newActionName(action))
}

// ─── Per-policy pattern cache ────────────────────────────────────────────────

// policyPatterns returns every action pattern in p, in a stable order, each
// paired with where it appears in the policy.
func policyPatterns(p *Policy) [][2]string {
	var out [][2]string
	add := func(where, pat string) {
		if pat != "" {
			out = append(out, [2]string{where, pat})
		}
	}
	for i, r := range p.Rules {
		add(fmt.Sprintf("rules[%d] (%q).match", i, r.ID), r.Match)
		for j, ex := range r.Except {
			add(fmt.Sprintf("rules[%d] (%q).except[%d]", i, r.ID, j), ex)
		}
	}
	roleNames := make([]string, 0, len(p.Roles))
	for n := range p.Roles {
		roleNames = append(roleNames, n)
	}
	sort.Strings(roleNames)
	for _, n := range roleNames {
		for i, a := range p.Roles[n].Allow {
			add(fmt.Sprintf("roles.%s.allow[%d]", n, i), a)
		}
		for i, d := range p.Roles[n].Deny {
			add(fmt.Sprintf("roles.%s.deny[%d]", n, i), d)
		}
	}
	if u := p.UserPermissions; u != nil {
		userRoles := make([]string, 0, len(u.Roles))
		for n := range u.Roles {
			userRoles = append(userRoles, n)
		}
		sort.Strings(userRoles)
		for _, n := range userRoles {
			for i, a := range u.Roles[n].Allow {
				add(fmt.Sprintf("user_permissions.roles.%s.allow[%d]", n, i), a)
			}
			for i, d := range u.Roles[n].Deny {
				add(fmt.Sprintf("user_permissions.roles.%s.deny[%d]", n, i), d)
			}
		}
	}
	scopeNames := make([]string, 0, len(p.AgentScopes))
	for n := range p.AgentScopes {
		scopeNames = append(scopeNames, n)
	}
	sort.Strings(scopeNames)
	for _, n := range scopeNames {
		for i, d := range p.AgentScopes[n].Deny {
			add(fmt.Sprintf("agent_scopes.%s.deny[%d]", n, i), d)
		}
		for i, c := range p.AgentScopes[n].Compute {
			add(fmt.Sprintf("agent_scopes.%s.compute[%d].action", n, i), c.Action)
		}
	}
	for i, s := range p.SessionRules.SensitiveRead {
		add(fmt.Sprintf("session_rules.sensitive_read[%d]", i), s)
	}
	for i, s := range p.SessionRules.Egress {
		add(fmt.Sprintf("session_rules.egress[%d]", i), s)
	}
	for i, c := range p.Criticality {
		add(fmt.Sprintf("criticality[%d].match", i), c.Match)
	}
	return out
}

// compilePatterns normalizes every pattern in p once, at load time.
func compilePatterns(p *Policy) {
	p.patterns = make(map[string]namePattern)
	for _, wp := range policyPatterns(p) {
		if _, ok := p.patterns[wp[1]]; !ok {
			p.patterns[wp[1]] = newNamePattern(wp[1])
		}
	}
}

// pattern returns the normalized form of pat, from the load-time cache when
// it is there.
func (p *Policy) pattern(pat string) namePattern {
	if np, ok := p.patterns[pat]; ok {
		return np
	}
	return newNamePattern(pat)
}

// match reports whether policy pattern pat matches the normalized action a.
func (p *Policy) match(pat string, a actionName) bool {
	return p.pattern(pat).matches(a)
}

// ruleMatches reports whether a top-level rule's match pattern matches a and
// none of its except patterns do. The actor and when are checked separately.
func (p *Policy) ruleMatches(r PatternRule, a actionName) bool {
	if !p.match(r.Match, a) {
		return false
	}
	for _, ex := range r.Except {
		if p.match(ex, a) {
			return false
		}
	}
	return true
}

// policyWarnings lists patterns that do not mean what they look like. Matching
// is case-insensitive and folds lookalike characters, so a pattern written
// with capitals or non-ASCII letters matches as its normalized form, which an
// author reading "DeleteUser" may not expect.
func policyWarnings(p *Policy) []string {
	var out []string
	for _, wp := range policyPatterns(p) {
		where, pat := wp[0], wp[1]
		hasUpper, hasNonASCII := false, false
		for _, r := range pat {
			if unicode.IsUpper(r) {
				hasUpper = true
			}
			if r > unicode.MaxASCII {
				hasNonASCII = true
			}
		}
		switch {
		case hasNonASCII:
			out = append(out, fmt.Sprintf("%s: pattern %q contains non-ASCII characters; names are matched after NFKC and lookalike folding, so it matches as %q", where, pat, NormalizeName(pat)))
		case hasUpper:
			out = append(out, fmt.Sprintf("%s: pattern %q contains uppercase letters; names are matched case-insensitively with camelCase split into snake_case, so it matches as %q", where, pat, NormalizeName(pat)))
		}
	}
	out = append(out, exceptWarnings(p)...)
	return out
}

// exceptWarnings lists except entries that can never apply: an exact name
// (no "*") that the rule's own match pattern does not match. Such an entry is
// usually a typo, and the rule then denies (or reviews) the name its author
// meant to carve out.
func exceptWarnings(p *Policy) []string {
	var out []string
	for i, r := range p.Rules {
		for j, ex := range r.Except {
			if strings.Contains(ex, "*") {
				continue
			}
			if !p.match(r.Match, newActionName(ex)) {
				out = append(out, fmt.Sprintf("rules[%d] (%q).except[%d]: %q is not matched by the rule's match pattern %q, so this exception never applies", i, r.ID, j, ex, r.Match))
			}
		}
	}
	return out
}
