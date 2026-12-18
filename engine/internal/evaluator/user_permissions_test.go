package evaluator

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// On-behalf-of: the agent may refund, read and export; the user's roles
// narrow that per user (#231).
const oboPolicy = `
version: "1.0"
rules:
  - id: big-refunds-need-review
    match: "refund"
    when: 'has(args.amount) && args.amount > 1000'
    decision: human_review
  - id: no-export-for-contractors
    match: "export_*"
    when: 'user.present && has(user.claims.employment) && user.claims.employment == "contractor"'
    decision: deny
    reason: "contractors may not export"
roles:
  support:
    allow: [refund, "read_*", "export_*", "low_conf_*"]
agent_scopes:
  support_bot:
    inherits: support
    constraints:
      - require_human_approval_if_confidence_below: 0.5
user_permissions:
  roles_claim: groups
  roles:
    billing:
      allow: [refund, "read_*"]
    support-agents:
      allow: ["read_*", "export_*", "low_conf_*"]
      deny: [read_ssn]
    reviewers-only:
      allow: []
  default: deny
`

func oboReq(action string, user *Identity) AgentAuthRequest {
	r := AgentAuthRequest{Actor: "support_bot", Action: action, Confidence: 0.9}
	if user != nil {
		r.User = *user
	}
	return r
}

func userWith(groups ...interface{}) *Identity {
	return &Identity{Verified: true, Method: "oidc", ID: "ann@acme.test", Claims: map[string]interface{}{"groups": groups}}
}

func TestUserPermissions_Intersection(t *testing.T) {
	e := New()
	require.NoError(t, e.LoadPolicyBytes([]byte(oboPolicy)))
	ctx := context.Background()

	cases := []struct {
		name       string
		action     string
		args       map[string]interface{}
		conf       float64
		user       *Identity
		wantAllow  bool
		wantReview bool
		reason     string
	}{
		{name: "both allow", action: "refund", user: userWith("billing"), wantAllow: true},
		{name: "agent allows, user does not", action: "refund", user: userWith("support-agents"), reason: "none of their roles"},
		{name: "user allows, agent does not", action: "delete_customer", user: userWith("billing"), reason: "not in inherited role"},
		{name: "user role deny wins over another role's allow", action: "read_ssn", user: userWith("billing", "support-agents"), reason: `denied by role "support-agents"`},
		{name: "union of roles", action: "export_csv", user: userWith("billing", "support-agents"), wantAllow: true},
		{name: "role the policy does not know", action: "read_x", user: userWith("strangers"), reason: "none of their roles"},
		{name: "agent review, user allows: review", action: "refund", args: map[string]interface{}{"amount": 5000}, user: userWith("billing"), wantReview: true},
		{name: "agent review, user denies: deny", action: "refund", args: map[string]interface{}{"amount": 5000}, user: userWith("support-agents"), reason: "none of their roles"},
		{name: "confidence review kept, user allows", action: "low_conf_x", conf: 0.2, user: userWith("support-agents"), wantAllow: true, wantReview: true},
		{name: "claims-based rule on user.*", action: "export_csv", user: &Identity{Verified: true, ID: "bob", Claims: map[string]interface{}{"groups": []interface{}{"support-agents"}, "employment": "contractor"}}, reason: "contractors may not export"},
		{name: "space-separated roles claim", action: "refund", user: &Identity{Verified: true, ID: "c", Claims: map[string]interface{}{"groups": "support-agents billing"}}, wantAllow: true},
		{name: "no user: unchanged by default", action: "refund", wantAllow: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := oboReq(c.action, c.user)
			req.Args = c.args
			if c.conf != 0 {
				req.Confidence = c.conf
			}
			d, err := e.EvaluateAgent(ctx, req)
			require.NoError(t, err)
			require.Equal(t, c.wantAllow, d.Allowed, d.Reason)
			require.Equal(t, c.wantReview, d.RequiresHumanReview, d.Reason)
			if c.reason != "" {
				require.Contains(t, d.Reason, c.reason)
			}
		})
	}
}

func TestUserPermissions_DefaultReviewAndAbsentUser(t *testing.T) {
	ctx := context.Background()
	base := `
version: "1.0"
roles:
  r: {allow: ["*"]}
agent_scopes:
  support_bot: {inherits: r}
user_permissions:
  roles:
    viewer: {allow: ["read_*"]}
`
	for _, tc := range []struct {
		extra      string
		user       *Identity
		wantAllow  bool
		wantReview bool
	}{
		{"  default: human_review\n", userWith("viewer"), false, true},
		{"  absent_user: human_review\n", nil, false, true},
		{"  absent_user: deny\n", nil, false, false},
		{"  absent_user: allow\n", nil, true, false},
		{"", nil, true, false},
	} {
		e := New()
		require.NoError(t, e.LoadPolicyBytes([]byte(base+tc.extra)), tc.extra)
		d, err := e.EvaluateAgent(ctx, oboReq("write_x", tc.user))
		require.NoError(t, err)
		require.Equal(t, tc.wantAllow, d.Allowed, "%s: %s", tc.extra, d.Reason)
		require.Equal(t, tc.wantReview, d.RequiresHumanReview, "%s: %s", tc.extra, d.Reason)
	}

	for _, bad := range []string{"  default: allow\n", "  absent_user: maybe\n"} {
		require.Error(t, New().LoadPolicyBytes([]byte(base+bad)), bad)
	}
}

func TestUserPermissions_AbsentUserFlagInWhen(t *testing.T) {
	e := New()
	require.NoError(t, e.LoadPolicyBytes([]byte(`
version: "1.0"
rules:
  - id: background-refunds
    match: refund
    when: context.user_absent
    decision: human_review
roles:
  r: {allow: ["*"]}
agent_scopes:
  support_bot: {inherits: r}
`)))
	d, err := e.EvaluateAgent(context.Background(), oboReq("refund", nil))
	require.NoError(t, err)
	require.True(t, d.RequiresHumanReview)
	d, err = e.EvaluateAgent(context.Background(), oboReq("refund", userWith()))
	require.NoError(t, err)
	require.True(t, d.Allowed)
	require.False(t, d.RequiresHumanReview)
}

func TestUserAndAgentInRegoAndCedar(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	user := userWith("billing")
	user.Claims["sub"] = "ann"
	req := oboReq("refund", user)
	req.Agent = Identity{Verified: true, Method: "oidc", ID: "support_bot", Claims: map[string]interface{}{"repository": "acme/bot"}}

	rego := filepath.Join(dir, "p.rego")
	require.NoError(t, os.WriteFile(rego, []byte(`package lelu.authz
import rego.v1
default decision := {"allowed": false, "reason": "no"}
decision := {"allowed": true, "reason": "both"} if {
	input.agent.claims.repository == "acme/bot"
	input.user.present
	"billing" in input.user.claims.groups
	not input.user_absent
}
`), 0o600))
	e := New()
	require.NoError(t, e.LoadRegoPolicy(rego, "data.lelu.authz.decision"))
	d, err := e.EvaluateAgent(ctx, req)
	require.NoError(t, err)
	require.True(t, d.Allowed, d.Reason)
	d, err = e.EvaluateAgent(ctx, oboReq("refund", nil))
	require.NoError(t, err)
	require.False(t, d.Allowed)

	cedarPath := filepath.Join(dir, "p.cedar")
	require.NoError(t, os.WriteFile(cedarPath, []byte(`permit (principal, action, resource)
when { context.user.present && context.user.claims.groups.contains("billing") && context.agent.verified };
@decision("human_review")
permit (principal, action, resource) when { context.user_absent };
`), 0o600))
	e = New()
	require.NoError(t, e.LoadCedarPolicy(cedarPath))
	d, err = e.EvaluateAgent(ctx, req)
	require.NoError(t, err)
	require.True(t, d.Allowed, d.Reason)
	d, err = e.EvaluateAgent(ctx, oboReq("refund", nil))
	require.NoError(t, err)
	require.True(t, d.RequiresHumanReview, d.Reason)
}
