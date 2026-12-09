package evaluator_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/evaluator"
)

// Fuzz tests for the policy loaders (#148). A policy is operator input, but it
// is also accepted over HTTP (PUT /v1/policy, /v1/policy/validate), so a
// malformed one must be rejected with an error, never panic the engine, and
// never replace the policy that was already loaded.

// fuzzBasePolicy is the policy loaded before each fuzz input. A rejected input
// must leave its digest in place.
var fuzzBasePolicy = []byte(`
version: "1.0"
roles:
  finance_manager:
    allow: [view_invoices, approve_refunds]
    deny: [delete_invoices]
agent_scopes:
  invoice_bot:
    inherits: finance_manager
    constraints:
      - require_human_approval_if_confidence_below: 0.90
      - hard_deny_if_confidence_below: 0.50
    deny: [delete_invoices]
`)

func FuzzLoadPolicyBytes(f *testing.F) {
	seeds := []string{
		string(fuzzBasePolicy),
		"",
		"version: \"1.0\"\n",
		"{}",
		"[]",
		"null",
		"~",
		"version: [1, 2]\n",
		"roles: not-a-map\n",
		"roles:\n  r:\n    allow: 3\n",
		"rules:\n  - id: r1\n    match: \"*\"\n    decision: alow\n",
		"rules:\n  - id: r1\n    decision: deny\n",
		"rules:\n  - id: r1\n    match: \"delete_*\"\n    decision: deny\n    except: [\"*\"]\n",
		"rules:\n  - id: r1\n    match: \"delete_*\"\n    decision: deny\n    except: [\"\"]\n",
		"rules:\n  - id: c\n    match: \"sum_*\"\n    decision: compute\n",
		"rules:\n  - id: c\n    match: \"sum_*\"\n    decision: compute\n    safe_tool: calc\n",
		"rules:\n  - id: a\n    match: \"pay_*\"\n    decision: human_review\n    approvals_required: 2\n",
		"rules:\n  - id: a\n    match: \"pay_*\"\n    decision: deny\n    approvals_required: 2\n",
		"rules:\n  - id: a\n    match: \"pay_*\"\n    decision: human_review\n    approvals_required: -1\n",
		"rules:\n  - id: w\n    match: \"refund*\"\n    decision: deny\n    when: \"args.amount > 100\"\n",
		"rules:\n  - id: w\n    match: \"refund*\"\n    decision: deny\n    when: \"args.amount >\"\n",
		"rules:\n  - id: w\n    match: \"refund*\"\n    decision: deny\n    when: \"((((((((((((\"\n",
		"agent_scopes:\n  bot:\n    compute:\n      - action: sum\n",
		"agent_scopes:\n  bot:\n    inherits: bot\n",
		"agent_scopes:\n  a:\n    inherits: b\n  b:\n    inherits: a\n",
		"criticality:\n  high: [\"*\"]\n",
		"criticality: 7\n",
		"a: &a [*a, *a]\nb: &b [*a, *a]\nc: &c [*b, *b]\n",
		"roles: &r\n  x: *r\n",
		"!!binary AAAA",
		"roles:\n  \"\\u0000\":\n    allow: [\"\\uFFFD\"]\n",
		"\xff\xfe\x00r\x00o\x00l\x00e\x00s",
		"version: \"1.0\"\nversion: \"2.0\"\n",
		"? [a, b]\n: c\n",
		"--- \n...\n--- \nroles: {}\n",
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		e := evaluator.New()
		if err := e.LoadPolicyBytes(fuzzBasePolicy); err != nil {
			t.Fatalf("base policy: %v", err)
		}
		before := e.PolicyDigest()

		if err := e.LoadPolicyBytes(data); err != nil {
			if after := e.PolicyDigest(); after != before {
				t.Fatalf("rejected policy replaced the loaded one: digest %s -> %s (err %v)", before, after, err)
			}
			return
		}

		// An accepted policy must be usable: evaluating against it may deny,
		// but must not panic or hang.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = e.Evaluate(ctx, evaluator.AuthRequest{UserID: "finance_manager", Action: "delete_invoices"})
		for _, action := range []string{"view_invoices", "approve_refunds", "delete_invoices", "sum_totals"} {
			_, _ = e.EvaluateAgent(ctx, evaluator.AgentAuthRequest{
				Actor:      "invoice_bot",
				Action:     action,
				Confidence: 0.95,
				Args:       map[string]interface{}{"amount": 150.0},
			})
		}
		_, _ = e.CheckDelegation(ctx, "invoice_bot", "helper_bot", []string{"view_invoices"}, 0.95)
		_, _, _ = e.IsAlwaysDenied("invoice_bot", "delete_invoices")
		_ = e.PolicyWarnings()
	})
}

func FuzzLoadRegoPolicy(f *testing.F) {
	seeds := []string{
		"package lelu\n\nimport rego.v1\n\ndefault authz := {\"allowed\": false, \"reason\": \"default deny\"}\n\nauthz := {\"allowed\": true, \"reason\": \"read\"} if {\n\tinput.kind == \"agent\"\n\tstartswith(input.action_normalized, \"view_\")\n}\n",
		"package lelu\n\nimport rego.v1\n\ndefault authz := false\n\nauthz if input.confidence > 0.9\n",
		"package lelu\n\nimport rego.v1\n\nauthz := 42\n",
		"package lelu\n\nimport rego.v1\n\nauthz := [1, 2, 3]\n",
		"package lelu\n\nimport rego.v1\n\nauthz := {\"allowed\": \"yes\", \"requires_human_review\": 1}\n",
		"package lelu\n\nimport rego.v1\n\nauthz := x if { x := input.args.nope }\n",
		"package lelu\n\nimport rego.v1\n\nauthz := {\"allowed\": true} if { input.args.amount / 0 > 1 }\n",
		"package lelu\n\nimport rego.v1\n\nauthz := {\"allowed\": true} if { count(input.resource) > 0 }\n",
		"package lelu\n\nimport rego.v1\n\nauthz := {\"allowed\": true} if { regex.match(\"(a+)+$\", input.action) }\n",
		"package lelu\n\nimport rego.v1\n\nauthz := v if { v := numbers.range(1, 100)[_] }\n",
		"package lelu\n\nauthz {\n",
		"package lelu\n\nimport rego.v1\n\nauthz := a\na := b\nb := a\n",
		"package lelu\n\nimport rego.v1\n\nauthz := 1\nauthz := 2\n",
		"package",
		"",
		"package lelu\nimport data.nothing\nauthz = true\n",
		"package lelu\n\nimport future.keywords\n\nauthz contains x if { some x in input.args }\n",
		"\x00\xff",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	dir := f.TempDir()
	path := filepath.Join(dir, "policy.rego")

	f.Fuzz(func(t *testing.T, module string) {
		if err := os.WriteFile(path, []byte(module), 0o600); err != nil {
			t.Fatal(err)
		}
		e := evaluator.New()
		if err := e.LoadRegoPolicy(path, "data.lelu.authz"); err != nil {
			return
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = e.EvaluateAgent(ctx, evaluator.AgentAuthRequest{
			Actor:      "invoice_bot",
			Action:     "view_invoices",
			Confidence: 0.95,
			Resource:   map[string]string{"account": "a1"},
			Args:       map[string]interface{}{"amount": 150.0, "nested": map[string]interface{}{"k": []interface{}{1.0, "x"}}},
		})
		_, _ = e.Evaluate(ctx, evaluator.AuthRequest{UserID: "u1", Action: "delete_invoices"})
		_, _ = e.CheckDelegation(ctx, "invoice_bot", "helper_bot", []string{"view_invoices"}, 0.95)
		_, _, _ = e.IsAlwaysDenied("invoice_bot", "delete_invoices")
	})
}
