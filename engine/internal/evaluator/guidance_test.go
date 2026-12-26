package evaluator

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPatternRule_DenyGuidance(t *testing.T) {
	ev := New()
	err := ev.LoadPolicyBytes([]byte(`
version: "1.0"
rules:
  - id: deny-force-push
    match: "*force*"
    decision: deny
    reason: "Force push rewrites shared history."
    guidance: "Push to a new branch and open a pull request instead."
  - id: deny-wipe
    match: "*wipe*"
    decision: deny
    reason: "Wipe is forbidden."
roles:
  dev:
    allow: ["*"]
agent_scopes:
  coder:
    inherits: dev
`))
	require.NoError(t, err)

	ctx := context.Background()

	// Agent path: deny with guidance.
	dec, err := ev.EvaluateAgent(ctx, AgentAuthRequest{
		Actor:      "coder",
		Action:     "git_force_push",
		Confidence: 0.99,
	})
	require.NoError(t, err)
	assert.False(t, dec.Allowed)
	assert.False(t, dec.RequiresHumanReview)
	assert.Equal(t, "Force push rewrites shared history.", dec.Reason)
	assert.Equal(t, "Push to a new branch and open a pull request instead.", dec.Guidance)

	// Human path: deny with guidance.
	hdec, err := ev.Evaluate(ctx, AuthRequest{
		UserID: "alice",
		Action: "git_force_push",
	})
	require.NoError(t, err)
	assert.False(t, hdec.Allowed)
	assert.Equal(t, "Push to a new branch and open a pull request instead.", hdec.Guidance)

	// Deny without guidance omits the JSON field.
	noGuide, err := ev.EvaluateAgent(ctx, AgentAuthRequest{
		Actor:      "coder",
		Action:     "wipe_disk",
		Confidence: 0.99,
	})
	require.NoError(t, err)
	assert.False(t, noGuide.Allowed)
	assert.Empty(t, noGuide.Guidance)
	raw, err := json.Marshal(noGuide)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "guidance")
}

func TestPatternRule_GuidanceValidation(t *testing.T) {
	for _, decision := range []string{"allow", "human_review", "compute"} {
		t.Run(decision, func(t *testing.T) {
			extra := ""
			if decision == "compute" {
				extra = "\n    safe_tool: read_file"
			}
			policy := `
version: "1.0"
rules:
  - id: bad-guidance
    match: "foo"
    decision: ` + decision + extra + `
    guidance: "Do something else."
`
			ev := New()
			err := ev.LoadPolicyBytes([]byte(policy))
			require.Error(t, err)
			assert.Contains(t, err.Error(), "guidance only applies to decision deny")
		})
	}
}

func TestRego_DenyGuidance(t *testing.T) {
	dir := t.TempDir()
	regoPath := filepath.Join(dir, "policy.rego")
	regoSrc := `package lelu
import rego.v1

authz := {
	"allowed": false,
	"reason": "Direct SQL is blocked.",
	"guidance": "Use the read-only reporting API instead.",
} if {
	input.action == "run_sql"
} else := {
	"allowed": true,
	"reason": "allowed",
	"guidance": "ignored on allow",
} if {
	input.action == "get_report"
} else := {
	"allowed": false,
	"requires_human_review": true,
	"reason": "needs review",
	"guidance": "ignored on review",
}
`
	require.NoError(t, os.WriteFile(regoPath, []byte(regoSrc), 0o600))

	ev := New()
	require.NoError(t, ev.LoadRegoPolicy(regoPath, "data.lelu.authz"))

	ctx := context.Background()

	denied, err := ev.EvaluateAgent(ctx, AgentAuthRequest{Actor: "bot", Action: "run_sql", Confidence: 0.95})
	require.NoError(t, err)
	assert.False(t, denied.Allowed)
	assert.Equal(t, "Use the read-only reporting API instead.", denied.Guidance)

	allowed, err := ev.EvaluateAgent(ctx, AgentAuthRequest{Actor: "bot", Action: "get_report", Confidence: 0.95})
	require.NoError(t, err)
	assert.True(t, allowed.Allowed)
	assert.Empty(t, allowed.Guidance)

	review, err := ev.EvaluateAgent(ctx, AgentAuthRequest{Actor: "bot", Action: "other", Confidence: 0.95})
	require.NoError(t, err)
	assert.True(t, review.RequiresHumanReview)
	assert.Empty(t, review.Guidance)
}
