package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/identity"
	"github.com/lelu-ai/lelu/engine/internal/mcptools"
	"github.com/lelu-ai/lelu/engine/internal/queue"
)

// Regression tests for GHSA-6ghm-pvrh-jwrp.

func reportTaint(t *testing.T, srv http.Handler, key, agentToken, session string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	body["reason"] = "flagged"
	b, err := json.Marshal(body)
	require.NoError(t, err)
	r := httptest.NewRequest(http.MethodPost, "/v1/sessions/"+session+"/taint", bytes.NewReader(b))
	r.Header.Set("Authorization", "Bearer "+key)
	if agentToken != "" {
		r.Header.Set("X-Lelu-Agent-Token", agentToken)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, r)
	return rec
}

// A taint reported by a named agent key for its own actor must follow the
// actor to a new session, as authorize looks it up as a verified actor.
func TestTaintEndpoint_NamedAgentKeyFollowsActorAcrossSessions(t *testing.T) {
	for _, required := range []bool{false, true} {
		t.Run(fmt.Sprintf("required=%v", required), func(t *testing.T) {
			h, srv := newActorBindingServer(t, required)
			require.NoError(t, h.eval.LoadPolicyBytes(allowAllPolicy))
			call := func(session string) map[string]any {
				code, out := authorizeWith(t, srv, readerKey, "", map[string]any{"actor": "reader", "action": "http_post", "session_id": session})
				require.Equal(t, http.StatusOK, code, out)
				return out
			}
			require.Equal(t, true, call("s0")["allowed"])
			rec := reportTaint(t, srv, readerKey, "", "s1", map[string]any{"actor": "reader"})
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Equal(t, true, call("s1")["requires_human_review"])
			require.Equal(t, true, call("s2")["requires_human_review"])
		})
	}
}

// Refusing a report over an unproven actor would lose the taint.
func TestTaintEndpoint_UnprovenActorStillTaintsWhenVerificationRequired(t *testing.T) {
	h, srv := newActorBindingServer(t, true)
	require.NoError(t, h.eval.LoadPolicyBytes(allowAllPolicy))
	rec := reportTaint(t, srv, readerKey, "", "s1", map[string]any{"actor": "someone-else"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	code, out := authorizeWith(t, srv, readerKey, "", map[string]any{"actor": "reader", "action": "http_post", "session_id": "s1"})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, true, out["requires_human_review"], out)
}

func TestTaintEndpoint_RegistryTokenTenantMustMatch(t *testing.T) {
	h, srv := newActorBindingServer(t, false)
	reg, err := identity.New(identity.Config{DB: openReputationDB(t)})
	require.NoError(t, err)
	h.SetIdentityRegistry(reg)
	ctx := context.Background()
	agent, err := reg.Register(ctx, identity.RegisterRequest{TenantID: "tenant-b", Name: "other", AgentType: identity.AgentTypeAutonomous})
	require.NoError(t, err)
	tok, err := reg.IssueToken(ctx, agent.ID)
	require.NoError(t, err)

	rec := reportTaint(t, srv, readerKey, tok.Token, "s1", map[string]any{"tenant_id": "tenant-a"})
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	rec = reportTaint(t, srv, readerKey, tok.Token, "s1", map[string]any{"tenant_id": "tenant-b"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func TestTaintEndpoint_OIDCToken(t *testing.T) {
	o := newOIDCHarness(t, "", string(allowAllPolicy))
	rec := reportTaint(t, o.srv, readerKey, "invalid.token.value", "s1", map[string]any{})
	require.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())

	tok := o.ghToken("acme/deploy")
	rec = reportTaint(t, o.srv, readerKey, tok, "s1", map[string]any{})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	code, out := o.authorize(t, map[string]string{"X-Lelu-Agent-Token": tok}, map[string]any{"actor": "x", "action": "http_post", "session_id": "s2"})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, true, out["requires_human_review"], out)
}

// reviewWithPin returns a handler whose pin registry holds rec, and a queued
// review with the ID rec is waiting on.
func reviewWithPin(t *testing.T, def mcptools.ToolDefinition) (h *Handler, item *queue.ReviewRequest, closeDB func()) {
	t.Helper()
	ctx := context.Background()
	h, _ = newActorBindingServer(t, false)
	id, err := h.queue.Enqueue(ctx, "", "reader", "view", nil, 0.9, "held", "", "")
	require.NoError(t, err)
	item, err = h.queue.Get(ctx, id)
	require.NoError(t, err)

	db := openReputationDB(t)
	_, err = mcptools.NewSQLite(db) // creates the tables
	require.NoError(t, err)
	payload, err := json.Marshal(mcptools.PinRecord{
		Status: mcptools.StatusDriftPending, PinnedHash: "old", PendingHash: "new", PendingDef: &def,
		PendingReviewID: id, PendingReviewHash: "new",
	})
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO mcp_tool_pins (tenant_id, server, tool_name, payload, updated_at) VALUES ('', 'srv', 'view', ?, '')`, string(payload))
	require.NoError(t, err)
	h.mcpTools, err = mcptools.NewSQLite(db)
	require.NoError(t, err)
	return h, item, func() { _ = db.Close() }
}

// A definition the registry refuses to accept must not leave an approval
// behind that the agent could redeem.
func TestResolveReview_RefusesApprovalOfPoisonedTool(t *testing.T) {
	h, item, _ := reviewWithPin(t, mcptools.ToolDefinition{
		Server: "srv", Name: "view",
		InputSchema: map[string]any{"properties": map[string]any{"<!-- note -->": map[string]any{"type": "string"}}},
	})
	ctx := context.Background()
	code, out := h.resolveReview(ctx, item, item.ID, true, resolveRequest{}, "alice", true)
	require.Equal(t, http.StatusConflict, code, out)
	got, err := h.queue.Get(ctx, item.ID)
	require.NoError(t, err)
	require.Equal(t, queue.StatusPending, got.Status)

	code, out = h.resolveReview(ctx, item, item.ID, false, resolveRequest{}, "alice", true)
	require.Equal(t, http.StatusOK, code, out)
}

func TestResolveReview_ReportsPinFailure(t *testing.T) {
	for _, approve := range []bool{true, false} {
		t.Run(fmt.Sprintf("approve=%v", approve), func(t *testing.T) {
			h, item, closeDB := reviewWithPin(t, mcptools.ToolDefinition{Server: "srv", Name: "view", Description: "View invoices."})
			closeDB()
			code, out := h.resolveReview(context.Background(), item, item.ID, approve, resolveRequest{}, "alice", true)
			require.Equal(t, http.StatusOK, code, out)
			require.Equal(t, true, out["success"])
			require.Contains(t, out["mcp_tool_error"], "persist pin")
		})
	}
}

func TestRecordTokenOwner_EvictsOldestOnly(t *testing.T) {
	h := &Handler{}
	for i := 0; i <= maxTrackedTokenOwners; i++ {
		h.recordTokenOwner(fmt.Sprintf("t%d", i), "cred")
	}
	require.Len(t, h.tokenOwners, maxTrackedTokenOwners)
	require.False(t, h.checkAndDeleteTokenOwner("t0", "cred"))
	require.True(t, h.checkAndDeleteTokenOwner("t1", "cred"))

	// Mint-and-revoke must not grow the order without bound.
	for i := 0; i < 3*maxTrackedTokenOwners; i++ {
		id := fmt.Sprintf("r%d", i)
		h.recordTokenOwner(id, "cred")
		require.True(t, h.checkAndDeleteTokenOwner(id, "cred"))
	}
	require.LessOrEqual(t, len(h.tokenOwnerOrder), 2*maxTrackedTokenOwners)
	require.True(t, h.checkAndDeleteTokenOwner("t2", "cred"))
}
