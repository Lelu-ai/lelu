package evaluator

import (
	"context"
	"fmt"
	"testing"
)

func TestApprovalsRequired_Validation(t *testing.T) {
	tests := []struct {
		name     string
		decision string
		n        int
		wantErr  bool
	}{
		{"default", "human_review", 0, false},
		{"two reviewers", "human_review", 2, false},
		{"upper bound", "human_review", maxApprovalsRequired, false},
		{"over the cap", "human_review", maxApprovalsRequired + 1, true},
		{"negative", "human_review", -1, true},
		{"quorum on allow is meaningless", "allow", 2, true},
		{"quorum on deny is meaningless", "deny", 2, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			policy := fmt.Sprintf(`
version: "1.0"
rules:
  - id: r
    match: wire_*
    decision: %s
    approvals_required: %d
roles: {}
agent_scopes: {}
`, tt.decision, tt.n)
			err := New().LoadPolicyBytes([]byte(policy))
			if (err != nil) != tt.wantErr {
				t.Fatalf("err=%v, wantErr=%v", err, tt.wantErr)
			}
		})
	}
}

func TestApprovalsRequired_CarriedOnDecision(t *testing.T) {
	e := New()
	if err := e.LoadPolicyBytes([]byte(`
version: "1.0"
rules:
  - id: wires
    match: wire_*
    decision: human_review
    approvals_required: 3
roles: {}
agent_scopes: {}
`)); err != nil {
		t.Fatal(err)
	}
	dec, err := e.EvaluateAgent(context.Background(), AgentAuthRequest{Actor: "bot", Action: "wire_funds", Confidence: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !dec.RequiresHumanReview || dec.ApprovalsRequired != 3 {
		t.Fatalf("decision: %+v", dec)
	}
}
