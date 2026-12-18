package evaluator

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// #380: auto_approve: task_aligned on a human_review rule.

func autoApprovePolicy(rule string) string {
	return fmt.Sprintf(`
version: "1.0"
rules:
%s
roles: {}
agent_scopes: {}
`, rule)
}

func TestAutoApprove_OnDecision(t *testing.T) {
	e := New()
	require.NoError(t, e.LoadPolicyBytes([]byte(autoApprovePolicy(`
  - id: issue-reads
    match: "list_issues"
    decision: human_review
    auto_approve: task_aligned
  - id: other-reads
    match: "read_*"
    decision: human_review`))))

	d, err := e.EvaluateAgent(context.Background(), AgentAuthRequest{Actor: "bot", Action: "list_issues", Confidence: 1})
	require.NoError(t, err)
	assert.True(t, d.RequiresHumanReview)
	assert.Equal(t, AutoApproveTaskAligned, d.AutoApprove)
	assert.Equal(t, "issue-reads", d.RuleID)

	// A rule without auto_approve leaves it off: no behavior change.
	d, err = e.EvaluateAgent(context.Background(), AgentAuthRequest{Actor: "bot", Action: "read_file", Confidence: 1})
	require.NoError(t, err)
	assert.True(t, d.RequiresHumanReview)
	assert.Empty(t, d.AutoApprove)
}

func TestAutoApprove_Validation(t *testing.T) {
	for _, tt := range []struct{ rule, want string }{
		{`
  - id: r
    match: "x"
    decision: human_review
    auto_approve: always`, `auto_approve "always" is not "task_aligned"`},
		{`
  - id: r
    match: "x"
    decision: allow
    auto_approve: task_aligned`, "auto_approve only applies to decision human_review"},
		{`
  - id: r
    match: "x"
    decision: deny
    auto_approve: task_aligned`, "auto_approve only applies to decision human_review"},
		{`
  - id: r
    match: "x"
    decision: human_review
    approvals_required: 2
    auto_approve: task_aligned`, "cannot be combined with approvals_required"},
	} {
		err := New().LoadPolicyBytes([]byte(autoApprovePolicy(tt.rule)))
		require.Error(t, err, tt.rule)
		assert.Contains(t, err.Error(), tt.want)
	}
}

func TestAutoApprove_Cedar(t *testing.T) {
	e := loadTestCedar(t, `
@id("issue-reads") @decision("human_review") @auto_approve("task_aligned")
permit (principal, action == Action::"list_issues", resource);

@id("issue-reads-too") @decision("human_review")
permit (principal, action == Action::"list_issues", resource) when { context.args has extra };

@id("file-reads") @decision("human_review")
permit (principal, action == Action::"read_file", resource);
`)
	ctx := context.Background()
	d, err := e.EvaluateAgent(ctx, agentReq("bot", "list_issues", nil))
	require.NoError(t, err)
	assert.True(t, d.RequiresHumanReview)
	assert.Equal(t, AutoApproveTaskAligned, d.AutoApprove)
	assert.Equal(t, "issue-reads", d.RuleID)

	// A second matching human_review permit without the annotation wins.
	d, err = e.EvaluateAgent(ctx, agentReq("bot", "list_issues", map[string]interface{}{"extra": "1"}))
	require.NoError(t, err)
	assert.True(t, d.RequiresHumanReview)
	assert.Empty(t, d.AutoApprove)

	d, err = e.EvaluateAgent(ctx, agentReq("bot", "read_file", nil))
	require.NoError(t, err)
	assert.True(t, d.RequiresHumanReview)
	assert.Empty(t, d.AutoApprove)
}

func TestAutoApprove_CedarLoadErrors(t *testing.T) {
	for name, src := range map[string]string{
		"bad mode": `@decision("human_review") @auto_approve("always") permit (principal, action, resource);`,
		"on allow": `@auto_approve("task_aligned") permit (principal, action, resource);`,
		"forbid":   `@auto_approve("task_aligned") forbid (principal, action, resource);`,
		"quorum":   `@decision("human_review") @approvals_required("2") @auto_approve("task_aligned") permit (principal, action, resource);`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "p.cedar")
			require.NoError(t, os.WriteFile(path, []byte(src), 0o600))
			require.Error(t, New().LoadCedarPolicy(path))
		})
	}
}

func TestAutoApprove_Rego(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.rego")
	require.NoError(t, os.WriteFile(path, []byte(`package lelu

import rego.v1

default authz := {"allowed": false, "requires_human_review": true, "reason": "held"}

authz := {"allowed": false, "requires_human_review": true, "auto_approve": "task_aligned", "reason": "held, may auto-approve"} if {
	input.action == "list_issues"
}

authz := {"allowed": true, "auto_approve": "task_aligned"} if {
	input.action == "view_report"
}

authz := {"allowed": false, "requires_human_review": true, "auto_approve": "yes"} if {
	input.action == "read_file"
}
`), 0o600))
	e := New()
	require.NoError(t, e.LoadRegoPolicy(path, "data.lelu.authz"))
	ctx := context.Background()

	d, err := e.EvaluateAgent(ctx, AgentAuthRequest{Actor: "a", Action: "list_issues", Confidence: 1})
	require.NoError(t, err)
	assert.Equal(t, AutoApproveTaskAligned, d.AutoApprove)
	assert.Equal(t, "rego", d.RuleID)

	for _, action := range []string{"view_report", "read_file", "other"} {
		d, err = e.EvaluateAgent(ctx, AgentAuthRequest{Actor: "a", Action: action, Confidence: 1})
		require.NoError(t, err)
		assert.Empty(t, d.AutoApprove, action)
	}
}

// When the user's permissions (#231) also ask for a person, the agent rule's
// auto_approve can't settle the review: the engine must not see it.
func TestAutoApprove_ClearedWhenUserNeedsReview(t *testing.T) {
	e := New()
	require.NoError(t, e.LoadPolicyBytes([]byte(`
version: "1.0"
rules:
  - id: issue-writes
    match: "write_issue"
    decision: human_review
    auto_approve: task_aligned
roles: {}
agent_scopes: {}
user_permissions:
  roles_claim: groups
  default: human_review
  absent_user: human_review
  roles:
    viewer: {allow: ["read_*"]}
    writer: {allow: ["write_*"]}
`)))
	ctx := context.Background()

	d, err := e.EvaluateAgent(ctx, oboReq("write_issue", userWith("writer")))
	require.NoError(t, err)
	assert.True(t, d.RequiresHumanReview)
	assert.Equal(t, AutoApproveTaskAligned, d.AutoApprove, "the user may write issues, so only the agent rule holds it")

	d, err = e.EvaluateAgent(ctx, oboReq("write_issue", userWith("viewer")))
	require.NoError(t, err)
	assert.True(t, d.RequiresHumanReview)
	assert.Empty(t, d.AutoApprove, "the user's permissions also want a person")

	d, err = e.EvaluateAgent(ctx, oboReq("write_issue", nil))
	require.NoError(t, err)
	assert.True(t, d.RequiresHumanReview)
	assert.Empty(t, d.AutoApprove, "absent user goes to review")
}
