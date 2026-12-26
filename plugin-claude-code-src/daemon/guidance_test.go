package daemon

import (
	"testing"
)

func TestPolicyEvaluate_DenyGuidancePropagated(t *testing.T) {
	ps := &PolicySet{
		DestructiveCommands: []destructiveRule{
			{
				Name:         "recursive-force-delete",
				Command:      "rm",
				RequireFlags: []string{"r"},
				Severity:     "deny_if_protected",
				Guidance:     "Remove only specific temporary files inside the workspace instead.",
			},
		},
		ProtectedPaths: []protectedPathRule{
			{Name: ".env"},
		},
	}

	a := AnalyzeCommand("rm -rf .env", "/tmp/project", nil)
	d := ps.Evaluate(a, "/Users/test")
	if d.Outcome != OutcomeDeny {
		t.Fatalf("outcome = %q, want deny", d.Outcome)
	}
	if d.Guidance != "Remove only specific temporary files inside the workspace instead." {
		t.Errorf("guidance = %q, want rule guidance", d.Guidance)
	}
}
