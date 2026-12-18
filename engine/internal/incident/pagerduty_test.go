package incident_test

import (
	"strings"
	"testing"

	"github.com/lelu-ai/lelu/engine/internal/incident"
)

func TestFormatPagerDuty_ReviewEvent_HasLink(t *testing.T) {
	evt := incident.Event{
		Type:                "authorization.review_required",
		Severity:            "medium",
		Actor:               "invoice_bot",
		Action:              "approve_refunds",
		ConfidenceUsed:      0.78,
		TraceID:             "trace-abc",
		Decision:            "human_review",
		RequiresHumanReview: true,
		Timestamp:           "2026-02-25T20:00:00Z",
	}
	routingKey := "R0123456789ABCDEF"
	payload := incident.FormatPagerDuty(evt, routingKey, incident.Links{DashboardURL: "https://dash.example.com"})

	if payload["routing_key"] != routingKey {
		t.Errorf("expected routing_key=%s, got %v", routingKey, payload["routing_key"])
	}
	if payload["event_action"] != "trigger" {
		t.Errorf("expected event_action=trigger, got %v", payload["event_action"])
	}

	p, ok := payload["payload"].(map[string]any)
	if !ok {
		t.Fatal("expected payload map")
	}
	if p["severity"] != "warning" {
		t.Errorf("expected severity=warning for medium, got %v", p["severity"])
	}

	links, ok := payload["links"].([]map[string]any)
	if !ok || len(links) == 0 {
		t.Fatal("expected links for review event")
	}
	href, _ := links[0]["href"].(string)
	if !strings.Contains(href, "https://dash.example.com/reviews") {
		t.Errorf("unexpected link href: %s", href)
	}
}

func TestFormatPagerDuty_CriticalSeverity(t *testing.T) {
	evt := incident.Event{
		Type:      "security.injection_attempt",
		Severity:  "critical",
		Actor:     "invoice_bot",
		Action:    "ignore previous instructions",
		Decision:  "denied",
		TraceID:   "trace-xyz",
		Timestamp: "2026-02-25T20:00:00Z",
	}
	payload := incident.FormatPagerDuty(evt, "key", incident.Links{})
	p := payload["payload"].(map[string]any)
	if p["severity"] != "critical" {
		t.Errorf("expected severity=critical, got %v", p["severity"])
	}
	// No links expected when no engineURL or no human review.
	if _, hasLinks := payload["links"]; hasLinks {
		t.Error("did not expect links for non-review event")
	}
}

// An escalation re-triggers the incident its review opened, and the decision
// resolves it (#416).
func TestFormatPagerDuty_OneIncidentPerReview(t *testing.T) {
	ev := func(typ, trace string) incident.Event {
		return incident.Event{Type: typ, ReviewID: "rev-1", TraceID: trace}
	}
	opened := incident.FormatPagerDuty(ev("authorization.review_required", "t1"), "rk", incident.Links{})
	escalated := incident.FormatPagerDuty(ev("review.escalated", "t2"), "rk", incident.Links{})
	resolved := incident.FormatPagerDuty(ev(incident.EventReviewResolved, ""), "rk", incident.Links{})

	if opened["dedup_key"] != "lelu-review-rev-1" || escalated["dedup_key"] != opened["dedup_key"] || resolved["dedup_key"] != opened["dedup_key"] {
		t.Errorf("dedup keys differ: %v, %v, %v", opened["dedup_key"], escalated["dedup_key"], resolved["dedup_key"])
	}
	if escalated["event_action"] != "trigger" || resolved["event_action"] != "resolve" {
		t.Errorf("event actions: %v, %v", escalated["event_action"], resolved["event_action"])
	}
	denied := incident.FormatPagerDuty(incident.Event{Type: "authorization.denied", TraceID: "t3"}, "rk", incident.Links{})
	if denied["dedup_key"] != "lelu-authorization.denied-t3" {
		t.Errorf("dedup key without a review: %v", denied["dedup_key"])
	}
}
