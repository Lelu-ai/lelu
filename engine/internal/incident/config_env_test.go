package incident_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/incident"
)

func clearIncidentEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"INCIDENT_WEBHOOK_URL", "INCIDENT_WEBHOOK_TIMEOUT_MS",
		"INCIDENT_WEBHOOK_SLACK_MODE", "INCIDENT_WEBHOOK_TEAMS_MODE", "INCIDENT_WEBHOOK_PAGERDUTY_MODE",
		"PAGERDUTY_ROUTING_KEY", "LELU_ENGINE_PUBLIC_URL",
	} {
		t.Setenv(k, "")
	}
}

func TestConfigFromEnv_ReadsEverySetting(t *testing.T) {
	clearIncidentEnv(t)
	t.Setenv("INCIDENT_WEBHOOK_URL", "https://hooks.example.com/x")
	t.Setenv("INCIDENT_WEBHOOK_TIMEOUT_MS", "3500")
	t.Setenv("INCIDENT_WEBHOOK_SLACK_MODE", "true")
	t.Setenv("INCIDENT_WEBHOOK_TEAMS_MODE", "1")
	t.Setenv("INCIDENT_WEBHOOK_PAGERDUTY_MODE", "TRUE")
	t.Setenv("PAGERDUTY_ROUTING_KEY", "rk")
	t.Setenv("LELU_ENGINE_PUBLIC_URL", "https://engine.example.com")

	cfg := incident.ConfigFromEnv()
	assert.Equal(t, "https://hooks.example.com/x", cfg.WebhookURL)
	assert.Equal(t, 3500*time.Millisecond, cfg.Timeout)
	assert.True(t, cfg.SlackMode)
	assert.True(t, cfg.TeamsMode)
	assert.True(t, cfg.PagerDutyMode)
	assert.Equal(t, "rk", cfg.PagerDutyRoutingKey)
	assert.Equal(t, "https://engine.example.com", cfg.EnginePublicURL)
}

func TestConfigFromEnv_Defaults(t *testing.T) {
	clearIncidentEnv(t)
	for _, v := range []string{"", "abc", "0", "-5"} {
		t.Setenv("INCIDENT_WEBHOOK_TIMEOUT_MS", v)
		cfg := incident.ConfigFromEnv()
		assert.Equal(t, 2*time.Second, cfg.Timeout, "timeout %q", v)
		assert.False(t, cfg.SlackMode || cfg.TeamsMode || cfg.PagerDutyMode)
	}
}

// The engine builds its notifier as incident.New(incident.ConfigFromEnv()).
// With INCIDENT_WEBHOOK_SLACK_MODE set, the webhook must receive the Slack
// format, with hidden characters marked, not the plain JSON event.
func TestNotifierFromEnv_SlackModeReachesWebhook(t *testing.T) {
	body := make(chan string, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body <- string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	clearIncidentEnv(t)
	t.Setenv("INCIDENT_WEBHOOK_URL", ts.URL)
	t.Setenv("INCIDENT_WEBHOOK_SLACK_MODE", "true")

	n := incident.New(incident.ConfigFromEnv())
	require.NoError(t, n.Notify(context.Background(), incident.Event{
		Type:                "authorization.review_required",
		Severity:            "medium",
		Action:              "send_email",
		TraceID:             "trace-1",
		Decision:            "human_review",
		RequiresHumanReview: true,
		Args:                map[string]any{"to": "pat@example.com​other@example.com"},
	}))

	select {
	case got := <-body:
		assert.Contains(t, got, `"blocks"`, "expected a Slack Block Kit payload")
		assert.Contains(t, got, "[U+200B]")
		assert.False(t, strings.Contains(got, "​"), "hidden character reached Slack unmarked")
	case <-time.After(2 * time.Second):
		t.Fatal("expected webhook call")
	}
}
