package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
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

var allowAllPolicy = []byte(`
version: "1.0"
rules:
  - {id: all, match: "*", decision: allow, reason: ok}
roles: {}
agent_scopes: {}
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

// callAs runs a decision with p as the authenticated principal.
func callAs(t *testing.T, h *Handler, p Principal, req agentAuthorizeRequest) agentDecisionResult {
	t.Helper()
	if req.Confidence == nil {
		req.Confidence = f64(0.97)
	}
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v1/agent/authorize", nil)
	r = r.WithContext(withPrincipal(r.Context(), p))
	res, handled := h.evaluateAgentDecision(r.Context(), rec, r, req, nil, time.Now(), "test-input-hash")
	require.False(t, handled, rec.Body.String())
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
	assert.Contains(t, res.resp.Reason, "this session")
}

func TestSessionTaint_SensitivePathInResourceTaintsAndIsNamed(t *testing.T) {
	h := newTaintHandler(t)
	callIn(t, h, "s1", "read_file", map[string]string{"path": "/app/.env"})
	res := callIn(t, h, "s1", "send_email", nil)
	assert.True(t, res.resp.RequiresHumanReview)
	assert.Contains(t, res.resp.Reason, "/app/.env")
}

func TestSessionTaint_IsPerTenantAndPerActor(t *testing.T) {
	h := newTaintHandler(t)
	callIn(t, h, "s1", "read_secret", nil)

	res, _, _ := evaluate(t, h, agentAuthorizeRequest{
		TenantID: "other", Actor: "bot", Action: "http_post", Confidence: f64(0.97), SessionID: "s1",
	})
	assert.True(t, res.resp.Allowed, "the same session id in another tenant")

	res, _, _ = evaluate(t, h, agentAuthorizeRequest{
		Actor: "other_bot", Action: "http_post", Confidence: f64(0.97), SessionID: "s2",
	})
	assert.True(t, res.resp.Allowed, "another actor in another session")
}

// G-15: a caller that sends no session_id is tracked in a default session
// derived from tenant, credential and actor.
func TestSessionTaint_OmittedSessionIDUsesDefaultSession(t *testing.T) {
	h := newTaintHandler(t)
	callIn(t, h, "", "read_secret", nil)
	res := callIn(t, h, "", "http_post", nil)
	assert.False(t, res.resp.Allowed)
	assert.True(t, res.resp.RequiresHumanReview)
	assert.Contains(t, res.resp.Reason, "read_secret")
	assert.Contains(t, res.resp.Reason, "default session")

	// Mixing: a read with no session_id, then egress with a fresh one.
	h = newTaintHandler(t)
	callIn(t, h, "", "read_secret", nil)
	assert.True(t, callIn(t, h, "fresh", "http_post", nil).resp.RequiresHumanReview)
}

// A fresh session_id after the read does not escape review: the principal
// (tenant, credential, actor) is tainted too.
func TestSessionTaint_RotatedSessionIDStillReviewed(t *testing.T) {
	h := newTaintHandler(t)
	require.True(t, callIn(t, h, "s1", "read_secret", nil).resp.Allowed)
	res := callIn(t, h, "s2", "http_post", nil)
	assert.False(t, res.resp.Allowed)
	assert.True(t, res.resp.RequiresHumanReview)
	assert.Contains(t, res.resp.Reason, "another session of the same agent")
	assert.Contains(t, res.resp.Reason, `"bot"`)
	assert.Contains(t, res.resp.Reason, "read_secret")
}

func TestSessionTaint_PrincipalIsPerCredential(t *testing.T) {
	h := newTaintHandler(t)
	keyA := Principal{IsStaticAdminKey: true, CredentialID: credentialID("static", "key-a")}
	keyB := Principal{IsStaticAdminKey: true, CredentialID: credentialID("static", "key-b")}
	callAs(t, h, keyA, agentAuthorizeRequest{Actor: "bot", Action: "read_secret"})
	assert.True(t, callAs(t, h, keyA, agentAuthorizeRequest{Actor: "bot", Action: "http_post"}).resp.RequiresHumanReview)
	assert.True(t, callAs(t, h, keyB, agentAuthorizeRequest{Actor: "bot", Action: "http_post"}).resp.Allowed)
}

func TestSessionTaint_DeniedReadDoesNotTaint(t *testing.T) {
	h := newTaintHandler(t)
	require.False(t, callIn(t, h, "s1", "read_vault", nil).resp.Allowed)
	assert.True(t, callIn(t, h, "s1", "http_post", nil).resp.Allowed)
	assert.True(t, callIn(t, h, "s2", "http_post", nil).resp.Allowed)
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

func TestSessionTaint_NoReadTaintWithoutSessionRules(t *testing.T) {
	h := newDecisionHandler(t, ConfidenceConfig{AllowUnverifiedConfidence: true})
	require.NoError(t, h.eval.LoadPolicyBytes(allowAllPolicy))
	callIn(t, h, "s1", "read_secret", nil)
	assert.True(t, callIn(t, h, "s1", "http_post", nil).resp.Allowed)
}

// ─── Cross-tenant isolation over HTTP, one shared engine key ────────────────

const taintTestKey = "shared-engine-key"

// taintServer is the handler behind the real auth middleware, with one static
// API key, as on the hosted cloud.
func taintServer(t *testing.T, policy []byte) (*Handler, http.Handler) {
	t.Helper()
	h := newDecisionHandler(t, ConfidenceConfig{AllowUnverifiedConfidence: true})
	require.NoError(t, h.eval.LoadPolicyBytes(policy))
	h.apiKey = taintTestKey
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	return h, h.authMiddleware(mux)
}

func postJSON(t *testing.T, srv http.Handler, path, key string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	switch b := body.(type) {
	case string:
		buf.WriteString(b)
	default:
		require.NoError(t, json.NewEncoder(&buf).Encode(b))
	}
	r := httptest.NewRequest(http.MethodPost, path, &buf)
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, r)
	return rec
}

func taintAuthorizeHTTP(t *testing.T, srv http.Handler, body map[string]any) agentAuthorizeResponse {
	t.Helper()
	body["confidence"] = 0.97
	rec := postJSON(t, srv, "/v1/agent/authorize", taintTestKey, body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	return decodeResp(t, rec)
}

func TestSessionTaint_CrossTenantIsolationOnSharedKey(t *testing.T) {
	_, srv := taintServer(t, sessionTaintPolicy)

	// Tenant A reads a secret with no session_id.
	require.True(t, taintAuthorizeHTTP(t, srv, map[string]any{"tenant_id": "A", "actor": "cloud_customer", "action": "read_secret"}).Allowed)

	// Tenant B on the same key and actor, no session_id: not tainted.
	b := taintAuthorizeHTTP(t, srv, map[string]any{"tenant_id": "B", "actor": "cloud_customer", "action": "http_post"})
	assert.True(t, b.Allowed, b.Reason)
	// Nor with the session id tenant A might use.
	b = taintAuthorizeHTTP(t, srv, map[string]any{"tenant_id": "B", "actor": "cloud_customer", "action": "http_post", "session_id": "s1"})
	assert.True(t, b.Allowed, b.Reason)

	// Tenant A is tainted, with or without a session_id.
	a := taintAuthorizeHTTP(t, srv, map[string]any{"tenant_id": "A", "actor": "cloud_customer", "action": "http_post"})
	assert.True(t, a.RequiresHumanReview, a.Reason)
	a = taintAuthorizeHTTP(t, srv, map[string]any{"tenant_id": "A", "actor": "cloud_customer", "action": "http_post", "session_id": "new"})
	assert.True(t, a.RequiresHumanReview, a.Reason)

	// An external taint for tenant A does not reach tenant B either.
	rec := postJSON(t, srv, "/v1/sessions/s9/taint", taintTestKey, map[string]any{"reason": "flagged", "source": "mcp-proxy", "tenant_id": "A"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	b = taintAuthorizeHTTP(t, srv, map[string]any{"tenant_id": "B", "actor": "cloud_customer", "action": "send_email", "session_id": "s9"})
	assert.True(t, b.Allowed, b.Reason)
}

// ─── POST /v1/sessions/{session_id}/taint ───────────────────────────────────

func TestSessionTaintEndpoint_TaintsWithoutSessionRules(t *testing.T) {
	_, srv := taintServer(t, allowAllPolicy)

	before := time.Now()
	rec := postJSON(t, srv, "/v1/sessions/run-42/taint", taintTestKey, map[string]any{
		"reason": "tool output contained an injection", "source": "mcp-proxy",
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, "run-42", out["session_id"])
	assert.Equal(t, true, out["tainted"])
	exp, err := time.Parse(time.RFC3339, out["expires_at"].(string))
	require.NoError(t, err)
	assert.WithinDuration(t, before.Add(defaultSessionTaintTTL), exp, 5*time.Second)

	// Egress in that session goes to review; the reason names the signal.
	res := taintAuthorizeHTTP(t, srv, map[string]any{"actor": "proxy", "action": "http_post", "session_id": "run-42"})
	assert.False(t, res.Allowed)
	assert.True(t, res.RequiresHumanReview)
	assert.Contains(t, res.Reason, "mcp-proxy")
	assert.Contains(t, res.Reason, "tool output contained an injection")
	assert.Contains(t, res.Reason, "this session")

	// Default egress patterns: these are egress...
	for _, a := range []string{"send_email", "fetch_url", "curl", "upload_file", "call_webhook", "create_post"} {
		res = taintAuthorizeHTTP(t, srv, map[string]any{"actor": "proxy", "action": a, "session_id": "run-42"})
		assert.True(t, res.RequiresHumanReview, "%s: %s", a, res.Reason)
	}
	// ...and these are not.
	for _, a := range []string{"read_file", "postgres_query", "list_files"} {
		res = taintAuthorizeHTTP(t, srv, map[string]any{"actor": "proxy", "action": a, "session_id": "run-42"})
		assert.True(t, res.Allowed, "%s: %s", a, res.Reason)
	}

	// The call named no actor, so the taint covers this credential and
	// tenant: another session and actor goes to review too.
	res = taintAuthorizeHTTP(t, srv, map[string]any{"actor": "someone_else", "action": "http_post", "session_id": "other"})
	assert.True(t, res.RequiresHumanReview, res.Reason)
	assert.Contains(t, res.Reason, "this credential")
}

func TestSessionTaintEndpoint_ActorNarrowsThePrincipal(t *testing.T) {
	_, srv := taintServer(t, allowAllPolicy)
	rec := postJSON(t, srv, "/v1/sessions/s1/taint", taintTestKey, map[string]any{
		"reason": "flagged", "source": "mcp-proxy", "actor": "proxy",
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	res := taintAuthorizeHTTP(t, srv, map[string]any{"actor": "proxy", "action": "http_post", "session_id": "rotated"})
	assert.True(t, res.RequiresHumanReview, "same actor, rotated session: %s", res.Reason)
	assert.Contains(t, res.Reason, "another session of the same agent")

	res = taintAuthorizeHTTP(t, srv, map[string]any{"actor": "other", "action": "http_post", "session_id": "other"})
	assert.True(t, res.Allowed, "another actor and session: %s", res.Reason)
}

func TestSessionTaintEndpoint_UsesSessionRulesTTLAndEgress(t *testing.T) {
	_, srv := taintServer(t, []byte(`
version: "1.0"
rules:
  - {id: all, match: "*", decision: allow, reason: ok}
roles: {}
agent_scopes: {}
session_rules:
  sensitive_read: ["read_secret"]
  egress: ["git_push"]
  ttl_seconds: 60
`))
	before := time.Now()
	rec := postJSON(t, srv, "/v1/sessions/s1/taint", taintTestKey, map[string]any{"reason": "r", "source": "s"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out sessionTaintResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	exp, err := time.Parse(time.RFC3339, out.ExpiresAt)
	require.NoError(t, err)
	assert.WithinDuration(t, before.Add(time.Minute), exp, 5*time.Second)

	assert.True(t, taintAuthorizeHTTP(t, srv, map[string]any{"actor": "a", "action": "git_push", "session_id": "s1"}).RequiresHumanReview)
	assert.True(t, taintAuthorizeHTTP(t, srv, map[string]any{"actor": "a", "action": "send_email", "session_id": "s1"}).Allowed,
		"the policy's egress list replaces the defaults")
}

func TestSessionTaintEndpoint_RequiresAuth(t *testing.T) {
	_, srv := taintServer(t, allowAllPolicy)
	body := map[string]any{"reason": "r", "source": "s"}
	assert.Equal(t, http.StatusUnauthorized, postJSON(t, srv, "/v1/sessions/s1/taint", "", body).Code)
	assert.Equal(t, http.StatusUnauthorized, postJSON(t, srv, "/v1/sessions/s1/taint", "wrong-key", body).Code)

	r := httptest.NewRequest(http.MethodGet, "/v1/sessions/s1/taint", nil)
	r.Header.Set("Authorization", "Bearer "+taintTestKey)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, r)
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

func TestSessionTaintEndpoint_Validation(t *testing.T) {
	h, srv := taintServer(t, allowAllPolicy)

	for name, tc := range map[string]struct {
		path string
		body any
	}{
		"bad json":          {"/v1/sessions/s1/taint", "{not json"},
		"missing reason":    {"/v1/sessions/s1/taint", map[string]any{"source": "s"}},
		"blank reason":      {"/v1/sessions/s1/taint", map[string]any{"reason": "   ", "source": "s"}},
		"reason not string": {"/v1/sessions/s1/taint", `{"reason": 5}`},
		"blank session id":  {"/v1/sessions/%20/taint", map[string]any{"reason": "r"}},
		"long session id":   {"/v1/sessions/" + strings.Repeat("x", maxTaintSessionIDBytes+1) + "/taint", map[string]any{"reason": "r"}},
	} {
		rec := postJSON(t, srv, tc.path, taintTestKey, tc.body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, "%s: %s", name, rec.Body.String())
	}
	assert.Equal(t, 0, h.sessionTaint.size(), "a rejected call taints nothing")

	// Overlong reason and source are cut, not rejected, and source defaults.
	rec := postJSON(t, srv, "/v1/sessions/s1/taint", taintTestKey, map[string]any{
		"reason": strings.Repeat("é", maxTaintReasonBytes), "source": strings.Repeat("s", 200),
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	sc := newTaintScope(context.Background(), "", "s1", "", false)
	src, ok := h.sessionTaint.get(sc.session, time.Hour, time.Now())
	require.True(t, ok)
	assert.LessOrEqual(t, len(src.Reason), maxTaintReasonBytes)
	assert.True(t, strings.HasPrefix(src.Reason, "éé"))
	assert.NotContains(t, src.Reason, "�")
	assert.Len(t, src.Source, maxTaintSourceBytes)

	rec = postJSON(t, srv, "/v1/sessions/s2/taint", taintTestKey, map[string]any{"reason": "r"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	sc = newTaintScope(context.Background(), "", "s2", "", false)
	src, ok = h.sessionTaint.get(sc.session, time.Hour, time.Now())
	require.True(t, ok)
	assert.Equal(t, "external", src.Source)
}

// An account-bound key's tenant wins over the body's tenant_id, as on
// /v1/agent/authorize.
func TestSessionTaintEndpoint_PlatformKeyTenantOverridesBody(t *testing.T) {
	h := newDecisionHandler(t, ConfidenceConfig{AllowUnverifiedConfidence: true})
	require.NoError(t, h.eval.LoadPolicyBytes(allowAllPolicy))
	acct := Principal{UserID: "acct-1", CredentialID: credentialID("key", "lelu_sk_one")}

	r := httptest.NewRequest(http.MethodPost, "/v1/sessions/s1/taint",
		strings.NewReader(`{"reason":"flagged","source":"mcp-proxy","tenant_id":"victim"}`))
	r.SetPathValue("session_id", "s1")
	r = r.WithContext(withPrincipal(r.Context(), acct))
	rec := httptest.NewRecorder()
	h.handleSessionTaint(rec, r)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// The account's own session is tainted...
	assert.True(t, callAs(t, h, acct, agentAuthorizeRequest{TenantID: "anything", Actor: "a", Action: "http_post", SessionID: "s1"}).resp.RequiresHumanReview)
	// ...and the tenant it claimed is not.
	admin := Principal{IsStaticAdminKey: true, CredentialID: credentialID("static", "k")}
	assert.True(t, callAs(t, h, admin, agentAuthorizeRequest{TenantID: "victim", Actor: "a", Action: "http_post", SessionID: "s1"}).resp.Allowed)
}

func TestSessionTaintEndpoint_AuditLogged(t *testing.T) {
	h, buf := newDecisionHandlerWithSink(t)
	r := httptest.NewRequest(http.MethodPost, "/v1/sessions/s1/taint",
		strings.NewReader(`{"reason":"tool output flagged","source":"mcp-proxy","tenant_id":"t1"}`))
	r.SetPathValue("session_id", "s1")
	r = r.WithContext(withPrincipal(r.Context(), Principal{IsStaticAdminKey: true, CredentialID: "static:x"}))
	rec := httptest.NewRecorder()
	h.handleSessionTaint(rec, r)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	h.audit.Close()

	var got audit.Event = lastAuditEvent(t, buf)
	assert.Equal(t, "session:taint", got.Action)
	assert.Equal(t, "tainted", got.Decision)
	assert.Equal(t, "t1", got.TenantID)
	assert.Equal(t, "tool output flagged", got.Reason)
	assert.Equal(t, "s1", got.Resource["session_id"])
	assert.Equal(t, "mcp-proxy", got.Resource["source"])
	assert.Equal(t, "credential", got.Resource["principal_scope"])
}

// ─── Store ───────────────────────────────────────────────────────────────────

func TestSessionTaintStore_TTLAndBound(t *testing.T) {
	s := newSessionTaintStore()
	s.max = 3
	now := time.Now()
	s.mark("t", "old", sessionTaintSource{Action: "a", At: now.Add(-2 * time.Hour)}, time.Hour)
	_, ok := s.get("old", time.Hour, now)
	assert.False(t, ok, "expired")

	for i := 0; i < 5; i++ {
		s.mark("t", fmt.Sprintf("k%d", i), sessionTaintSource{At: now.Add(time.Duration(i) * time.Second)}, time.Hour)
	}
	assert.LessOrEqual(t, s.size(), 3)
	_, ok = s.get("k4", time.Hour, now.Add(5*time.Second))
	assert.True(t, ok, "the newest survives eviction")

	got := s.mark("t", "k4", sessionTaintSource{Action: "second", At: now.Add(6 * time.Second)}, time.Hour)
	assert.NotEqual(t, "second", got.Action, "the first read is kept")
	got, _ = s.get("k4", time.Hour, now.Add(7*time.Second))
	assert.NotEqual(t, "second", got.Action, "the first read is kept")
}

// One tenant filling the store evicts its own entries, not another tenant's.
func TestSessionTaintStore_FloodingTenantEvictsItsOwn(t *testing.T) {
	s := newSessionTaintStore()
	s.max = 10
	now := time.Now()
	s.mark("victim", "v1", sessionTaintSource{Action: "read_secret", At: now}, time.Hour)
	for i := 0; i < 100; i++ {
		s.mark("attacker", fmt.Sprintf("a%d", i), sessionTaintSource{Action: "read_secret", At: now.Add(time.Duration(i+1) * time.Second)}, time.Hour)
	}
	assert.Equal(t, 10, s.size())
	_, ok := s.get("v1", time.Hour, now.Add(time.Minute))
	assert.True(t, ok, "the victim's entry is the oldest, but the attacker holds the most entries")
	_, ok = s.get("a99", time.Hour, now.Add(time.Minute))
	assert.True(t, ok)
	s.mu.Lock()
	assert.Equal(t, 9, s.perTenant["attacker"])
	assert.Equal(t, 1, s.perTenant["victim"])
	s.mu.Unlock()
}

// Rotating session ids grows the store only up to its cap.
func TestSessionTaint_RotationIsBounded(t *testing.T) {
	h := newTaintHandler(t)
	h.sessionTaint.max = 50
	for i := 0; i < 500; i++ {
		callIn(t, h, fmt.Sprintf("s%d", i), "read_secret", nil)
	}
	assert.LessOrEqual(t, h.sessionTaint.size(), 50)
	assert.True(t, callIn(t, h, "brand-new", "http_post", nil).resp.RequiresHumanReview)
}

func TestTaintHash_PartsAreUnambiguous(t *testing.T) {
	assert.NotEqual(t, taintHash("session", "a\x00b", "c"), taintHash("session", "a", "b\x00c"))
	assert.NotEqual(t, taintHash("ab", "c"), taintHash("a", "bc"))
}

func TestDefaultEgressPatterns(t *testing.T) {
	for _, a := range []string{
		"send_email", "SendSlackMessage", "compose_email", "http_post", "HTTPPost", "http_get",
		"post", "post_message", "postMessage", "create_post", "upload_file", "call_webhook",
		"fetch", "fetch_url", "curl", "wget",
	} {
		assert.True(t, isSessionEgress(evaluator.SessionRules{}, agentAuthorizeRequest{Action: a}), a)
	}
	for _, a := range []string{"postgres_query", "read_file", "list_posts_count", "get_user", "compost"} {
		assert.False(t, isSessionEgress(evaluator.SessionRules{}, agentAuthorizeRequest{Action: a}), a)
	}
	// A policy egress list replaces the defaults.
	assert.False(t, isSessionEgress(evaluator.SessionRules{Egress: []string{"git_push"}}, agentAuthorizeRequest{Action: "send_email"}))
}

// A standing grant for an action does not cover that action after a taint:
// the grant was for the action, not for sending data out after the read.
func TestSessionTaint_StandingGrantDoesNotCoverTaintedEgress(t *testing.T) {
	clearRiskEnv(t)
	q := queue.NewInMemory()
	eval := evaluator.New()
	require.NoError(t, eval.LoadPolicyBytes([]byte(`
version: "1.0"
rules:
  - {id: mail, match: send_email, decision: human_review, reason: mail needs a person}
  - {id: rest, match: "*", decision: allow, reason: ok}
roles: {}
agent_scopes: {}
session_rules:
  sensitive_read: ["read_secret"]
  egress: ["send_*"]
`)))
	h, err := New(eval, tokens.New(tokens.Config{SigningKey: "k"}), confidence.New(),
		audit.New(audit.Config{Sink: &bytes.Buffer{}}),
		q, "", ConfidenceConfig{AllowUnverifiedConfidence: true}, EnforcementModeEnforce, nil, nil, nil, nil, nil)
	require.NoError(t, err)
	_, err = q.CreateGrant(context.Background(), queue.Grant{
		Actor: "bot", Action: "send_email", Scope: queue.GrantAction, ReviewID: "r", GrantedBy: "alice",
		ExpiresAt: time.Now().Add(time.Hour),
	})
	require.NoError(t, err)

	res := callIn(t, h, "s1", "send_email", nil)
	require.True(t, res.resp.Allowed, "the grant covers an untainted call: %s", res.resp.Reason)

	callIn(t, h, "s1", "read_secret", nil)
	res = callIn(t, h, "s1", "send_email", nil)
	assert.False(t, res.resp.Allowed)
	assert.True(t, res.resp.RequiresHumanReview)
	assert.Contains(t, res.resp.Reason, "read_secret")
}
