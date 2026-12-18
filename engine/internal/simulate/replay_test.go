package simulate

import (
	"context"
	"strings"
	"testing"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
)

func TestClassify(t *testing.T) {
	tests := []struct {
		name string
		e    audit.Event
		want eventKind
	}{
		{"pipeline decision", audit.Event{Decision: "allowed", Action: "read_x", InputHash: "h"}, kindReplayable},
		{"no input hash", audit.Event{Decision: "denied", Action: "read_x"}, kindUnreplayable},
		{"review resolution", audit.Event{Decision: "allowed", Actor: "reviewer:alice", Action: "review:approve"}, kindNotADecision},
		{"redemption", audit.Event{Decision: "allowed", Action: "send", Reason: "redeem review r1: ok"}, kindNotADecision},
		{"policy update", audit.Event{Decision: "allowed", Action: "policy:update"}, kindNotADecision},
		{"delegation", audit.Event{Decision: "denied", Action: "agent:delegate"}, kindNotADecision},
		{"engine record", audit.Event{Decision: "allowed", Action: "vault:inject", Origin: audit.OriginEngine}, kindNotADecision},
		{"caller using an engine name", audit.Event{Decision: "allowed", Actor: "reviewer:alice", Action: "review:approve", InputHash: "h", Origin: audit.OriginCaller}, kindReplayable},
		{"caller redemption", audit.Event{Decision: "allowed", Action: "send", Reason: "redeem review r1: ok", Origin: audit.OriginCaller}, kindNotADecision},
		{"shadow agent", audit.Event{Decision: "shadow_detected", Action: "read_x"}, kindNotADecision},
	}
	for _, tt := range tests {
		if got, _ := classify(tt.e); got != tt.want {
			t.Errorf("%s: got %d, want %d", tt.name, got, tt.want)
		}
	}
}

func TestRecordedOutcome(t *testing.T) {
	cases := map[string]audit.Event{
		OutcomeAllow:    {Decision: "allowed"},
		OutcomeReadOnly: {Decision: "denied", DowngradedScope: "read_only"},
		OutcomeReview:   {Decision: "human_review"},
		OutcomeCompute:  {Decision: "compute"},
		OutcomeDeny:     {Decision: "denied"},
	}
	for want, e := range cases {
		if got := RecordedOutcome(e); got != want {
			t.Errorf("%+v: got %s, want %s", e, got, want)
		}
	}
}

func TestAnalyzePolicy(t *testing.T) {
	yaml := []byte(`
version: "1.0"
rules:
  - id: big-refunds
    match: "refund*"
    when: args.amount > 500
    decision: human_review
  - id: names-only
    match: "read_*"
    when: action != "read_secrets"
    decision: allow
roles: {}
agent_scopes:
  bot:
    constraints:
      - max_refund_amount: 100
`)
	dep := AnalyzePolicy(yaml, false)
	if len(dep.Rules) != 1 || dep.Rules[0].ID != "big-refunds" || !dep.Refunds {
		t.Fatalf("dep = %+v", dep)
	}
	if dep.Explain("refund_payment") == "" || dep.Explain("issue_refunds") == "" {
		t.Error("refund actions should not be replayable")
	}
	if dep.Explain("read_ticket") != "" {
		t.Error("a when: on the action name alone is replayable")
	}

	if !AnalyzePolicy([]byte(`allow if input.args.amount < 5`), true).All {
		t.Error("input.args not detected")
	}
	if !AnalyzePolicy([]byte(`allow if input["args"]["amount"] < 5`), true).All {
		t.Error(`input["args"] not detected`)
	}
	if AnalyzePolicy([]byte(`allow if input.action == "read"`), true).All {
		t.Error("a Rego policy that ignores args was flagged")
	}
}

func TestAnalyzeCedarPolicy(t *testing.T) {
	dep := AnalyzeCedarPolicy([]byte(`permit (principal, action, resource) when { context.args.amount < 5 };`))
	if !dep.All || dep.ResourceAll {
		t.Fatalf("dep = %+v", dep)
	}
	if !AnalyzeCedarPolicy([]byte(`forbid (principal, action, resource) when { context.code_args.contains("rm -rf /") };`)).All {
		t.Error("context.code_args not detected")
	}
	dep = AnalyzeCedarPolicy([]byte(`permit (principal, action, resource) when { resource has type && resource.type == "x" };`))
	if dep.All || !dep.ResourceAll {
		t.Fatalf("dep = %+v", dep)
	}
	if got := dep.ExplainResource("read", "hash"); !strings.Contains(got, "Cedar") {
		t.Errorf("ExplainResource = %q", got)
	}
	dep = AnalyzeCedarPolicy([]byte(`permit (principal == Agent::"bot", action == Action::"read", resource);`))
	if dep.All || dep.ResourceAll {
		t.Fatalf("a Cedar policy on principal and action only was flagged: %+v", dep)
	}
}

func TestGlobMatch(t *testing.T) {
	for _, c := range []struct {
		p, s string
		want bool
	}{
		{"*", "x", true}, {"send_*", "send_email", true}, {"*_prod", "write_prod", true},
		{"write_*_prod", "write_db_prod", true}, {"read_*", "write_x", false}, {"a.b", "aXb", false}, {"", "x", false},
	} {
		if got := globMatch(c.p, c.s); got != c.want {
			t.Errorf("globMatch(%q, %q) = %v", c.p, c.s, got)
		}
	}
}

func TestReplay_PayloadModeWithheldResource(t *testing.T) {
	dep := AnalyzePolicy([]byte(`
rules:
  - id: eu-only
    match: "export_*"
    when: resource.region == "eu"
    decision: allow
`), false)
	if len(dep.ResourceRules) != 1 || len(dep.Rules) != 0 {
		t.Fatalf("dep = %+v", dep)
	}
	if !AnalyzePolicy([]byte(`allow if input.resource.region == "eu"`), true).ResourceAll {
		t.Error("input.resource not detected")
	}

	events := []audit.Event{
		{Decision: "allowed", Action: "export_csv", InputHash: "h", PayloadMode: "hash", PayloadKeys: []string{"resource.region"}},
		{Decision: "allowed", Action: "export_csv", InputHash: "h", PayloadMode: "redact", Resource: map[string]string{"region": "[redacted]"}},
	}
	res := Replay(context.Background(), events, ReplayOptions{Deps: []ArgsDependence{dep}})
	if res.Summary.NotReplayable != 2 {
		t.Fatalf("summary = %+v", res.Summary)
	}
	for _, it := range res.Items {
		if it.Replayable || it.NotReplayed == "" {
			t.Errorf("item = %+v", it)
		}
	}
	// A redact-mode event whose resource values all survived, or a policy
	// that never reads resource, still replays.
	if resourceWithheld(audit.Event{PayloadMode: "redact", Resource: map[string]string{"region": "eu"}}) {
		t.Error("intact redact-mode resource reported as withheld")
	}
	if (ArgsDependence{}).ExplainResource("export_csv", "hash") != "" {
		t.Error("a policy that ignores resource was flagged")
	}
}

func TestSimulatedComputeOutcome(t *testing.T) {
	ev := evaluator.New()
	if err := ev.LoadPolicyBytes([]byte(`
version: "1.0"
rules:
  - id: sandbox
    match: deploy_app
    decision: compute
    safe_tool: deploy_staging
roles: {}
agent_scopes: {}
`)); err != nil {
		t.Fatal(err)
	}
	conf := 0.99
	sim := Evaluator{}
	d, err := sim.Evaluate(context.Background(), ev, Trace{Kind: "agent", Actor: "a", Action: "deploy_app", Confidence: &conf})
	if err != nil {
		t.Fatal(err)
	}
	if SimulatedOutcome(d) != OutcomeCompute || d.Outcome != "allow" {
		t.Errorf("outcome %s / simulator outcome %s", SimulatedOutcome(d), d.Outcome)
	}
}
