package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
	"github.com/stretchr/testify/require"
)

// The shape of lelu-mcp's coding-agent preset: explicit allow rules for
// reads, a role that allows more, and session rules.
const missingSignalPolicy = `
version: "1.0"
rules:
  - id: allow-read
    match: "read_*"
    decision: allow
  - id: allow-post
    match: "http_post"
    decision: allow
  - id: allow-delete-scratch
    match: "delete_scratch"
    decision: allow
roles:
  dev:
    allow: ["*"]
agent_scopes:
  claude:
    inherits: dev
session_rules:
  sensitive_read: ["read_secret*"]
  egress: ["http_*"]
`

// newMissingSignalServer is configured like lelu-mcp start when
// allowUnverified is true: self-reported confidence accepted, missing
// confidence routed to review.
func newMissingSignalServer(t *testing.T, allowUnverified bool) http.Handler {
	t.Helper()
	clearRiskEnv(t)
	t.Setenv("LELU_REQUIRE_VERIFIED_ACTOR", "")
	eval := evaluator.New()
	require.NoError(t, eval.LoadPolicyBytes([]byte(missingSignalPolicy)))
	tokSvc := tokens.New(tokens.Config{SigningKey: "test-signing-key-at-least-32-chars!!"})
	h, err := New(eval, tokSvc, confidence.New(), audit.New(audit.Config{Sink: &bytes.Buffer{}}), queue.NewInMemory(), "legacy-api-key-123456",
		ConfidenceConfig{AllowUnverifiedConfidence: allowUnverified, MissingSignalMode: MissingConfidenceReview}, EnforcementModeEnforce, nil, nil, nil, nil, nil)
	require.NoError(t, err)
	h.SetCredentialStore(NewCredentialStore(&CredentialConfig{
		Agents:    []CredentialEntry{{Name: "claude", Secret: "claude-agent-secret-123456"}},
		Reviewers: []CredentialEntry{{Name: "alice", Secret: "reviewer-alice-secret-1"}},
		AdminKey:  "admin-secret-1234567890",
	}), true)
	return NewHTTPServer(":0", h).Handler
}

// authorizeNoConfidence sends an agent request with no confidence at all.
func authorizeNoConfidence(t *testing.T, srv http.Handler, body map[string]any) map[string]any {
	t.Helper()
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(http.MethodPost, "/v1/agent/authorize", bytes.NewReader(b))
	r.Header.Set("Authorization", "Bearer claude-agent-secret-123456")
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, r)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func TestMissingSignal_ExplicitAllowIsAllowedInDevMode(t *testing.T) {
	srv := newMissingSignalServer(t, true)

	out := authorizeNoConfidence(t, srv, map[string]any{"actor": "claude", "action": "read_file", "args": map[string]any{"path": "src/app.ts"}})
	require.Equal(t, true, out["allowed"], out)
	require.Equal(t, false, out["requires_human_review"])
	require.Contains(t, out["reason"], "allowed because a policy rule explicitly allows this action")
	require.Equal(t, true, out["actor_verified"])
}

func TestMissingSignal_HighCriticalityStillReviewed(t *testing.T) {
	srv := newMissingSignalServer(t, true)

	// Explicitly allowed, but "delete" is high-criticality.
	out := authorizeNoConfidence(t, srv, map[string]any{"actor": "claude", "action": "delete_scratch"})
	require.Equal(t, false, out["allowed"], out)
	require.Equal(t, true, out["requires_human_review"])
}

func TestMissingSignal_RoleAllowStillReviewed(t *testing.T) {
	srv := newMissingSignalServer(t, true)

	// Allowed only by the role's "*", not by an explicit rule.
	out := authorizeNoConfidence(t, srv, map[string]any{"actor": "claude", "action": "list_dir"})
	require.Equal(t, false, out["allowed"], out)
	require.Equal(t, true, out["requires_human_review"])
}

func TestMissingSignal_ProductionModeUnchanged(t *testing.T) {
	// Without CONFIDENCE_ALLOW_UNVERIFIED a self-reported confidence isn't
	// trusted either, so omitting it keeps going to review.
	srv := newMissingSignalServer(t, false)

	out := authorizeNoConfidence(t, srv, map[string]any{"actor": "claude", "action": "read_file"})
	require.Equal(t, false, out["allowed"], out)
	require.Equal(t, true, out["requires_human_review"])
}

func TestMissingSignal_SessionTaintStillApplies(t *testing.T) {
	srv := newMissingSignalServer(t, true)

	// Egress before any sensitive read: explicitly allowed.
	out := authorizeNoConfidence(t, srv, map[string]any{"actor": "claude", "action": "http_post", "session_id": "s1"})
	require.Equal(t, true, out["allowed"], out)

	// A sensitive read on this path taints the session...
	out = authorizeNoConfidence(t, srv, map[string]any{"actor": "claude", "action": "read_secret", "session_id": "s1"})
	require.Equal(t, true, out["allowed"], out)

	// ...so the same egress now goes to review.
	out = authorizeNoConfidence(t, srv, map[string]any{"actor": "claude", "action": "http_post", "session_id": "s1"})
	require.Equal(t, false, out["allowed"], out)
	require.Equal(t, true, out["requires_human_review"])
	require.Contains(t, out["reason"], "sensitive read")
}
