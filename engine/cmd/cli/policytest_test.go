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

func TestPolicyTest_Cedar(t *testing.T) {
	cases := writeCases(t, `
cases:
  - name: reads are allowed
    actor: support_bot
    action: get_ticket
    expect: allow
  - name: small refund
    actor: billing_bot
    action: refund_payment
    args: {amount: 20}
    confidence: 0.9
    expect: allow
  - name: big refund needs a human
    actor: billing_bot
    action: refund_payment
    args: {amount: 5000}
    expect: review
    reason_contains: approval
  - name: exports are masked
    actor: support_bot
    action: export_customers
    expect: compute
  - name: deletes are denied
    actor: billing_bot
    action: deleteCustomer
    expect: deny
  - name: wire transfers need a provider signal
    actor: billing_bot
    action: wire_transfer
    args: {amount: 10}
    expect: deny
  - name: low confidence on a small refund
    actor: billing_bot
    action: refund_payment
    args: {amount: 20}
    confidence: 0.5
    expect: deny
`)
	policy := filepath.Join("..", "..", "..", "config", "auth.cedar")
	if code, out, errs := runPT(t, "--policy", policy, "--cases", cases); code != policyTestOK {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}

	// A failing expectation fails the run.
	bad := writeCases(t, `
cases:
  - name: deletes are not allowed
    actor: billing_bot
    action: delete_customer
    expect: allow
`)
	code, out, _ := runPT(t, "--policy", policy, "--cases", bad)
	if code != policyTestFailed || !strings.Contains(out, "FAIL") {
		t.Fatalf("exit %d\n%s", code, out)
	}

	// A bad Cedar file is a usage error, before any case runs.
	broken := filepath.Join(t.TempDir(), "broken.cedar")
	if err := os.WriteFile(broken, []byte(`@decision("maybe") permit (principal, action, resource);`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := runPT(t, "--policy", broken, "--cases", bad); code != policyTestUsage || !strings.Contains(errs, "@decision") {
		t.Fatalf("exit %d\n%s", code, errs)
	}
}

func TestLoadPolicyFile_SelectsByExtension(t *testing.T) {
	dir := t.TempDir()
	cedarPath := filepath.Join(dir, "p.cedar")
	if err := os.WriteFile(cedarPath, []byte(`permit (principal, action, resource) when { context.args.ok };`), 0o600); err != nil {
		t.Fatal(err)
	}
	ev, dep, err := loadPolicyFile(cedarPath, "data.lelu.authz")
	if err != nil {
		t.Fatal(err)
	}
	if ev.PolicyFormat() != "cedar" || !dep.All {
		t.Fatalf("format %q, dep %+v", ev.PolicyFormat(), dep)
	}
	// The same text under .yaml is not Cedar, and fails as YAML.
	yamlPath := filepath.Join(dir, "p.yaml")
	if err := os.WriteFile(yamlPath, []byte(`permit (principal, action, resource);`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadPolicyFile(yamlPath, "data.lelu.authz"); err == nil {
		t.Fatal("Cedar text in a .yaml file loaded")
	}
	ev, _, err = loadPolicyFile(policyTestPolicy, "data.lelu.authz")
	if err != nil || ev.PolicyFormat() != "yaml" {
		t.Fatalf("yaml: %v %v", err, ev)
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

// #378: a case can say its confidence came from a consistency signal, which
// is gated against stricter thresholds and is not a provider signal.
func TestPolicyTest_ConfidenceSource(t *testing.T) {
	cases := writeCases(t, `
cases:
  - name: consistency at 0.92 needs a human
    actor: billing_bot
    action: view_reports
    confidence: 0.92
    confidence_source: consistency
    expect: review
  - name: log-probs at 0.92 go through
    actor: billing_bot
    action: view_reports
    confidence: 0.92
    confidence_source: logprobs
    expect: allow
  - name: consistency is not a provider signal
    actor: billing_bot
    action: wire_transfer
    confidence_source: consistency
    expect: review
    reason_contains: self-reported confidence on a wire transfer
`)
	code, out, errs := runPT(t, "--policy", policyTestPolicy, "--cases", cases)
	if code != policyTestOK {
		t.Fatalf("exit %d, want 0\nstdout:\n%s\nstderr:\n%s", code, out, errs)
	}
}

// #217: a case can set the injection_score a policy reads.
func TestPolicyTest_InjectionScore(t *testing.T) {
	dir := t.TempDir()
	policy := filepath.Join(dir, "policy.yaml")
	if err := os.WriteFile(policy, []byte(`
version: "1.0"
rules:
  - id: suspicious-exports
    match: "export_reports"
    when: "context.injection_score > 0.2"
    decision: human_review
    reason: possible injection
roles:
  reports_agent:
    allow: [export_reports]
agent_scopes:
  reports_bot:
    inherits: reports_agent
`), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := writeCases(t, `
cases:
  - name: a clean export goes through
    actor: reports_bot
    action: export_reports
    expect: allow
  - name: a suspicious export needs a human
    actor: reports_bot
    action: export_reports
    injection_score: 0.3
    expect: review
    reason_contains: possible injection
`)
	code, out, errs := runPT(t, "--policy", policy, "--cases", cases)
	if code != policyTestOK {
		t.Fatalf("exit %d, want 0\nstdout:\n%s\nstderr:\n%s", code, out, errs)
	}

	bad := writeCases(t, `
cases:
  - actor: reports_bot
    action: export_reports
    injection_score: 1.5
    expect: allow
`)
	code, _, errs = runPT(t, "--policy", policy, "--cases", bad)
	if code != policyTestUsage || !strings.Contains(errs, "injection_score must be between 0 and 1") {
		t.Fatalf("exit %d, stderr %q", code, errs)
	}
}

func TestPolicyTest_ValueLabelsAndCanary(t *testing.T) {
	policy := filepath.Join(t.TempDir(), "policy.yaml")
	if err := os.WriteFile(policy, []byte(`
version: "1.0"
rules:
  - id: secrets-stay-in
    match: "send_*"
    when: '"secret" in context.value_labels'
    decision: human_review
    reason: secret on its way out
roles:
  mailer:
    allow: [send_email]
agent_scopes:
  mail_bot:
    inherits: mailer
`), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := writeCases(t, `
cases:
  - name: an ordinary mail goes through
    actor: mail_bot
    action: send_email
    value_labels: [untrusted]
    expect: allow
  - name: a secret needs a human
    actor: mail_bot
    action: send_email
    value_labels: [secret]
    expect: review
    reason_contains: secret on its way out
  - name: a canary needs a human
    actor: mail_bot
    action: send_email
    canary_triggered: true
    expect: review
    reason_contains: canary token
  - name: a canary never loosens a deny
    actor: mail_bot
    action: delete_mailbox
    canary_triggered: true
    expect: deny
`)
	code, out, errs := runPT(t, "--policy", policy, "--cases", cases)
	if code != policyTestOK {
		t.Fatalf("exit %d, want 0\nstdout:\n%s\nstderr:\n%s", code, out, errs)
	}

	bad := writeCases(t, `
cases:
  - actor: mail_bot
    action: send_email
    value_labels: [secrets]
    expect: review
`)
	if code, _, errs := runPT(t, "--policy", policy, "--cases", bad); code == policyTestOK || !strings.Contains(errs, "value_labels") {
		t.Fatalf("a mistyped label must fail the run: exit %d, stderr:\n%s", code, errs)
	}
}
