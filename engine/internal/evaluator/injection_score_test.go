package evaluator

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Tests for #217: policy sees the prompt-injection screen's score as
// injection_score.

func TestWhen_InjectionScore(t *testing.T) {
	e := loadWhen(t, "human_review", `context.injection_score > 0.2`)

	d := evalAgent(t, e, AgentAuthRequest{Confidence: 0.99, InjectionScore: 0.3})
	assert.True(t, d.RequiresHumanReview)
	assert.Equal(t, "conditional-rule", d.Reason)

	d = evalAgent(t, e, AgentAuthRequest{Confidence: 0.99})
	assert.False(t, d.RequiresHumanReview, "no score is 0")
}

func TestWhen_InjectionScoreZeroOnHumanPath(t *testing.T) {
	e := loadWhen(t, "allow", `context.injection_score == 0.0`)
	d, err := e.Evaluate(context.Background(), AuthRequest{UserID: "alice", Action: "refund_view"})
	require.NoError(t, err)
	assert.True(t, d.Allowed)
}

func TestRego_InjectionScore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.rego")
	require.NoError(t, os.WriteFile(path, []byte(`package lelu

import rego.v1

default authz := {"allowed": true, "reason": "ok"}

authz := {"allowed": false, "requires_human_review": true, "reason": "possible injection"} if {
	input.injection_score > 0.2
}
`), 0o600))
	e := New()
	require.NoError(t, e.LoadRegoPolicy(path, "data.lelu.authz"))

	d, err := e.EvaluateAgent(context.Background(), AgentAuthRequest{Actor: "a", Action: "wire_transfer", Confidence: 1, InjectionScore: 0.3})
	require.NoError(t, err)
	assert.True(t, d.RequiresHumanReview)
	assert.Equal(t, "possible injection", d.Reason)

	d, err = e.EvaluateAgent(context.Background(), AgentAuthRequest{Actor: "a", Action: "wire_transfer", Confidence: 1, InjectionScore: 0.1})
	require.NoError(t, err)
	assert.True(t, d.Allowed)
}

func TestCedar_InjectionScore(t *testing.T) {
	e := loadTestCedar(t, `
@id("no-suspicious-transfers")
forbid (principal, action == Action::"wire_transfer", resource)
when { context.injection_score.greaterThan(decimal("0.2")) };

permit (principal, action, resource);
`)
	ctx := context.Background()
	for _, tc := range []struct {
		score   float64
		allowed bool
	}{{0, true}, {0.1, true}, {0.2, true}, {0.3, false}, {1, false}} {
		d, err := e.EvaluateAgent(ctx, AgentAuthRequest{Action: "wire_transfer", Confidence: 0.95, InjectionScore: tc.score})
		require.NoError(t, err)
		assert.Equal(t, tc.allowed, d.Allowed, "score %v: %s", tc.score, d.Reason)
	}

	h, err := e.Evaluate(ctx, AuthRequest{UserID: "alice", Action: "wire_transfer"})
	require.NoError(t, err)
	assert.True(t, h.Allowed, "humans get 0.0, not a missing attribute")
}
