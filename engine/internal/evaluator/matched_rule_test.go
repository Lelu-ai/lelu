package evaluator

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMatchedRule_YAML(t *testing.T) {
	eval := New()
	policy := []byte(`
version: "1.0"
rules:
  - id: allow-reads
    match: "read_*"
    decision: allow
    reason: reads allowed
  - id: deny-deletes
    match: "delete_*"
    decision: deny
    reason: deletes denied
  - id: review-refunds
    match: "refund_*"
    decision: human_review
    reason: refunds need review
  - id: compute-export
    match: "export_*"
    decision: compute
    safe_tool: "safe_export"
    reason: redirect export
roles:
  worker:
    allow: [list_items]
agent_scopes:
  bot:
    inherits: worker
`)
	require.NoError(t, eval.LoadPolicyBytes(policy))
	ctx := context.Background()

	cases := []struct {
		name     string
		actor    string
		action   string
		wantRule string
	}{
		{"top-level allow", "bot", "read_order", "allow-reads"},
		{"top-level deny", "bot", "delete_order", "deny-deletes"},
		{"top-level human_review", "bot", "refund_order", "review-refunds"},
		{"top-level compute", "bot", "export_csv", "compute-export"},
		{"role allow fallback", "bot", "list_items", "default"},
		{"role deny fallback", "bot", "other_action", "default"},
		{"unknown scope fallback", "unknown_bot", "list_items", "default"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec, err := eval.EvaluateAgent(ctx, AgentAuthRequest{
				Actor:      tc.actor,
				Action:     tc.action,
				Confidence: 0.95,
			})
			require.NoError(t, err)
			assert.Equal(t, tc.wantRule, dec.MatchedRule)
		})
	}

	// Human Evaluate also sets MatchedRule.
	dec, err := eval.Evaluate(ctx, AuthRequest{UserID: "alice", Action: "read_order"})
	require.NoError(t, err)
	assert.Equal(t, "allow-reads", dec.MatchedRule)

	dec, err = eval.Evaluate(ctx, AuthRequest{UserID: "alice", Action: "list_items"})
	require.NoError(t, err)
	assert.Equal(t, "default", dec.MatchedRule)
}

func TestMatchedRule_Rego(t *testing.T) {
	dir := t.TempDir()
	regoPath := filepath.Join(dir, "policy.rego")
	regoSrc := `package lelu

authz = {"allowed": false, "reason": "blocked by rego", "matched_rule": "rego-block-delete"} {
	input.action == "delete_db"
} else = {"allowed": true, "reason": "allowed by rego", "rule": "rego-allow-read"} {
	input.action == "read_db"
} else = {"allowed": false, "reason": "default deny"}
`
	require.NoError(t, os.WriteFile(regoPath, []byte(regoSrc), 0o600))

	eval := New()
	require.NoError(t, eval.LoadRegoPolicy(regoPath, "data.lelu.authz"))
	ctx := context.Background()

	dec, err := eval.EvaluateAgent(ctx, AgentAuthRequest{Actor: "bot", Action: "delete_db", Confidence: 0.95})
	require.NoError(t, err)
	assert.False(t, dec.Allowed)
	assert.Equal(t, "rego-block-delete", dec.MatchedRule)

	dec, err = eval.EvaluateAgent(ctx, AgentAuthRequest{Actor: "bot", Action: "read_db", Confidence: 0.95})
	require.NoError(t, err)
	assert.True(t, dec.Allowed)
	assert.Equal(t, "rego-allow-read", dec.MatchedRule)

	dec, err = eval.EvaluateAgent(ctx, AgentAuthRequest{Actor: "bot", Action: "unknown", Confidence: 0.95})
	require.NoError(t, err)
	assert.False(t, dec.Allowed)
	assert.Equal(t, "default", dec.MatchedRule)
}
