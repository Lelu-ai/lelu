package evaluator

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The four shipped sample policies (config/auth.rego and the three
// config/skills/*.rego) failed to parse with the bundled OPA until
// `import rego.v1` was added, and nothing in CI caught it (#80, audit
// reference POL-13a). This test loads every .rego file under config/
// with loadRegoPolicy, which compiles it, so the suite fails the
// moment a sample stops parsing — and asserts one real decision per
// sample: the happy path the sample documents on its face.
//
// The skill samples match a string resource (startswith(input.resource,
// "payment:")), which the typed request structs cannot express, so their
// happy paths are asserted through the raw input the underlying policy
// takes; auth.rego's is asserted with the agent input shape the CLI
// documents.
func TestShippedRegoSamplesLoadAndDecide(t *testing.T) {
	samples := map[string]map[string]any{
		"auth.rego": {
			"kind":       "agent",
			"actor":     "invoice_bot",
			"action":    "approve_refunds",
			"confidence": 0.95,
		},
		"payment-guardrail.rego": {
			"kind":       "agent",
			"action":     "payments.refund",
			"resource":   "payment:p-1",
			"confidence": 0.95,
		},
		"ticket-triage.rego": {
			"kind":       "agent",
			"action":     "tickets.classify",
			"resource":   "ticket:t-1",
			"confidence": 0.85,
		},
		"tool-call.rego": {
			"kind":       "agent",
			"action":     "tool.read",
			"resource":   "kb:doc-1",
			"confidence": 0.80,
		},
	}
	found := 0
	err := filepath.WalkDir(filepath.Join("..", "..", "..", "config"), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".rego") {
			return nil
		}
		found++
		name := filepath.Base(path)
		input, ok := samples[name]
		if !ok {
			t.Errorf("a new .rego sample exists under config/ without a decision assertion here: %s", name)
			return nil
		}
		t.Run(name, func(t *testing.T) {
			p, err := loadRegoPolicy(path, "")
			if err != nil {
				t.Fatalf("the sample no longer parses: %v", err)
			}
			dec, err := p.evaluate(context.Background(), input)
			if err != nil {
				t.Fatalf("evaluating the sample's happy path: %v", err)
			}
			if !dec.Allowed {
				t.Errorf("the sample's happy path must be allowed, got %+v", dec)
			}
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walking config/ for sample policies: %v", err)
	}
	if found != len(samples) {
		t.Errorf("expected %d shipped sample policies under config/, found %d", len(samples), found)
	}
}
