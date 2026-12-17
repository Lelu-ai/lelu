package incident_test

import (
	"testing"

	"github.com/lelu-ai/lelu/engine/internal/incident"
)

func TestFormatTeams_ReviewEvent_HasActions(t *testing.T) {
	evt := incident.Event{
		Type:                "authorization.review_required",
		Severity:            "medium",
		Actor:               "invoice_bot",
		Action:              "approve_refunds",
		ConfidenceUsed:      0.78,
		ActingFor:           "user_123",
		Reason:              "confidence below threshold",
		TraceID:             "trace-abc",
		Decision:            "human_review",
		RequiresHumanReview: true,
		Timestamp:           "2026-02-25T20:00:00Z",
	}
	payload := incident.FormatTeams(evt, incident.Links{DashboardURL: "https://dash.example.com"})

	attachments, ok := payload["attachments"].([]map[string]any)
	if !ok || len(attachments) == 0 {
		t.Fatal("expected non-empty attachments")
	}
	card, ok := attachments[0]["content"].(map[string]any)
	if !ok {
		t.Fatal("expected adaptive card content")
	}
	actions, ok := card["actions"].([]map[string]any)
	if !ok || len(actions) != 1 || actions[0]["url"] != "https://dash.example.com/reviews" {
		t.Fatalf("expected one link to the dashboard, got %v", actions)
	}
}

func TestFormatTeams_DeniedNoActions(t *testing.T) {
	evt := incident.Event{
		Type:                "authorization.denied",
		Severity:            "high",
		Actor:               "rogue_bot",
		Action:              "delete_database",
		Decision:            "denied",
		RequiresHumanReview: false,
		Timestamp:           "2026-02-25T20:00:00Z",
	}
	payload := incident.FormatTeams(evt, incident.Links{DashboardURL: "https://dash.example.com"})
	attachments := payload["attachments"].([]map[string]any)
	card := attachments[0]["content"].(map[string]any)
	if _, hasActions := card["actions"]; hasActions {
		t.Error("did not expect actions for a non-review denial")
	}
}
