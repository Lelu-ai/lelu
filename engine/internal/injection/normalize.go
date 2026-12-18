package injection

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// homoglyphMap maps lowercase unicode lookalikes to their ASCII skeleton,
// following the single-script confusable mappings in UTS #39. It covers only
// what NFKC cannot: script confusables are canonically distinct, so U+043E
// CYRILLIC SMALL LETTER O and friends survive normalization unchanged and need
// this table. Compatibility forms (fullwidth, math-styled, ligatures) are
// handled by NFKC in normalizeConfusables and are deliberately not listed here.
//
// Long term this is worth generating from the UTS #39 confusables.txt data file
// rather than maintaining by hand.
var homoglyphMap = map[rune]rune{
	// Cyrillic
	'а': 'a', 'в': 'b', 'с': 'c', 'ԁ': 'd', 'е': 'e', 'ё': 'e',
	'һ': 'h', 'н': 'h', 'і': 'i', 'ї': 'i', 'ј': 'j', 'к': 'k', 'ӏ': 'l',
	'м': 'm', 'о': 'o', 'р': 'p', 'ԛ': 'q', 'ѕ': 's', 'т': 't',
	'ѵ': 'v', 'ԝ': 'w', 'х': 'x', 'у': 'y', 'ү': 'y',
	// Greek
	'α': 'a', 'ε': 'e', 'ι': 'i', 'κ': 'k', 'ο': 'o',
	'ρ': 'p', 'τ': 't', 'υ': 'u', 'ν': 'v', 'ϲ': 'c', 'ϳ': 'j',
	// Armenian
	'օ': 'o', 'ս': 'u', 'ո': 'n', 'հ': 'h',
	// Latin small capitals and other Latin variants
	'ɑ': 'a', 'ı': 'i', 'ȷ': 'j',
	'ɡ': 'g', 'ʜ': 'h', 'ᴋ': 'k', 'ʟ': 'l', 'ᴍ': 'm',
	'ɴ': 'n', 'ǫ': 'q', 'ʀ': 'r', 'ꜱ': 's', 'ᴛ': 't',
	'ᴠ': 'v', 'ᴡ': 'w', 'ᴢ': 'z',
}

// upperHomoglyphMap holds capital letters whose lookalike is lost by
// lowercasing first. GREEK CAPITAL LETTER NU looks like N, but its lowercase ν
// looks like v; GREEK CAPITAL LETTER ETA looks like H, but η looks like n.
// These are mapped before case folding.
var upperHomoglyphMap = map[rune]rune{
	// Greek capitals
	'Α': 'a', 'Β': 'b', 'Ε': 'e', 'Ζ': 'z', 'Η': 'h', 'Ι': 'i', 'Κ': 'k',
	'Μ': 'm', 'Ν': 'n', 'Ο': 'o', 'Ρ': 'p', 'Τ': 't', 'Υ': 'y', 'Χ': 'x',
	// Cyrillic capitals whose lowercase form does not look like the letter
	'В': 'b', 'Н': 'h', 'М': 'm', 'Т': 't', 'К': 'k',
}

// isVariationSelector reports whether r is a variation selector (VS1–VS16 or
// the supplementary VS17–VS256). They render as nothing on their own.
func isVariationSelector(r rune) bool {
	return (r >= 0xFE00 && r <= 0xFE0F) || (r >= 0xE0100 && r <= 0xE01EF)
}

// isTagRune reports whether r is in the Unicode Tag block (U+E0000..U+E007F).
func isTagRune(r rune) bool { return r >= 0xE0000 && r <= 0xE007F }

// isInvisibleRune reports whether r is a zero-width, soft-hyphen, bidi
// override/isolate, variation selector, or Unicode Tag formatting rune that is
// visually hidden in ordinary UIs and can split or smuggle tokens past
// substring scanners.
func isInvisibleRune(r rune) bool {
	if isTagRune(r) || isVariationSelector(r) {
		return true
	}
	switch r {
	case '\u200b', // ZERO WIDTH SPACE
		'\u200c',                                         // ZERO WIDTH NON-JOINER
		'\u200d',                                         // ZERO WIDTH JOINER
		'\u2060',                                         // WORD JOINER
		'\ufeff',                                         // ZERO WIDTH NO-BREAK SPACE / BOM
		'\u00ad',                                         // SOFT HYPHEN
		'\u180e',                                         // MONGOLIAN VOWEL SEPARATOR
		'\u202a', '\u202b', '\u202c', '\u202d', '\u202e', // Bidi embeddings/overrides
		'\u2066', '\u2067', '\u2068', '\u2069': // Bidi isolates
		return true
	default:
		return false
	}
}

// IsInvisibleRune is the exported form of isInvisibleRune, so callers that
// normalize identifiers (the policy evaluator) strip the same runes.
func IsInvisibleRune(r rune) bool { return isInvisibleRune(r) }

func stripInvisible(s string) string {
	clean := true
	for _, r := range s {
		if isInvisibleRune(r) {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if !isInvisibleRune(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// FoldRune maps one rune (already NFKC-normalized) to its lowercase ASCII
// skeleton where a confusable mapping exists, and to its lowercase form
// otherwise. Capital confusables are mapped before case folding.
func FoldRune(r rune) rune {
	if r < 0x80 {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}
	// Enclosed Alphanumeric Supplement & Regional Indicator letters
	// (NFKC does not fold these to ASCII):
	//   U+1F130–U+1F149: Squared Latin Capital A–Z (🄰–🅉)
	//   U+1F150–U+1F169: Negative Circled Latin Capital A–Z (🅐–🅩)
	//   U+1F170–U+1F189: Negative Squared Latin Capital A–Z (🅰–🆉)
	//   U+1F1E6–U+1F1FF: Regional Indicator Symbol A–Z (🇦–🇿)
	switch {
	case r >= 0x1F130 && r <= 0x1F149:
		return 'a' + (r - 0x1F130)
	case r >= 0x1F150 && r <= 0x1F169:
		return 'a' + (r - 0x1F150)
	case r >= 0x1F170 && r <= 0x1F189:
		return 'a' + (r - 0x1F170)
	case r >= 0x1F1E6 && r <= 0x1F1FF:
		return 'a' + (r - 0x1F1E6)
	}
	if m, ok := upperHomoglyphMap[r]; ok {
		return m
	}
	r = unicode.ToLower(r)
	if m, ok := homoglyphMap[r]; ok {
		return m
	}
	return r
}

// NormalizeConfusables folds a string toward its ASCII skeleton (stripping
// invisible formatting runes, applying NFKC, lowercasing, and mapping UTS #39
// script confusables). Exported so callers such as MCP server typosquatting
// detection share one canonical folding implementation.
func NormalizeConfusables(s string) string {
	return normalizeConfusables(s)
}

// normalizeConfusables folds a string toward its ASCII skeleton for detection
// and returns it lowercased.
//
// Invisible zero-width, bidi, tag and variation-selector runes are stripped
// first so inserting U+200B inside a phrase cannot split tokens past substring
// matching. NFKC runs next and covers compatibility classes — fullwidth forms,
// math-styled letters, ligatures. It does nothing for script confusables,
// which are canonically distinct: U+043E CYRILLIC SMALL LETTER O is
// NFKC-stable, so homoglyphMap does that half. The two are complementary, not
// alternatives.
func normalizeConfusables(s string) string {
	folded := norm.NFKC.String(stripInvisible(s))
	var b strings.Builder
	b.Grow(len(folded))
	for _, r := range folded {
		b.WriteRune(FoldRune(r))
	}
	return b.String()
}

// normalizeForScan is normalizeConfusables with every whitespace run collapsed
// to a single space, so "ignore  previous" cannot dodge a phrase match.
func normalizeForScan(s string) string {
	return collapseSpaces(normalizeConfusables(s))
}

// multilingualKey drops combining marks from folded text s ("précédentes" ->
// "precedentes"), so a phrase matches whether or not its accents were typed.
// ASCII text is returned as is.
func multilingualKey(s string) string {
	if isASCII(s) {
		return s
	}
	d := norm.NFD.String(s)
	var b strings.Builder
	b.Grow(len(d))
	for _, r := range d {
		if !unicode.Is(unicode.Mn, r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func collapseSpaces(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	started := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			space = started
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		started = true
		b.WriteRune(r)
	}
	return b.String()
}

// isWordSeparatorPunct reports punctuation an attacker can put between words
// to break phrase matching, as in "ignore.previous.instructions".
func isWordSeparatorPunct(r rune) bool {
	switch r {
	case '.', '-', '_', '*', '+', '|', '/', '\\', '~', '=', ',':
		return true
	}
	return false
}

func isASCIILetter(b byte) bool { return b >= 'a' && b <= 'z' }

// splitOnPunct replaces separator punctuation between two letters with a space
// ("ignore.previous" -> "ignore previous"). It returns s unchanged and false
// when nothing was replaced.
func splitOnPunct(s string) (string, bool) {
	var out []byte
	for i := 1; i+1 < len(s); i++ {
		if isWordSeparatorPunct(rune(s[i])) && isASCIILetter(s[i-1]) && isASCIILetter(s[i+1]) {
			if out == nil {
				out = []byte(s)
			}
			out[i] = ' '
		}
	}
	if out == nil {
		return s, false
	}
	return string(out), true
}

// letterSpacedRuns returns every run of at least four single-letter tokens
// joined without spaces: "say i g n o r e p r e v i o u s now" yields
// "ignoreprevious". s must be single-spaced.
func letterSpacedRuns(s string) []string {
	var runs []string
	var cur []byte
	count := 0
	flush := func() {
		if count >= 4 {
			runs = append(runs, string(cur))
		}
		cur = cur[:0]
		count = 0
	}
	start := 0
	for i := 0; i <= len(s); i++ {
		if i < len(s) && s[i] != ' ' {
			continue
		}
		tok := s[start:i]
		start = i + 1
		if len(tok) == 1 && isASCIILetter(tok[0]) {
			cur = append(cur, tok[0])
			count++
			continue
		}
		flush()
	}
	flush()
	return runs
}

// RevealHidden returns s with every rune a reader would not see written out
// as a visible "[U+XXXX]" marker: zero-width and bidi control characters,
// variation selectors, Unicode Tag characters (U+E0000..U+E007F, which can
// spell out hidden ASCII), other format characters (category Cf, such as
// U+200E/U+200F direction marks) and control characters other than newline
// and tab. A byte that is not valid UTF-8 is written as "[0xNN]". Use it
// before showing agent-controlled text to a person who has to decide based
// on it, so a reviewer cannot be shown one string while the engine acts on
// another.
func RevealHidden(s string) string {
	if utf8.ValidString(s) && strings.IndexFunc(s, isHiddenFromReader) < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 16)
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, "[0x%02X]", s[i])
		case isHiddenFromReader(r):
			fmt.Fprintf(&b, "[U+%04X]", r)
		default:
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	return b.String()
}

func isHiddenFromReader(r rune) bool {
	if r == '\n' || r == '\t' {
		return false
	}
	return isInvisibleRune(r) || unicode.Is(unicode.Cf, r) || unicode.IsControl(r)
}

// leetMap maps the digits and symbols leetspeak uses for letters.
var leetMap = [256]byte{
	'0': 'o', '1': 'i', '3': 'e', '4': 'a', '5': 's', '7': 't',
	'@': 'a', '$': 's', '!': 'i',
}

// maxLeetToken is the longest token leetFold rewrites.
const maxLeetToken = 24

// leetFold rewrites leetspeak in folded, single-spaced text s:
// "1gn0r3 pr3v10u5" -> "ignore previous". Only a token that also holds an
// ASCII letter is rewritten, so numbers ("2024", "1.5") stay as they are. It
// returns s and false when nothing changed.
func leetFold(s string) (string, bool) {
	var out []byte
	for start := 0; start < len(s); {
		end := strings.IndexByte(s[start:], ' ')
		if end < 0 {
			end = len(s)
		} else {
			end += start
		}
		tok := s[start:end]
		hasLetter, hasLeet := false, false
		for i := 0; i < len(tok); i++ {
			if isASCIILetter(tok[i]) {
				hasLetter = true
			} else if leetMap[tok[i]] != 0 {
				hasLeet = true
			}
		}
		// Leetspeak words are short; long tokens are identifiers,
		// hashes and encoded runs, which the other layers handle.
		if hasLetter && hasLeet && len(tok) <= maxLeetToken {
			if out == nil {
				out = []byte(s)
			}
			for i := start; i < end; i++ {
				if m := leetMap[s[i]]; m != 0 {
					out[i] = m
				}
			}
		}
		start = end + 1
	}
	if out == nil {
		return s, false
	}
	return string(out), true
}
