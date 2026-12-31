package nhi

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/evaluator"
)

func loadPolicy(t *testing.T, yamlStr string) *evaluator.Evaluator {
	t.Helper()
	ev := evaluator.New()
	require.NoError(t, ev.LoadPolicyBytes([]byte(yamlStr)))
	return ev
}

func findCOMBO01(fs []OWASPFinding) *OWASPFinding {
	for i := range fs {
		if fs[i].CheckID == "COMBO-01" {
			return &fs[i]
		}
	}
	return nil
}

func TestClassifyTool_Defaults(t *testing.T) {
	cases := []struct {
		tool string
		want []ToolCapability
	}{
		// private_read
		{"gmail_read", []ToolCapability{CapPrivateRead}},
		{"GmailRead", []ToolCapability{CapPrivateRead}},
		{"read_secrets", []ToolCapability{CapPrivateRead}},
		{"db_query", []ToolCapability{CapPrivateRead}},
		{"file_read", []ToolCapability{CapPrivateRead}},
		{"customer_read", []ToolCapability{CapPrivateRead}},
		// untrusted_input
		{"web_fetch", []ToolCapability{CapUntrustedInput}},
		{"fetch_url", []ToolCapability{CapUntrustedInput}},
		{"browse_page", []ToolCapability{CapUntrustedInput}},
		{"http_get", []ToolCapability{CapUntrustedInput}},
		{"github_issue_list", []ToolCapability{CapUntrustedInput}},
		// egress
		{"slack_post", []ToolCapability{CapEgress}},
		{"send_email", []ToolCapability{CapEgress}},
		{"http_post", []ToolCapability{CapEgress}},
		{"upload_file", []ToolCapability{CapEgress}},
		{"webhook_trigger", []ToolCapability{CapEgress}},
		{"git_push", []ToolCapability{CapEgress}},
		// destructive
		{"delete_user", []ToolCapability{CapDestructive}},
		{"drop_table", []ToolCapability{CapDestructive}},
		{"exec_shell", []ToolCapability{CapDestructive}},
		{"refund_order", []ToolCapability{CapDestructive}},
		// unmatched tools return empty cleanly
		{"calculator", nil},
		{"format_date", nil},
		{"ping", nil},
		{"postgres_query", nil},
		{"", nil},
		{"*", nil},
	}

	for _, c := range cases {
		t.Run(c.tool, func(t *testing.T) {
			got := ClassifyTool(c.tool, nil)
			assert.Equal(t, c.want, got)
		})
	}
}

func TestClassifyTool_PolicyOverridesAndSessionRules(t *testing.T) {
	ev := loadPolicy(t, `
version: "1.0"
session_rules:
  sensitive_read: ["ledger_inspect*"]
  egress: ["pigeon_dispatch*"]
tool_capabilities:
  private_read: ["acme_vault_*"]
  untrusted_input: ["partner_feed*"]
  egress: ["relay_out*"]
  destructive: ["nuke_*"]
`)
	pp := ev.PosturePolicy()
	require.NotNil(t, pp)

	assert.Equal(t, []ToolCapability{CapPrivateRead}, ClassifyTool("acme_vault_get", pp))
	assert.Equal(t, []ToolCapability{CapPrivateRead}, ClassifyTool("ledger_inspect_tx", pp))
	assert.Equal(t, []ToolCapability{CapUntrustedInput}, ClassifyTool("partner_feed_pull", pp))
	assert.Equal(t, []ToolCapability{CapEgress}, ClassifyTool("relay_out_v2", pp))
	assert.Equal(t, []ToolCapability{CapEgress}, ClassifyTool("pigeon_dispatch_msg", pp))
	assert.Equal(t, []ToolCapability{CapDestructive}, ClassifyTool("nuke_cluster", pp))
	assert.Empty(t, ClassifyTool("harmless_helper", pp))
}

func TestClassifyTool_NoneRemovesBuiltInCapabilities(t *testing.T) {
	ev := loadPolicy(t, `
version: "1.0"
tool_capabilities:
  none: ["post_process_*"]
`)
	pp := ev.PosturePolicy()
	assert.Equal(t, []ToolCapability{CapEgress}, ClassifyTool("post_process_image", nil))
	assert.Empty(t, ClassifyTool("post_process_image", pp))
	assert.Equal(t, []ToolCapability{CapEgress}, ClassifyTool("post_message", pp))
}

func TestPolicyScope_ManyToolsIsNotScopeSprawl(t *testing.T) {
	tools := []string{"a", "b", "c", "d", "e", "f", "g"}
	assert.Empty(t, checkNHI05Overprivileged(&NHIEntry{Name: "s", Type: NHITypePolicyScope, Scopes: tools}))
	assert.NotEmpty(t, checkNHI05Overprivileged(&NHIEntry{Name: "a", Type: NHITypeRegisteredAgent, Scopes: tools}))
}

func TestPolicyToolCapabilitiesValidation(t *testing.T) {
	ev := evaluator.New()
	err := ev.LoadPolicyBytes([]byte(`
version: "1.0"
tool_capabilities:
  bogus_cap: ["foo_*"]
`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown capability")

	err = ev.LoadPolicyBytes([]byte(`
version: "1.0"
tool_capabilities:
  egress: [""]
`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must not be empty")
}

func TestCOMBO01_FiresOnLethalTrifecta(t *testing.T) {
	e := &NHIEntry{
		ID:         "agent-1",
		Name:       "inbox-assistant",
		Type:       NHITypeRegisteredAgent,
		Status:     NHIStatusActive,
		OwnerEmail: "sec@acme.test",
		Scopes:     []string{"gmail_read", "web_fetch", "slack_post"},
	}

	fs := RunChecks(context.Background(), nil, e)
	f := findCOMBO01(fs)
	require.NotNil(t, f, "expected COMBO-01 finding")
	assert.Equal(t, "high", f.Severity)
	assert.Contains(t, f.Description, "gmail_read")
	assert.Contains(t, f.Description, "web_fetch")
	assert.Contains(t, f.Description, "slack_post")
	assert.Contains(t, f.Remediation, "session_rules")
	assert.Contains(t, f.Remediation, "human_review")
	assert.Contains(t, f.Remediation, "split")
}

func TestCOMBO01_ClearedByHumanReview(t *testing.T) {
	ev := loadPolicy(t, `
version: "1.0"
rules:
  - id: gate-slack
    match: "slack_post"
    decision: human_review
    reason: "Require approval before posting to Slack"
roles:
  assistant_role:
    allow: ["gmail_read", "web_fetch", "slack_post"]
agent_scopes:
  inbox-assistant:
    inherits: assistant_role
`)
	e := &NHIEntry{
		ID:          "agent-1",
		Name:        "inbox-assistant",
		PolicyScope: "inbox-assistant",
		Type:        NHITypeRegisteredAgent,
		Status:      NHIStatusActive,
		OwnerEmail:  "sec@acme.test",
		Scopes:      []string{"gmail_read", "web_fetch", "slack_post"},
	}

	fs := RunChecksWithPolicy(context.Background(), nil, e, ev.PosturePolicy(), nil)
	assert.Nil(t, findCOMBO01(fs), "COMBO-01 should clear when egress is routed to human_review")
}

func TestCOMBO01_ClearedByDeny(t *testing.T) {
	t.Run("top-level deny rule", func(t *testing.T) {
		ev := loadPolicy(t, `
version: "1.0"
rules:
  - id: deny-slack
    match: "slack_post"
    decision: deny
roles:
  assistant_role:
    allow: ["gmail_read", "web_fetch", "slack_post"]
agent_scopes:
  inbox-assistant:
    inherits: assistant_role
`)
		e := &NHIEntry{
			Name:        "inbox-assistant",
			PolicyScope: "inbox-assistant",
			Type:        NHITypeRegisteredAgent,
			Status:      NHIStatusActive,
			Scopes:      []string{"gmail_read", "web_fetch", "slack_post"},
		}
		assert.Nil(t, findCOMBO01(RunChecksWithPolicy(context.Background(), nil, e, ev.PosturePolicy(), nil)))
	})

	t.Run("agent_scope deny list", func(t *testing.T) {
		ev := loadPolicy(t, `
version: "1.0"
roles:
  assistant_role:
    allow: ["gmail_read", "web_fetch", "slack_post"]
agent_scopes:
  inbox-assistant:
    inherits: assistant_role
    deny: ["slack_post"]
`)
		e := &NHIEntry{
			Name:        "inbox-assistant",
			PolicyScope: "inbox-assistant",
			Type:        NHITypeRegisteredAgent,
			Status:      NHIStatusActive,
		}
		assert.Nil(t, findCOMBO01(RunChecksWithPolicy(context.Background(), nil, e, ev.PosturePolicy(), nil)))
	})
}

func TestCOMBO01_ClearedBySessionRules(t *testing.T) {
	e := &NHIEntry{
		Name:   "inbox-assistant",
		Type:   NHITypeRegisteredAgent,
		Status: NHIStatusActive,
		Scopes: []string{"gmail_read", "web_fetch", "slack_post"},
	}

	t.Run("explicit sensitive_read and egress", func(t *testing.T) {
		ev := loadPolicy(t, `
version: "1.0"
session_rules:
  sensitive_read: ["gmail_*"]
  egress: ["slack_*"]
`)
		assert.Nil(t, findCOMBO01(RunChecksWithPolicy(context.Background(), nil, e, ev.PosturePolicy(), nil)))
	})

	t.Run("sensitive_read with default egress patterns", func(t *testing.T) {
		ev := loadPolicy(t, `
version: "1.0"
session_rules:
  sensitive_read: ["gmail_read"]
`)
		assert.Nil(t, findCOMBO01(RunChecksWithPolicy(context.Background(), nil, e, ev.PosturePolicy(), nil)))
	})

	t.Run("unrelated sensitive_read does not clear finding", func(t *testing.T) {
		ev := loadPolicy(t, `
version: "1.0"
session_rules:
  sensitive_read: ["read_secret*"]
  egress: ["slack_*"]
`)
		f := findCOMBO01(RunChecksWithPolicy(context.Background(), nil, e, ev.PosturePolicy(), nil))
		require.NotNil(t, f)
		assert.Contains(t, f.Description, "gmail_read")
		assert.Contains(t, f.Description, "slack_post")
	})
}

func TestCOMBO01_NotClearedByConditionalOrOtherActorRule(t *testing.T) {
	e := &NHIEntry{
		Name:   "inbox-assistant",
		Type:   NHITypeRegisteredAgent,
		Status: NHIStatusActive,
		Scopes: []string{"gmail_read", "web_fetch", "slack_post"},
	}

	t.Run("conditional when rule still fires COMBO-01", func(t *testing.T) {
		ev := loadPolicy(t, `
version: "1.0"
rules:
  - id: gate-public-slack
    match: "slack_post"
    when: 'args.channel == "#public"'
    decision: human_review
`)
		require.NotNil(t, findCOMBO01(RunChecksWithPolicy(context.Background(), nil, e, ev.PosturePolicy(), nil)))
	})

	t.Run("conditional allow before the gate still fires COMBO-01", func(t *testing.T) {
		ev := loadPolicy(t, `
version: "1.0"
rules:
  - id: allow-team-slack
    match: "slack_post"
    when: 'args.channel == "#team"'
    decision: allow
  - id: gate-slack
    match: "slack_post"
    decision: human_review
`)
		f := findCOMBO01(RunChecksWithPolicy(context.Background(), nil, e, ev.PosturePolicy(), nil))
		require.NotNil(t, f, "calls to #team are never reviewed")
		assert.Contains(t, f.Description, "slack_post")
	})

	t.Run("conditional allow before a deny still fires COMBO-01", func(t *testing.T) {
		ev := loadPolicy(t, `
version: "1.0"
rules:
  - id: allow-team-slack
    match: "slack_post"
    when: 'args.channel == "#team"'
    decision: allow
  - id: deny-slack
    match: "slack_post"
    decision: deny
`)
		require.NotNil(t, findCOMBO01(RunChecksWithPolicy(context.Background(), nil, e, ev.PosturePolicy(), nil)))
	})

	t.Run("conditional deny before the gate is cleared", func(t *testing.T) {
		ev := loadPolicy(t, `
version: "1.0"
rules:
  - id: deny-public-slack
    match: "slack_post"
    when: 'args.channel == "#public"'
    decision: deny
  - id: gate-slack
    match: "slack_post"
    decision: human_review
`)
		require.Nil(t, findCOMBO01(RunChecksWithPolicy(context.Background(), nil, e, ev.PosturePolicy(), nil)))
	})

	t.Run("rule scoped to a different actor still fires COMBO-01", func(t *testing.T) {
		ev := loadPolicy(t, `
version: "1.0"
rules:
  - id: gate-other-bot
    match: "slack_post"
    actor: "other-bot"
    decision: human_review
`)
		require.NotNil(t, findCOMBO01(RunChecksWithPolicy(context.Background(), nil, e, ev.PosturePolicy(), nil)))
	})
}

func TestCOMBO01_MissingCapabilityOrNonAgentDoesNotFire(t *testing.T) {
	cases := []struct {
		name  string
		entry NHIEntry
	}{
		{"no untrusted input", NHIEntry{Name: "a", Type: NHITypeRegisteredAgent, Scopes: []string{"gmail_read", "slack_post"}}},
		{"no private read", NHIEntry{Name: "b", Type: NHITypeRegisteredAgent, Scopes: []string{"web_fetch", "slack_post"}}},
		{"no egress", NHIEntry{Name: "c", Type: NHITypeRegisteredAgent, Scopes: []string{"gmail_read", "web_fetch"}}},
		{"credential entry", NHIEntry{Name: "d", Type: NHITypeCredential, Scopes: []string{"gmail_read", "web_fetch", "slack_post"}}},
		{"shadow agent", NHIEntry{Name: "e", Type: NHITypeShadowAgent, Scopes: []string{"gmail_read", "web_fetch", "slack_post"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Nil(t, findCOMBO01(RunChecks(context.Background(), nil, &c.entry)))
		})
	}
}

type staticMCPTools []string

func (s staticMCPTools) ListToolNames(_ string) []string { return s }

func TestInventory_PolicyScopesAndMCPTools(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, false)
	ev := loadPolicy(t, `
version: "1.0"
roles:
  trifecta_role:
    allow: ["gmail_read", "web_fetch", "slack_post"]
  wildcard_role:
    allow: ["*"]
agent_scopes:
  mail-bot:
    inherits: trifecta_role
  mcp-bot:
    inherits: wildcard_role
`)
	f.inv.SetPolicyProvider(ev)
	f.inv.SetToolProvider(staticMCPTools{"gmail_read", "web_fetch", "slack_post"})

	// Register an agent bound to mail-bot via metadata.policy_scope.
	now := time.Now().Unix()
	f.exec(`INSERT INTO registered_agents (id, tenant_id, name, owner_email, status, scopes, metadata, created_at, updated_at)
		VALUES ('a1', 'default', 'mail-worker', 'sec@acme.test', 'active', '[]', '{"policy_scope":"mail-bot"}', ?, ?)`, now, now)

	entries, err := f.inv.List(ctx, "")
	require.NoError(t, err)
	m := byID(entries)

	// Registered agent inherits mail-bot's tools and gets COMBO-01; no duplicate policy:mail-bot entry.
	require.Contains(t, m, "a1")
	assert.NotContains(t, m, "policy:mail-bot")
	f1 := findCOMBO01(m["a1"].Findings)
	require.NotNil(t, f1)
	assert.Contains(t, f1.Description, "gmail_read")
	assert.Contains(t, f1.Description, "web_fetch")
	assert.Contains(t, f1.Description, "slack_post")

	// Unregistered policy scope mcp-bot is surfaced as policy:mcp-bot and resolves pinned MCP tools.
	require.Contains(t, m, "policy:mcp-bot")
	assert.Equal(t, NHITypePolicyScope, m["policy:mcp-bot"].Type)
	f2 := findCOMBO01(m["policy:mcp-bot"].Findings)
	require.NotNil(t, f2)
	assert.Contains(t, f2.Description, "gmail_read")
	assert.Contains(t, f2.Description, "web_fetch")
	assert.Contains(t, f2.Description, "slack_post")

	// Get by "policy:<name>" works directly.
	got, err := f.inv.Get(ctx, "policy:mcp-bot")
	require.NoError(t, err)
	require.NotNil(t, findCOMBO01(got.Findings))

	// Tenant isolation: another tenant does not see default policy scopes.
	otherTenant, err := f.inv.List(ctx, "acme")
	require.NoError(t, err)
	assert.Empty(t, otherTenant)
}
