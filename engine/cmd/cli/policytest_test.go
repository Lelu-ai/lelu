package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Tests for `lelu-cli policy test` (#236).

const (
	policyTestPolicy = "testdata/policytest/policy.yaml"
	policyTestCases  = "testdata/policytest/cases.yaml"
)

func runPT(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := runPolicyTest(args, &out, &errb)
	return code, out.String(), errb.String()
}

func writeCases(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "cases.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPolicyTest_ExampleCasesPass(t *testing.T) {
	code, out, errs := runPT(t, "--policy", policyTestPolicy, "--cases", policyTestCases)
	if code != policyTestOK {
		t.Fatalf("exit %d, want 0\nstdout:\n%s\nstderr:\n%s", code, out, errs)
	}
	if !strings.Contains(out, "8 case(s): 8 passed, 0 failed") {
		t.Fatalf("unexpected summary:\n%s", out)
	}
}

func TestPolicyTest_WrongExpectationFails(t *testing.T) {
	cases := writeCases(t, `
cases:
  - name: refund
    actor: billing_bot
    action: refund_payment
    args: {amount: 900, recipient: x@gmail.com}
    expect: allow
  - name: delete
    actor: billing_bot
    action: delete_invoice
    expect: deny
`)
	code, out, _ := runPT(t, "--policy", policyTestPolicy, "--cases", cases)
	if code != policyTestFailed {
		t.Fatalf("exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, "FAIL  refund: expected allow, got review") {
		t.Fatalf("missing failure line:\n%s", out)
	}
	if !strings.Contains(out, "PASS  delete") || !strings.Contains(out, "2 case(s): 1 passed, 1 failed") {
		t.Fatalf("other cases must still run:\n%s", out)
	}
}

func TestPolicyTest_ReasonContains(t *testing.T) {
	cases := writeCases(t, `
cases:
  - name: wrong reason
    actor: billing_bot
    action: refund_payment
    args: {amount: 900, recipient: x@gmail.com}
    expect: human_review
    reason_contains: something else
`)
	code, out, _ := runPT(t, "--policy", policyTestPolicy, "--cases", cases)
	if code != policyTestFailed || !strings.Contains(out, `does not contain "something else"`) {
		t.Fatalf("exit %d, want 1 with a reason mismatch:\n%s", code, out)
	}
}

// YAML reads `amount: 20` as an int; the engine sees a JSON float64. The
// runner converts, so a condition comparing with a float literal behaves as
// it does on live traffic.
func TestPolicyTest_ArgsUseJSONTypes(t *testing.T) {
	dir := t.TempDir()
	policy := filepath.Join(dir, "policy.yaml")
	if err := os.WriteFile(policy, []byte(`
version: "1.0"
rules:
  - id: exact
    match: "refund*"
    when: args.amount == 20.5 || type(args.amount) == double
    decision: deny
    reason: float-seen
roles:
  r:
    allow: [refund_payment]
agent_scopes:
  bot:
    inherits: r
`), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := writeCases(t, `
cases:
  - name: int literal arrives as double
    actor: bot
    action: refund_payment
    args: {amount: 20}
    expect: deny
    reason_contains: float-seen
`)
	code, out, errs := runPT(t, "--policy", policy, "--cases", cases)
	if code != policyTestOK {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
}

func TestPolicyTest_CasesFileErrors(t *testing.T) {
	tests := []struct {
		name, body, want string
	}{
		{"unknown key", "cases:\n  - name: a\n    actor: b\n    action: c\n    expected: allow\n", "expected"},
		{"no cases", "cases: []\n", "has no cases"},
		{"empty file", "", "is empty"},
		{"bad expect", "cases:\n  - actor: b\n    action: c\n    expect: maybe\n", "expect must be one of"},
		{"missing action", "cases:\n  - actor: b\n    expect: allow\n", "action is required"},
		{"missing actor", "cases:\n  - action: c\n    expect: allow\n", "actor is required"},
		{"human without user", "cases:\n  - kind: human\n    action: c\n    expect: allow\n", "user_id is required"},
		{"bad kind", "cases:\n  - kind: robot\n    actor: b\n    action: c\n    expect: allow\n", "kind must be agent or human"},
		{"bad confidence", "cases:\n  - actor: b\n    action: c\n    confidence: 1.5\n    expect: allow\n", "confidence must be between 0 and 1"},
		{"duplicate name", "cases:\n  - name: x\n    actor: b\n    action: c\n    expect: allow\n  - name: x\n    actor: b\n    action: c\n    expect: allow\n", "duplicate name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, _, errs := runPT(t, "--policy", policyTestPolicy, "--cases", writeCases(t, tt.body))
			if code != policyTestUsage || !strings.Contains(errs, tt.want) {
				t.Fatalf("exit %d, stderr %q; want exit 2 mentioning %q", code, errs, tt.want)
			}
		})
	}
}

func TestPolicyTest_Usage(t *testing.T) {
	if code, _, errs := runPT(t); code != policyTestUsage || !strings.Contains(errs, "--policy and --cases are required") {
		t.Fatalf("exit %d, stderr %q", code, errs)
	}
	if code, _, _ := runPT(t, "--help"); code != policyTestOK {
		t.Fatalf("--help exit %d, want 0", code)
	}
	if code, _, errs := runPT(t, "--policy", "does-not-exist.yaml", "--cases", policyTestCases); code != policyTestUsage || !strings.Contains(errs, "--policy") {
		t.Fatalf("missing policy: exit %d, stderr %q", code, errs)
	}
	// Reached through `lelu-cli policy test`.
	var out, errb bytes.Buffer
	if code := runPolicy([]string{"test", "--policy", policyTestPolicy, "--cases", policyTestCases}, &out, &errb); code != policyTestOK {
		t.Fatalf("runPolicy test: exit %d\n%s", code, errb.String())
	}
}

func TestPolicyTest_HumanCase(t *testing.T) {
	dir := t.TempDir()
	policy := filepath.Join(dir, "policy.yaml")
	if err := os.WriteFile(policy, []byte(`
version: "1.0"
roles:
  finance:
    allow: [view_invoices]
`), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := writeCases(t, `
cases:
  - name: finance user can view invoices
    kind: human
    user_id: alice
    action: view_invoices
    expect: allow
  - name: finance user cannot pay
    kind: human
    user_id: alice
    action: pay_invoice
    expect: deny
`)
	if code, out, errs := runPT(t, "--policy", policy, "--cases", cases); code != policyTestOK {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
}

func TestPolicyTest_Rego(t *testing.T) {
	dir := t.TempDir()
	policy := filepath.Join(dir, "policy.rego")
	if err := os.WriteFile(policy, []byte(`package lelu

import rego.v1

default authz := {"allowed": false, "reason": "default deny"}

authz := {"allowed": true, "reason": "small amount"} if {
	input.args.amount < 100
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := writeCases(t, `
cases:
  - name: small
    actor: bot
    action: refund
    args: {amount: 10}
    expect: allow
  - name: large
    actor: bot
    action: refund
    args: {amount: 1000}
    expect: deny
    reason_contains: default deny
`)
	if code, out, errs := runPT(t, "--policy", policy, "--cases", cases); code != policyTestOK {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
}

func TestPolicyTest_JSON(t *testing.T) {
	code, out, _ := runPT(t, "--policy", policyTestPolicy, "--cases", policyTestCases, "--json")
	if code != policyTestOK {
		t.Fatalf("exit %d\n%s", code, out)
	}
	var r struct {
		Total, Passed, Failed int
		Results               []policyTestResult
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("decode: %v\n%s", err, out)
	}
	if r.Total != 8 || r.Passed != 8 || r.Failed != 0 || len(r.Results) != 8 {
		t.Fatalf("unexpected totals: %+v", r)
	}
	if r.Results[1].Expected != "review" || r.Results[1].Got != "review" {
		t.Fatalf("unexpected result: %+v", r.Results[1])
	}
}
