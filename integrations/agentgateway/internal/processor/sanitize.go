package processor

import (
	"regexp"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// A port of the wrapping in sdk/mcp/src/sanitize.ts, so tool output that
// passes through agentgateway reaches the model in the same form as output
// that passes through lelu-mcp proxy.

const tagNames = `untrusted_(?:tool_output|resource|prompt)`

// "<", its look-alikes and its HTML entities, then an optional "/", then one
// of our tag names. Case-insensitive, so <UNTRUSTED_TOOL_OUTPUT> counts too.
var delimiterRE = regexp.MustCompile(`(?i)(?:<|\x{FF1C}|\x{FE64}|\x{2329}|\x{3008}|\x{2039}|&lt;?|&#0*60;?|&#x0*3c;?)(\s*(?:/|\x{FF0F}|\x{2044}|\x{2215})?\s*)(` + tagNames + `)`)

// The same, after NFKC folding (full-width letters and brackets become ASCII).
var foldedDelimiterRE = regexp.MustCompile(`(?i)<\s*/?\s*` + tagNames)

var slashRE = regexp.MustCompile(`[/\x{FF0F}\x{2044}\x{2215}]`)

// neutralizeDelimiters makes every opening or closing untrusted_… delimiter in
// text inert by replacing its "<" with "[", so content can't end the wrapper
// and pose as gateway or user text. Text that only spells a delimiter with
// Unicode look-alike letters is NFKC-folded first.
func neutralizeDelimiters(text string) string {
	once := func(s string) string {
		return delimiterRE.ReplaceAllStringFunc(s, func(m string) string {
			sub := delimiterRE.FindStringSubmatch(m)
			slash := ""
			if slashRE.MatchString(sub[1]) {
				slash = "/"
			}
			return "[" + slash + sub[2]
		})
	}
	out := once(text)
	folded := norm.NFKC.String(out)
	if folded != out && foldedDelimiterRE.MatchString(folded) {
		out = once(folded)
	}
	return out
}

var controlRE = regexp.MustCompile(`[\x00-\x1f\x7f]`)

func escapeAttr(v string) string {
	v = controlRE.ReplaceAllString(v, " ")
	v = strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;", ">", "&gt;").Replace(v)
	return neutralizeDelimiters(v)
}

// wrapUntrusted wraps text in spotlighting delimiters:
//
//	<untrusted_tool_output tool="fetch_page">
//	[notices, one per line]
//	…content, with delimiters neutralized…
//	</untrusted_tool_output>
func wrapUntrusted(tag string, attrs [][2]string, body string, notices ...string) string {
	var b strings.Builder
	b.WriteString("<" + tag)
	for _, a := range attrs {
		b.WriteString(" " + a[0] + `="` + escapeAttr(a[1]) + `"`)
	}
	b.WriteString(">")
	lines := []string{b.String()}
	lines = append(lines, notices...)
	lines = append(lines, neutralizeDelimiters(body), "</"+tag+">")
	return strings.Join(lines, "\n")
}
