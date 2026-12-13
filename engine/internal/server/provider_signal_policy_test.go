package server_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// #253: a policy can require that confidence came from a provider signal.
// The engine passes provider_signal_present to the evaluator, so a rule on
// context.provider_signal_present sees the same value the response reports.

var providerSignalPolicy = []byte(`
version: "1.0"
rules:
  - id: reports-need-provider-signal
    match: "view_reports"
    when: "!context.provider_signal_present"
    decision: human_review
    reason: self-reported-confidence-needs-review
roles:
  reports_agent:
    allow: [view_reports]
agent_scopes:
  reports_bot:
    inherits: reports_agent
`)

func TestAgentAuthorize_PolicyCanRequireProviderSignal(t *testing.T) {
	srv := newConformanceServer(t, providerSignalPolicy)

	authorize := func(body map[string]any) map[string]any {
		t.Helper()
		resp := postJSON(t, srv, "/v1/agent/authorize", body)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var out map[string]any
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
		return out
	}

	selfReported := authorize(map[string]any{
		"actor": "reports_bot", "action": "view_reports", "confidence": 0.99,
	})
	assert.Equal(t, false, selfReported["provider_signal_present"])
	assert.Equal(t, false, selfReported["allowed"])
	assert.Equal(t, true, selfReported["requires_human_review"])
	assert.Contains(t, selfReported["reason"], "self-reported-confidence-needs-review")

	withSignal := authorize(map[string]any{
		"actor": "reports_bot", "action": "view_reports",
		"confidence_signal": map[string]any{
			"provider":       "openai",
			"token_logprobs": []float64{-0.01, -0.02, -0.01},
		},
	})
	assert.Equal(t, true, withSignal["provider_signal_present"])
	assert.Equal(t, true, withSignal["allowed"], "reason: %v", withSignal["reason"])
}
