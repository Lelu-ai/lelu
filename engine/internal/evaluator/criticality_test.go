package evaluator

import (
	"strings"
	"testing"
)

const criticalityPolicy = `
version: "1.0"
criticality:
  - match: "get_transfer_status"
    level: low
  - match: "*"
    server: "stripe*"
    level: high
  - match: "billing_*"
    level: high
  - match: "billing_report"
    level: low
roles: {}
agent_scopes: {}
`

func TestCriticalityOverride(t *testing.T) {
	e := New()
	if err := e.LoadPolicyBytes([]byte(criticalityPolicy)); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		action, server, want string
		ok                   bool
	}{
		{"get_transfer_status", "", "low", true},
		{"GetTransferStatus", "", "low", true}, // same normalization as rule match
		{"billing_refund", "", "high", true},
		{"billing_report", "", "high", true}, // first match wins
		{"list_charges", "stripe", "high", true},
		{"list_charges", "stripe-test", "high", true},
		{"list_charges", "github", "", false},
		{"list_charges", "", "", false}, // a server rule never matches a call without a server
		{"read_file", "", "", false},
	}
	for _, c := range cases {
		got, ok := e.CriticalityOverride(c.action, c.server)
		if got != c.want || ok != c.ok {
			t.Errorf("CriticalityOverride(%q, %q) = %q, %v; want %q, %v", c.action, c.server, got, ok, c.want, c.ok)
		}
	}
}

func TestCriticalityOverride_NoPolicy(t *testing.T) {
	if _, ok := New().CriticalityOverride("anything", ""); ok {
		t.Fatal("no policy loaded: expected no override")
	}
}

func TestCriticalityValidation(t *testing.T) {
	for name, tc := range map[string]struct{ yaml, wantErr string }{
		"bad level":     {"version: \"1.0\"\ncriticality:\n  - match: x\n    level: critical\n", `level "critical" must be one of low, medium, high`},
		"missing level": {"version: \"1.0\"\ncriticality:\n  - match: x\n", `level "" must be one of`},
		"missing match": {"version: \"1.0\"\ncriticality:\n  - level: low\n", "criticality[0]: match is required"},
	} {
		err := New().LoadPolicyBytes([]byte(tc.yaml))
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s: got %v, want an error containing %q", name, err, tc.wantErr)
		}
	}
}
