package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/identity"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
	"github.com/stretchr/testify/require"
)

// Two agents with different rights: reader may only read, payer may also
// pay. Binding the actor to the credential (#128) is what stops reader's key
// from claiming payer's scope.
const actorBindingPolicy = `
version: "1.0"
roles:
  reading:
    allow: [read_invoice]
  paying:
    allow: [read_invoice, pay_invoice]
agent_scopes:
  reader:
    inherits: reading
  payer:
    inherits: paying
`

const (
	readerKey = "reader-agent-secret-123456"
	payerKey  = "payer-agent-secret-1234567"
)

func newActorBindingServer(t *testing.T, require_ bool) (*Handler, http.Handler) {
	t.Helper()
	clearRiskEnv(t)
	if require_ {
		t.Setenv("LELU_REQUIRE_VERIFIED_ACTOR", "true")
	} else {
		t.Setenv("LELU_REQUIRE_VERIFIED_ACTOR", "")
	}
	eval := evaluator.New()
	require.NoError(t, eval.LoadPolicyBytes([]byte(actorBindingPolicy)))
	tokSvc := tokens.New(tokens.Config{SigningKey: "test-signing-key-at-least-32-chars!!"})
	h, err := New(eval, tokSvc, confidence.New(), audit.New(audit.Config{Sink: &bytes.Buffer{}}), queue.NewInMemory(), "legacy-api-key-123456", ConfidenceConfig{AllowUnverifiedConfidence: true}, EnforcementModeEnforce, nil, nil, nil, nil, nil)
	require.NoError(t, err)
	h.SetCredentialStore(NewCredentialStore(&CredentialConfig{
		Agents: []CredentialEntry{
			{Name: "reader", Secret: readerKey},
			{Name: "payer", Secret: payerKey},
		},
		Reviewers: []CredentialEntry{{Name: "alice", Secret: "reviewer-alice-secret-1"}},
		AdminKey:  "admin-secret-1234567890",
	}), true)
	return h, NewHTTPServer(":0", h).Handler
}

func authorizeWith(t *testing.T, srv http.Handler, key, agentToken string, body map[string]any) (int, map[string]any) {
	t.Helper()
	if _, ok := body["confidence"]; !ok {
		body["confidence"] = 0.99
	}
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(http.MethodPost, "/v1/agent/authorize", bytes.NewReader(b))
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("Content-Type", "application/json")
	if agentToken != "" {
		r.Header.Set("X-Lelu-Agent-Token", agentToken)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, r)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestActorBinding_KeyNamedAfterActorIsVerified(t *testing.T) {
	_, srv := newActorBindingServer(t, false)

	code, out := authorizeWith(t, srv, readerKey, "", map[string]any{"actor": "reader", "action": "read_invoice"})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, true, out["allowed"])
	require.Equal(t, true, out["actor_verified"])
}

func TestActorBinding_OptionalModeAcceptsMismatchUnverified(t *testing.T) {
	_, srv := newActorBindingServer(t, false)

	// Without LELU_REQUIRE_VERIFIED_ACTOR the old behavior stays: the
	// claimed actor is evaluated, but it is not marked verified.
	code, out := authorizeWith(t, srv, readerKey, "", map[string]any{"actor": "payer", "action": "pay_invoice"})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, false, out["actor_verified"])
}

func TestActorBinding_RequiredModeRejectsAnotherAgentsActor(t *testing.T) {
	_, srv := newActorBindingServer(t, true)

	// reader's key claiming payer's scope to pay an invoice.
	code, out := authorizeWith(t, srv, readerKey, "", map[string]any{"actor": "payer", "action": "pay_invoice"})
	require.Equal(t, http.StatusForbidden, code, out)
	require.Contains(t, out["error"], `does not match the agent key "reader"`)

	// The same key acting as itself still works, and is denied what its
	// scope doesn't allow.
	code, out = authorizeWith(t, srv, readerKey, "", map[string]any{"actor": "reader", "action": "pay_invoice"})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, false, out["allowed"])
	require.Equal(t, true, out["actor_verified"])

	code, out = authorizeWith(t, srv, payerKey, "", map[string]any{"actor": "payer", "action": "pay_invoice"})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, true, out["allowed"])
}

func TestActorBinding_RequiredModeRejectsUnnamedCredential(t *testing.T) {
	h, _ := newActorBindingServer(t, true)
	// Non-strict legacy mode: the single API key authenticates, but it names
	// no actor, so a required binding has nothing to check against.
	h.SetCredentialStore(NewCredentialStore(&CredentialConfig{LegacyAPIKey: "legacy-api-key-123456"}), false)
	srv := NewHTTPServer(":0", h).Handler

	code, out := authorizeWith(t, srv, "legacy-api-key-123456", "", map[string]any{"actor": "payer", "action": "pay_invoice"})
	require.Equal(t, http.StatusForbidden, code, out)
	require.Contains(t, out["error"], "actor is not verified")
}

func TestActorBinding_AgentToken(t *testing.T) {
	h, srv := newActorBindingServer(t, true)
	reg, err := identity.New(identity.Config{DB: openReputationDB(t)})
	require.NoError(t, err)
	h.SetIdentityRegistry(reg)
	ctx := context.Background()

	// A registered agent mapped to the payer scope.
	mapped, err := reg.Register(ctx, identity.RegisterRequest{TenantID: "default", Name: "billing-agent", AgentType: identity.AgentTypeAutonomous, Metadata: map[string]any{"policy_scope": "payer"}})
	require.NoError(t, err)
	tok, err := reg.IssueToken(ctx, mapped.ID)
	require.NoError(t, err)

	// The token decides the actor, whatever the body claims, and the policy
	// sees the mapped scope. The key's name doesn't matter here.
	code, out := authorizeWith(t, srv, readerKey, tok.Token, map[string]any{"actor": "someone-else", "action": "pay_invoice"})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, true, out["allowed"], out)
	require.Equal(t, true, out["actor_verified"])

	// A token for another tenant's agent is refused.
	other, err := reg.Register(ctx, identity.RegisterRequest{TenantID: "tenant-b", Name: "other", AgentType: identity.AgentTypeAutonomous, Metadata: map[string]any{"policy_scope": "payer"}})
	require.NoError(t, err)
	otherTok, err := reg.IssueToken(ctx, other.ID)
	require.NoError(t, err)
	code, out = authorizeWith(t, srv, readerKey, otherTok.Token, map[string]any{"actor": "x", "action": "pay_invoice", "tenant_id": "tenant-a"})
	require.Equal(t, http.StatusForbidden, code, out)
	require.Contains(t, out["error"], `belongs to tenant "tenant-b"`)

	// An agent without a mapped scope is evaluated under its ID, which no
	// agent_scopes entry names, so it is denied.
	plain, err := reg.Register(ctx, identity.RegisterRequest{TenantID: "default", Name: "plain", AgentType: identity.AgentTypeAutonomous})
	require.NoError(t, err)
	plainTok, err := reg.IssueToken(ctx, plain.ID)
	require.NoError(t, err)
	code, out = authorizeWith(t, srv, readerKey, plainTok.Token, map[string]any{"actor": "x", "action": "read_invoice"})
	require.Equal(t, http.StatusOK, code, out)
	require.Equal(t, false, out["allowed"])
	require.Contains(t, out["reason"], "unknown agent scope")
}

func TestSameTenant(t *testing.T) {
	require.True(t, sameTenant("", "default"))
	require.True(t, sameTenant("default", ""))
	require.True(t, sameTenant("a", "a"))
	require.False(t, sameTenant("a", "b"))
	require.False(t, sameTenant("", "b"))
}
