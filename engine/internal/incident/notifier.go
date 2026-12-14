package incident

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	WebhookURL string
	Timeout    time.Duration
	// SlackMode formats the outbound payload as a Slack Block Kit message with
	// Approve / Deny buttons. Set INCIDENT_WEBHOOK_SLACK_MODE=true to enable.
	SlackMode bool
	// SlackInteractive sends real Approve / Deny buttons that post back to the
	// engine (POST /integrations/slack/interactions) instead of links. It needs
	// a Slack app with interactivity on; the engine turns it on when
	// LELU_SLACK_SIGNING_SECRET is set (#383).
	SlackInteractive bool
	// TeamsMode formats the outbound payload as a Microsoft Teams Adaptive Card.
	// Set INCIDENT_WEBHOOK_TEAMS_MODE=true to enable.
	TeamsMode bool
	// PagerDutyMode formats the outbound payload as a PagerDuty Events API v2
	// trigger. Set INCIDENT_WEBHOOK_PAGERDUTY_MODE=true to enable.
	PagerDutyMode bool
	// PagerDutyRoutingKey is the integration/routing key for the PagerDuty service.
	PagerDutyRoutingKey string
	// EnginePublicURL is required for Slack/Teams/PagerDuty modes — it is used
	// to build the Approve / Deny button URLs. e.g. "https://lelu.yourcompany.com"
	EnginePublicURL string
}

type Event struct {
	Timestamp           string            `json:"timestamp"`
	Type                string            `json:"type"`
	Severity            string            `json:"severity"`
	TenantID            string            `json:"tenant_id,omitempty"`
	Actor               string            `json:"actor,omitempty"`
	ActingFor           string            `json:"acting_for,omitempty"`
	Action              string            `json:"action"`
	TraceID             string            `json:"trace_id"`
	Reason              string            `json:"reason,omitempty"`
	Decision            string            `json:"decision"`
	RequiresHumanReview bool              `json:"requires_human_review"`
	ConfidenceUsed      float64           `json:"confidence_used,omitempty"`
	Resource            map[string]string `json:"resource,omitempty"`

	// Fields for an event that asks a person to review a call. ReviewID is
	// the queue item (GET /v1/queue/{review_id}); Args and Scope are what
	// the approval binds, so a reviewer reading the alert sees the payload
	// rather than only its action name. Args follow the audit payload mode:
	// redacted under redact, withheld (nil, with ArgsNote saying so) under
	// hash. ArgsTruncated marks a preview of arguments too large to send.
	// All of it is agent-controlled: the chat formatters escape it and make
	// hidden characters visible (see render.go).
	ReviewID      string         `json:"review_id,omitempty"`
	Args          map[string]any `json:"args,omitempty"`
	ArgsTruncated bool           `json:"args_truncated,omitempty"`
	ArgsNote      string         `json:"args_note,omitempty"`
	Scope         string         `json:"scope,omitempty"`
}

// queueRef is the queue item an event's links point at: the review ID when
// the event carries one, otherwise the trace ID (events from before review
// IDs were attached).
func (e Event) queueRef() string {
	if e.ReviewID != "" {
		return e.ReviewID
	}
	return e.TraceID
}

type Notifier struct {
	webhookURL          string
	client              *http.Client
	slackMode           bool
	teamsMode           bool
	pagerDutyMode       bool
	pagerDutyRoutingKey string
	enginePublicURL     string
	slackInteractive    bool
}

func New(cfg Config) *Notifier {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 2 * time.Second
	}
	return &Notifier{
		webhookURL:          strings.TrimSpace(cfg.WebhookURL),
		client:              &http.Client{Timeout: cfg.Timeout},
		slackMode:           cfg.SlackMode,
		slackInteractive:    cfg.SlackInteractive,
		teamsMode:           cfg.TeamsMode,
		pagerDutyMode:       cfg.PagerDutyMode,
		pagerDutyRoutingKey: strings.TrimSpace(cfg.PagerDutyRoutingKey),
		enginePublicURL:     strings.TrimSpace(cfg.EnginePublicURL),
	}
}

// ConfigFromEnv reads the notifier configuration from environment variables:
//   - INCIDENT_WEBHOOK_URL
//   - INCIDENT_WEBHOOK_TIMEOUT_MS   (default 2000; non-positive or invalid uses the default)
//   - INCIDENT_WEBHOOK_SLACK_MODE   ("true" / "1" to enable)
//   - LELU_SLACK_SIGNING_SECRET     (set: Slack buttons post back to the engine)
//   - INCIDENT_WEBHOOK_TEAMS_MODE   ("true" / "1" to enable)
//   - INCIDENT_WEBHOOK_PAGERDUTY_MODE   ("true" / "1" to enable)
//   - PAGERDUTY_ROUTING_KEY         (required for PagerDuty mode)
//   - LELU_ENGINE_PUBLIC_URL        (required for action button URLs)
//
// The engine builds its notifier from this, so every setting documented here
// takes effect; it previously passed only the URL and timeout.
func ConfigFromEnv() Config {
	timeout := 2 * time.Second
	if ms, err := strconv.Atoi(strings.TrimSpace(os.Getenv("INCIDENT_WEBHOOK_TIMEOUT_MS"))); err == nil && ms > 0 {
		timeout = time.Duration(ms) * time.Millisecond
	}
	return Config{
		WebhookURL:          os.Getenv("INCIDENT_WEBHOOK_URL"),
		Timeout:             timeout,
		SlackMode:           envBool("INCIDENT_WEBHOOK_SLACK_MODE"),
		SlackInteractive:    strings.TrimSpace(os.Getenv("LELU_SLACK_SIGNING_SECRET")) != "",
		TeamsMode:           envBool("INCIDENT_WEBHOOK_TEAMS_MODE"),
		PagerDutyMode:       envBool("INCIDENT_WEBHOOK_PAGERDUTY_MODE"),
		PagerDutyRoutingKey: os.Getenv("PAGERDUTY_ROUTING_KEY"),
		EnginePublicURL:     os.Getenv("LELU_ENGINE_PUBLIC_URL"),
	}
}

// NewFromEnv constructs a Notifier from ConfigFromEnv.
func NewFromEnv() *Notifier {
	return New(ConfigFromEnv())
}

func envBool(key string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	return v == "true" || v == "1"
}

func (n *Notifier) Enabled() bool {
	return n != nil && n.webhookURL != ""
}

func (n *Notifier) Notify(ctx context.Context, event Event) error {
	if !n.Enabled() {
		return nil
	}
	if event.Timestamp == "" {
		event.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}

	var payload any = event
	switch {
	case n.slackMode:
		payload = formatSlack(event, n.enginePublicURL, n.slackInteractive)
	case n.teamsMode:
		payload = FormatTeams(event, n.enginePublicURL)
	case n.pagerDutyMode:
		payload = FormatPagerDuty(event, n.pagerDutyRoutingKey, n.enginePublicURL)
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("incident notifier: marshal event: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.webhookURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("incident notifier: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.client.Do(req)
	if err != nil {
		return fmt.Errorf("incident notifier: post webhook: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("incident notifier: webhook returned status %d", resp.StatusCode)
	}
	return nil
}
