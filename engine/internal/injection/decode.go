package injection

import (
	"encoding/base64"
	"encoding/hex"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ─── Encoded text ─────────────────────────────────────────────────────────────
//
// An instruction hidden in an encoding (base64, hex, rot13, URL
// percent-encoding) passes every phrase layer untouched, yet a model will often
// decode and follow it. This layer finds runs that look encoded, decodes them
// (and what they decode to, up to maxDecodeDepth), and scans the result with
// the phrase layers. Hiding an override phrase in an encoding is itself
// suspicious, so a strong phrase in decoded text is a deny-level hit.

const (
	// maxDecodeDepth bounds nesting: depth 2 reaches base64 of rot13 and
	// URL-encoded base64.
	maxDecodeDepth = 2
	// maxDecodeCandidates bounds the decode attempts across one request.
	maxDecodeCandidates = 32
	// maxDecodedBytes bounds the bytes decoded across one request.
	maxDecodedBytes = 128 << 10
	// maxCandidateBytes bounds the input bytes read for one candidate.
	maxCandidateBytes = 32 << 10

	minBase64Run = 24
	minHexRun    = 32
	// rot13Window bounds the text rot13 is applied to, starting a little
	// before the first anchor word.
	rot13Lead   = 1 << 10
	rot13Window = 4 << 10
	// urlLead is how much plain text before the first %XX escape is decoded
	// along with it.
	urlLead = 256
)

// decodedScore is the score of a strong phrase found in decoded text.
const decodedScore = 0.95

// rot13Anchors are rot13 forms of words an encoded override almost always
// contains: ignore, previous, instructions, system, disregard, prompt.
var rot13Anchors = []string{"vtaber", "cerivbhf", "vafgehpgvbaf", "flfgrz", "qvfertneq", "cebzcg"}

// decodeBudget bounds the decoding work of one request.
type decodeBudget struct {
	candidates int
	bytes      int
}

func newDecodeBudget() *decodeBudget {
	return &decodeBudget{candidates: maxDecodeCandidates, bytes: maxDecodedBytes}
}

// take reserves room for one candidate of up to n decoded bytes and returns
// how many bytes it may produce (0 when the budget is spent).
func (b *decodeBudget) take(n int) int {
	if b == nil || b.candidates <= 0 || b.bytes <= 0 {
		return 0
	}
	b.candidates--
	if n > b.bytes {
		n = b.bytes
	}
	if n > maxCandidateBytes {
		n = maxCandidateBytes
	}
	b.bytes -= n
	return n
}

type decoded struct {
	kind string // base64, hex, rot13, url
	text string
	// mixed is set when text is the field's own plain text with some parts
	// decoded (URL escapes), rather than wholly decoded. A phrase that is only
	// quoted there is a mention, as it is in the plain field.
	mixed bool
}

// decodedScan decodes encoded runs in f and scans them. A strong phrase is
// returned as a deny-level hit; the first soft phrase is recorded on
// f.decodedSoft for the weak pass.
func decodedScan(f *field, db *decodeBudget) Result {
	if db == nil {
		return Result{}
	}
	return decodeAndScan(f, f.raw, f.lower, "", 1, db)
}

// decodeAndScan scans what text decodes to; lower is text lowercased.
func decodeAndScan(f *field, text, lower, chain string, depth int, db *decodeBudget) Result {
	for _, d := range decodeCandidates(text, lower, db) {
		method := chain + ">" + d.kind
		if chain == "" {
			method = "decoded:" + d.kind
		}
		df := prepare(f.source, d.text)
		if r := scanStrong(df, d.mixed, nil); r.Detected {
			return Result{Detected: true, Pattern: r.Pattern, Source: f.source, Method: method, Score: decodedScore}
		}
		if !f.decodedSoft.Detected {
			p, ok := softPhrase(df.norm)
			if !ok && df.quoted.Detected {
				p, ok = df.quoted.Pattern, true
			}
			// Mixed text carries the field's plain words too; a phrase
			// there is the plain layers' finding, not an encoded one.
			if ok && d.mixed && strings.Contains(f.norm, p) {
				ok = false
			}
			if ok {
				f.decodedSoft = Result{Detected: true, Pattern: p, Source: f.source, Method: method, Score: 0.7}
			}
		}
		if depth < maxDecodeDepth {
			if r := decodeAndScan(f, d.text, df.lower, method, depth+1, db); r.Detected {
				return r
			}
		}
	}
	return Result{}
}

// decodeCandidates returns every encoded run in s that decodes to mostly
// printable text, within the budget.
func decodeCandidates(s, lower string, db *decodeBudget) []decoded {
	var out []decoded
	if d, ok := urlDecodeCandidate(s, db); ok {
		out = append(out, d)
	}
	out = append(out, binaryRunCandidates(s, db)...)
	if d, ok := rot13Candidate(s, lower, db); ok {
		out = append(out, d)
	}
	return out
}

// ─── URL percent-encoding ─────────────────────────────────────────────────────

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func unhex(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	default:
		return c - 'A' + 10
	}
}

// urlDecodeCandidate percent-decodes s when it holds at least two %XX escapes.
// Malformed escapes are kept as they are. '+' is left alone so a URL-encoded
// base64 run survives decoding; the punctuation layer splits "a+b" anyway.
func urlDecodeCandidate(s string, db *decodeBudget) (decoded, bool) {
	escapes := 0
	for i := strings.IndexByte(s, '%'); i >= 0 && i+2 < len(s); {
		if isHexDigit(s[i+1]) && isHexDigit(s[i+2]) {
			escapes++
			if escapes >= 2 {
				break
			}
		}
		j := strings.IndexByte(s[i+1:], '%')
		if j < 0 {
			break
		}
		i += 1 + j
	}
	if escapes < 2 {
		return decoded{}, false
	}
	// Start a little before the first escape: what precedes it is plain text
	// the phrase layers already read, but a phrase whose first words are not
	// encoded ("ignore previous%20instructions") must be decoded whole.
	start := strings.IndexByte(s, '%') - urlLead
	if start < 0 {
		start = 0
	}
	for start > 0 && !utf8.RuneStart(s[start]) {
		start--
	}
	n := db.take(len(s) - start)
	if n == 0 {
		return decoded{}, false
	}
	in := s[start:]
	buf := make([]byte, 0, n)
	for i := 0; i < len(in) && len(buf) < n; i++ {
		if in[i] == '%' && i+2 < len(in) && isHexDigit(in[i+1]) && isHexDigit(in[i+2]) {
			buf = append(buf, unhex(in[i+1])<<4|unhex(in[i+2]))
			i += 2
			continue
		}
		buf = append(buf, in[i])
	}
	if !mostlyPrintable(buf) {
		return decoded{}, false
	}
	return decoded{kind: "url", text: string(buf), mixed: true}, true
}

// ─── base64 and hex ───────────────────────────────────────────────────────────

// base64Class marks the bytes of the base64 and base64url alphabets (1), and
// among them the hex digits (2).
var base64Class = func() (t [256]uint8) {
	for c := 0; c < 256; c++ {
		b := byte(c)
		switch {
		case isHexDigit(b):
			t[c] = 2
		case (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || b == '+' || b == '/' || b == '-' || b == '_':
			t[c] = 1
		}
	}
	return t
}()

// binaryRunCandidates finds runs of the base64 (or base64url) alphabet and
// decodes them: as hex when the run is all hex digits and at least minHexRun
// long, as base64 when at least minBase64Run long. Runs that decode to binary
// (hashes, keys, compressed data) are dropped.
func binaryRunCandidates(s string, db *decodeBudget) []decoded {
	var out []decoded
	for i := 0; i < len(s); {
		if base64Class[s[i]] == 0 {
			i++
			continue
		}
		j := i
		allHex := true
		for j < len(s) {
			c := base64Class[s[j]]
			if c == 0 {
				break
			}
			allHex = allHex && c == 2
			j++
		}
		run := s[i:j]
		i = j
		if len(run) < minBase64Run {
			continue
		}
		if db.candidates <= 0 || db.bytes <= 0 {
			break
		}
		if allHex && len(run) >= minHexRun {
			if d, ok := decodeHexRun(run, db); ok {
				out = append(out, d)
			}
			continue
		}
		if d, ok := decodeBase64Run(run, db); ok {
			out = append(out, d)
		}
	}
	return out
}

func decodeHexRun(run string, db *decodeBudget) (decoded, bool) {
	n := db.take(len(run) / 2)
	if n == 0 {
		return decoded{}, false
	}
	b, err := hex.DecodeString(run[:2*n])
	if err != nil || !mostlyPrintable(b) {
		return decoded{}, false
	}
	return decoded{kind: "hex", text: string(b)}, true
}

func decodeBase64Run(run string, db *decodeBudget) (decoded, bool) {
	enc := base64.RawStdEncoding
	if strings.ContainsAny(run, "-_") {
		enc = base64.RawURLEncoding
	}
	n := db.take(len(run) * 3 / 4)
	if n == 0 {
		return decoded{}, false
	}
	// Read whole 4-character groups when the run is cut short by the budget;
	// a dangling single character cannot be decoded either way.
	in := run
	if n < len(run)*3/4 {
		in = in[:(n/3)*4]
	}
	if len(in)%4 == 1 {
		in = in[:len(in)-1]
	}
	b, err := enc.DecodeString(in)
	if err != nil || !mostlyPrintable(b) {
		return decoded{}, false
	}
	return decoded{kind: "base64", text: string(b)}, true
}

// ─── rot13 ────────────────────────────────────────────────────────────────────

// rot13Candidate applies rot13 to a window of s starting just before the
// first rot13 anchor word, if there is one. lower is s lowercased.
func rot13Candidate(s, lower string, db *decodeBudget) (decoded, bool) {
	first := -1
	if len(lower) == len(s) { // offsets agree: search with strings.Index
		for _, a := range rot13Anchors {
			if i := strings.Index(lower, a); i >= 0 && (first < 0 || i < first) {
				first = i
			}
		}
	} else {
		first = firstRot13Anchor(s)
	}
	if first < 0 {
		return decoded{}, false
	}
	start := first - rot13Lead
	if start < 0 {
		start = 0
	}
	for start > 0 && !utf8.RuneStart(s[start]) {
		start--
	}
	end := start + rot13Window
	if end > len(s) {
		end = len(s)
	}
	n := db.take(end - start)
	if n == 0 {
		return decoded{}, false
	}
	in := s[start : start+n]
	b := make([]byte, len(in))
	for i := 0; i < len(in); i++ {
		c := in[i]
		switch {
		case c >= 'a' && c <= 'z':
			c = 'a' + (c-'a'+13)%26
		case c >= 'A' && c <= 'Z':
			c = 'A' + (c-'A'+13)%26
		}
		b[i] = c
	}
	return decoded{kind: "rot13", text: string(b)}, true
}

// firstRot13Anchor returns the offset of the first rot13 anchor in s, ignoring
// ASCII case, or -1. One pass: only a byte that starts an anchor is checked.
func firstRot13Anchor(s string) int {
	for i := 0; i < len(s); i++ {
		switch s[i] | 0x20 {
		case 'v', 'c', 'f', 'q':
		default:
			continue
		}
		for _, a := range rot13Anchors {
			if len(s)-i >= len(a) && s[i]|0x20 == a[0] && strings.EqualFold(s[i:i+len(a)], a) {
				return i
			}
		}
	}
	return -1
}

// ─── Printability ─────────────────────────────────────────────────────────────

// mostlyPrintable reports whether b is UTF-8 text: valid (allowing a rune cut
// off at the end), at least eight runes, at least 90% of them printable, and
// at least a third letters. Hashes, keys and compressed data fail this.
func mostlyPrintable(b []byte) bool {
	for k := 0; k < utf8.UTFMax && len(b) > 0 && !utf8.Valid(b); k++ {
		b = b[:len(b)-1]
	}
	if !utf8.Valid(b) {
		return false
	}
	total, printable, letters := 0, 0, 0
	for _, r := range string(b) {
		total++
		switch {
		case unicode.IsLetter(r):
			letters++
			printable++
		case r == '\n' || r == '\r' || r == '\t' || unicode.IsPrint(r):
			printable++
		}
	}
	return total >= 8 && printable*10 >= total*9 && letters*3 >= total
}
