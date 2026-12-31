package incident

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	WebhookURL string
	// Timeout caps each attempt to post an event, not the whole send, which
	// may retry (see Budget).
	Timeout time.Duration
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
	// EnginePublicURL is the engine's public base URL, named in messages that
	// point at the full review item. e.g. "https://lelu.yourcompany.com"
	EnginePublicURL string
	// DashboardURL is the base URL of a self-hosted dashboard whose /reviews
	// page is on. Review messages then carry an "Open review" link to it.
	DashboardURL string
	// Events limits which event types are sent. Empty sends all of them.
	Events []string
}

// EventReviewResolved closes the PagerDuty incident a review opened. The other
// formats don't send it.
const EventReviewResolved = "review.resolved"

// KnownEventTypes are the values INCIDENT_WEBHOOK_EVENTS accepts.
var KnownEventTypes = []string{
	"authorization.denied",
	"authorization.review_required",
	"review.escalated",
	"security.anomaly_spike",
	"security.injection_attempt",
	"mcp.tool.drift_detected",
	"mcp.tool.poisoning_detected",
	"mcp.server.typosquat",
	"shadow.agent.detected",
	"shadow.detector.error",
}

// Links are the base URLs review messages point at.
type Links struct {
	EngineURL    string
	DashboardURL string
}

// reviewPage is the dashboard page where a person can decide the review, or
// "" when there is none. The engine's own approve and deny routes are never
// linked: they are POST-only and need a credential, so a browser following
// such a link only got a 401.
func (l Links) reviewPage(e Event) string {
	if l.DashboardURL == "" || !e.RequiresHumanReview {
		return ""
	}
	return strings.TrimRight(l.DashboardURL, "/") + "/reviews"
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
	links               Links
	slackInteractive    bool
	events              []string
	retryDelay          time.Duration
	// teamsBot, when set, sends Teams cards through the engine's Teams bot
	// instead of a webhook (#387). See SetTeamsBot.
	teamsBot TeamsBot
}

// TeamsBot posts a message activity (an Adaptive Card from TeamsMessage) to
// the review channel through the Teams bot.
type TeamsBot interface {
	SendTeamsMessage(ctx context.Context, activity map[string]any) error
}

// SetTeamsBot sends events to Teams through bot, as cards with Approve and
// Deny buttons, from now on. With INCIDENT_WEBHOOK_TEAMS_MODE on, the bot
// replaces the webhook, which would post the same card a second time without
// buttons; a webhook in another format keeps getting events. Call it before
// the first Notify.
func (n *Notifier) SetTeamsBot(bot TeamsBot) {
	if n != nil {
		n.teamsBot = bot
	}
}

// Links are the base URLs this notifier's messages point at.
func (n *Notifier) Links() Links {
	if n == nil {
		return Links{}
	}
	return n.links
}

// maxAttempts bounds how often one event is posted. Retries also stop when
// the caller's context ends.
const maxAttempts = 3

// teamsBotTimeout caps one send through the Teams bot, which has no setting of
// its own, so a slow bot doesn't use up the webhook's time.
const teamsBotTimeout = 3 * time.Second

// backoff is the wait after the given failed attempt, counted from 1.
func (n *Notifier) backoff(attempt int) time.Duration {
	return n.retryDelay << (attempt - 1)
}

// Budget is the longest one Notify can need: every attempt running into its
// timeout, the waits between them and, with a Teams bot, its send. A caller's
// deadline should allow this much, or INCIDENT_WEBHOOK_TIMEOUT_MS is cut short.
func (n *Notifier) Budget() time.Duration {
	if n == nil {
		return 0
	}
	total := maxAttempts * n.client.Timeout
	for attempt := 1; attempt < maxAttempts; attempt++ {
		total += n.backoff(attempt)
	}
	if n.teamsBot != nil {
		total += teamsBotTimeout
	}
	return total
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
		links: Links{
			EngineURL:    baseURL(cfg.EnginePublicURL),
			DashboardURL: baseURL(cfg.DashboardURL),
		},
		events:     cfg.Events,
		retryDelay: 250 * time.Millisecond,
	}
}

func baseURL(s string) string {
	return strings.TrimRight(strings.TrimSpace(s), "/")
}

// ConfigFromEnv reads the notifier configuration from environment variables:
//   - INCIDENT_WEBHOOK_URL
//   - INCIDENT_WEBHOOK_TIMEOUT_MS   (per attempt, of up to 3; default 2000; non-positive or invalid uses the default)
//   - INCIDENT_WEBHOOK_SLACK_MODE   ("true" / "1" to enable)
//   - LELU_SLACK_SIGNING_SECRET     (set: Slack buttons post back to the engine)
//   - INCIDENT_WEBHOOK_TEAMS_MODE   ("true" / "1" to enable)
//   - INCIDENT_WEBHOOK_PAGERDUTY_MODE   ("true" / "1" to enable)
//   - PAGERDUTY_ROUTING_KEY         (required for PagerDuty mode)
//   - LELU_ENGINE_PUBLIC_URL        (named where a message points at the full item)
//   - LELU_DASHBOARD_URL            (adds an "Open review" link to <url>/reviews)
//   - INCIDENT_WEBHOOK_EVENTS       (comma-separated event types; default all)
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
		DashboardURL:        os.Getenv("LELU_DASHBOARD_URL"),
		Events:              splitList(os.Getenv("INCIDENT_WEBHOOK_EVENTS")),
	}
}

func splitList(s string) []string {
	var out []string
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// EnvWarnings describes INCIDENT_WEBHOOK_* settings that would otherwise be
// ignored without a word, for the engine to log at startup. It never includes
// the webhook URL or the routing key, which are secrets.
func EnvWarnings() []string {
	var warnings, on []string
	for _, key := range []string{"INCIDENT_WEBHOOK_SLACK_MODE", "INCIDENT_WEBHOOK_TEAMS_MODE", "INCIDENT_WEBHOOK_PAGERDUTY_MODE"} {
		switch v := strings.ToLower(strings.TrimSpace(os.Getenv(key))); v {
		case "", "false", "0":
		case "true", "1":
			on = append(on, key)
		default:
			warnings = append(warnings, fmt.Sprintf("%s=%q is not recognised, so that format is off; use true or false", key, v))
		}
	}
	cfg := ConfigFromEnv()
	if len(on) > 1 {
		warnings = append(warnings, fmt.Sprintf("%s are all on, but one webhook gets one format; only %s applies", strings.Join(on, ", "), on[0]))
	}
	if len(on) > 0 && strings.TrimSpace(cfg.WebhookURL) == "" {
		warnings = append(warnings, on[0]+" is on but INCIDENT_WEBHOOK_URL is not set, so nothing is sent")
	}
	if cfg.PagerDutyMode && !cfg.SlackMode && !cfg.TeamsMode && strings.TrimSpace(cfg.PagerDutyRoutingKey) == "" {
		warnings = append(warnings, "INCIDENT_WEBHOOK_PAGERDUTY_MODE is on but PAGERDUTY_ROUTING_KEY is not set; PagerDuty will reject every event")
	}
	for _, e := range cfg.Events {
		if !slices.Contains(KnownEventTypes, e) {
			warnings = append(warnings, fmt.Sprintf("INCIDENT_WEBHOOK_EVENTS names %q, which is not an event type; the types are %s", e, strings.Join(KnownEventTypes, ", ")))
		}
	}
	return warnings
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
	return n != nil && (n.webhookURL != "" || n.teamsBot != nil)
}

// webhookOn reports whether events go to the webhook: one is set, and it
// isn't a Teams webhook the bot replaces.
func (n *Notifier) webhookOn() bool {
	return n.webhookURL != "" && !(n.teamsBot != nil && n.teamsMode && !n.slackMode)
}

func (n *Notifier) Notify(ctx context.Context, event Event) error {
	if !n.Enabled() {
		return nil
	}
	if event.Timestamp == "" {
		event.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	var botErr error
	if n.teamsBot != nil && event.Type != EventReviewResolved && n.wantsType(event.Type) {
		botCtx, cancel := context.WithTimeout(ctx, teamsBotTimeout)
		if err := n.teamsBot.SendTeamsMessage(botCtx, TeamsMessage(TeamsCard(event, n.links, true))); err != nil {
			botErr = fmt.Errorf("incident notifier: teams bot: %w", err)
		}
		cancel()
	}
	if !n.webhookOn() || !n.wants(event.Type) {
		return botErr
	}
	return errors.Join(botErr, n.notifyWebhook(ctx, event))
}

// notifyWebhook posts event to the webhook in its configured format.
func (n *Notifier) notifyWebhook(ctx context.Context, event Event) error {
	var payload any = event
	switch {
	case n.slackMode:
		payload = formatSlack(event, n.links, n.slackInteractive)
	case n.teamsMode:
		payload = FormatTeams(event, n.links)
	case n.pagerDutyMode:
		payload = FormatPagerDuty(event, n.pagerDutyRoutingKey, n.links)
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("incident notifier: marshal event: %w", err)
	}
	for attempt := 1; ; attempt++ {
		retry, err := n.post(ctx, body)
		if err == nil {
			return nil
		}
		if !retry || attempt == maxAttempts {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(n.backoff(attempt)):
		}
	}
}

// wants reports whether events of this type are sent. Only PagerDuty has an
// incident to resolve. A resolve ignores the event filter: several event types
// can open a review's incident, and PagerDuty drops a resolve for one that was
// never opened.
func (n *Notifier) wants(eventType string) bool {
	if eventType == EventReviewResolved {
		return n.pagerDutyMode && !n.slackMode && !n.teamsMode
	}
	return n.wantsType(eventType)
}

// wantsType applies INCIDENT_WEBHOOK_EVENTS.
func (n *Notifier) wantsType(eventType string) bool {
	return len(n.events) == 0 || slices.Contains(n.events, eventType)
}

// post sends body once. retry is true for a failure that may pass: no
// answer, 429 or a 5xx. A receiver that took the event but answered too late
// gets it twice; PagerDuty folds the two together by dedup_key.
func (n *Notifier) post(ctx context.Context, body []byte) (retry bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.webhookURL, bytes.NewReader(body))
	if err != nil {
		return false, fmt.Errorf("incident notifier: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.client.Do(req)
	if err != nil {
		return true, fmt.Errorf("incident notifier: post webhook: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		retry = resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		return retry, fmt.Errorf("incident notifier: webhook returned status %d", resp.StatusCode)
	}
	return false, nil
}
