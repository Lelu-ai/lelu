package incident

import "fmt"

// FormatTeams converts an incident Event into a Microsoft Teams Adaptive Card
// payload suitable for posting to a Teams Incoming Webhook connector.
//
// A review event gets an "Open review" button when links has a dashboard, and
// no button otherwise.
func FormatTeams(event Event, links Links) map[string]any {
	severityColor := "attention" // yellow default
	switch event.Severity {
	case "critical":
		severityColor = "attention"
	case "high":
		severityColor = "attention"
	case "medium":
		severityColor = "warning"
	case "low":
		severityColor = "good"
	}

	confidenceText := "N/A"
	if event.ConfidenceUsed > 0 {
		confidenceText = fmt.Sprintf("%.0f%%", event.ConfidenceUsed*100)
	}

	// FactSet values are rendered as Markdown, so only engine-generated
	// values go in it. Everything the agent controls (or a reason that can
	// quote it) goes in TextRuns, which Teams shows as plain text, with
	// hidden characters made visible (render.go).
	facts := []map[string]any{
		{"title": "Confidence", "value": confidenceText},
		{"title": "Decision", "value": event.Decision},
		{"title": "Trace ID", "value": event.TraceID},
	}
	if event.ReviewID != "" {
		facts = append(facts, map[string]any{"title": "Review ID", "value": event.ReviewID})
	}

	var runs []any
	addRun := func(label, value string, mono bool) {
		if len(runs) > 0 {
			runs = append(runs, teamsRun("\n", false, false))
		}
		runs = append(runs, teamsRun(label+": ", true, false), teamsRun(value, false, mono))
	}
	addRun("Agent", event.Actor, true)
	addRun("Action", event.Action, true)
	if event.ActingFor != "" {
		addRun("Acting For", event.ActingFor, false)
	}
	if event.Scope != "" {
		addRun("Scope", event.Scope, true)
	}
	if event.Reason != "" {
		addRun("Reason", event.Reason, false)
	}

	body := []any{
		map[string]any{
			"type":   "TextBlock",
			"size":   "Large",
			"weight": "Bolder",
			"color":  severityColor,
			"text":   fmt.Sprintf("Lelu: %s", humanEventType(event.Type)),
		},
		map[string]any{"type": "RichTextBlock", "inlines": runs},
		map[string]any{"type": "FactSet", "facts": facts},
	}
	if event.Args != nil {
		rendered, cut := RenderArgs(event.Args, MaxChatArgsChars)
		body = append(body, map[string]any{
			"type": "RichTextBlock",
			"inlines": []any{
				teamsRun("Arguments (what an approval binds):\n", true, false),
				teamsRun(rendered, false, true),
			},
		})
		if note := argsTruncationNote(event, cut, links.EngineURL); note != "" {
			body = append(body, map[string]any{
				"type":    "RichTextBlock",
				"inlines": []any{map[string]any{"type": "TextRun", "text": note, "weight": "Bolder", "color": "Attention"}},
			})
		}
	}
	if event.ArgsNote != "" {
		body = append(body, map[string]any{
			"type":    "RichTextBlock",
			"inlines": []any{teamsRun(event.ArgsNote, false, false)},
		})
	}

	card := map[string]any{
		"type":    "AdaptiveCard",
		"$schema": "http://adaptivecards.io/schemas/adaptive-card.json",
		"version": "1.4",
		"body":    body,
	}

	if page := links.reviewPage(event); page != "" {
		card["actions"] = []map[string]any{
			{"type": "Action.OpenUrl", "title": "Open review", "url": page},
		}
	}

	// Teams webhook envelope wrapping the Adaptive Card.
	return map[string]any{
		"type": "message",
		"attachments": []map[string]any{
			{
				"contentType": "application/vnd.microsoft.card.adaptive",
				"content":     card,
			},
		},
	}
}
