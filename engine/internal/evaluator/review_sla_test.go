package evaluator

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// #382: review_sla on a human_review rule.

func slaPolicy(decision, sla string) string {
	return fmt.Sprintf(`
version: "1.0"
rules:
  - id: payments
    match: "pay_*"
    decision: %s
    review_sla: %q
    reason: payments need a person
roles: {}
agent_scopes: {}
`, decision, sla)
}

func TestReviewSLA_OnDecision(t *testing.T) {
	e := New()
	require.NoError(t, e.LoadPolicyBytes([]byte(slaPolicy("human_review", "30m"))))
	d, err := e.EvaluateAgent(context.Background(), AgentAuthRequest{Actor: "bot", Action: "pay_invoice", Confidence: 1})
	require.NoError(t, err)
	assert.True(t, d.RequiresHumanReview)
	assert.Equal(t, 30*time.Minute, d.ReviewSLA)
}

func TestReviewSLA_Validation(t *testing.T) {
	for _, tt := range []struct{ decision, sla, want string }{
		{"deny", "30m", "only applies to decision human_review"},
		{"human_review", "soon", "must be a duration"},
		{"human_review", "30s", "must be a duration"},
		{"human_review", "168h", "must be a duration"},
		{"human_review", "-5m", "must be a duration"},
	} {
		err := New().LoadPolicyBytes([]byte(slaPolicy(tt.decision, tt.sla)))
		require.Error(t, err, "%s %s", tt.decision, tt.sla)
		assert.Contains(t, err.Error(), tt.want)
	}
	require.NoError(t, New().LoadPolicyBytes([]byte(slaPolicy("human_review", "1m"))))
	require.NoError(t, New().LoadPolicyBytes([]byte(slaPolicy("human_review", "167h"))))
}
