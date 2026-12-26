package evaluator

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Tests for #378: policy can tell a lower-assurance consistency signal apart
// from log-probs through confidence_source.

func TestWhen_ConfidenceSource(t *testing.T) {
	e := loadWhen(t, "human_review", `context.confidence_source == "consistency"`)

	d := evalAgent(t, e, AgentAuthRequest{Confidence: 0.99, ConfidenceSource: "consistency"})
	assert.True(t, d.RequiresHumanReview, "a consistency signal must match the rule")
	assert.Equal(t, "conditional-rule", d.Reason)

	d = evalAgent(t, e, AgentAuthRequest{Confidence: 0.99, ProviderSignalPresent: true, ConfidenceSource: "logprobs"})
	assert.False(t, d.RequiresHumanReview)
	assert.Equal(t, "fallback-deny", d.Reason)
}

// A consistency signal is not a provider signal: a rule that requires one
// still holds the call.
func TestWhen_ConsistencyIsNotAProviderSignal(t *testing.T) {
	e := loadWhen(t, "human_review", `!context.provider_signal_present`)
	d := evalAgent(t, e, AgentAuthRequest{Confidence: 1, ConfidenceSource: "consistency"})
	assert.True(t, d.RequiresHumanReview)
}

// Callers that predate confidence_source get a value implied by
// provider_signal_present.
func TestWhen_ConfidenceSourceDefaults(t *testing.T) {
	e := loadWhen(t, "human_review", `context.confidence_source == "self_reported"`)
	d := evalAgent(t, e, AgentAuthRequest{Confidence: 0.99})
	assert.True(t, d.RequiresHumanReview)

	e = loadWhen(t, "human_review", `context.confidence_source == "logprobs"`)
	d = evalAgent(t, e, AgentAuthRequest{Confidence: 0.99, ProviderSignalPresent: true})
	assert.True(t, d.RequiresHumanReview)
}

func TestWhen_ConfidenceSourceNoneOnHumanPath(t *testing.T) {
	e := loadWhen(t, "allow", `context.confidence_source == "none"`)
	d, err := e.Evaluate(context.Background(), AuthRequest{UserID: "alice", Action: "refund_view"})
	require.NoError(t, err)
	assert.True(t, d.Allowed)
}

func TestRego_ConfidenceSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.rego")
	require.NoError(t, os.WriteFile(path, []byte(`package lelu

import rego.v1

default authz := {"allowed": true, "reason": "ok"}

authz := {"allowed": false, "requires_human_review": true, "reason": "consistency needs a human"} if {
	input.confidence_source == "consistency"
}
`), 0o600))
	e := New()
	require.NoError(t, e.LoadRegoPolicy(path, "data.lelu.authz"))

	d, err := e.EvaluateAgent(context.Background(), AgentAuthRequest{Actor: "a", Action: "wire_transfer", Confidence: 1, ConfidenceSource: "consistency"})
	require.NoError(t, err)
	assert.True(t, d.RequiresHumanReview)
	assert.Equal(t, "consistency needs a human", d.Reason)

	d, err = e.EvaluateAgent(context.Background(), AgentAuthRequest{Actor: "a", Action: "wire_transfer", Confidence: 1, ProviderSignalPresent: true})
	require.NoError(t, err)
	assert.True(t, d.Allowed)
}

func TestWhen_ObservedConfidenceRequired(t *testing.T) {
	e := loadWhen(t, "human_review", `context.confidence_source != "observed"`)

	d := evalAgent(t, e, AgentAuthRequest{Confidence: 0.99, ProviderSignalPresent: true, ConfidenceSource: "logprobs"})
	assert.True(t, d.RequiresHumanReview, "caller-submitted logprobs must not satisfy observed")

	d = evalAgent(t, e, AgentAuthRequest{Confidence: 0.99, ConfidenceSource: "self_reported"})
	assert.True(t, d.RequiresHumanReview, "self_reported must not satisfy observed")

	d = evalAgent(t, e, AgentAuthRequest{Confidence: 0.99, ProviderSignalPresent: true, ConfidenceSource: "observed"})
	assert.False(t, d.RequiresHumanReview, "observed must satisfy the rule")
	assert.Equal(t, "fallback-deny", d.Reason)
}

func TestRego_ObservedConfidenceRequired(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.rego")
	require.NoError(t, os.WriteFile(path, []byte(`package lelu

import rego.v1

default authz := {"allowed": false, "requires_human_review": true, "reason": "observed confidence required"}

authz := {"allowed": true, "reason": "ok"} if {
	input.confidence_source == "observed"
}
`), 0o600))
	e := New()
	require.NoError(t, e.LoadRegoPolicy(path, "data.lelu.authz"))

	d, err := e.EvaluateAgent(context.Background(), AgentAuthRequest{Actor: "a", Action: "wire_transfer", Confidence: 0.99, ProviderSignalPresent: true, ConfidenceSource: "logprobs"})
	require.NoError(t, err)
	assert.False(t, d.Allowed)
	assert.True(t, d.RequiresHumanReview)

	d, err = e.EvaluateAgent(context.Background(), AgentAuthRequest{Actor: "a", Action: "wire_transfer", Confidence: 0.99, ProviderSignalPresent: true, ConfidenceSource: "observed"})
	require.NoError(t, err)
	assert.True(t, d.Allowed)
}
