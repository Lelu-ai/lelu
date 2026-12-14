package server_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/queue"
)

// #382: a rule's review_sla sets the review item's due_at.

var reviewSLAPolicy = []byte(`
version: "1.0"
rules:
  - id: payments
    match: "send_report"
    decision: human_review
    review_sla: 30m
    reason: reports need a person within half an hour
roles:
  reports_agent:
    allow: [send_report]
agent_scopes:
  reports_bot:
    inherits: reports_agent
`)

func TestReviewSLA_SetsDueAtOnItem(t *testing.T) {
	t.Setenv("LELU_REVIEW_ESCALATE_AFTER", "")
	q := queue.NewInMemory()
	srv := newTestHTTPServerWithConfig(t, reviewSLAPolicy, "", q)
	defer srv.Close()

	before := time.Now()
	resp := postJSON(t, srv, "/v1/agent/authorize", map[string]any{
		"actor": "reports_bot", "action": "send_report",
		"confidence_signal": map[string]any{"provider": "openai", "token_logprobs": []float64{-0.01, -0.01}},
	})
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var dec map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&dec))
	id, _ := dec["review_id"].(string)
	require.NotEmpty(t, id, "reason: %v", dec["reason"])

	got, err := http.Get(srv.URL + "/v1/queue/" + id)
	require.NoError(t, err)
	defer got.Body.Close()
	var item struct {
		DueAt       *time.Time `json:"due_at"`
		SLABreached bool       `json:"sla_breached"`
	}
	require.NoError(t, json.NewDecoder(got.Body).Decode(&item))
	require.NotNil(t, item.DueAt)
	assert.WithinDuration(t, before.Add(30*time.Minute), *item.DueAt, 5*time.Second)
	assert.False(t, item.SLABreached)
}
