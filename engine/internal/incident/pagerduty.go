package incident

import (
	"fmt"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/injection"
)

// PagerDuty Events API v2 severity mapping.
func pagerDutySeverity(s string) string {
	switch s {
	case "critical":
		return "critical"
	case "high":
		return "error"
	case "medium":
		return "warning"
	default:
		return "info"
	}
}

// FormatPagerDuty converts an incident Event into a PagerDuty Events API v2
// trigger payload. The caller is responsible for posting this to
// https://events.pagerduty.com/v2/enqueue.
//
// routingKey is the PagerDuty integration/routing key for the service.
// links adds a link to the dashboard's review page when one is configured.
//
// Events about one review share a dedup key, so an escalation re-triggers the
// incident the review opened, and EventReviewResolved closes it.
func FormatPagerDuty(event Event, routingKey string, links Links) map[string]any {
	dedupKey := fmt.Sprintf("lelu-%s-%s", event.Type, event.TraceID)
	if event.ReviewID != "" {
		dedupKey = "lelu-review-" + event.ReviewID
	}
	if event.Type == EventReviewResolved {
		return map[string]any{
			"routing_key":  routingKey,
			"event_action": "resolve",
			"dedup_key":    dedupKey,
		}
	}

	summary := fmt.Sprintf("Lelu %s — %s: %s (actor: %s)",
		event.Severity, humanEventType(event.Type), injection.RevealHidden(event.Action), injection.RevealHidden(event.Actor))

	ts := event.Timestamp
	if ts == "" {
		ts = time.Now().UTC().Format(time.RFC3339)
	}

	customDetails := map[string]any{
		"actor":      event.Actor,
		"action":     event.Action,
		"decision":   event.Decision,
		"trace_id":   event.TraceID,
		"confidence": event.ConfidenceUsed,
		"reason":     event.Reason,
		"tenant_id":  event.TenantID,
	}
	if event.ActingFor != "" {
		customDetails["acting_for"] = event.ActingFor
	}
	// The review fields. args goes in as rendered text (compact JSON, hidden
	// characters made visible, capped) rather than an object: PagerDuty shows
	// custom details to a person, who must see what the approval binds.
	if event.ReviewID != "" {
		customDetails["review_id"] = event.ReviewID
	}
	if event.Scope != "" {
		customDetails["scope"] = injection.RevealHidden(event.Scope)
	}
	if event.Args != nil {
		rendered, cut := RenderArgs(event.Args, MaxChatArgsChars)
		customDetails["args"] = rendered
		if note := argsTruncationNote(event, cut, links.EngineURL); note != "" {
			customDetails["args_truncated"] = note
		}
	}
	if event.ArgsNote != "" {
		customDetails["args_note"] = event.ArgsNote
	}

	payload := map[string]any{
		"summary":        summary,
		"timestamp":      ts,
		"severity":       pagerDutySeverity(event.Severity),
		"source":         "lelu-engine",
		"component":      "authorization",
		"group":          event.TenantID,
		"class":          event.Type,
		"custom_details": customDetails,
	}

	out := map[string]any{
		"routing_key":  routingKey,
		"event_action": "trigger",
		"dedup_key":    dedupKey,
		"payload":      payload,
	}
	if page := links.reviewPage(event); page != "" {
		out["links"] = []map[string]any{{"href": page, "text": "Open review"}}
	}
	return out
}
