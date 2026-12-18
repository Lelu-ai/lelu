package simulate

import (
	"context"
	"testing"

	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
)

// #378: a simulated consistency signal is gated against the consistency
// thresholds and reaches policy as confidence_source "consistency".
func TestSimulate_ConsistencySignal(t *testing.T) {
	eval := evaluator.New()
	if err := eval.LoadPolicyBytes([]byte(`
version: "1.0"
rules:
  - id: anything
    match: "read_*"
    decision: allow
`)); err != nil {
		t.Fatal(err)
	}
	sim := Evaluator{}
	ctx := context.Background()
	score := 0.92

	d, err := sim.Evaluate(ctx, eval, Trace{Kind: "agent", Actor: "a", Action: "read_x", Confidence: &score, ProviderSignalPresent: true})
	if err != nil {
		t.Fatal(err)
	}
	if d.Outcome != "allow" {
		t.Fatalf("log-probs 0.92: got %q, want allow", d.Outcome)
	}

	d, err = sim.Evaluate(ctx, eval, Trace{Kind: "agent", Actor: "a", Action: "read_x", Confidence: &score, ConfidenceSource: "consistency"})
	if err != nil {
		t.Fatal(err)
	}
	if d.Outcome != "review" {
		t.Fatalf("consistency 0.92: got %q, want review", d.Outcome)
	}

	d, err = sim.Evaluate(ctx, eval, Trace{Kind: "agent", Actor: "a", Action: "read_x", Signal: &confidence.Signal{
		Provider: confidence.ProviderAnthropic, Consistency: &confidence.Consistency{Samples: 5, Agreeing: 4},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if d.Outcome != "review" {
		t.Fatalf("consistency 4/5: got %q, want review", d.Outcome)
	}

	if _, err := sim.Evaluate(ctx, eval, Trace{Kind: "agent", Actor: "a", Action: "read_x", Confidence: &score, ConfidenceSource: "bogus"}); err == nil {
		t.Fatal("an unknown confidence_source must be rejected")
	}
}
