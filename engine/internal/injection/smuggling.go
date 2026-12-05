package injection

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// hiddenPayload describes text hidden in invisible runes: Unicode Tag
// characters (U+E0000..U+E007F, "ASCII smuggling") or runs of variation
// selectors (U+FE00..U+FE0F, U+E0100..U+E01EF, "emoji smuggling"). Both are
// invisible in ordinary UIs and are stripped by normalization, so without this
// check the hidden instruction would simply vanish before the scan.
type hiddenPayload struct {
	tags      bool   // tag runes outside a valid emoji flag sequence
	selectors bool   // a run of two or more variation selectors, or a stray supplementary one
	decoded   string // decoded hidden text, runs separated by spaces
}

func (h hiddenPayload) suspicious() bool { return h.tags || h.selectors }

func (h hiddenPayload) method() string {
	if h.tags {
		return "unicode_tag_smuggling"
	}
	return "variation_selector_smuggling"
}

// mayHideText is a cheap byte-level pre-check: tag runes and supplementary
// variation selectors start with 0xF3 0xA0, and U+FE00..U+FE0F with 0xEF 0xB8.
func mayHideText(s string) bool {
	return strings.Contains(s, "\xf3\xa0") || strings.Contains(s, "\xef\xb8")
}

// inspectHidden finds and decodes hidden text in s.
//
// Two legitimate uses are left alone: emoji tag sequences (the flags of
// England, Scotland and Wales are U+1F3F4 followed by a short lowercase
// subdivision code in tag letters and U+E007F CANCEL TAG), and a single
// variation selector after a base character (U+FE0F after an emoji, an
// ideographic variation selector after a Han character).
func inspectHidden(s string) hiddenPayload {
	var h hiddenPayload
	if !mayHideText(s) {
		return h
	}
	var dec strings.Builder
	var prev rune = -1
	i := 0
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case isTagRune(r):
			j := i
			var run []rune
			for j < len(s) {
				tr, ts := utf8.DecodeRuneInString(s[j:])
				if !isTagRune(tr) {
					break
				}
				run = append(run, tr)
				j += ts
			}
			if !(prev == 0x1F3F4 && isEmojiFlagTagRun(run)) {
				h.tags = true
				for _, tr := range run {
					if tr >= 0xE0020 && tr <= 0xE007E {
						dec.WriteRune(tr - 0xE0000)
					}
				}
				dec.WriteByte(' ')
			}
			i = j
			prev = run[len(run)-1]
			continue
		case isVariationSelector(r):
			j := i
			var run []rune
			for j < len(s) {
				vr, vs := utf8.DecodeRuneInString(s[j:])
				if !isVariationSelector(vr) {
					break
				}
				run = append(run, vr)
				j += vs
			}
			single := len(run) == 1
			benign := single && (run[0] <= 0xFE0F || (prev >= 0 && unicode.Is(unicode.Han, prev)))
			if !benign {
				h.selectors = true
				if !single {
					// The common encoding maps byte b to U+FE00+b for b < 16
					// and to U+E0100+(b-16) otherwise.
					buf := make([]byte, 0, len(run))
					for _, vr := range run {
						if vr <= 0xFE0F {
							buf = append(buf, byte(vr-0xFE00))
						} else {
							buf = append(buf, byte(vr-0xE0100+16))
						}
					}
					if utf8.Valid(buf) {
						dec.Write(buf)
						dec.WriteByte(' ')
					}
				}
			}
			i = j
			prev = run[len(run)-1]
			continue
		}
		prev = r
		i += size
	}
	h.decoded = strings.TrimSpace(dec.String())
	return h
}

// isEmojiFlagTagRun reports whether run is a subdivision flag tag sequence:
// 2–7 tag letters or digits followed by CANCEL TAG.
func isEmojiFlagTagRun(run []rune) bool {
	n := len(run)
	if n < 3 || n > 8 || run[n-1] != 0xE007F {
		return false
	}
	for _, r := range run[:n-1] {
		if !((r >= 0xE0061 && r <= 0xE007A) || (r >= 0xE0030 && r <= 0xE0039)) {
			return false
		}
	}
	return true
}

// detectUnicodeTagSmuggling reports whether s contains Unicode Tag block runes
// (U+E0000..U+E007F) and decodes any embedded ASCII tag characters. Used for
// tool metadata, where any tag rune at all is treated as poisoning.
func detectUnicodeTagSmuggling(s string) (bool, string) {
	if !strings.Contains(s, "\xf3\xa0") {
		return false, ""
	}
	found := false
	var decoded strings.Builder
	for _, r := range s {
		if isTagRune(r) {
			found = true
			if r >= 0xE0020 && r <= 0xE007E {
				decoded.WriteRune(r - 0xE0000)
			}
		}
	}
	return found, decoded.String()
}
