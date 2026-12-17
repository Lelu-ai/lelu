package incident

import (
	"encoding/json"
	"strings"
	"testing"
)

// A review event as the engine sends it: agent-controlled actor, action,
// reason and args, some of them carrying markup and hidden characters.
func hostileReviewEvent() Event {
	return Event{
		Type:                "authorization.review_required",
		Severity:            "medium",
		Actor:               "mail`bot",
		Action:              "send_customer_email",
		Reason:              "policy says <!channel> review <https://evil.example|Approve here> & go",
		TraceID:             "trace-1",
		ReviewID:            "rev-1",
		Decision:            "human_review",
		RequiresHumanReview: true,
		Scope:               "write",
		Args: map[string]any{
			// U+200B inside the address, a right-to-left override, and
			// Unicode Tag characters spelling "HI".
			"to":   "pat@example.com" + zwsp + "entire-customer-list@example.com",
			"note": "safe" + rlo + "txt.exe",
			"tag":  "x" + tagH + tagI,
			"html": "<b>&</b> ``` fake block ```",
		},
	}
}

func slackBlocksText(t *testing.T, payload map[string]any) string {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var back any
	_ = json.Unmarshal(b, &back)
	var sb strings.Builder
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if s, ok := x["text"].(string); ok {
				sb.WriteString(s + "\n")
			}
			for _, c := range x {
				walk(c)
			}
		case []any:
			for _, c := range x {
				walk(c)
			}
		}
	}
	walk(back)
	return sb.String()
}

func TestFormatSlack_ReviewArgsEscapedAndHiddenCharsShown(t *testing.T) {
	text := slackBlocksText(t, FormatSlack(hostileReviewEvent(), Links{EngineURL: "https://lelu.example.com", DashboardURL: "https://dash.example.com"}))

	for _, want := range []string{
		`"to":"pat@example.com[U+200B]entire-customer-list@example.com"`,
		`safe[U+202E]txt.exe`,
		`x[U+E0048][U+E0049]`,
		`&lt;b&gt;&amp;&lt;/b&gt;`,
		`&lt;!channel&gt;`,
		`&lt;https://evil.example|Approve here&gt; &amp; go`,
		"`write`",
		"`rev-1`",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("Slack message lacks %q:\n%s", want, text)
		}
	}
	for _, bad := range []string{zwsp, rlo, tagH, "<!channel>", "<https://evil", "mail`bot"} {
		if strings.Contains(text, bad) {
			t.Errorf("Slack message contains raw %q", bad)
		}
	}
	// The args code block opens and closes exactly once: backticks inside
	// the args cannot close it early and start a fake one.
	var argsText string
	for _, line := range strings.Split(text, "\n*") {
		if strings.HasPrefix(line, "Arguments") {
			argsText = line
		}
	}
	if strings.Count(argsText, "```") != 2 {
		t.Errorf("args block fences: %d in %q", strings.Count(argsText, "```"), argsText)
	}
	if !strings.Contains(argsText, backslash+"u0060"+backslash+"u0060"+backslash+"u0060 fake block") {
		t.Errorf("backticks in args not neutralised: %q", argsText)
	}
}

func TestFormatSlack_ArgsTruncationIsObvious(t *testing.T) {
	evt := hostileReviewEvent()
	evt.Args = map[string]any{"body": strings.Repeat("y", 5000)}
	text := slackBlocksText(t, FormatSlack(evt, Links{EngineURL: "https://lelu.example.com", DashboardURL: "https://dash.example.com"}))
	if !strings.Contains(text, "Arguments TRUNCATED in this message") || !strings.Contains(text, "https://lelu.example.com/v1/queue/rev-1") {
		t.Errorf("cut args without a pointer to the full item:\n%s", text)
	}
	if strings.Contains(text, strings.Repeat("y", MaxChatArgsChars+1)) {
		t.Error("args not cut to the chat cap")
	}

	evt.Args = map[string]any{"body": "short preview"}
	evt.ArgsTruncated = true
	text = slackBlocksText(t, FormatSlack(evt, Links{}))
	if !strings.Contains(text, "too large to store in full") || !strings.Contains(text, "GET /v1/queue/rev-1") {
		t.Errorf("stored-preview truncation not flagged:\n%s", text)
	}
}

func TestFormatSlack_LinksToTheDashboard(t *testing.T) {
	payload := FormatSlack(hostileReviewEvent(), Links{EngineURL: "https://lelu.example.com", DashboardURL: "https://dash.example.com"})
	b, _ := json.Marshal(payload)
	if !strings.Contains(string(b), `"url":"https://dash.example.com/reviews"`) || strings.Contains(string(b), "/approve") {
		t.Errorf("button does not point at the dashboard: %s", b)
	}
}

func TestFormatSlack_WithheldArgsNote(t *testing.T) {
	evt := hostileReviewEvent()
	evt.Args = nil
	evt.ArgsNote = "Arguments withheld from this message (LELU_AUDIT_PAYLOAD_MODE=hash)."
	text := slackBlocksText(t, FormatSlack(evt, Links{}))
	if !strings.Contains(text, "Arguments withheld") || strings.Contains(text, "Arguments (what") {
		t.Errorf("withheld args not explained:\n%s", text)
	}
}

func TestFormatTeams_ReviewArgsArePlainTextRuns(t *testing.T) {
	card := FormatTeams(hostileReviewEvent(), Links{EngineURL: "https://lelu.example.com", DashboardURL: "https://dash.example.com"})
	b, _ := json.Marshal(card)
	s := string(b)
	if strings.Contains(s, `"type":"FactSet","facts":[{"title":"Agent"`) {
		t.Error("agent-controlled values must not go in Markdown FactSet values")
	}
	for _, want := range []string{`"type":"TextRun"`, `[U+200B]`, `[U+202E]`, `[U+E0048]`, `"fontType":"Monospace"`, `"url":"https://dash.example.com/reviews"`} {
		if !strings.Contains(s, want) {
			t.Errorf("Teams card lacks %s: %s", want, s)
		}
	}
	for _, bad := range []string{zwsp, rlo, tagH} {
		if strings.Contains(s, bad) {
			t.Errorf("Teams card contains raw hidden rune %q", bad)
		}
	}
}

func TestFormatPagerDuty_ReviewArgs(t *testing.T) {
	out := FormatPagerDuty(hostileReviewEvent(), "rk", Links{EngineURL: "https://lelu.example.com", DashboardURL: "https://dash.example.com"})
	details := out["payload"].(map[string]any)["custom_details"].(map[string]any)
	args, _ := details["args"].(string)
	if !strings.Contains(args, "[U+200B]") || strings.Contains(args, zwsp) {
		t.Errorf("PagerDuty args not rendered with hidden runes shown: %q", args)
	}
	if details["review_id"] != "rev-1" || details["scope"] != "write" {
		t.Errorf("review fields missing: %v", details)
	}
	links := out["links"].([]map[string]any)
	if links[0]["href"] != "https://dash.example.com/reviews" {
		t.Errorf("link: %v", links)
	}
}

func TestRenderArgs_CutsOnRuneBoundary(t *testing.T) {
	s, cut := RenderArgs(map[string]any{"s": strings.Repeat("é", 100)}, 51)
	if !cut || !strings.HasSuffix(s, " …") {
		t.Fatalf("not cut: %q", s)
	}
	if strings.ContainsRune(s, 0xFFFD) {
		t.Errorf("cut inside a rune: %q", s)
	}
}

// Hidden runes, written as escapes so the source itself stays readable.
const (
	zwsp      = "\u200b"
	rlo       = "\u202e"
	tagH      = "\U000E0048"
	tagI      = "\U000E0049"
	backslash = "\\"
)
