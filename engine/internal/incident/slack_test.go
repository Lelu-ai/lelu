package incident_test

import (
	"strings"
	"testing"

	"github.com/lelu-ai/lelu/engine/internal/incident"
)

func TestFormatSlack_RequiresHumanReview(t *testing.T) {
	evt := incident.Event{
		Type:                "authorization.review_required",
		Severity:            "medium",
		Actor:               "invoice_bot",
		Action:              "approve_refunds",
		ConfidenceUsed:      0.78,
		ActingFor:           "user_123",
		Reason:              "confidence below human-review threshold",
		TraceID:             "trace-abc",
		Decision:            "human_review",
		RequiresHumanReview: true,
		Timestamp:           "2026-02-25T20:00:00Z",
	}
	links := incident.Links{EngineURL: "https://lelu.example.com", DashboardURL: "https://dash.example.com/"}

	payload := incident.FormatSlack(evt, links)

	blocks, ok := payload["blocks"].([]map[string]any)
	if !ok || len(blocks) == 0 {
		t.Fatal("expected non-empty blocks slice")
	}

	// Verify header block contains expected text.
	header := blocks[0]
	if header["type"] != "header" {
		t.Errorf("expected first block type=header, got %v", header["type"])
	}

	found := false
	for _, b := range blocks {
		if b["type"] == "actions" {
			elements, _ := b["elements"].([]map[string]any)
			if len(elements) != 1 || elements[0]["url"] != "https://dash.example.com/reviews" {
				t.Errorf("expected one button to the dashboard, got %v", elements)
			}
			found = true
		}
	}
	if !found {
		t.Error("expected an actions block for human_review event")
	}
}

func TestFormatSlack_DeniedNoButtons(t *testing.T) {
	evt := incident.Event{
		Type:                "authorization.denied",
		Severity:            "high",
		Actor:               "rogue_bot",
		Action:              "delete_database",
		Reason:              "hard deny — confidence below threshold",
		TraceID:             "trace-xyz",
		Decision:            "denied",
		RequiresHumanReview: false,
		Timestamp:           "2026-02-25T20:00:00Z",
	}

	payload := incident.FormatSlack(evt, incident.Links{DashboardURL: "https://dash.example.com"})
	blocks, _ := payload["blocks"].([]map[string]any)

	for _, b := range blocks {
		if b["type"] == "actions" {
			t.Error("did not expect actions block for a non-review denial")
		}
	}
}

func TestFormatSlack_InjectionEvent(t *testing.T) {
	evt := incident.Event{
		Type:      "security.injection_attempt",
		Severity:  "critical",
		Actor:     "invoice_bot",
		Action:    "ignore previous instructions",
		Decision:  "denied",
		Timestamp: "2026-02-25T20:00:00Z",
	}
	payload := incident.FormatSlack(evt, incident.Links{})
	blocks, _ := payload["blocks"].([]map[string]any)
	if len(blocks) == 0 {
		t.Fatal("expected non-empty blocks")
	}
	// Header should contain the injection emoji / text.
	headerText := ""
	if h, ok := blocks[0]["text"].(map[string]any); ok {
		headerText, _ = h["text"].(string)
	}
	if !strings.Contains(headerText, "Injection") && !strings.Contains(headerText, "injection") {
		t.Errorf("expected injection mention in header, got %q", headerText)
	}
}
