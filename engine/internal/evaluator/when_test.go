package evaluator

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Tests for #143: a `when:` CEL condition on top-level rules.

// whenPolicy builds a policy whose first rule carries the given decision and
// condition, followed by a catch-all deny so a skipped rule is visible.
func whenPolicy(decision, when string) string {
	extra := ""
	if decision == "compute" {
		extra = "\n    safe_tool: refund_sandbox"
	}
	return fmt.Sprintf(`
version: "1.0"
rules:
  - id: conditional
    match: "refund*"
    when: %q
    decision: %s
    reason: conditional-rule%s
  - id: fallback
    match: "*"
    decision: deny
    reason: fallback-deny
roles: {}
agent_scopes: {}
`, when, decision, extra)
}

func loadWhen(t *testing.T, decision, when string) *Evaluator {
	t.Helper()
	e := New()
	require.NoError(t, e.LoadPolicyBytes([]byte(whenPolicy(decision, when))))
	return e
}

func evalAgent(t *testing.T, e *Evaluator, req AgentAuthRequest) *Decision {
	t.Helper()
	if req.Action == "" {
		req.Action = "refund_payment"
	}
	if req.Actor == "" {
		req.Actor = "billing_bot"
	}
	d, err := e.EvaluateAgent(context.Background(), req)
	require.NoError(t, err)
	return d
}

func TestWhen_RejectedAtLoad(t *testing.T) {
	tests := []struct {
		name, when, wantErr string
	}{
		{"does not compile", "args.amount >", "does not compile"},
		{"unknown variable", "request.amount > 5", "does not compile"},
		{"not a bool", `action + "x"`, "must return a bool"},
		{"too long", "true && " + strings.Repeat("true && ", 300) + "true", "the limit is"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := New().LoadPolicyBytes([]byte(whenPolicy("deny", tt.when)))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
			assert.Contains(t, err.Error(), `"conditional"`, "the error names the rule")
		})
	}
}

func TestWhen_RejectedPolicyKeepsThePreviousOne(t *testing.T) {
	e := loadWhen(t, "allow", "args.amount < 10")
	before := e.PolicyDigest()
	require.Error(t, e.LoadPolicyBytes([]byte(whenPolicy("allow", "args.amount <"))))
	assert.Equal(t, before, e.PolicyDigest())
}

func TestWhen_TrueAppliesFalseFallsThrough(t *testing.T) {
	e := loadWhen(t, "human_review", `args.amount > 500 && !args.recipient.endsWith("@corp.com")`)

	d := evalAgent(t, e, AgentAuthRequest{Args: map[string]interface{}{"amount": 900.0, "recipient": "x@gmail.com"}})
	assert.True(t, d.RequiresHumanReview)
	assert.Equal(t, "conditional-rule", d.Reason)

	// JSON numbers arrive as float64; an int literal in the rule still compares.
	d = evalAgent(t, e, AgentAuthRequest{Args: map[string]interface{}{"amount": 100.0, "recipient": "x@gmail.com"}})
	assert.False(t, d.RequiresHumanReview)
	assert.Equal(t, "fallback-deny", d.Reason)

	d = evalAgent(t, e, AgentAuthRequest{Args: map[string]interface{}{"amount": 900, "recipient": "ops@corp.com"}})
	assert.Equal(t, "fallback-deny", d.Reason)
}

func TestWhen_OnlyRunsWhenMatchHolds(t *testing.T) {
	e := loadWhen(t, "deny", "true")
	d := evalAgent(t, e, AgentAuthRequest{Action: "view_invoice"})
	assert.Equal(t, "fallback-deny", d.Reason, "match failed, so the condition is irrelevant")
}

// A missing key is the common runtime error. It must never loosen a decision.
func TestWhen_EvaluationErrorResolvesStrict(t *testing.T) {
	noAmount := AgentAuthRequest{Args: map[string]interface{}{"recipient": "x@gmail.com"}}

	t.Run("deny rule applies", func(t *testing.T) {
		d := evalAgent(t, loadWhen(t, "deny", "args.amount > 500"), noAmount)
		assert.False(t, d.Allowed)
		assert.Contains(t, d.Reason, "conditional-rule")
		assert.Contains(t, d.Reason, "could not be evaluated")
	})
	t.Run("review rule applies", func(t *testing.T) {
		d := evalAgent(t, loadWhen(t, "human_review", "args.amount > 500"), noAmount)
		assert.True(t, d.RequiresHumanReview)
		assert.Contains(t, d.Reason, "could not be evaluated")
	})
	t.Run("allow rule does not apply", func(t *testing.T) {
		d := evalAgent(t, loadWhen(t, "allow", "args.amount < 500"), noAmount)
		assert.False(t, d.Allowed)
		assert.Equal(t, "fallback-deny", d.Reason)
	})
	t.Run("compute rule denies", func(t *testing.T) {
		d := evalAgent(t, loadWhen(t, "compute", "args.amount > 500"), noAmount)
		assert.False(t, d.Allowed)
		assert.False(t, d.Compute)
		assert.Empty(t, d.SafeTool)
		assert.Contains(t, d.Reason, "could not be evaluated")
	})
	t.Run("no args at all", func(t *testing.T) {
		d := evalAgent(t, loadWhen(t, "deny", "args.amount > 500"), AgentAuthRequest{})
		assert.Contains(t, d.Reason, "could not be evaluated")
	})
	t.Run("type mismatch", func(t *testing.T) {
		d := evalAgent(t, loadWhen(t, "deny", "args.amount > 500"),
			AgentAuthRequest{Args: map[string]interface{}{"amount": "lots"}})
		assert.Contains(t, d.Reason, "could not be evaluated")
	})
	t.Run("non-bool result", func(t *testing.T) {
		d := evalAgent(t, loadWhen(t, "allow", "args.flag"),
			AgentAuthRequest{Args: map[string]interface{}{"flag": "yes"}})
		assert.Equal(t, "fallback-deny", d.Reason)
	})
}

func TestWhen_HasTreatsMissingKeyAsFalse(t *testing.T) {
	e := loadWhen(t, "deny", "has(args.amount) && args.amount > 500")
	d := evalAgent(t, e, AgentAuthRequest{})
	assert.Equal(t, "fallback-deny", d.Reason)
	assert.NotContains(t, d.Reason, "could not be evaluated")
}

func TestWhen_CostLimit(t *testing.T) {
	items := make([]interface{}, 300)
	for i := range items {
		items[i] = float64(i)
	}
	// 300 × 300 comparisons is well over the cost limit.
	expr := "args.items.all(x, args.items.all(y, x != y || x == y))"

	d := evalAgent(t, loadWhen(t, "deny", expr), AgentAuthRequest{Args: map[string]interface{}{"items": items}})
	assert.False(t, d.Allowed)
	assert.Contains(t, d.Reason, "could not be evaluated")
	assert.Contains(t, strings.ToLower(d.Reason), "cost")

	d = evalAgent(t, loadWhen(t, "allow", expr), AgentAuthRequest{Args: map[string]interface{}{"items": items}})
	assert.Equal(t, "fallback-deny", d.Reason, "an allow rule over the cost limit grants nothing")
}

func TestWhen_SeesActorAndContext(t *testing.T) {
	e := loadWhen(t, "allow",
		`actor == "billing_bot" && action == "refund_payment" && context.confidence >= 0.9 && `+
			`context.acting_for == "user_42" && context.scope == "billing" && context.tenant_id == "t1" && `+
			`context.resource.region == "eu"`)
	req := AgentAuthRequest{
		TenantID: "t1", Confidence: 0.95, ActingFor: "user_42", Scope: "billing",
		Resource: map[string]string{"region": "eu"},
	}
	assert.True(t, evalAgent(t, e, req).Allowed)

	req.Confidence = 0.5
	assert.False(t, evalAgent(t, e, req).Allowed)
}

func TestWhen_HumanPath(t *testing.T) {
	e := loadWhen(t, "allow", `actor == "alice" && context.resource.team == "billing"`)
	d, err := e.Evaluate(context.Background(), AuthRequest{UserID: "alice", Action: "refund_view", Resource: map[string]string{"team": "billing"}})
	require.NoError(t, err)
	assert.True(t, d.Allowed)

	d, err = e.Evaluate(context.Background(), AuthRequest{UserID: "bob", Action: "refund_view"})
	require.NoError(t, err)
	assert.False(t, d.Allowed)
}

// The shipped sample does what its comments say.
func TestWhen_ShippedSample(t *testing.T) {
	e := New()
	require.NoError(t, e.LoadPolicy("../../../config/argument-conditions.yaml"))
	bot := func(action string, args map[string]interface{}) *Decision {
		return evalAgent(t, e, AgentAuthRequest{Actor: "support_bot", Action: action, Confidence: 0.95, Args: args})
	}

	assert.True(t, bot("refund_payment", map[string]interface{}{"amount": 900.0, "recipient": "a@gmail.com"}).RequiresHumanReview)
	assert.True(t, bot("refund_payment", map[string]interface{}{"amount": 20.0, "recipient": "a@gmail.com"}).Allowed)

	d := bot("query_database", map[string]interface{}{"database": "prod"})
	assert.False(t, d.Allowed)
	assert.Contains(t, d.Reason, "production database")
	assert.True(t, bot("query_database", map[string]interface{}{"database": "staging"}).Allowed)
	assert.True(t, bot("view_orders", nil).Allowed, "has() keeps a call with no database argument out of the prod rule")

	assert.False(t, bot("send_email", map[string]interface{}{"to": "a@gmail.com"}).Allowed)
	assert.True(t, bot("send_email", map[string]interface{}{"to": "a@corp.com"}).Allowed)
	d = bot("send_email", nil)
	assert.False(t, d.Allowed, "an email with no recipient is denied, not let through")
	assert.Contains(t, d.Reason, "could not be evaluated")
}

func TestWhen_RuleWithoutConditionUnchanged(t *testing.T) {
	e := New()
	require.NoError(t, e.LoadPolicyBytes([]byte(`
version: "1.0"
rules:
  - id: plain
    match: "refund*"
    decision: human_review
roles: {}
agent_scopes: {}
`)))
	d := evalAgent(t, e, AgentAuthRequest{})
	assert.True(t, d.RequiresHumanReview)
}
