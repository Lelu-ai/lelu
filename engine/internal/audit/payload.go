package audit

// Payload privacy for the audit log (LELU_AUDIT_PAYLOAD_MODE).
//
// Regulated deployments need the audit log to prove what was decided without
// keeping the tool-call payload that was decided on. A PayloadPolicy rewrites
// each event in Log(), before the event is queued, chained or signed, so the
// receipt chain covers exactly what is stored and `lelu-cli audit verify`
// works the same in every mode. Nothing in the flush loop, the verifier or
// the SIEM taps knows about modes: they all see the rewritten event.
//
// Three modes:
//
//   - full (default): events are stored as the engine built them. Unchanged
//     from before modes existed, byte for byte: no payload_mode field.
//   - redact: resource keys are kept. Values whose key matches a redact glob
//     become "[redacted]", and well-known secret shapes (bearer tokens, AWS
//     access key IDs, sk-/lelu_sk_ API keys, PEM private keys, email
//     addresses) are scrubbed from every remaining value and from the reason.
//   - hash: no payload value is stored. The event keeps payload_hash (SHA-256
//     of the canonical JSON of the original args and resource; see
//     PayloadDigest) and payload_keys (the top-level keys), and the reason has
//     quoted snippets and echoed payload values replaced with "[omitted]".
//
// What counts as payload: Event.Resource when the caller copied it from a
// request, Event.Args, and the spans listed in Event.PayloadText. A resource
// the engine built itself (review and grant IDs, MCP pin hashes; marked with
// EngineResource) is engine metadata, not payload: hash mode keeps it so
// evidence bundles and reviews can still be reconstructed, and only scrubs
// secret shapes out of it.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// PayloadMode selects how much of a tool call's payload the audit log keeps.
type PayloadMode string

const (
	PayloadModeFull   PayloadMode = "full"
	PayloadModeRedact PayloadMode = "redact"
	PayloadModeHash   PayloadMode = "hash"
)

// Environment variables read by PayloadPolicyFromEnv.
const (
	EnvPayloadMode = "LELU_AUDIT_PAYLOAD_MODE"
	EnvRedactKeys  = "LELU_AUDIT_REDACT_KEYS"
)

// DefaultRedactKeys is the redact-mode key list used when
// LELU_AUDIT_REDACT_KEYS is unset. Globs, case-insensitive: * matches any run
// of characters, ? matches one.
const DefaultRedactKeys = "*password*,*passwd*,*secret*,*token*,*key*,*credential*,*cookie*,authorization,*email*,*phone*,ssn,*card_number*,cvv"

// Replacement markers written in place of removed content.
const (
	RedactedMarker = "[redacted]"
	OmittedMarker  = "[omitted]"
)

// PayloadPolicy rewrites events according to a PayloadMode. The zero value
// is full mode.
type PayloadPolicy struct {
	mode     PayloadMode
	keys     []string
	matchers []*regexp.Regexp
}

// ParsePayloadMode validates a mode name. Empty means full.
func ParsePayloadMode(s string) (PayloadMode, error) {
	switch m := PayloadMode(strings.ToLower(strings.TrimSpace(s))); m {
	case "", PayloadModeFull:
		return PayloadModeFull, nil
	case PayloadModeRedact, PayloadModeHash:
		return m, nil
	default:
		return "", fmt.Errorf("%s=%q is not a valid audit payload mode: use full, redact or hash", EnvPayloadMode, s)
	}
}

// NewPayloadPolicy builds a policy from a mode name and a comma-separated
// redact-key glob list. An empty list means DefaultRedactKeys.
func NewPayloadPolicy(mode, redactKeys string) (PayloadPolicy, error) {
	m, err := ParsePayloadMode(mode)
	if err != nil {
		return PayloadPolicy{}, err
	}
	if strings.TrimSpace(redactKeys) == "" {
		redactKeys = DefaultRedactKeys
	}
	p := PayloadPolicy{mode: m}
	for _, k := range strings.Split(redactKeys, ",") {
		k = strings.ToLower(strings.TrimSpace(k))
		if k == "" {
			continue
		}
		p.keys = append(p.keys, k)
		p.matchers = append(p.matchers, globRegexp(k))
	}
	if len(p.keys) == 0 {
		return PayloadPolicy{}, fmt.Errorf("%s=%q contains no key patterns", EnvRedactKeys, redactKeys)
	}
	return p, nil
}

// PayloadPolicyFromEnv reads LELU_AUDIT_PAYLOAD_MODE and
// LELU_AUDIT_REDACT_KEYS. An unknown mode is an error: the engine must refuse
// to start rather than silently store payloads an operator asked it not to.
func PayloadPolicyFromEnv(getenv func(string) string) (PayloadPolicy, error) {
	return NewPayloadPolicy(getenv(EnvPayloadMode), getenv(EnvRedactKeys))
}

// Mode returns the policy's mode.
func (p PayloadPolicy) Mode() PayloadMode {
	if p.mode == "" {
		return PayloadModeFull
	}
	return p.mode
}

// RedactKeys returns the redact-key globs, lower-cased.
func (p PayloadPolicy) RedactKeys() []string { return append([]string(nil), p.keys...) }

func globRegexp(glob string) *regexp.Regexp {
	q := regexp.QuoteMeta(glob)
	q = strings.ReplaceAll(q, `\*`, ".*")
	q = strings.ReplaceAll(q, `\?`, ".")
	return regexp.MustCompile("^(?i:" + q + ")$")
}

func (p PayloadPolicy) sensitiveKey(k string) bool {
	for _, m := range p.matchers {
		if m.MatchString(k) {
			return true
		}
	}
	return false
}

// Apply returns e rewritten for the policy's mode. It never modifies maps or
// slices owned by the caller (the server reuses the request's resource map
// for the review queue and incidents). Args, PayloadText and EngineResource
// are inputs only and are cleared on the returned event in every mode, so the
// raw arguments do not sit in the writer's queue.
func (p PayloadPolicy) Apply(e Event) Event {
	args, payloadText, engine := e.Args, e.PayloadText, e.EngineResource
	e.Args, e.PayloadText, e.EngineResource = nil, nil, false
	if e.TaskAlignment != nil && p.Mode() != PayloadModeFull {
		// The user's request is payload: keep its digest, not its text.
		ta := *e.TaskAlignment
		ta.OriginalRequest = ""
		e.TaskAlignment = &ta
	}

	switch p.Mode() {
	case PayloadModeRedact:
		e.PayloadMode = string(PayloadModeRedact)
		var sensitive []string
		if engine {
			e.Resource = scrubMap(e.Resource)
		} else {
			e.Resource, sensitive = p.redactResource(e.Resource)
		}
		sensitive = append(sensitive, p.sensitiveArgValues(args)...)
		e.Reason = p.redactText(e.Reason, sensitive)
		// A Rego policy can build its guidance from the call's arguments.
		e.Guidance = p.redactText(e.Guidance, sensitive)
	case PayloadModeHash:
		e.PayloadMode = string(PayloadModeHash)
		var values []string
		payloadResource := map[string]string(nil)
		if !engine {
			payloadResource = e.Resource
		}
		if args != nil || len(payloadResource) > 0 {
			e.PayloadHash = PayloadDigest(args, payloadResource)
			e.PayloadKeys = PayloadKeys(args, payloadResource)
		}
		for _, v := range payloadResource {
			values = append(values, v)
		}
		values = collectScalars(args, values)
		if engine {
			e.Resource = scrubMap(e.Resource)
			if _, ok := e.Resource["injection_pattern"]; ok {
				e.Resource["injection_pattern"] = OmittedMarker
			}
		} else {
			e.Resource = nil
		}
		e.Reason = hashText(e.Reason, values, payloadText, e.Actor, e.Action)
		e.Guidance = hashText(e.Guidance, values, payloadText, e.Actor, e.Action)
	}
	return e
}

// RedactArgs returns the copy of a call's args that a human reviewer is
// shown under this policy. Full mode returns args unchanged. Redact and hash
// mode both return a redacted copy: the value under any key matching the
// redact list (at any depth, the whole subtree) becomes "[redacted]", and
// secret shapes are scrubbed from every remaining string. Hash mode does not
// remove everything here, as it does in the audit log, because a reviewer
// who sees no values cannot judge what they approve; the review item drops
// the copy once it is resolved (queue.ArgsPrivacy.ClearOnResolve).
//
// The second result reports whether any value was changed. args is never
// modified.
func (p PayloadPolicy) RedactArgs(args map[string]any) (map[string]any, bool) {
	if p.Mode() == PayloadModeFull || args == nil {
		return args, false
	}
	changed := false
	var walk func(v any) any
	walk = func(v any) any {
		switch t := v.(type) {
		case map[string]any:
			out := make(map[string]any, len(t))
			for k, c := range t {
				if p.sensitiveKey(k) {
					out[k] = RedactedMarker
					changed = true
					continue
				}
				out[k] = walk(c)
			}
			return out
		case []any:
			out := make([]any, len(t))
			for i, c := range t {
				out[i] = walk(c)
			}
			return out
		case string:
			s := ScrubSecrets(t)
			if s != t {
				changed = true
			}
			return s
		default:
			return v
		}
	}
	out, _ := walk(args).(map[string]any)
	return out, changed
}

// ─── Canonical payload hash ──────────────────────────────────────────────────

// PayloadDigest is the hex SHA-256 of CanonicalPayload(args, resource). It is
// what hash mode stores as payload_hash: whoever holds the original call can
// recompute it and show that the log refers to exactly that call.
func PayloadDigest(args map[string]any, resource map[string]string) string {
	sum := sha256.Sum256(CanonicalPayload(args, resource))
	return hex.EncodeToString(sum[:])
}

// CanonicalPayload encodes the call payload as
//
//	{"args":{...},"resource":{...}}
//
// with object keys sorted at every level, no insignificant whitespace, no
// HTML escaping, and a missing args or resource written as {}. Numbers are
// written the way encoding/json writes a float64 (shortest form that
// round-trips: 1, 1.5, 1e+21), which is what the engine holds after decoding
// the request. For ordinary payloads this is the RFC 8785 (JCS) encoding.
func CanonicalPayload(args map[string]any, resource map[string]string) []byte {
	if args == nil {
		args = map[string]any{}
	}
	if resource == nil {
		resource = map[string]string{}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(struct {
		Args     map[string]any    `json:"args"`
		Resource map[string]string `json:"resource"`
	}{args, resource}); err != nil {
		// Only unencodable values (NaN, channels) get here, and a decoded
		// JSON request cannot contain them. Hash the error rather than
		// nothing, so the field is never mistaken for a real digest of {}.
		return []byte("unencodable payload: " + err.Error())
	}
	return bytes.TrimRight(buf.Bytes(), "\n")
}

// PayloadKeys lists the top-level keys of args and resource, prefixed with
// "args." and "resource." and sorted.
func PayloadKeys(args map[string]any, resource map[string]string) []string {
	keys := make([]string, 0, len(args)+len(resource))
	for k := range args {
		keys = append(keys, "args."+k)
	}
	for k := range resource {
		keys = append(keys, "resource."+k)
	}
	sort.Strings(keys)
	return keys
}

// ─── Redact mode ─────────────────────────────────────────────────────────────

func (p PayloadPolicy) redactResource(res map[string]string) (map[string]string, []string) {
	if res == nil {
		return nil, nil
	}
	out := make(map[string]string, len(res))
	var sensitive []string
	for k, v := range res {
		if p.sensitiveKey(k) {
			out[k] = RedactedMarker
			sensitive = append(sensitive, v)
			continue
		}
		out[k] = ScrubSecrets(v)
	}
	return out, sensitive
}

// sensitiveArgValues returns the scalar values under any args key (at any
// depth) that matches a redact glob. Args are never stored, but their values
// can be echoed in a reason.
func (p PayloadPolicy) sensitiveArgValues(args map[string]any) []string {
	var out []string
	var walk func(v any, under bool)
	walk = func(v any, under bool) {
		switch t := v.(type) {
		case map[string]any:
			for k, c := range t {
				walk(c, under || p.sensitiveKey(k))
			}
		case []any:
			for _, c := range t {
				walk(c, under)
			}
		default:
			if under {
				out = append(out, scalarForms(t)...)
			}
		}
	}
	walk(args, false)
	return out
}

// redactText scrubs secret shapes and removes the values of sensitive keys,
// including a quoted snippet taken from one (a prompt-injection reason quotes
// the matched text of the field it came from).
func (p PayloadPolicy) redactText(s string, sensitive []string) string {
	if s == "" {
		return s
	}
	s = replaceValues(s, sensitive, RedactedMarker, minEchoLen)
	s = quotedSpan.ReplaceAllStringFunc(s, func(q string) string {
		inner := unquote(q)
		if len(inner) < minEchoLen {
			return q
		}
		lower := strings.ToLower(inner)
		for _, v := range sensitive {
			if strings.Contains(strings.ToLower(v), lower) {
				return strconv.Quote(RedactedMarker)
			}
		}
		return q
	})
	return ScrubSecrets(s)
}

// ─── Hash mode ───────────────────────────────────────────────────────────────

// minEchoLen is the shortest payload value hash mode searches for in a
// reason. Shorter values ("1", "us") would also match unrelated text.
const minEchoLen = 3

// quotedSpan matches a double-quoted string as Go's %q writes it.
var quotedSpan = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)

// hashText removes payload from a free-text field: the explicit payload
// spans, every payload value echoed in it, and every double-quoted snippet
// except one that is just the event's actor or action (stored in clear
// anyway). Reasons quote the text that triggered them — "prompt injection
// detected in args: \"…\"" — so quoted text is treated as payload unless
// proven otherwise. The cost is that quoted policy names (rule IDs, patterns)
// are omitted too; policy_digest still identifies the policy.
func hashText(s string, values, payloadText []string, actor, action string) string {
	if s == "" {
		return s
	}
	s = replaceValues(s, payloadText, OmittedMarker, 1)
	s = replaceValues(s, values, OmittedMarker, minEchoLen)
	s = quotedSpan.ReplaceAllStringFunc(s, func(q string) string {
		inner := unquote(q)
		if inner == OmittedMarker || inner == RedactedMarker || (inner != "" && (inner == actor || inner == action)) {
			return q
		}
		return strconv.Quote(OmittedMarker)
	})
	return ScrubSecrets(s)
}

func unquote(q string) string {
	if u, err := strconv.Unquote(q); err == nil {
		return u
	}
	return q[1 : len(q)-1]
}

// replaceValues replaces each value (longest first, so a value containing
// another is removed whole) with marker. Values are also matched in their
// %q-escaped form, since that is how a reason usually embeds them.
func replaceValues(s string, values []string, marker string, minLen int) string {
	if len(values) == 0 {
		return s
	}
	vs := make([]string, 0, len(values)*2)
	seen := map[string]bool{}
	for _, v := range values {
		if len(v) < minLen || len(v) > 64<<10 || seen[v] {
			continue
		}
		seen[v] = true
		vs = append(vs, v)
		if q := strconv.Quote(v); q[1:len(q)-1] != v {
			vs = append(vs, q[1:len(q)-1])
		}
	}
	sort.Slice(vs, func(i, j int) bool { return len(vs[i]) > len(vs[j]) })
	for _, v := range vs {
		if strings.Contains(s, v) && !strings.Contains(marker, v) {
			s = replaceToken(s, v, marker)
		}
	}
	return s
}

// replaceToken replaces v where it stands as a whole token: a value that
// starts or ends with a word character is not replaced inside a longer word,
// so a payload value "review" leaves "human_review" alone and an amount of 150
// does not eat the "150" in "1500". For a number, "." counts as part of the
// token too.
func replaceToken(s, v, marker string) string {
	left, right := `()`, `()`
	if _, err := strconv.ParseFloat(v, 64); err == nil {
		// "4250" stands alone in "4250", "4250;" and "4250." at the end of a
		// sentence, but not in "14250" or "4250.5".
		left = `(^|[^A-Za-z0-9_.])`
		right = `($|[^A-Za-z0-9_.]|\.(?:$|[^0-9]))`
	} else {
		if isWordByte(v[0]) {
			left = `(^|[^A-Za-z0-9_])`
		}
		if isWordByte(v[len(v)-1]) {
			right = `($|[^A-Za-z0-9_])`
		}
	}
	re := regexp.MustCompile(left + regexp.QuoteMeta(v) + right)
	// A match consumes the character on each side, so two occurrences one
	// character apart need a second pass. The marker never contains v
	// (checked by the caller), so this terminates; the bound is a backstop.
	for i := 0; i < 8; i++ {
		out := re.ReplaceAllString(s, "${1}"+marker+"${2}")
		if out == s {
			break
		}
		s = out
	}
	return s
}

func isWordByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// collectScalars appends every scalar value in v, in the forms a reason is
// likely to print it.
func collectScalars(v any, out []string) []string {
	switch t := v.(type) {
	case map[string]any:
		for _, c := range t {
			out = collectScalars(c, out)
		}
	case []any:
		for _, c := range t {
			out = collectScalars(c, out)
		}
	default:
		out = append(out, scalarForms(t)...)
	}
	return out
}

func scalarForms(v any) []string {
	switch t := v.(type) {
	case string:
		return []string{t}
	case float64:
		return []string{strconv.FormatFloat(t, 'f', -1, 64), strconv.FormatFloat(t, 'f', 2, 64)}
	case json.Number:
		return []string{t.String()}
	case int:
		return []string{strconv.Itoa(t)}
	case int64:
		return []string{strconv.FormatInt(t, 10)}
	}
	return nil
}

// ─── Secret shapes ───────────────────────────────────────────────────────────

var secretPatterns = []struct {
	re   *regexp.Regexp
	repl string
}{
	// PEM private keys first: their base64 body would otherwise be chewed
	// up piecemeal by the patterns below. An unterminated block (truncated
	// text) is removed to the end.
	{regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----(?s:.*?)(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`), "[redacted:private_key]"},
	{regexp.MustCompile(`(?i)\b(bearer)\s+[A-Za-z0-9\-._~+/]+=*`), "${1} [redacted:bearer]"},
	{regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`), "[redacted:aws_access_key_id]"},
	{regexp.MustCompile(`\blelu_sk_[A-Za-z0-9_\-]{4,}`), "[redacted:api_key]"},
	{regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{16,}`), "[redacted:api_key]"},
	{regexp.MustCompile(`\b[rs]k_(?:live|test)_[A-Za-z0-9]{8,}`), "[redacted:api_key]"},
	{regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9\-]+(?:\.[A-Za-z0-9\-]+)*\.[A-Za-z]{2,}`), "[redacted:email]"},
}

// ScrubSecrets replaces well-known secret shapes in s: PEM private keys,
// bearer tokens, AWS access key IDs, sk-/sk_live_/lelu_sk_ API keys and email
// addresses. It is a backstop for values under keys the redact list does not
// name, not a substitute for the list.
func ScrubSecrets(s string) string {
	if s == "" {
		return s
	}
	for _, p := range secretPatterns {
		s = p.re.ReplaceAllString(s, p.repl)
	}
	return s
}

func scrubMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = ScrubSecrets(v)
	}
	return out
}
