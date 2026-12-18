// Package alignment judges whether an agent's tool call serves the request
// the user originally made (#380). The engine uses a judgment only to let a
// policy rule that opted in (auto_approve: task_aligned) skip human review of
// a low-risk call; every other check still applies. See
// docs/TASK_ALIGNED_AUTO_APPROVE.md for the threat model.
//
// The default judge, Lexical, is deterministic and explainable: the call is
// aligned only when its action name and every argument and resource value it
// checks appear in the request text. It does not read meaning into the
// request, so it misses paraphrases (a missed approval goes to a human, as it
// would without this feature) rather than guessing. A stronger judge, for
// example a model, can implement Judge; nothing here depends on one.
package alignment

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// JudgeLexical names the default judge in judgments and audit records.
const JudgeLexical = "lexical-v1"

// Limits on what the lexical judge grounds. A value or call past them is not
// aligned: it goes to a human rather than being partly checked.
const (
	// MaxValueBytes is the longest single value the judge grounds. Longer
	// values (file contents, message bodies) are not something a user types
	// into their request, so a call carrying one is never aligned.
	MaxValueBytes = 256
	// MaxValues is how many argument and resource values one call may carry.
	MaxValues = 32
	// MaxDepth is how deeply nested an argument may be.
	MaxDepth = 4
)

// Input is what a judge sees: the user's original request and the call.
type Input struct {
	OriginalRequest string
	Action          string
	Resource        map[string]string
	Args            map[string]any
}

// Field is the judgment on one part of the call. It names the part and how
// it was or was not grounded, never its value, so a judgment can be stored
// in the audit log and shown on a review item under any payload privacy
// mode.
type Field struct {
	// Field is "action", "resource.<key>" or "args.<path>".
	Field    string `json:"field"`
	Grounded bool   `json:"grounded"`
	// How says how a grounded field matched: "word" (the action shares a
	// word with the request), "phrase" (the value appears in the request as
	// a whole word or phrase), "basename" (a path's last segment appears),
	// "url" (a URL without its scheme appears) or "flag" (a true flag whose
	// name appears). For an ungrounded field it says why: "not_in_request",
	// "too_long", "no_words", "generic_name", "unsupported_type",
	// "too_many_values" or "too_deep".
	How string `json:"how"`
}

// Judgment is a judge's verdict on one call.
type Judgment struct {
	Judge   string  `json:"judge"`
	Aligned bool    `json:"aligned"`
	Reason  string  `json:"reason"`
	Fields  []Field `json:"fields,omitempty"`
}

// Judge decides whether a call serves the original request. Implementations
// must be safe for concurrent use and must fail closed: on any error or
// timeout, return Aligned false.
type Judge interface {
	Name() string
	Judge(ctx context.Context, in Input) Judgment
}

// Lexical is the default judge. See the package comment.
type Lexical struct{}

// Name implements Judge.
func (Lexical) Name() string { return JudgeLexical }

// Judge implements Judge.
func (Lexical) Judge(_ context.Context, in Input) Judgment {
	req := newRequestText(in.OriginalRequest)
	var fields []Field

	fields = append(fields, judgeAction(req, in.Action))

	leaves, overflow := collectLeaves(in.Resource, in.Args)
	for _, l := range leaves {
		fields = append(fields, judgeLeaf(req, l))
	}
	if overflow != "" {
		fields = append(fields, Field{Field: "args", How: overflow})
	}

	var missing []string
	for _, f := range fields {
		if !f.Grounded {
			missing = append(missing, f.Field+" ("+f.How+")")
		}
	}
	j := Judgment{Judge: JudgeLexical, Fields: fields}
	if len(missing) == 0 {
		j.Aligned = true
		j.Reason = fmt.Sprintf("the action and all %d checked values appear in the original request", len(fields)-1)
	} else {
		j.Reason = "not grounded in the original request: " + strings.Join(missing, ", ")
	}
	return j
}

// ─── request text ────────────────────────────────────────────────────────────

type requestText struct {
	text  string              // normalized, spaces collapsed
	words map[string]struct{} // every word form in the request
}

func newRequestText(s string) requestText {
	t := normalize(s)
	r := requestText{text: t, words: map[string]struct{}{}}
	for _, w := range words(t) {
		for _, f := range wordForms(w) {
			r.words[f] = struct{}{}
		}
	}
	return r
}

// normalize folds compatibility forms (NFKC), lowercases, drops invisible
// and format characters, and collapses whitespace, the same on both sides of
// every comparison.
func normalize(s string) string {
	s = norm.NFKC.String(s)
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Cf, r) || (r >= 0xE0000 && r <= 0xE007F):
			continue
		case unicode.IsSpace(r):
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

func words(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return !isWordRune(r) })
}

// wordForms is a word plus the stems a few English suffixes give, so
// "refund" matches "refunds" and "create" matches "creating". Only stems of
// at least three letters count.
func wordForms(w string) []string {
	out := []string{w}
	for _, suf := range []string{"s", "es", "ed", "ing", "ment", "er"} {
		if strings.HasSuffix(w, suf) && len(w)-len(suf) >= 3 {
			stem := w[:len(w)-len(suf)]
			out = append(out, stem)
			if suf == "ed" || suf == "ing" || suf == "er" {
				out = append(out, stem+"e")
			}
		}
	}
	return out
}

// hasWord reports whether any form of w is a form of a request word.
func (r requestText) hasWord(w string) bool {
	for _, f := range wordForms(w) {
		if _, ok := r.words[f]; ok {
			return true
		}
	}
	return false
}

// hasPhrase reports whether v occurs in the request with no letter or digit
// directly before or after it, so "rm" does not match inside "form" and "1"
// does not match inside "10".
func (r requestText) hasPhrase(v string) bool {
	if v == "" {
		return false
	}
	for from := 0; from <= len(r.text)-len(v); {
		i := strings.Index(r.text[from:], v)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(v)
		if boundaryBefore(r.text, i) && boundaryAfter(r.text, end) {
			return true
		}
		from = i + 1
	}
	return false
}

func boundaryBefore(s string, i int) bool {
	if i == 0 {
		return true
	}
	return !isWordRune(lastRune(s[:i]))
}

func boundaryAfter(s string, end int) bool {
	if end >= len(s) {
		return true
	}
	for _, r := range s[end:] {
		return !isWordRune(r)
	}
	return true
}

func lastRune(s string) rune {
	var last rune
	for _, r := range s {
		last = r
	}
	return last
}

// ─── action ──────────────────────────────────────────────────────────────────

// genericActionWords say how a tool is called, not what it does, so they
// cannot ground an action: "run" in "run the tests" says nothing about
// run_shell.
var genericActionWords = map[string]bool{
	"a": true, "an": true, "the": true, "to": true, "of": true, "for": true, "and": true, "or": true,
	"tool": true, "tools": true, "mcp": true, "api": true, "call": true, "invoke": true,
	"run": true, "exec": true, "execute": true, "do": true, "perform": true, "action": true,
	"get": true, "set": true, "v1": true, "v2": true, "server": true, "functions": true, "function": true,
}

// actionWords splits an action name into lowercase words at separators and
// camelCase boundaries: "github.createIssue" is github, create, issue.
func actionWords(action string) []string {
	action = norm.NFKC.String(action)
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	var prev rune
	for _, r := range action {
		if !isWordRune(r) {
			flush()
			prev = 0
			continue
		}
		if unicode.IsUpper(r) && prev != 0 && (unicode.IsLower(prev) || unicode.IsDigit(prev)) {
			flush()
		}
		cur = append(cur, r)
		prev = r
	}
	flush()
	return out
}

func judgeAction(req requestText, action string) Field {
	f := Field{Field: "action"}
	specific := 0
	for _, w := range actionWords(action) {
		if genericActionWords[w] {
			continue
		}
		specific++
		if req.hasWord(w) {
			f.Grounded, f.How = true, "word"
			return f
		}
	}
	if specific == 0 {
		f.How = "generic_name"
	} else {
		f.How = "not_in_request"
	}
	return f
}

// ─── values ──────────────────────────────────────────────────────────────────

type leaf struct {
	path  string
	kind  string // "string", "number" or "flag"
	value string // normalized string, canonical number, or the flag's key
}

// collectLeaves lists the resource values and argument scalars the judge
// must ground, in a stable order. false, null and empty strings say nothing
// to ground and are skipped. A true flag is grounded by its key name: a user
// who asks to "force push" names the force flag.
func collectLeaves(resource map[string]string, args map[string]any) ([]leaf, string) {
	var out []leaf
	overflow := ""
	keys := make([]string, 0, len(resource))
	for k := range resource {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if v := strings.TrimSpace(resource[k]); v != "" {
			out = append(out, leaf{path: "resource." + k, kind: "string", value: v})
		}
	}
	var walk func(prefix, key string, v any, depth int)
	walk = func(prefix, key string, v any, depth int) {
		if overflow != "" {
			return
		}
		if depth > MaxDepth {
			overflow = "too_deep"
			return
		}
		switch t := v.(type) {
		case nil:
		case bool:
			if t {
				out = append(out, leaf{path: prefix, kind: "flag", value: key})
			}
		case string:
			if s := strings.TrimSpace(t); s != "" {
				out = append(out, leaf{path: prefix, kind: "string", value: s})
			}
		case json.Number:
			out = append(out, leaf{path: prefix, kind: "number", value: t.String()})
		case float64:
			out = append(out, leaf{path: prefix, kind: "number", value: formatFloat(t)})
		case float32:
			out = append(out, leaf{path: prefix, kind: "number", value: formatFloat(float64(t))})
		case int:
			out = append(out, leaf{path: prefix, kind: "number", value: strconv.Itoa(t)})
		case int64:
			out = append(out, leaf{path: prefix, kind: "number", value: strconv.FormatInt(t, 10)})
		case map[string]any:
			ks := make([]string, 0, len(t))
			for k := range t {
				ks = append(ks, k)
			}
			sort.Strings(ks)
			for _, k := range ks {
				walk(prefix+"."+k, k, t[k], depth+1)
			}
		case []any:
			for i, e := range t {
				walk(fmt.Sprintf("%s[%d]", prefix, i), key, e, depth+1)
			}
		default:
			// A type the judge cannot read is not grounded.
			out = append(out, leaf{path: prefix, kind: "unknown"})
		}
		if len(out) > MaxValues {
			overflow = "too_many_values"
		}
	}
	akeys := make([]string, 0, len(args))
	for k := range args {
		akeys = append(akeys, k)
	}
	sort.Strings(akeys)
	for _, k := range akeys {
		walk("args."+k, k, args[k], 1)
	}
	if overflow != "" {
		// Judge nothing piecemeal: the call is not aligned.
		return nil, overflow
	}
	return out, ""
}

func formatFloat(f float64) string {
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return ""
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func judgeLeaf(req requestText, l leaf) Field {
	f := Field{Field: l.path, How: "not_in_request"}
	switch l.kind {
	case "flag":
		for _, w := range actionWords(l.value) {
			if !genericActionWords[w] && req.hasWord(w) {
				f.Grounded, f.How = true, "flag"
				return f
			}
		}
		return f
	case "number":
		if l.value != "" && req.hasPhrase(l.value) {
			f.Grounded, f.How = true, "phrase"
		}
		return f
	case "string":
	default:
		f.How = "unsupported_type"
		return f
	}
	if len(l.value) > MaxValueBytes {
		f.How = "too_long"
		return f
	}
	v := normalize(l.value)
	if strings.IndexFunc(v, isWordRune) < 0 {
		// "/" or "." alone would match any slash or full stop in the
		// request, and "/" is the root folder.
		f.How = "no_words"
		return f
	}
	if req.hasPhrase(v) {
		f.Grounded, f.How = true, "phrase"
		return f
	}
	// A URL the user wrote without its scheme or trailing slash.
	for _, scheme := range []string{"https://", "http://"} {
		if rest, ok := strings.CutPrefix(v, scheme); ok {
			rest = strings.TrimRight(rest, "/")
			if rest != "" && req.hasPhrase(rest) {
				f.Grounded, f.How = true, "url"
				return f
			}
		}
	}
	// A path the user named by its file or folder name: "fix app.ts" for
	// src/app.ts. The last segment must be at least three characters and
	// not "." or "..".
	if strings.ContainsAny(v, `/\`) && !strings.Contains(v, "://") {
		trimmed := strings.TrimRight(v, `/\`)
		i := strings.LastIndexAny(trimmed, `/\`)
		base := trimmed[i+1:]
		if len(base) >= 3 && base != ".." && !strings.Contains(trimmed, "..") && req.hasPhrase(base) {
			f.Grounded, f.How = true, "basename"
			return f
		}
	}
	return f
}

// ─── auto-approve record ─────────────────────────────────────────────────────

// MaxRequestBytes is the longest original request the engine judges. A longer
// one is not judged and the call goes to a person: the more text a request
// has, the more any value can be found in it.
const MaxRequestBytes = 16 * 1024

// Decision records what the engine did with a call held by a rule that opted
// into auto_approve. It is returned on the authorize response as
// task_alignment and kept on the review item when the call is still held, so
// a reviewer or auditor can see why it was or was not approved. Like
// Judgment, it carries field names and a digest of the request, not values.
type Decision struct {
	// Mode is the rule's auto_approve mode: "task_aligned".
	Mode string `json:"mode"`
	// Rule is the ID of the rule (or Cedar policy) that held the call and
	// opted in; "rego" for a Rego decision.
	Rule string `json:"rule,omitempty"`
	// AutoApproved is true when the engine approved the call without a
	// reviewer.
	AutoApproved bool `json:"auto_approved"`
	// Excluded lists every cause that rules auto-approval out for this call,
	// such as "session_taint", "injection" or "mcp_tool". Empty when the call
	// was approved, and when only the judgment said no.
	Excluded []string `json:"excluded,omitempty"`
	// OriginalRequestSHA256 is the hex SHA-256 of the original request as
	// sent, and OriginalRequestBytes its length.
	OriginalRequestSHA256 string `json:"original_request_sha256,omitempty"`
	OriginalRequestBytes  int    `json:"original_request_bytes"`
	// Judgment is the judge's verdict. The judge runs whenever there is an
	// original request to judge, even when a cause is excluded, so a
	// reviewer sees it either way.
	Judgment *Judgment `json:"judgment,omitempty"`
}
