package incident

import (
	"encoding/json"
	"strings"
	"testing"
)

// #383: interactive Slack buttons carry the review ID and post back to the
// engine; link buttons stay for setups without a Slack app.

func actionsBlock(t *testing.T, payload map[string]any) map[string]any {
	t.Helper()
	for _, b := range payload["blocks"].([]map[string]any) {
		if b["type"] == "actions" {
			return b
		}
	}
	return nil
}

func TestFormatSlack_InteractiveButtons(t *testing.T) {
	ev := Event{Type: "authorization.review_required", RequiresHumanReview: true, ReviewID: "rev-1", TraceID: "tr-1", Action: "send_email"}
	block := actionsBlock(t, formatSlack(ev, Links{EngineURL: "https://lelu.example"}, true))
	if block == nil {
		t.Fatal("no actions block")
	}
	if block["block_id"] != SlackActionsBlockID {
		t.Fatalf("block_id = %v", block["block_id"])
	}
	els := block["elements"].([]map[string]any)
	if len(els) != 2 || els[0]["action_id"] != SlackApproveActionID || els[1]["action_id"] != SlackDenyActionID {
		t.Fatalf("unexpected buttons: %v", els)
	}
	for _, e := range els {
		if e["value"] != "rev-1" {
			t.Fatalf("button value = %v, want the review ID", e["value"])
		}
		if _, ok := e["url"]; ok {
			t.Fatal("an interactive button must not be a link")
		}
		if _, ok := e["confirm"]; !ok {
			t.Fatal("each button asks for confirmation")
		}
	}
	b, _ := json.Marshal(block)
	if strings.Contains(string(b), "/v1/queue/") {
		t.Fatal("interactive buttons don't point at the API")
	}
}

func TestFormatSlack_InteractiveNeedsAReviewID(t *testing.T) {
	// An event without a review ID (only a trace ID) has nothing to decide.
	ev := Event{Type: "authorization.review_required", RequiresHumanReview: true, TraceID: "tr-1"}
	block := actionsBlock(t, formatSlack(ev, Links{EngineURL: "https://lelu.example"}, true))
	if block != nil && block["block_id"] == SlackActionsBlockID {
		t.Fatal("interactive buttons without a review ID")
	}
}

// Approve and deny are POST routes that need a credential, so a link to them
// can only return 401 (#416). Without a dashboard there is no button.
func TestFormatters_NoButtonThatCannotWork(t *testing.T) {
	ev := Event{Type: "authorization.review_required", RequiresHumanReview: true, ReviewID: "rev-1"}
	engineOnly := Links{EngineURL: "https://lelu.example"}
	for name, payload := range map[string]any{
		"slack":     FormatSlack(ev, engineOnly),
		"teams":     FormatTeams(ev, engineOnly),
		"pagerduty": FormatPagerDuty(ev, "rk", engineOnly),
	} {
		b, _ := json.Marshal(payload)
		for _, bad := range []string{"/approve", "/deny", `"url"`, `"href"`, `"actions"`} {
			if strings.Contains(string(b), bad) {
				t.Errorf("%s message contains %s: %s", name, bad, b)
			}
		}
	}
}

func TestConfigFromEnv_SlackInteractive(t *testing.T) {
	t.Setenv("LELU_SLACK_SIGNING_SECRET", "")
	if ConfigFromEnv().SlackInteractive {
		t.Fatal("interactive without a signing secret")
	}
	t.Setenv("LELU_SLACK_SIGNING_SECRET", "s3cret")
	if !ConfigFromEnv().SlackInteractive {
		t.Fatal("a signing secret turns interactive buttons on")
	}
}
