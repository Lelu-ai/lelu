package server

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var sessionTaintPolicy = []byte(`
version: "1.0"
rules:
  - id: no-vault
    match: read_vault
    decision: deny
    reason: vault reads are denied
  - id: no-exfil
    match: http_delete
    decision: deny
    reason: never
  - id: allow-the-rest
    match: "*"
    decision: allow
    reason: allowed
roles: {}
agent_scopes: {}
session_rules:
  sensitive_read: ["read_secret", "read_vault", "*/.env", "*/.ssh/*"]
  egress: ["http_*", "send_*"]
`)

func newTaintHandler(t *testing.T) *Handler {
	t.Helper()
	h := newDecisionHandler(t, ConfidenceConfig{AllowUnverifiedConfidence: true})
	require.NoError(t, h.eval.LoadPolicyBytes(sessionTaintPolicy))
	return h
}

func callIn(t *testing.T, h *Handler, session, action string, resource map[string]string) agentDecisionResult {
	t.Helper()
	res, handled, _ := evaluate(t, h, agentAuthorizeRequest{
		Actor: "bot", Action: action, Confidence: f64(0.97), SessionID: session, Resource: resource,
	})
	require.False(t, handled)
	return res
}

func TestSessionTaint_EgressBeforeReadIsAllowed(t *testing.T) {
	h := newTaintHandler(t)
	res := callIn(t, h, "s1", "http_post", nil)
	assert.True(t, res.resp.Allowed, res.resp.Reason)
}

func TestSessionTaint_EgressAfterSensitiveActionGoesToReview(t *testing.T) {
	h := newTaintHandler(t)
	require.True(t, callIn(t, h, "s1", "read_secret", nil).resp.Allowed)
	res := callIn(t, h, "s1", "http_post", nil)
	assert.False(t, res.resp.Allowed)
	assert.True(t, res.resp.RequiresHumanReview)
	assert.Contains(t, res.resp.Reason, "read_secret")
	assert.Contains(t, res.resp.Reason, "sends data out")
}

func TestSessionTaint_SensitivePathInResourceTaintsAndIsNamed(t *testing.T) {
	h := newTaintHandler(t)
	callIn(t, h, "s1", "read_file", map[string]string{"path": "/app/.env"})
	res := callIn(t, h, "s1", "send_email", nil)
	assert.True(t, res.resp.RequiresHumanReview)
	assert.Contains(t, res.resp.Reason, "/app/.env")
}

func TestSessionTaint_IsPerSessionAndPerTenant(t *testing.T) {
	h := newTaintHandler(t)
	callIn(t, h, "s1", "read_secret", nil)
	assert.True(t, callIn(t, h, "s2", "http_post", nil).resp.Allowed, "another session")

	res, _, _ := evaluate(t, h, agentAuthorizeRequest{
		TenantID: "other", Actor: "bot", Action: "http_post", Confidence: f64(0.97), SessionID: "s1",
	})
	assert.True(t, res.resp.Allowed, "the same session id in another tenant")
}

func TestSessionTaint_NoSessionIDNoTaint(t *testing.T) {
	h := newTaintHandler(t)
	callIn(t, h, "", "read_secret", nil)
	assert.True(t, callIn(t, h, "", "http_post", nil).resp.Allowed)
}

func TestSessionTaint_DeniedReadDoesNotTaint(t *testing.T) {
	h := newTaintHandler(t)
	require.False(t, callIn(t, h, "s1", "read_vault", nil).resp.Allowed)
	assert.True(t, callIn(t, h, "s1", "http_post", nil).resp.Allowed)
}

func TestSessionTaint_NeverLoosensADeny(t *testing.T) {
	h := newTaintHandler(t)
	callIn(t, h, "s1", "read_secret", nil)
	res := callIn(t, h, "s1", "http_delete", nil)
	assert.False(t, res.resp.Allowed)
	assert.False(t, res.resp.RequiresHumanReview, "a deny stays a deny")
	assert.Contains(t, res.resp.Reason, "never")
}

func TestSessionTaint_NonEgressAfterReadIsAllowed(t *testing.T) {
	h := newTaintHandler(t)
	callIn(t, h, "s1", "read_secret", nil)
	assert.True(t, callIn(t, h, "s1", "list_files", nil).resp.Allowed)
}

func TestSessionTaint_OffWithoutSessionRules(t *testing.T) {
	h := newDecisionHandler(t, ConfidenceConfig{AllowUnverifiedConfidence: true})
	require.NoError(t, h.eval.LoadPolicyBytes([]byte(`
version: "1.0"
rules:
  - {id: all, match: "*", decision: allow, reason: ok}
roles: {}
agent_scopes: {}
`)))
	callIn(t, h, "s1", "read_secret", nil)
	assert.True(t, callIn(t, h, "s1", "http_post", nil).resp.Allowed)
}

func TestSessionTaintStore_TTLAndBound(t *testing.T) {
	s := newSessionTaintStore()
	s.max = 3
	now := time.Now()
	s.mark("old", sessionTaintSource{Action: "a", At: now.Add(-2 * time.Hour)}, time.Hour)
	_, ok := s.get("old", time.Hour, now)
	assert.False(t, ok, "expired")

	for i := 0; i < 5; i++ {
		s.mark(fmt.Sprintf("k%d", i), sessionTaintSource{At: now.Add(time.Duration(i) * time.Second)}, time.Hour)
	}
	assert.LessOrEqual(t, len(s.sessions), 3)
	_, ok = s.get("k4", time.Hour, now.Add(5*time.Second))
	assert.True(t, ok, "the newest survives eviction")

	s.mark("k4", sessionTaintSource{Action: "second", At: now.Add(6 * time.Second)}, time.Hour)
	got, _ := s.get("k4", time.Hour, now.Add(7*time.Second))
	assert.NotEqual(t, "second", got.Action, "the first read is kept")
}
