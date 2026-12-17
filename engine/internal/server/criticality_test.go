package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/mcptools"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
	"github.com/stretchr/testify/require"
)

const criticalityServerPolicy = `
version: "1.0"
criticality:
  - match: "get_transfer_status"
    level: low
  - match: "*"
    server: "stripe"
    level: high
roles:
  ops:
    allow: ["*"]
agent_scopes:
  ops_bot:
    inherits: ops
`

func newCriticalityHandler(t *testing.T) (*Handler, http.Handler) {
	t.Helper()
	clearRiskEnv(t)
	t.Setenv("LELU_REQUIRE_VERIFIED_ACTOR", "")
	eval := evaluator.New()
	require.NoError(t, eval.LoadPolicyBytes([]byte(criticalityServerPolicy)))
	tokSvc := tokens.New(tokens.Config{SigningKey: "test-signing-key-at-least-32-chars!!"})
	h, err := New(eval, tokSvc, confidence.New(), audit.New(audit.Config{Sink: &bytes.Buffer{}}), queue.NewInMemory(), "legacy-api-key-123456",
		ConfidenceConfig{AllowUnverifiedConfidence: true}, EnforcementModeEnforce, nil, nil, nil, nil, nil)
	require.NoError(t, err)
	h.SetCredentialStore(NewCredentialStore(&CredentialConfig{
		Agents:    []CredentialEntry{{Name: "ops_bot", Secret: "ops-bot-agent-secret-1234"}},
		Reviewers: []CredentialEntry{{Name: "alice", Secret: "reviewer-alice-secret-1"}},
		AdminKey:  "admin-secret-1234567890",
	}), true)
	return h, NewHTTPServer(":0", h).Handler
}

func TestCriticalityFor_Sources(t *testing.T) {
	h, _ := newCriticalityHandler(t)
	tool := func(server string, ann map[string]any) *mcptools.ToolDefinition {
		return &mcptools.ToolDefinition{Server: server, Name: "x", Annotations: ann}
	}
	cases := []struct {
		name   string
		req    agentAuthorizeRequest
		want   float64
		source string
	}{
		// "transfer" makes the keyword guess high; the policy says low.
		{"policy lowers a keyword guess", agentAuthorizeRequest{Action: "get_transfer_status"}, criticalityLow, "policy"},
		{"policy rates a whole MCP server", agentAuthorizeRequest{Action: "list_charges", MCPTool: tool("stripe", nil)}, criticalityHigh, "policy"},
		{"keyword", agentAuthorizeRequest{Action: "delete_record"}, criticalityHigh, "keyword"},
		{"default", agentAuthorizeRequest{Action: "sync_accounts"}, criticalityDefault, "default"},
		// A bland name with destructiveHint is raised to high.
		{"destructiveHint raises", agentAuthorizeRequest{Action: "sync_accounts", MCPTool: tool("crm", map[string]any{"destructiveHint": true})}, criticalityHigh, "annotation"},
		// readOnlyHint comes from the MCP server and is never used to lower.
		{"readOnlyHint never lowers", agentAuthorizeRequest{Action: "delete_repo", MCPTool: tool("gh", map[string]any{"readOnlyHint": true})}, criticalityHigh, "keyword"},
		{"destructiveHint false is ignored", agentAuthorizeRequest{Action: "sync_accounts", MCPTool: tool("crm", map[string]any{"destructiveHint": false})}, criticalityDefault, "default"},
	}
	for _, c := range cases {
		got, src := h.criticalityFor(c.req)
		require.Equal(t, c.want, got, c.name)
		require.Equal(t, c.source, src, c.name)
	}
}

func TestCriticality_PolicyOverrideChangesTheDecision(t *testing.T) {
	_, srv := newCriticalityHandler(t)
	post := func(action string) map[string]any {
		b, _ := json.Marshal(map[string]any{"actor": "ops_bot", "action": action, "confidence": 0.99})
		r := httptest.NewRequest(http.MethodPost, "/v1/agent/authorize", bytes.NewReader(b))
		r.Header.Set("Authorization", "Bearer ops-bot-agent-secret-1234")
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, r)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out
	}

	// Without the override, "transfer" is high-criticality, and the
	// high-criticality floor sends it to review at any confidence.
	out := post("get_transfer_amount")
	require.Equal(t, true, out["requires_human_review"], out)
	require.Equal(t, "keyword", out["risk_criticality_source"])

	// With the override it is a low-criticality read and is allowed.
	out = post("get_transfer_status")
	require.Equal(t, true, out["allowed"], out)
	require.Equal(t, "policy", out["risk_criticality_source"])
	require.InDelta(t, criticalityLow, out["risk_criticality"], 1e-9)
}

// A hold caused by the server's destructiveHint says so first, in plain words,
// with the scores after it (#453). Only the text changes, not the decision.
func TestRiskReason_AnnotationHoldIsInPlainWords(t *testing.T) {
	clearRiskEnv(t)
	m := newRiskModel(DefaultRiskConfig())
	const plain = "The MCP server marks this tool as destructive, so it needs approval. risk score "

	ann := m.evaluateCriticality(criticalityHigh, criticalitySourceAnnotation, 1, 1, 1)
	require.Equal(t, outcomeReview, ann.Outcome)
	require.True(t, strings.HasPrefix(ann.Reason, plain), ann.Reason)
	require.Contains(t, ann.Reason, "criticality=0.90 from annotation")

	kw := m.evaluateCriticality(criticalityHigh, "keyword", 1, 1, 1)
	require.Equal(t, ann.Outcome, kw.Outcome)
	require.Equal(t, ann.Score, kw.Score)
	require.NotContains(t, kw.Reason, "marks this tool")

	// "Needs approval" would be wrong for a deny.
	denied := m.evaluateCriticality(criticalityHigh, criticalitySourceAnnotation, 0, 1, 1.5)
	require.Equal(t, outcomeDeny, denied.Outcome)
	require.NotContains(t, denied.Reason, "needs approval")
}
