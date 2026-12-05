package incident

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/lelu-ai/lelu/engine/internal/injection"
)

// Rendering agent-controlled text for a person.
//
// Actor, action, reason, scope and args all come, directly or by quotation,
// from the agent under review. In a chat message they are rendered by Slack
// or Teams, so they are escaped for that format (a "<!channel>" or
// "<https://evil|Approve>" in an argument must stay text, and a backtick must
// not close the code block the args sit in and start a fake one), and
// invisible characters are written out ("[U+200B]"), so a reviewer cannot be
// shown "pat@example.com" while the call carries something else.

// MaxChatArgsChars caps the args JSON shown in a chat message. The full
// item is linked.
const MaxChatArgsChars = 1500

// RenderArgs returns args as compact JSON with hidden characters made
// visible, cut to at most limit bytes. The second result reports whether it
// was cut. HTML characters are not escaped here: each formatter escapes for
// its own target.
func RenderArgs(args map[string]any, limit int) (string, bool) {
	if args == nil {
		return "", false
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(args); err != nil {
		return fmt.Sprintf("(arguments could not be encoded: %v)", err), false
	}
	s := injection.RevealHidden(strings.TrimRight(buf.String(), "\n"))
	if limit <= 0 || len(s) <= limit {
		return s, false
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + " …", true
}

// argsTruncationNote says where the full arguments are when the shown ones
// are partial, or "" when they are not.
func argsTruncationNote(e Event, cutHere bool, engineURL string) string {
	if !cutHere && !e.ArgsTruncated {
		return ""
	}
	where := "the review item"
	if ref := e.queueRef(); ref != "" {
		where = "GET /v1/queue/" + ref
		if engineURL != "" {
			where = strings.TrimRight(engineURL, "/") + "/v1/queue/" + ref
		}
	}
	if e.ArgsTruncated {
		return "Arguments TRUNCATED: the call's arguments are too large to store in full; this is a preview. The approval binds the full arguments. Item: " + where
	}
	return "Arguments TRUNCATED in this message. Full arguments: " + where
}

// slackText escapes s for Slack mrkdwn: hidden characters made visible,
// &, < and > as entities (Slack's own rule, which also stops "<!channel>"
// and "<url|label>" links), and backticks replaced with U+02CB so the text
// cannot open or close a code span or block.
func slackText(s string) string {
	s = injection.RevealHidden(s)
	s = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "`", "ˋ").Replace(s)
	return s
}

// slackCode is s as an inline code span: inside one, *, _ and ~ are literal.
// A newline would end the span, so it is written as "⏎".
func slackCode(s string) string {
	return "`" + strings.ReplaceAll(slackText(s), "\n", "⏎") + "`"
}

// slackArgsBlock renders args JSON as a mrkdwn code block. A backtick can
// only occur inside a JSON string, where \u0060 is the same character, so
// the block cannot be closed early and the JSON stays valid.
func slackArgsBlock(rendered string) string {
	rendered = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "`", `\u0060`).Replace(rendered)
	return "```" + rendered + "```"
}

// teamsRun is an Adaptive Card TextRun: plain text that Teams does not parse
// as Markdown, so an agent cannot add links or emphasis through it. Hidden
// characters are made visible.
func teamsRun(text string, bold, mono bool) map[string]any {
	run := map[string]any{"type": "TextRun", "text": injection.RevealHidden(text)}
	if bold {
		run["weight"] = "Bolder"
	}
	if mono {
		run["fontType"] = "Monospace"
	}
	return run
}
