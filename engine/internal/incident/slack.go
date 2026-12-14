package incident

import "fmt"

// FormatSlack converts an incident Event into a Slack Block Kit payload.
// The resulting map can be JSON-serialised and posted to a Slack Incoming
// Webhook URL to produce a rich card with Approve / Deny buttons.
//
// engineURL should be the public base URL of the Lelu engine sidecar,
// e.g. "https://lelu.yourcompany.com". It is used to build the button
// action URLs that link directly to the HITL queue endpoints.
func FormatSlack(event Event, engineURL string) map[string]any {
	return formatSlack(event, engineURL, false)
}

// Identifiers of the interactive review buttons, read back by the engine's
// Slack interaction handler (server/slack_interactions.go, #383).
const (
	SlackActionsBlockID  = "lelu_review_actions"
	SlackApproveActionID = "lelu_approve"
	SlackDenyActionID    = "lelu_deny"
)

// formatSlack is FormatSlack, with interactive buttons when interactive is
// true: they carry the review ID and post back to the engine, which checks
// who clicked. Link buttons only open the API endpoint in a browser.
func formatSlack(event Event, engineURL string, interactive bool) map[string]any {
	severityEmoji := "⚠️"
	switch event.Severity {
	case "critical":
		severityEmoji = "🚨"
	case "high":
		severityEmoji = "🔴"
	case "medium":
		severityEmoji = "🟡"
	}

	headerText := fmt.Sprintf("%s Lelu: %s", severityEmoji, humanEventType(event.Type))

	confidenceText := "N/A"
	if event.ConfidenceUsed > 0 {
		confidenceText = fmt.Sprintf("%.0f%%", event.ConfidenceUsed*100)
	}

	// Every value below except the confidence comes from, or can quote, the
	// agent under review: escaped for mrkdwn and hidden characters shown
	// (render.go).
	actingForText := "*Acting For:*\n—"
	if event.ActingFor != "" {
		actingForText = fmt.Sprintf("*Acting For:*\n%s", slackText(event.ActingFor))
	}

	fields := []map[string]any{
		{"type": "mrkdwn", "text": fmt.Sprintf("*Agent:*\n%s", slackCode(event.Actor))},
		{"type": "mrkdwn", "text": fmt.Sprintf("*Action:*\n%s", slackCode(event.Action))},
		{"type": "mrkdwn", "text": fmt.Sprintf("*Confidence:*\n%s", confidenceText)},
		{"type": "mrkdwn", "text": actingForText},
	}
	if event.Scope != "" {
		fields = append(fields, map[string]any{
			"type": "mrkdwn",
			"text": fmt.Sprintf("*Scope:*\n%s", slackCode(event.Scope)),
		})
	}
	if event.Reason != "" {
		fields = append(fields, map[string]any{
			"type": "mrkdwn",
			"text": fmt.Sprintf("*Reason:*\n%s", slackText(event.Reason)),
		})
	}
	if event.ReviewID != "" {
		fields = append(fields, map[string]any{
			"type": "mrkdwn",
			"text": fmt.Sprintf("*Review ID:*\n%s", slackCode(event.ReviewID)),
		})
	}
	if event.TraceID != "" {
		fields = append(fields, map[string]any{
			"type": "mrkdwn",
			"text": fmt.Sprintf("*Trace ID:*\n%s", slackCode(event.TraceID)),
		})
	}

	blocks := []map[string]any{
		{
			"type": "header",
			"text": map[string]any{
				"type":  "plain_text",
				"text":  headerText,
				"emoji": true,
			},
		},
		{
			"type":   "section",
			"fields": fields,
		},
	}
	blocks = append(blocks, slackArgsBlocks(event, engineURL)...)
	blocks = append(blocks, map[string]any{"type": "divider"})

	// Only add Approve / Deny buttons for human-review events, where a
	// queue item exists that a reviewer can act on.
	if interactive && event.RequiresHumanReview && event.ReviewID != "" {
		blocks = append(blocks, slackInteractiveButtons(event.ReviewID))
	} else if event.RequiresHumanReview && engineURL != "" && event.queueRef() != "" {
		approveURL := fmt.Sprintf("%s/v1/queue/%s/approve", engineURL, event.queueRef())
		denyURL := fmt.Sprintf("%s/v1/queue/%s/deny", engineURL, event.queueRef())

		blocks = append(blocks, map[string]any{
			"type": "actions",
			"elements": []map[string]any{
				{
					"type":  "button",
					"style": "primary",
					"text":  map[string]any{"type": "plain_text", "text": "✅ Approve", "emoji": true},
					"url":   approveURL,
				},
				{
					"type":  "button",
					"style": "danger",
					"text":  map[string]any{"type": "plain_text", "text": "❌ Deny", "emoji": true},
					"url":   denyURL,
				},
			},
		})
	}

	// Context footer.
	blocks = append(blocks, map[string]any{
		"type": "context",
		"elements": []map[string]any{
			{
				"type": "mrkdwn",
				"text": fmt.Sprintf("Lelu · %s · %s", event.Decision, event.Timestamp),
			},
		},
	})

	return map[string]any{"blocks": blocks}
}

// slackArgsBlocks renders the call's arguments for a review event: a code
// block of compact JSON, plus a context line when the view is partial
// (truncated here or on the item) or redacted, and the reason when args are
// withheld. Nothing for an event without args.
func slackArgsBlocks(event Event, engineURL string) []map[string]any {
	var blocks []map[string]any
	if event.Args != nil {
		rendered, cut := RenderArgs(event.Args, MaxChatArgsChars)
		blocks = append(blocks, map[string]any{
			"type": "section",
			"text": map[string]any{"type": "mrkdwn", "text": "*Arguments (what an approval binds):*\n" + slackArgsBlock(rendered)},
		})
		if note := argsTruncationNote(event, cut, engineURL); note != "" {
			blocks = append(blocks, map[string]any{
				"type":     "context",
				"elements": []map[string]any{{"type": "mrkdwn", "text": ":warning: *" + slackText(note) + "*"}},
			})
		}
	}
	if event.ArgsNote != "" {
		blocks = append(blocks, map[string]any{
			"type":     "context",
			"elements": []map[string]any{{"type": "mrkdwn", "text": slackText(event.ArgsNote)}},
		})
	}
	return blocks
}

func humanEventType(t string) string {
	switch t {
	case "authorization.denied":
		return "Agent Action Denied"
	case "authorization.review_required":
		return "Agent Action Requires Human Approval"
	case "security.injection_attempt":
		return "🛡️ Prompt Injection Attempt Detected"
	case "security.anomaly_spike":
		return "🔴 Anomaly: Unusual Denial Spike"
	case "review.escalated":
		return "Review Still Waiting for a Decision"
	default:
		return t
	}
}

// slackInteractiveButtons is the actions block for a review: Approve and Deny
// buttons whose value is the review ID, each with a confirmation dialog, so a
// stray click doesn't decide a review. The review ID comes from the engine,
// not the agent.
func slackInteractiveButtons(reviewID string) map[string]any {
	confirm := func(title, text, yes string) map[string]any {
		return map[string]any{
			"title":   map[string]any{"type": "plain_text", "text": title},
			"text":    map[string]any{"type": "mrkdwn", "text": text},
			"confirm": map[string]any{"type": "plain_text", "text": yes},
			"deny":    map[string]any{"type": "plain_text", "text": "Cancel"},
		}
	}
	return map[string]any{
		"type":     "actions",
		"block_id": SlackActionsBlockID,
		"elements": []map[string]any{
			{
				"type":      "button",
				"style":     "primary",
				"action_id": SlackApproveActionID,
				"value":     reviewID,
				"text":      map[string]any{"type": "plain_text", "text": "✅ Approve", "emoji": true},
				"confirm":   confirm("Approve this call?", "The agent may run this exact call once.", "Approve"),
			},
			{
				"type":      "button",
				"style":     "danger",
				"action_id": SlackDenyActionID,
				"value":     reviewID,
				"text":      map[string]any{"type": "plain_text", "text": "❌ Deny", "emoji": true},
				"confirm":   confirm("Deny this call?", "The agent won't be allowed to run it.", "Deny"),
			},
		},
	}
}
