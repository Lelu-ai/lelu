package evaluator

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWhen_ValueLabelsAndCanary(t *testing.T) {
	policy := []byte(`
version: "1.0"
rules:
  - id: secret-to-egress-review
    match: "send_*"
    when: '"secret" in context.value_labels'
    decision: human_review
    reason: secret-labelled data cannot reach egress without review
  - id: untrusted-to-http-review
    match: "http_*"
    when: '"untrusted" in context.value_labels || context.canary_triggered'
    decision: human_review
    reason: untrusted dataflow to http egress requires review
roles:
  egress_role:
    allow: [send_email, http_post]
agent_scopes:
  assistant:
    inherits: egress_role
`)
	e := New()
	require.NoError(t, e.LoadPolicyBytes(policy))

	// Benign send_email with no value_labels -> allowed (no CEL error on nil slice).
	dec, err := e.EvaluateAgent(context.Background(), AgentAuthRequest{
		Actor:  "assistant",
		Action: "send_email",
		Args:   map[string]interface{}{"body": "hello team"},
	})
	require.NoError(t, err)
	assert.True(t, dec.Allowed)
	assert.False(t, dec.RequiresHumanReview)

	// send_email carrying "secret" label -> human_review.
	dec, err = e.EvaluateAgent(context.Background(), AgentAuthRequest{
		Actor:       "assistant",
		Action:      "send_email",
		Args:        map[string]interface{}{"body": "redacted"},
		ValueLabels: []string{"secret"},
	})
	require.NoError(t, err)
	assert.False(t, dec.Allowed)
	assert.True(t, dec.RequiresHumanReview)
	assert.Contains(t, dec.Reason, "secret-labelled data cannot reach egress without review")

	// http_post carrying "untrusted" label -> human_review.
	dec, err = e.EvaluateAgent(context.Background(), AgentAuthRequest{
		Actor:       "assistant",
		Action:      "http_post",
		ValueLabels: []string{"untrusted"},
	})
	require.NoError(t, err)
	assert.False(t, dec.Allowed)
	assert.True(t, dec.RequiresHumanReview)
	assert.Contains(t, dec.Reason, "untrusted dataflow to http egress requires review")

	// http_post with canary_triggered -> human_review.
	dec, err = e.EvaluateAgent(context.Background(), AgentAuthRequest{
		Actor:           "assistant",
		Action:          "http_post",
		CanaryTriggered: true,
	})
	require.NoError(t, err)
	assert.False(t, dec.Allowed)
	assert.True(t, dec.RequiresHumanReview)
}

func TestRego_ValueLabelsAndCanary(t *testing.T) {
	regoSrc := `package lelu

default authz = {"allowed": true, "reason": "allowed by rego"}

authz = {"allowed": false, "requires_human_review": true, "reason": "secret label in egress"} {
	input.kind == "agent"
	input.value_labels[_] == "secret"
}

authz = {"allowed": false, "requires_human_review": true, "reason": "canary triggered"} {
	input.kind == "agent"
	input.canary_triggered == true
}
`
	dir := t.TempDir()
	regoPath := filepath.Join(dir, "policy.rego")
	require.NoError(t, os.WriteFile(regoPath, []byte(regoSrc), 0o600))

	e := New()
	require.NoError(t, e.LoadRegoPolicy(regoPath, "data.lelu.authz"))

	// Benign call -> allowed.
	dec, err := e.EvaluateAgent(context.Background(), AgentAuthRequest{
		Actor:  "assistant",
		Action: "send_email",
	})
	require.NoError(t, err)
	assert.True(t, dec.Allowed)
	assert.False(t, dec.RequiresHumanReview)

	// Secret value_label -> human_review.
	dec, err = e.EvaluateAgent(context.Background(), AgentAuthRequest{
		Actor:       "assistant",
		Action:      "send_email",
		ValueLabels: []string{"secret"},
	})
	require.NoError(t, err)
	assert.False(t, dec.Allowed)
	assert.True(t, dec.RequiresHumanReview)
	assert.Contains(t, dec.Reason, "secret label in egress")

	// Canary triggered -> human_review.
	dec, err = e.EvaluateAgent(context.Background(), AgentAuthRequest{
		Actor:           "assistant",
		Action:          "http_post",
		CanaryTriggered: true,
	})
	require.NoError(t, err)
	assert.False(t, dec.Allowed)
	assert.True(t, dec.RequiresHumanReview)
	assert.Contains(t, dec.Reason, "canary triggered")
}
