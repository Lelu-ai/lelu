package oidcverify

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// A template is literal text with {claim} placeholders. {a.b} reads the b
// member of the object claim a. A placeholder whose claim is missing, empty
// or not a string, number or bool makes the whole mapping fail: an identity
// built from half a template would name someone else.
type template []templatePart

type templatePart struct {
	literal string
	claim   []string // nil for a literal part
}

func parseTemplate(src string) (template, error) {
	var out template
	rest := src
	for rest != "" {
		open := strings.IndexByte(rest, '{')
		close := strings.IndexByte(rest, '}')
		if open < 0 {
			if close >= 0 {
				return nil, fmt.Errorf("unmatched } in %q", src)
			}
			out = append(out, templatePart{literal: rest})
			break
		}
		if close >= 0 && close < open {
			return nil, fmt.Errorf("unmatched } in %q", src)
		}
		if open > 0 {
			out = append(out, templatePart{literal: rest[:open]})
		}
		end := strings.IndexByte(rest[open:], '}')
		if end < 0 {
			return nil, fmt.Errorf("unclosed { in %q", src)
		}
		name := strings.TrimSpace(rest[open+1 : open+end])
		if name == "" || strings.ContainsAny(name, "{") {
			return nil, fmt.Errorf("bad placeholder in %q", src)
		}
		path := strings.Split(name, ".")
		for _, p := range path {
			if p == "" {
				return nil, fmt.Errorf("bad placeholder {%s} in %q", name, src)
			}
		}
		out = append(out, templatePart{claim: path})
		rest = rest[open+end+1:]
	}
	return out, nil
}

// render fills the template from claims.
func (t template) render(claims map[string]any) (string, error) {
	var b strings.Builder
	for _, p := range t {
		if p.claim == nil {
			b.WriteString(p.literal)
			continue
		}
		v, ok := lookupClaim(claims, p.claim)
		if !ok {
			return "", fmt.Errorf("claim %q is missing", strings.Join(p.claim, "."))
		}
		s, ok := scalarString(v)
		if !ok || s == "" {
			return "", fmt.Errorf("claim %q is empty or not a string, number or bool", strings.Join(p.claim, "."))
		}
		b.WriteString(s)
	}
	return b.String(), nil
}

// lookupClaim follows path through nested objects. Claim names may contain
// dots themselves (Kubernetes puts its claims under "kubernetes.io"), so at
// each level the longest run of segments that names a member wins:
// {kubernetes.io.namespace} reads claims["kubernetes.io"]["namespace"].
func lookupClaim(claims map[string]any, path []string) (any, bool) {
	if len(path) == 0 {
		return claims, true
	}
	for i := len(path); i >= 1; i-- {
		v, ok := claims[strings.Join(path[:i], ".")]
		if !ok {
			continue
		}
		if i == len(path) {
			return v, true
		}
		if m, isMap := v.(map[string]any); isMap {
			if out, found := lookupClaim(m, path[i:]); found {
				return out, true
			}
		}
	}
	return nil, false
}

// scalarString renders a JSON scalar. Integral numbers are written without
// an exponent or fraction, so a numeric ID renders as 12345, not 1.2345e+04.
func scalarString(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case bool:
		return strconv.FormatBool(x), true
	case float64:
		if x == math.Trunc(x) && math.Abs(x) < 1<<53 {
			return strconv.FormatInt(int64(x), 10), true
		}
		return strconv.FormatFloat(x, 'f', -1, 64), true
	default:
		return "", false
	}
}

// claimStrings returns a claim as strings: a scalar as one, a list as its
// scalar elements.
func claimStrings(v any) []string {
	if s, ok := scalarString(v); ok {
		return []string{s}
	}
	if l, ok := v.([]any); ok {
		out := make([]string, 0, len(l))
		for _, e := range l {
			if s, ok := scalarString(e); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// checkRequire applies an issuer's require: rules.
func checkRequire(require map[string]StringList, claims map[string]any) error {
	for claim, patterns := range require {
		v, ok := lookupClaim(claims, strings.Split(claim, "."))
		if !ok {
			return fmt.Errorf("required claim %q is missing", claim)
		}
		vals := claimStrings(v)
		matched := false
		for _, s := range vals {
			for _, p := range patterns {
				if globMatch(p, s) {
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
		if !matched {
			return fmt.Errorf("claim %q does not match the issuer's require rule", claim)
		}
	}
	return nil
}

// globMatch matches s against p, where * matches any run of characters,
// slashes included (unlike path.Match), and nothing else is special.
func globMatch(p, s string) bool {
	if !strings.Contains(p, "*") {
		return p == s
	}
	parts := strings.Split(p, "*")
	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]
	last := parts[len(parts)-1]
	for _, mid := range parts[1 : len(parts)-1] {
		i := strings.Index(s, mid)
		if i < 0 {
			return false
		}
		s = s[i+len(mid):]
	}
	return strings.HasSuffix(s, last)
}

// Actor is one link of an RFC 8693 delegation chain, read from an act
// claim.
type Actor struct {
	Subject string `json:"sub"`
	Issuer  string `json:"iss,omitempty"`
}

// maxActDepth bounds how deep a nested act claim is read.
const maxActDepth = 8

// actChain reads the RFC 8693 act claim. act names the current actor and
// its own act the one before it, so the result is ordered from the first
// delegate to the current one.
func actChain(claims map[string]any) ([]Actor, error) {
	var chain []Actor
	cur, ok := claims["act"]
	for depth := 0; ok; depth++ {
		if depth == maxActDepth {
			return nil, errors.New("act claim is nested too deeply")
		}
		m, isMap := cur.(map[string]any)
		if !isMap {
			return nil, errors.New("act claim is not an object")
		}
		sub, _ := m["sub"].(string)
		if sub == "" {
			return nil, errors.New("act claim has no sub")
		}
		iss, _ := m["iss"].(string)
		chain = append(chain, Actor{Subject: sub, Issuer: iss})
		cur, ok = m["act"]
	}
	// Reverse: the innermost act is the first delegate.
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain, nil
}
