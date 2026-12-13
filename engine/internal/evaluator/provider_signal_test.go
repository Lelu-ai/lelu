package evaluator

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Tests for #253: policy can require that confidence came from a provider
// signal (confidence_signal) rather than a self-reported number.

func TestWhen_ProviderSignalPresent(t *testing.T) {
	e := loadWhen(t, "human_review", `!context.provider_signal_present`)

	// Self-reported confidence: the rule applies and holds the call.
	d := evalAgent(t, e, AgentAuthRequest{Confidence: 0.99})
	assert.True(t, d.RequiresHumanReview, "self-reported confidence must go to review")
	assert.Equal(t, "conditional-rule", d.Reason)

	// Provider signal: the rule does not apply and the fallback decides.
	d = evalAgent(t, e, AgentAuthRequest{Confidence: 0.99, ProviderSignalPresent: true})
	assert.False(t, d.RequiresHumanReview)
	assert.Equal(t, "fallback-deny", d.Reason)
}

func TestWhen_ProviderSignalPresentFalseOnHumanPath(t *testing.T) {
	e := loadWhen(t, "allow", `context.provider_signal_present`)
	d, err := e.Evaluate(context.Background(), AuthRequest{UserID: "alice", Action: "refund_view"})
	require.NoError(t, err)
	assert.False(t, d.Allowed, "the human path never has a provider signal")
}

func TestRego_ProviderSignalPresent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.rego")
	require.NoError(t, os.WriteFile(path, []byte(`package lelu

import rego.v1

default authz := {"allowed": false, "requires_human_review": true, "reason": "needs a provider signal"}

authz := {"allowed": true, "reason": "provider signal present"} if {
	input.provider_signal_present
}
`), 0o600))
	e := New()
	require.NoError(t, e.LoadRegoPolicy(path, "data.lelu.authz"))

	d, err := e.EvaluateAgent(context.Background(), AgentAuthRequest{Actor: "a", Action: "wire_transfer", Confidence: 0.9})
	require.NoError(t, err)
	assert.False(t, d.Allowed)
	assert.True(t, d.RequiresHumanReview)

	d, err = e.EvaluateAgent(context.Background(), AgentAuthRequest{Actor: "a", Action: "wire_transfer", Confidence: 0.9, ProviderSignalPresent: true})
	require.NoError(t, err)
	assert.True(t, d.Allowed)
	assert.Equal(t, "provider signal present", d.Reason)
}
