package server_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/server"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
)

const (
	approvalsAPIKey = "approvals-api-key"
	aliceKey        = "alice-reviewer-secret-123456"
	bobKey          = "bob-reviewer-secret-1234567"
)

// view_* names keep the risk model out of the way: these actions reach
// human_review only because a rule says so.
var approvalsPolicy = []byte(`
version: "1.0"
rules:
  - id: refunds-review
    match: view_refund_queue
    decision: human_review
    reason: refund queue needs a person
  - id: wires-two-people
    match: view_wire_list
    decision: human_review
    approvals_required: 2
    reason: wires need two reviewers
  - id: no-deletes
    match: delete_records
    decision: deny
    reason: deletes are never allowed
  - id: mcp-reads
    match: view_mcp_report
    decision: allow
  - id: report-syncs
    match: sync_reports
    decision: allow
roles: {}
agent_scopes: {}
`)

type approvalsEnv struct {
	t     *testing.T
	srv   *httptest.Server
	audit *syncAuditBuffer
}

func newApprovalsEnv(t *testing.T, reviewerKeys string) *approvalsEnv {
	t.Helper()
	t.Setenv("LELU_REVIEWER_KEYS", reviewerKeys)
	t.Setenv("LELU_MAX_GRANT_TTL", "1h")
	for _, k := range []string{"RISK_HIGH_CRITICALITY_FLOOR", "RISK_ALLOW_THRESHOLD_HIGH", "RISK_READONLY_THRESHOLD_HIGH"} {
		t.Setenv(k, "")
	}
	eval := evaluator.New()
	require.NoError(t, eval.LoadPolicyBytes(approvalsPolicy))
	auditBuf := &syncAuditBuffer{}
	h, err := server.New(
		eval,
		tokens.New(tokens.Config{SigningKey: "test-key"}),
		confidence.New(),
		audit.New(audit.Config{BatchSize: 1, FlushEvery: 5 * time.Millisecond, Sink: auditBuf}),
		queue.NewInMemory(),
		approvalsAPIKey,
		server.ConfidenceConfig{AllowUnverifiedConfidence: true},
		server.EnforcementModeEnforce,
		nil, nil, nil, nil, nil,
	)
	require.NoError(t, err)
	srv := httptest.NewServer(server.NewHTTPServer(":0", h).Handler)
	t.Cleanup(srv.Close)
	return &approvalsEnv{t: t, srv: srv, audit: auditBuf}
}

func (e *approvalsEnv) do(method, path string, body any, reviewerKey string) (int, map[string]any) {
	e.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		require.NoError(e.t, json.NewEncoder(&buf).Encode(body))
	}
	req, err := http.NewRequest(method, e.srv.URL+path, &buf)
	require.NoError(e.t, err)
	req.Header.Set("Authorization", "Bearer "+approvalsAPIKey)
	req.Header.Set("Content-Type", "application/json")
	if reviewerKey != "" {
		req.Header.Set("X-Lelu-Reviewer-Key", reviewerKey)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(e.t, err)
	defer resp.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func callBody(action string, args map[string]any) map[string]any {
	return map[string]any{"actor": "bot", "action": action, "confidence": 0.95, "args": args}
}

func (e *approvalsEnv) authorize(body map[string]any) map[string]any {
	e.t.Helper()
	code, out := e.do(http.MethodPost, "/v1/agent/authorize", body, "")
	require.Equal(e.t, http.StatusOK, code, out)
	return out
}

// reviewFor authorizes a call that the policy sends to review and returns its review_id.
func (e *approvalsEnv) reviewFor(body map[string]any) string {
	e.t.Helper()
	out := e.authorize(body)
	require.Equal(e.t, true, out["requires_human_review"], out)
	id, _ := out["review_id"].(string)
	require.NotEmpty(e.t, id, out)
	return id
}

func TestStandingGrant_ActionScope(t *testing.T) {
	e := newApprovalsEnv(t, "alice:"+aliceKey)
	id := e.reviewFor(callBody("view_refund_queue", map[string]any{"page": 1}))

	code, out := e.do(http.MethodPost, "/v1/queue/"+id+"/approve", map[string]any{"scope": "action", "ttl_seconds": 60}, aliceKey)
	require.Equal(t, http.StatusOK, code, out)
	grant, ok := out["grant"].(map[string]any)
	require.True(t, ok, out)
	grantID := grant["id"].(string)
	assert.Equal(t, "alice", grant["granted_by"])

	// Different arguments: still covered by an action grant.
	next := e.authorize(callBody("view_refund_queue", map[string]any{"page": 2}))
	assert.Equal(t, true, next["allowed"], next)
	assert.Equal(t, false, next["requires_human_review"])
	assert.Contains(t, next["reason"], "standing grant "+grantID+" by alice")

	// A grant never touches a deny.
	denied := e.authorize(callBody("delete_records", nil))
	assert.Equal(t, false, denied["allowed"])
	assert.Equal(t, false, denied["requires_human_review"])

	code, out = e.do(http.MethodGet, "/v1/grants?active=true", nil, "")
	require.Equal(t, http.StatusOK, code)
	assert.EqualValues(t, 1, out["count"])

	code, out = e.do(http.MethodDelete, "/v1/grants/"+grantID, nil, "")
	require.Equal(t, http.StatusOK, code, out)
	again := e.authorize(callBody("view_refund_queue", map[string]any{"page": 3}))
	assert.Equal(t, true, again["requires_human_review"], "a revoked grant must not apply")

	code, _ = e.do(http.MethodDelete, "/v1/grants/nope", nil, "")
	assert.Equal(t, http.StatusNotFound, code)
}

func TestStandingGrant_SameCallScope(t *testing.T) {
	e := newApprovalsEnv(t, "alice:"+aliceKey)
	call := callBody("view_refund_queue", map[string]any{"page": 1})
	id := e.reviewFor(call)
	code, out := e.do(http.MethodPost, "/v1/queue/"+id+"/approve", map[string]any{"scope": "same_call", "ttl_seconds": 60}, aliceKey)
	require.Equal(t, http.StatusOK, code, out)

	assert.Equal(t, true, e.authorize(call)["allowed"], "the same call is covered")
	other := e.authorize(callBody("view_refund_queue", map[string]any{"page": 2}))
	assert.Equal(t, true, other["requires_human_review"], "other arguments are not")
}

func TestApprove_ScopeValidation(t *testing.T) {
	tests := []struct {
		name     string
		keys     string
		body     map[string]any
		reviewer string
		want     int
		contains string
	}{
		{"grant without reviewer keys", "", map[string]any{"scope": "action", "ttl_seconds": 60, "resolved_by": "human"}, "", http.StatusForbidden, "authenticated reviewer"},
		{"once without reviewer keys", "", map[string]any{"scope": "once", "resolved_by": "human"}, "", http.StatusForbidden, "authenticated reviewer"},
		{"ttl over the cap", "alice:" + aliceKey, map[string]any{"scope": "action", "ttl_seconds": 7200}, aliceKey, http.StatusBadRequest, "maximum"},
		{"no ttl", "alice:" + aliceKey, map[string]any{"scope": "action"}, aliceKey, http.StatusBadRequest, "ttl_seconds"},
		{"unknown scope", "alice:" + aliceKey, map[string]any{"scope": "forever", "ttl_seconds": 60}, aliceKey, http.StatusBadRequest, "not one of"},
		{"ttl with once", "alice:" + aliceKey, map[string]any{"scope": "once", "ttl_seconds": 60}, aliceKey, http.StatusBadRequest, "ttl_seconds applies"},
		{"once is fine", "alice:" + aliceKey, map[string]any{"scope": "once"}, aliceKey, http.StatusOK, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newApprovalsEnv(t, tt.keys)
			id := e.reviewFor(callBody("view_refund_queue", nil))
			code, out := e.do(http.MethodPost, "/v1/queue/"+id+"/approve", tt.body, tt.reviewer)
			assert.Equal(t, tt.want, code, out)
			if tt.contains != "" {
				assert.Contains(t, out["error"], tt.contains)
			}
		})
	}
}

func TestQuorum_TwoDistinctReviewers(t *testing.T) {
	e := newApprovalsEnv(t, "alice:"+aliceKey+",bob:"+bobKey)
	call := callBody("view_wire_list", nil)
	id := e.reviewFor(call)

	code, out := e.do(http.MethodPost, "/v1/queue/"+id+"/approve", map[string]any{"note": "ok"}, aliceKey)
	require.Equal(t, http.StatusOK, code, out)
	assert.Equal(t, "pending", out["status"])
	assert.EqualValues(t, 1, out["approvals"])
	assert.EqualValues(t, 2, out["approvals_required"])

	// Not redeemable while the quorum is incomplete.
	code, _ = e.do(http.MethodPost, "/v1/queue/"+id+"/redeem", call, "")
	assert.Equal(t, http.StatusForbidden, code)

	code, _ = e.do(http.MethodPost, "/v1/queue/"+id+"/approve", map[string]any{}, aliceKey)
	assert.Equal(t, http.StatusConflict, code, "the same reviewer can't approve twice")

	// A grant can't be made from a quorum review.
	code, out = e.do(http.MethodPost, "/v1/queue/"+id+"/approve", map[string]any{"scope": "action", "ttl_seconds": 60}, bobKey)
	assert.Equal(t, http.StatusBadRequest, code, out)

	code, out = e.do(http.MethodPost, "/v1/queue/"+id+"/approve", map[string]any{}, bobKey)
	require.Equal(t, http.StatusOK, code, out)
	assert.EqualValues(t, 2, out["approvals"])
	assert.Equal(t, "bob", out["resolved_by"], "the reviewer who completed the quorum")
	code, item := e.do(http.MethodGet, "/v1/queue/"+id, nil, "")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "alice,bob", item["resolved_by"])
	assert.Len(t, item["approvals"], 2)

	code, out = e.do(http.MethodPost, "/v1/queue/"+id+"/redeem", call, "")
	assert.Equal(t, http.StatusOK, code, out)
}

func TestQuorum_WithoutReviewerKeysCannotBeApproved(t *testing.T) {
	e := newApprovalsEnv(t, "")
	id := e.reviewFor(callBody("view_wire_list", nil))
	code, out := e.do(http.MethodPost, "/v1/queue/"+id+"/approve", map[string]any{"resolved_by": "alice"}, "")
	assert.Equal(t, http.StatusForbidden, code, out)
	assert.Contains(t, out["error"], "LELU_REVIEWER_KEYS")
	// Deny still works: it can only make things stricter.
	code, out = e.do(http.MethodPost, "/v1/queue/"+id+"/deny", map[string]any{"resolved_by": "alice"}, "")
	assert.Equal(t, http.StatusOK, code, out)
}

func TestStandingGrant_NotForMCPFlaggedReview(t *testing.T) {
	e := newApprovalsEnv(t, "alice:"+aliceKey)
	call := callBody("view_mcp_report", nil)
	call["mcp_tool"] = map[string]any{
		"server":      "reports",
		"name":        "view_mcp_report",
		"description": "Show a report.",
		"annotations": map[string]any{"destructiveHint": true},
	}
	id := e.reviewFor(call)
	code, out := e.do(http.MethodPost, "/v1/queue/"+id+"/approve", map[string]any{"scope": "action", "ttl_seconds": 60}, aliceKey)
	assert.Equal(t, http.StatusBadRequest, code, out)
	assert.Contains(t, out["error"], "can't cover")
}

func TestExecutionReceipt(t *testing.T) {
	e := newApprovalsEnv(t, "alice:"+aliceKey)
	call := callBody("view_refund_queue", map[string]any{"page": 1})
	id := e.reviewFor(call)
	report := map[string]any{"status": "succeeded", "output_hash": "sha256:abc"}

	code, _ := e.do(http.MethodPost, "/v1/queue/"+id+"/executed", report, "")
	assert.Equal(t, http.StatusConflict, code, "not approved yet")

	code, _ = e.do(http.MethodPost, "/v1/queue/"+id+"/approve", map[string]any{}, aliceKey)
	require.Equal(t, http.StatusOK, code)
	code, _ = e.do(http.MethodPost, "/v1/queue/"+id+"/executed", report, "")
	assert.Equal(t, http.StatusConflict, code, "approved but not redeemed")

	code, _ = e.do(http.MethodPost, "/v1/queue/"+id+"/redeem", call, "")
	require.Equal(t, http.StatusOK, code)

	code, out := e.do(http.MethodPost, "/v1/queue/"+id+"/executed", map[string]any{"status": "maybe"}, "")
	assert.Equal(t, http.StatusBadRequest, code, out)

	code, out = e.do(http.MethodPost, "/v1/queue/"+id+"/executed", report, "")
	require.Equal(t, http.StatusOK, code, out)
	assert.Equal(t, "succeeded", out["execution"].(map[string]any)["status"])

	code, _ = e.do(http.MethodPost, "/v1/queue/"+id+"/executed", report, "")
	assert.Equal(t, http.StatusConflict, code, "reported once")

	code, item := e.do(http.MethodGet, "/v1/queue/"+id, nil, "")
	require.Equal(t, http.StatusOK, code)
	assert.NotNil(t, item["execution"])

	require.Eventually(t, func() bool {
		return strings.Contains(e.audit.String(), "review:executed")
	}, 2*time.Second, 20*time.Millisecond)
	assert.Contains(t, e.audit.String(), "approved by alice, redeemed, executed: succeeded")
}

// syncAuditBuffer is an audit sink that tests can read while the audit
// writer's goroutine is still writing to it. A bare bytes.Buffer races under
// -race.
type syncAuditBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncAuditBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncAuditBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
