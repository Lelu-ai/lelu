package evaluator

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const testCedarPolicy = `
@id("reads")
@reason("reads are fine")
permit (principal, action, resource)
when { context.action_normalized like "read_*" || context.action_normalized like "get_*" };

@id("small-refunds")
permit (principal == Agent::"billing_bot", action == Action::"refund_payment", resource)
when { context.args has amount && context.args.amount <= 100 && context.confidence.greaterThanOrEqual(decimal("0.8")) };

@id("big-refunds")
@decision("human_review")
@reason("big refunds need a human")
@approvals_required("2")
@review_sla("30m")
permit (principal == Agent::"billing_bot", action == Action::"refund_payment", resource)
when { context.args has amount && context.args.amount > 100 };

@id("export-redirect")
@decision("compute")
@safe_tool("export_masked")
@safe_args("{\"mask\": true}")
permit (principal, action == Action::"export_customers", resource);

@id("no-deletes")
@reason("deletes are never allowed")
forbid (principal, action, resource)
when { context.action_normalized like "*delete*" };

@id("signal-required")
forbid (principal, action == Action::"wire_transfer", resource)
unless { context.provider_signal_present };

permit (principal, action == Action::"wire_transfer", resource);

@id("invoices")
permit (principal == User::"alice", action == Action::"view_invoice", resource)
when { resource has type && resource.type == "invoice" };
`

func loadTestCedar(t *testing.T, src string) *Evaluator {
	t.Helper()
	path := filepath.Join(t.TempDir(), "policy.cedar")
	require.NoError(t, os.WriteFile(path, []byte(src), 0o600))
	e := New()
	require.NoError(t, e.LoadCedarPolicy(path))
	return e
}

func agentReq(actor, action string, args map[string]interface{}) AgentAuthRequest {
	return AgentAuthRequest{Actor: actor, Action: action, Args: args, Confidence: 0.95}
}

func TestCedar_Decisions(t *testing.T) {
	e := loadTestCedar(t, testCedarPolicy)
	ctx := context.Background()

	d, err := e.EvaluateAgent(ctx, agentReq("any", "getCustomer", nil))
	require.NoError(t, err)
	require.True(t, d.Allowed)
	require.Equal(t, "reads are fine", d.Reason)
	require.Equal(t, 0.95, d.ConfidenceUsed)
	require.NotEmpty(t, d.PolicyDigest)
	require.Equal(t, e.PolicyDigest(), d.PolicyDigest)

	// Integer and fractional amounts: 20 is a Long, 20.5 a decimal, which
	// Cedar's <= rejects, so that request errors and is denied.
	d, _ = e.EvaluateAgent(ctx, agentReq("billing_bot", "refund_payment", map[string]interface{}{"amount": json.Number("20")}))
	require.True(t, d.Allowed, d.Reason)
	require.Contains(t, d.Reason, `"small-refunds"`)
	d, _ = e.EvaluateAgent(ctx, agentReq("billing_bot", "refund_payment", map[string]interface{}{"amount": 20.5}))
	require.False(t, d.Allowed)
	require.Contains(t, d.Reason, "could not be evaluated")

	// Low confidence: the small-refunds permit does not hold, nothing else permits.
	low := agentReq("billing_bot", "refund_payment", map[string]interface{}{"amount": 20.0})
	low.Confidence = 0.5
	d, _ = e.EvaluateAgent(ctx, low)
	require.False(t, d.Allowed)
	require.Contains(t, d.Reason, "no cedar policy permits")

	d, _ = e.EvaluateAgent(ctx, agentReq("billing_bot", "refund_payment", map[string]interface{}{"amount": 5000}))
	require.False(t, d.Allowed)
	require.True(t, d.RequiresHumanReview)
	require.Equal(t, "big refunds need a human", d.Reason)
	require.Equal(t, 2, d.ApprovalsRequired)
	require.Equal(t, 30*time.Minute, d.ReviewSLA)

	d, _ = e.EvaluateAgent(ctx, agentReq("any", "export_customers", nil))
	require.True(t, d.Allowed)
	require.True(t, d.Compute)
	require.Equal(t, "export_masked", d.SafeTool)
	require.Equal(t, map[string]interface{}{"mask": true}, d.SafeArgs)

	// Forbid beats the reads permit, and matches lookalike spellings through
	// the normalized action.
	for _, action := range []string{"read_and_delete", "DeleteUser"} {
		d, _ = e.EvaluateAgent(ctx, agentReq("any", action, nil))
		require.False(t, d.Allowed, action)
		require.Equal(t, "deletes are never allowed", d.Reason)
	}

	d, _ = e.EvaluateAgent(ctx, agentReq("any", "wire_transfer", nil))
	require.False(t, d.Allowed)
	require.Contains(t, d.Reason, `"signal-required"`)
	signed := agentReq("any", "wire_transfer", nil)
	signed.ProviderSignalPresent = true
	d, _ = e.EvaluateAgent(ctx, signed)
	require.True(t, d.Allowed)
	require.Contains(t, d.Reason, `"policy6"`, "a policy without @id is named by its position")

	h, err := e.Evaluate(ctx, AuthRequest{UserID: "alice", Action: "view_invoice", Resource: map[string]string{"type": "invoice"}})
	require.NoError(t, err)
	require.True(t, h.Allowed, h.Reason)
	h, _ = e.Evaluate(ctx, AuthRequest{UserID: "alice", Action: "view_invoice", Resource: map[string]string{"type": "receipt"}})
	require.False(t, h.Allowed)
	h, _ = e.Evaluate(ctx, AuthRequest{UserID: "bob", Action: "view_invoice", Resource: map[string]string{"type": "invoice"}})
	require.False(t, h.Allowed)
}

func TestCedar_PolicyScopeIsPrincipal(t *testing.T) {
	e := loadTestCedar(t, `permit (principal == Agent::"billing_bot", action, resource) when { context.actor == "agent-123" };`)
	req := agentReq("agent-123", "anything", nil)
	req.PolicyScope = "billing_bot"
	d, _ := e.EvaluateAgent(context.Background(), req)
	require.True(t, d.Allowed, d.Reason)
}

func TestCedar_ErrorInForbidDenies(t *testing.T) {
	// The forbid reads an argument that is not there. Cedar alone would skip
	// it and let the permit allow; Lelu denies.
	e := loadTestCedar(t, `
permit (principal, action, resource);
forbid (principal, action, resource) when { context.args.amount > 10 };
`)
	d, _ := e.EvaluateAgent(context.Background(), agentReq("bot", "pay", nil))
	require.False(t, d.Allowed)
	require.Contains(t, d.Reason, "could not be evaluated")
}

func TestCedar_LoadErrors(t *testing.T) {
	cases := map[string]string{
		"syntax":              `permit (principal, action, resource`,
		"empty":               `// nothing`,
		"bad decision":        `@decision("human-review") permit (principal, action, resource);`,
		"forbid review":       `@decision("human_review") forbid (principal, action, resource);`,
		"compute no tool":     `@decision("compute") permit (principal, action, resource);`,
		"bad safe_args":       `@decision("compute") @safe_tool("x") @safe_args("[1]") permit (principal, action, resource);`,
		"tool without decide": `@safe_tool("x") permit (principal, action, resource);`,
		"bad approvals":       `@decision("human_review") @approvals_required("20") permit (principal, action, resource);`,
		"bad sla":             `@decision("human_review") @review_sla("soon") permit (principal, action, resource);`,
		"sla on allow":        `@review_sla("5m") permit (principal, action, resource);`,
		"duplicate id":        `@id("a") permit (principal, action, resource); @id("a") permit (principal, action, resource);`,
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "p.cedar")
			require.NoError(t, os.WriteFile(path, []byte(src), 0o600))
			require.Error(t, New().LoadCedarPolicy(path))
		})
	}
}

func TestCedar_ReplacesYAMLAndRego(t *testing.T) {
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, "auth.yaml")
	require.NoError(t, os.WriteFile(yamlPath, []byte("version: \"1.0\"\nroles:\n  r:\n    allow: [\"*\"]\nagent_scopes:\n  bot:\n    inherits: r\n"), 0o600))
	regoPath := filepath.Join(dir, "p.rego")
	require.NoError(t, os.WriteFile(regoPath, []byte("package lelu\nimport rego.v1\ndefault authz := true\n"), 0o600))
	cedarPath := filepath.Join(dir, "p.cedar")
	require.NoError(t, os.WriteFile(cedarPath, []byte(`forbid (principal, action, resource);`), 0o600))

	e := New()
	require.NoError(t, e.LoadPolicy(yamlPath))
	require.Equal(t, "yaml", e.PolicyFormat())
	yamlDigest := e.PolicyDigest()
	require.NoError(t, e.LoadRegoPolicy(regoPath, ""))
	require.Equal(t, "rego", e.PolicyFormat())
	require.NoError(t, e.LoadCedarPolicy(cedarPath))
	require.Equal(t, "cedar", e.PolicyFormat())
	require.NotEqual(t, yamlDigest, e.PolicyDigest())

	d, _ := e.EvaluateAgent(context.Background(), agentReq("bot", "read", nil))
	require.False(t, d.Allowed)
	denied, _, _ := e.IsAlwaysDenied("bot", "read")
	require.False(t, denied, "Cedar decisions depend on context, so tools stay listed")

	require.NoError(t, e.LoadRegoPolicy(regoPath, ""))
	require.Equal(t, "rego", e.PolicyFormat())
	d, _ = e.EvaluateAgent(context.Background(), agentReq("bot", "read", nil))
	require.True(t, d.Allowed)
}

func TestIsCedarPath(t *testing.T) {
	require.True(t, IsCedarPath("/etc/lelu/auth.cedar"))
	require.True(t, IsCedarPath("AUTH.CEDAR"))
	require.False(t, IsCedarPath("auth.yaml"))
	require.False(t, IsCedarPath("auth.rego"))
	require.False(t, IsCedarPath("cedar"))
}

func TestCedarValues(t *testing.T) {
	for in, want := range map[string]string{
		"20":                   "20",
		"20.50":                `decimal("20.5")`,
		"3.0":                  "3",
		"1e3":                  "1000",
		"0.12345":              `"0.12345"`,
		"18446744073709551615": `"18446744073709551615"`,
	} {
		require.Equal(t, want, string(cedarNumber(in).MarshalCedar()), in)
	}
	require.Equal(t, `decimal("0.8999")`, string(cedarConfidence(0.89999).MarshalCedar()))
	require.Equal(t, `decimal("0.95")`, string(cedarConfidence(0.95).MarshalCedar()))
	require.Equal(t, `decimal("1.0")`, string(cedarConfidence(1).MarshalCedar()))
	require.Equal(t, `decimal("0.0")`, string(cedarConfidence(0).MarshalCedar()))
	rec := cedarRecord(map[string]interface{}{"a": nil, "b": []interface{}{"x", true}, "c": map[string]interface{}{"d": 1}})
	got := string(rec.MarshalCedar())
	require.False(t, strings.Contains(got, `"a"`), got)
	require.Contains(t, got, `"x"`)
	require.Contains(t, got, `"d":1`)
}

// TestShippedCedarSample keeps config/auth.cedar loading and deciding as its
// comments say.
func TestShippedCedarSample(t *testing.T) {
	e := New()
	require.NoError(t, e.LoadCedarPolicy(filepath.Join("..", "..", "..", "config", "auth.cedar")))
	ctx := context.Background()
	for _, c := range []struct {
		req           AgentAuthRequest
		allow, review bool
	}{
		{agentReq("support_bot", "getTicket", nil), true, false},
		{agentReq("billing_bot", "refund_payment", map[string]interface{}{"amount": 50}), true, false},
		{agentReq("billing_bot", "refund_payment", map[string]interface{}{"amount": 500}), false, true},
		{agentReq("billing_bot", "delete_customer", nil), false, false},
		{agentReq("billing_bot", "wire_transfer", nil), false, false},
	} {
		d, err := e.EvaluateAgent(ctx, c.req)
		require.NoError(t, err)
		require.Equal(t, c.allow, d.Allowed, "%s: %s", c.req.Action, d.Reason)
		require.Equal(t, c.review, d.RequiresHumanReview, c.req.Action)
	}
	h, err := e.Evaluate(ctx, AuthRequest{UserID: "alice", Action: "view_invoices"})
	require.NoError(t, err)
	require.True(t, h.Allowed, h.Reason)
}

func TestCedar_ConfidenceSource(t *testing.T) {
	e := loadTestCedar(t, `
@id("logprobs-only")
forbid (principal, action == Action::"wire_transfer", resource)
unless { context.confidence_source == "logprobs" };

permit (principal, action, resource);
`)
	ctx := context.Background()
	cases := []struct {
		name    string
		req     AgentAuthRequest
		allowed bool
	}{
		{"log-probs", AgentAuthRequest{Action: "wire_transfer", Confidence: 0.95, ProviderSignalPresent: true}, true},
		{"explicit log-probs", AgentAuthRequest{Action: "wire_transfer", Confidence: 0.95, ConfidenceSource: "logprobs"}, true},
		{"consistency", AgentAuthRequest{Action: "wire_transfer", Confidence: 0.95, ConfidenceSource: "consistency"}, false},
		{"self-reported", AgentAuthRequest{Action: "wire_transfer", Confidence: 0.95}, false},
		{"other action", AgentAuthRequest{Action: "read_file", Confidence: 0.95, ConfidenceSource: "consistency"}, true},
	}
	for _, tc := range cases {
		d, err := e.EvaluateAgent(ctx, tc.req)
		require.NoError(t, err, tc.name)
		require.Equal(t, tc.allowed, d.Allowed, tc.name)
	}

	h, err := e.Evaluate(ctx, AuthRequest{UserID: "alice", Action: "wire_transfer"})
	require.NoError(t, err)
	require.False(t, h.Allowed, "humans have no confidence signal")
}

func TestCedar_ValueLabelsAndCanary(t *testing.T) {
	e := loadTestCedar(t, `
@id("no-secrets-out")
forbid (principal, action == Action::"send_email", resource)
when { context.value_labels.contains("secret") || context.canary_triggered };

permit (principal, action, resource);
`)
	for _, tc := range []struct {
		name    string
		req     AgentAuthRequest
		allowed bool
	}{
		{"no labels", AgentAuthRequest{Action: "send_email"}, true},
		{"untrusted only", AgentAuthRequest{Action: "send_email", ValueLabels: []string{"untrusted"}}, true},
		{"secret", AgentAuthRequest{Action: "send_email", ValueLabels: []string{"untrusted", "secret"}}, false},
		{"canary", AgentAuthRequest{Action: "send_email", CanaryTriggered: true}, false},
	} {
		d, err := e.EvaluateAgent(context.Background(), tc.req)
		require.NoError(t, err, tc.name)
		require.Equal(t, tc.allowed, d.Allowed, tc.name)
	}

	h, err := e.Evaluate(context.Background(), AuthRequest{UserID: "alice", Action: "send_email"})
	require.NoError(t, err)
	require.True(t, h.Allowed, "humans have no labels, and reading them is not an error")
}

func TestCedar_WholeNumberConfidenceCompares(t *testing.T) {
	e := loadTestCedar(t, `
permit (principal, action == Action::"refund_payment", resource)
when { context.confidence.greaterThanOrEqual(decimal("0.8")) };
`)
	for _, c := range []struct {
		conf    float64
		allowed bool
	}{{1, true}, {0, false}, {0.9, true}} {
		d, err := e.EvaluateAgent(context.Background(), AgentAuthRequest{Action: "refund_payment", Confidence: c.conf})
		require.NoError(t, err)
		require.Equal(t, c.allowed, d.Allowed, "confidence %v: %s", c.conf, d.Reason)
	}
}
