package server

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Tests for #114 (a read_only downgrade must not report allowed:true for a
// write) and #115 (a compute redirect reports allowed:false plus a redirect).

func TestIsReadOnlyAction(t *testing.T) {
	tests := []struct {
		action string
		want   bool
	}{
		{"view_invoices", true},
		{"list_users", true},
		{"read_email", true},
		{"get_issue", true},
		{"search-orders", true},
		{"fetchRecords", false}, // camelCase is one token; no read keyword is found, so it is a write
		{"update_customer_record", false},
		{"send_email", false},
		{"get_and_delete_user", false},
		{"fetch_then_send", false},
		{"approve_refunds", false},
		{"rotate_keys", false}, // no keyword at all: fail closed
		{"", false},
	}
	for _, tt := range tests {
		t.Run(tt.action, func(t *testing.T) {
			assert.Equal(t, tt.want, isReadOnlyAction(tt.action))
		})
	}
}

var readOnlyDowngradePolicy = []byte(`
version: "1.0"
roles:
  notes_agent:
    allow: [view_invoices, update_invoice_note]
agent_scopes:
  notes_bot:
    inherits: notes_agent
    constraints:
      - require_human_approval_if_confidence_below: 0.90
      - downgrade_to_read_only_if_confidence_below: 0.70
      - hard_deny_if_confidence_below: 0.50
`)

func TestReadOnlyDowngrade_ReadStaysAllowedWriteIsDenied(t *testing.T) {
	h := newDecisionHandler(t, ConfidenceConfig{AllowUnverifiedConfidence: true})
	require.NoError(t, h.eval.LoadPolicyBytes(readOnlyDowngradePolicy))

	read, handled, _ := evaluate(t, h, agentAuthorizeRequest{
		Actor: "notes_bot", Action: "view_invoices", Confidence: f64(0.60),
	})
	require.False(t, handled)
	assert.Equal(t, "read_only", read.resp.DowngradedScope)
	assert.True(t, read.resp.Allowed, "a read under a read_only scope still runs")

	write, handled, _ := evaluate(t, h, agentAuthorizeRequest{
		Actor: "notes_bot", Action: "update_invoice_note", Confidence: f64(0.60),
	})
	require.False(t, handled)
	assert.Equal(t, "read_only", write.resp.DowngradedScope)
	assert.False(t, write.resp.Allowed, "a client that checks only allowed must not run a write")
	assert.False(t, write.resp.RequiresHumanReview)
	assert.Contains(t, write.resp.Reason, "not a read action")
}

var lowRiskComputePolicy = []byte(`
version: "1.0"
rules:
  - id: compute-redirect
    match: view_production_report
    decision: compute
    reason: policy-compute-redirect
    safe_tool: view_staging_report
    safe_args:
      env: staging
roles: {}
agent_scopes: {}
`)

func TestComputeRedirect_ReportsAllowedFalseWithRedirect(t *testing.T) {
	h := newDecisionHandler(t, ConfidenceConfig{AllowUnverifiedConfidence: true})
	require.NoError(t, h.eval.LoadPolicyBytes(lowRiskComputePolicy))

	res, handled, _ := evaluate(t, h, agentAuthorizeRequest{
		Actor: "report_bot", Action: "view_production_report", Confidence: f64(0.95),
	})
	require.False(t, handled)
	assert.False(t, res.resp.Allowed, "the original action must not run")
	require.NotNil(t, res.resp.Redirect)
	assert.Equal(t, "view_staging_report", res.resp.Redirect.Tool)
	assert.Equal(t, map[string]interface{}{"env": "staging"}, res.resp.Redirect.Args)

	// The older fields stay for one release so existing SDKs keep working.
	assert.True(t, res.resp.Compute)
	assert.Equal(t, "view_staging_report", res.resp.SafeTool)

	// And the JSON a client receives carries the redirect object.
	b, err := json.Marshal(res.resp)
	require.NoError(t, err)
	var wire map[string]interface{}
	require.NoError(t, json.Unmarshal(b, &wire))
	assert.Equal(t, false, wire["allowed"])
	assert.Equal(t, map[string]interface{}{"tool": "view_staging_report", "args": map[string]interface{}{"env": "staging"}}, wire["redirect"])
}

func TestComputeRedirect_LegacyFlagKeepsAllowedTrue(t *testing.T) {
	t.Setenv("LELU_LEGACY_COMPUTE", "true")
	h := newDecisionHandler(t, ConfidenceConfig{AllowUnverifiedConfidence: true})
	require.NoError(t, h.eval.LoadPolicyBytes(lowRiskComputePolicy))

	res, handled, _ := evaluate(t, h, agentAuthorizeRequest{
		Actor: "report_bot", Action: "view_production_report", Confidence: f64(0.95),
	})
	require.False(t, handled)
	assert.True(t, res.resp.Allowed)
	require.NotNil(t, res.resp.Redirect, "the redirect is sent in legacy mode too")
	assert.True(t, res.resp.Compute)
}

func TestNoRedirectOnPlainAllow(t *testing.T) {
	h := newDecisionHandler(t, ConfidenceConfig{AllowUnverifiedConfidence: true})
	res, handled, _ := evaluate(t, h, agentAuthorizeRequest{
		Actor: "invoice_bot", Action: "view_invoices", Confidence: f64(0.95),
	})
	require.False(t, handled)
	assert.True(t, res.resp.Allowed)
	assert.Nil(t, res.resp.Redirect)
}

func TestComputeRedirect_FillsInOriginal(t *testing.T) {
	h := newDecisionHandler(t, ConfidenceConfig{AllowUnverifiedConfidence: true})
	require.NoError(t, h.eval.LoadPolicyBytes([]byte(`
version: "1.0"
rules:
  - id: sandbox-writes
    match: view_*_prod
    decision: compute
    safe_tool: write_file
    safe_args:
      path: "/tmp/lelu-sandbox/{original}"
roles: {}
agent_scopes: {}
`)))
	// Two calls in a row: the first must not change the policy's own safe_args.
	for target, want := range map[string]string{
		"app.yaml":         "/tmp/lelu-sandbox/app.yaml",
		"../../etc/passwd": "/tmp/lelu-sandbox/etc_passwd",
	} {
		res, handled, _ := evaluate(t, h, agentAuthorizeRequest{
			Actor: "bot", Action: "view_config_prod", Confidence: f64(0.95), Resource: map[string]string{"id": target},
		})
		require.False(t, handled)
		require.NotNil(t, res.resp.Redirect)
		assert.Equal(t, want, res.resp.Redirect.Args["path"])
		assert.Equal(t, want, res.resp.SafeArgs["path"], "the older field agrees")
	}
}
