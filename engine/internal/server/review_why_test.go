package server_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/server"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
)

// #237: a review item says why it was flagged — every check that fired and
// the signals the decision used.

var reviewWhyPolicy = []byte(`
version: "1.0"
rules:
  - id: mail-needs-a-person
    match: "send_report"
    decision: human_review
    reason: reports go out only after a person checks them
roles:
  reports_agent:
    allow: [send_report, view_reports]
agent_scopes:
  reports_bot:
    inherits: reports_agent
`)

func newReviewWhyServer(t *testing.T) (*httptest.Server, *queue.Queue) {
	t.Helper()
	clearRiskEnv(t)
	eval := evaluator.New()
	require.NoError(t, eval.LoadPolicyBytes(reviewWhyPolicy))
	q := queue.NewInMemory()
	h, err := server.New(
		eval,
		tokens.New(tokens.Config{SigningKey: "test-key"}),
		confidence.New(),
		audit.New(audit.Config{Sink: &bytes.Buffer{}}),
		q,
		"",
		server.ConfidenceConfig{MissingSignalMode: server.MissingConfidenceReview},
		server.EnforcementModeEnforce,
		nil, nil, nil, nil, nil,
	)
	require.NoError(t, err)
	srv := httptest.NewServer(server.NewHTTPServer(":0", h).Handler)
	t.Cleanup(srv.Close)
	return srv, q
}

type reviewWhy struct {
	Checks []struct {
		Check, Outcome, Reason string
	} `json:"checks"`
	Confidence            float64 `json:"confidence"`
	ProviderSignalPresent bool    `json:"provider_signal_present"`
	ConfidenceMissing     bool    `json:"confidence_missing"`
	ConfidenceSource      string  `json:"confidence_source"`
}

func authorizeAndFetchWhy(t *testing.T, srv *httptest.Server, body map[string]any) reviewWhy {
	t.Helper()
	resp := postJSON(t, srv, "/v1/agent/authorize", body)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var dec map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&dec))
	require.Equal(t, true, dec["requires_human_review"], "reason: %v", dec["reason"])
	id, _ := dec["review_id"].(string)
	require.NotEmpty(t, id)

	got, err := http.Get(srv.URL + "/v1/queue/" + id)
	require.NoError(t, err)
	defer got.Body.Close()
	require.Equal(t, http.StatusOK, got.StatusCode)
	var item struct {
		Why *reviewWhy `json:"why"`
	}
	require.NoError(t, json.NewDecoder(got.Body).Decode(&item))
	require.NotNil(t, item.Why, "review item has no why")
	return *item.Why
}

func checkNames(w reviewWhy) []string {
	var out []string
	for _, c := range w.Checks {
		out = append(out, c.Check)
	}
	return out
}

func TestReviewWhy_PolicyRuleWithProviderSignal(t *testing.T) {
	srv, _ := newReviewWhyServer(t)
	why := authorizeAndFetchWhy(t, srv, map[string]any{
		"actor": "reports_bot", "action": "send_report",
		"confidence_signal": map[string]any{"provider": "openai", "token_logprobs": []float64{-0.01, -0.01}},
	})
	assert.Contains(t, checkNames(why), "policy")
	for _, c := range why.Checks {
		if c.Check == "policy" {
			assert.Equal(t, "review", c.Outcome)
			assert.Contains(t, c.Reason, "only after a person checks them")
		}
	}
	assert.True(t, why.ProviderSignalPresent)
	assert.False(t, why.ConfidenceMissing)
	assert.Greater(t, why.Confidence, 0.9)
}

func TestReviewWhy_MissingSignal(t *testing.T) {
	srv, _ := newReviewWhyServer(t)
	why := authorizeAndFetchWhy(t, srv, map[string]any{"actor": "reports_bot", "action": "view_reports"})
	assert.Equal(t, []string{"missing_signal"}, checkNames(why))
	assert.Equal(t, "review", why.Checks[0].Outcome)
	assert.True(t, why.ConfidenceMissing)
	assert.False(t, why.ProviderSignalPresent)

	// A policy review on the missing-signal path names both causes.
	why = authorizeAndFetchWhy(t, srv, map[string]any{"actor": "reports_bot", "action": "send_report"})
	assert.ElementsMatch(t, []string{"missing_signal", "policy"}, checkNames(why))
}

// #378: a consistency signal the confidence gate held is named in the why.
func TestReviewWhy_ConsistencySignal(t *testing.T) {
	srv, _ := newReviewWhyServer(t)
	why := authorizeAndFetchWhy(t, srv, map[string]any{
		"actor": "reports_bot", "action": "view_reports",
		"confidence_signal": map[string]any{"provider": "anthropic", "consistency": map[string]any{"samples": 5, "agreeing": 4}},
	})
	assert.Equal(t, []string{"confidence"}, checkNames(why))
	assert.Contains(t, why.Checks[0].Reason, "lower-assurance consistency signal")
	assert.Equal(t, "consistency", why.ConfidenceSource)
	assert.False(t, why.ProviderSignalPresent)
	assert.InDelta(t, 0.8, why.Confidence, 1e-9)

	// A different action: an identical pending request reuses its review.
	why = authorizeAndFetchWhy(t, srv, map[string]any{"actor": "reports_bot", "action": "send_report"})
	assert.Equal(t, "none", why.ConfidenceSource)
}
