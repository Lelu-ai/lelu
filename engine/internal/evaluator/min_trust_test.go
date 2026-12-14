package evaluator

import (
	"context"
	"testing"
)

func TestMinTrustPolicyEnforcement(t *testing.T) {
	pYAML := `
version: "1.0"
rules:
  - id: deploy-needs-assisted
    match: "deploy_*"
    decision: allow
    min_trust: assisted
roles:
  ops:
    allow: ["read_logs", "deploy_prod"]
agent_scopes:
  deploy_bot:
    inherits: ops
`
	eval := New()
	if err := eval.LoadPolicyBytes([]byte(pYAML)); err != nil {
		t.Fatalf("load policy: %v", err)
	}

	// Supervised (or empty) tier is denied.
	decSup, err := eval.EvaluateAgent(context.Background(), AgentAuthRequest{
		Actor:     "deploy_bot",
		Action:    "deploy_prod",
		TrustTier: "supervised",
	})
	if err != nil {
		t.Fatalf("eval supervised: %v", err)
	}
	if decSup.Allowed {
		t.Fatalf("expected supervised tier to be denied by min_trust: assisted")
	}

	// Assisted tier is allowed.
	decAss, err := eval.EvaluateAgent(context.Background(), AgentAuthRequest{
		Actor:     "deploy_bot",
		Action:    "deploy_prod",
		TrustTier: "assisted",
	})
	if err != nil {
		t.Fatalf("eval assisted: %v", err)
	}
	if !decAss.Allowed {
		t.Fatalf("expected assisted tier to be allowed, got: %s", decAss.Reason)
	}

	// Invalid min_trust in policy must fail validation.
	badYAML := `
version: "1.0"
rules:
  - id: bad
    match: "*"
    decision: allow
    min_trust: godmode
`
	if err := eval.LoadPolicyBytes([]byte(badYAML)); err == nil {
		t.Fatalf("expected error for invalid min_trust")
	}

	// Invalid min_trust in agent_scopes must also fail validation.
	badScopeYAML := `
version: "1.0"
roles:
  ops:
    allow: ["read_logs"]
agent_scopes:
  deploy_bot:
    inherits: ops
    min_trust: invalid_tier
`
	if err := eval.LoadPolicyBytes([]byte(badScopeYAML)); err == nil {
		t.Fatalf("expected error for invalid agent_scopes.min_trust")
	}
}
