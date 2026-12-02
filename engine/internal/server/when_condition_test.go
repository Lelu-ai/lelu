package server_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// #143: a `when:` condition sees the request's JSON args end to end, through
// POST /v1/agent/authorize.

var whenConditionPolicy = []byte(`
version: "1.0"
rules:
  - id: large-external-refund
    match: "refund*"
    when: args.amount > 500 && !args.recipient.endsWith("@corp.com")
    decision: human_review
    reason: large-external-refund-needs-approval
  - id: no-prod-database
    match: "*"
    when: has(args.database) && args.database == "prod"
    decision: deny
    reason: no-prod-database
roles:
  reports_agent:
    allow: [view_reports, refund_payment]
agent_scopes:
  reports_bot:
    inherits: reports_agent
`)

func authorizeWithArgs(t *testing.T, action string, args map[string]any) map[string]any {
	t.Helper()
	srv := newTestHTTPServerWithConfig(t, whenConditionPolicy, "", nil)
	defer srv.Close()
	resp := postJSON(t, srv, "/v1/agent/authorize", map[string]any{
		"actor":  "reports_bot",
		"action": action,
		"args":   args,
		"confidence_signal": map[string]any{
			"provider":       "openai",
			"token_logprobs": []float64{-0.01, -0.02, -0.01},
		},
	})
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var body map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	return body
}

func TestAgentAuthorize_WhenConditionOnArgs(t *testing.T) {
	ok := authorizeWithArgs(t, "view_reports", map[string]any{"database": "staging"})
	assert.Equal(t, true, ok["allowed"], "reason: %v", ok["reason"])

	denied := authorizeWithArgs(t, "view_reports", map[string]any{"database": "prod"})
	assert.Equal(t, false, denied["allowed"])
	assert.Equal(t, false, denied["requires_human_review"])
	assert.Contains(t, denied["reason"], "no-prod-database")

	noArgs := authorizeWithArgs(t, "view_reports", nil)
	assert.Equal(t, true, noArgs["allowed"], "has() keeps a call without the argument out of the rule")
}

func TestAgentAuthorize_WhenConditionRefundExample(t *testing.T) {
	// The issue's example. Refunds are high-criticality, so the risk floor
	// reviews them anyway; the point is that the rule's reason is the one
	// the large external refund gets.
	big := authorizeWithArgs(t, "refund_payment", map[string]any{"amount": 900, "recipient": "x@gmail.com"})
	assert.Equal(t, false, big["allowed"])
	assert.Equal(t, true, big["requires_human_review"])
	assert.Contains(t, big["reason"], "large-external-refund-needs-approval")

	internal := authorizeWithArgs(t, "refund_payment", map[string]any{"amount": 900, "recipient": "ops@corp.com"})
	assert.NotContains(t, internal["reason"], "large-external-refund-needs-approval")
}
