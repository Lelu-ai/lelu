package nhi

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpsertLocalTools_IdempotentAndUpdatesInPlace(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, true)

	t1 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	summary1, err := f.inv.UpsertLocalTools(ctx, "acme", &LocalToolReport{
		Host:       "dev-laptop.local",
		ReportedAt: &t1,
		Tools: []LocalToolInput{
			{
				Agent:  "claude-code",
				Kind:   LocalToolKindMCPServer,
				Name:   "github",
				Target: "npx -y @modelcontextprotocol/server-github",
				Status: string(NHIStatusUnenforced),
			},
			{
				Agent:  "cursor",
				Kind:   LocalToolKindMCPServer,
				Name:   "stripe",
				Target: "npx lelu-mcp proxy -- npx @stripe/mcp",
				Status: string(NHIStatusEnforced),
			},
			{
				Agent:  "claude-code",
				Kind:   LocalToolKindSkill,
				Name:   "deploy-prod",
				Target: "~/.claude/skills/deploy-prod/SKILL.md",
				Status: string(NHIStatusUnenforced),
			},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "dev-laptop.local", summary1.Host)
	assert.Equal(t, "acme", summary1.TenantID)
	assert.Equal(t, 3, summary1.Upserted)
	assert.Equal(t, 1, summary1.Enforced)
	assert.Equal(t, 2, summary1.Unenforced)

	firstList, err := f.inv.List(ctx, "acme")
	require.NoError(t, err)
	require.Len(t, firstList, 3)

	// Re-report with github now enforced and updated target/timestamp.
	t2 := t1.Add(2 * time.Hour)
	summary2, err := f.inv.UpsertLocalTools(ctx, "acme", &LocalToolReport{
		Host:       "dev-laptop.local",
		ReportedAt: &t2,
		Tools: []LocalToolInput{
			{
				Agent:  "claude-code",
				Kind:   LocalToolKindMCPServer,
				Name:   "github",
				Target: "npx lelu-mcp proxy -- npx -y @modelcontextprotocol/server-github",
				Status: string(NHIStatusEnforced),
			},
			{
				Agent:  "cursor",
				Kind:   LocalToolKindMCPServer,
				Name:   "stripe",
				Target: "npx lelu-mcp proxy -- npx @stripe/mcp",
				Status: string(NHIStatusEnforced),
			},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, 2, summary2.Upserted)
	assert.Equal(t, 2, summary2.Enforced)
	assert.Equal(t, 0, summary2.Unenforced)

	secondList, err := f.inv.List(ctx, "acme")
	require.NoError(t, err)
	// Still 3 rows total — no duplicates created.
	require.Len(t, secondList, 3)

	var gh *NHIEntry
	for _, e := range secondList {
		if e.Name == "github" {
			gh = e
		}
	}
	require.NotNil(t, gh)
	assert.Equal(t, NHITypeLocalTool, gh.Type)
	assert.Equal(t, NHIStatusEnforced, gh.Status)
	assert.Equal(t, "dev-laptop.local", gh.Host)
	assert.Equal(t, "claude-code", gh.Agent)
	assert.Equal(t, LocalToolKindMCPServer, gh.Kind)
	assert.Equal(t, "npx lelu-mcp proxy -- npx -y @modelcontextprotocol/server-github", gh.Target)
	assert.Equal(t, t1.Unix(), gh.CreatedAt.Unix(), "created_at preserved on upsert")
	require.NotNil(t, gh.LastReportedAt)
	assert.Equal(t, t2.Unix(), gh.LastReportedAt.Unix(), "last_reported_at updated on upsert")

	// Get by ID works for local_tool entries too.
	fetched, err := f.inv.Get(ctx, gh.ID)
	require.NoError(t, err)
	assert.Equal(t, gh.ID, fetched.ID)
	assert.Equal(t, NHITypeLocalTool, fetched.Type)
}

func TestLocalToolsMergedIntoListScanAndStatsWithHostCounts(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, true)
	now := time.Now()
	f.agent("a1", "acme", "owner@acme.test", "active", `["read"]`, now)
	f.shadow("s1", "acme", "0123456789abcdef", 2)

	_, err := f.inv.UpsertLocalTools(ctx, "acme", &LocalToolReport{
		Host: "host-a",
		Tools: []LocalToolInput{
			{Agent: "claude-code", Kind: LocalToolKindMCPServer, Name: "fs", Target: "npx fs-mcp", Status: string(NHIStatusUnenforced)},
			{Agent: "claude-code", Kind: LocalToolKindHook, Name: "lelu-hook", Target: "lelu-hook", Status: string(NHIStatusEnforced)},
		},
	})
	require.NoError(t, err)
	_, err = f.inv.UpsertLocalTools(ctx, "acme", &LocalToolReport{
		Host: "host-b",
		Tools: []LocalToolInput{
			{Agent: "cursor", Kind: LocalToolKindMCPServer, Name: "db", Target: "https://mcp.db.internal/sse", Status: string(NHIStatusUnenforced)},
		},
	})
	require.NoError(t, err)

	all, err := f.inv.List(ctx, "acme")
	require.NoError(t, err)
	require.Len(t, all, 5)

	hostCounts := HostCounts(all)
	assert.Equal(t, HostToolCounts{Enforced: 1, Unenforced: 1, Total: 2}, hostCounts["host-a"])
	assert.Equal(t, HostToolCounts{Enforced: 0, Unenforced: 1, Total: 1}, hostCounts["host-b"])

	stats, err := f.inv.Stats(ctx, "acme")
	require.NoError(t, err)
	assert.Equal(t, 5, stats.TotalNHIs)
	assert.Equal(t, 3, stats.ByType[string(NHITypeLocalTool)])
	assert.Equal(t, 1, stats.ByStatus[string(NHIStatusEnforced)])
	assert.Equal(t, 2, stats.ByStatus[string(NHIStatusUnenforced)])
	assert.Equal(t, hostCounts, stats.ByHost)

	scan, err := f.inv.Scan(ctx, "acme")
	require.NoError(t, err)
	assert.Equal(t, hostCounts, scan.ByHost)
}

func TestSanitizeTarget(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		want     string
		forbiden []string
	}{
		{
			name:     "strips URL userinfo, query, and fragment",
			input:    "https://alice:s3cr3tPass@mcp.example.com:8443/v1/sse?api_key=tok_999#frag",
			want:     "https://mcp.example.com:8443/v1/sse",
			forbiden: []string{"alice", "s3cr3tPass", "tok_999", "frag"},
		},
		{
			name:     "strips leading env vars and sensitive CLI flags",
			input:    "GITHUB_TOKEN=ghp_secret123 npx -y mcp-server --header Authorization:Bearer_abc --token sk-12345 --url https://u:p@host.test/mcp?k=v",
			want:     "npx -y mcp-server --url https://host.test/mcp",
			forbiden: []string{"ghp_secret123", "Bearer_abc", "sk-12345", "u:p", "k=v"},
		},
		{
			name:     "keeps clean stdio command",
			input:    "npx -y @modelcontextprotocol/server-filesystem /workspace",
			want:     "npx -y @modelcontextprotocol/server-filesystem /workspace",
			forbiden: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SanitizeTarget(tc.input)
			assert.Equal(t, tc.want, got)
			for _, f := range tc.forbiden {
				assert.NotContains(t, got, f)
			}
		})
	}
}

func TestValidateReport_RejectsInvalidPayloads(t *testing.T) {
	assert.ErrorIs(t, ValidateReport(nil), ErrInvalidReport)
	assert.ErrorIs(t, ValidateReport(&LocalToolReport{Host: ""}), ErrInvalidReport)
	assert.ErrorIs(t, ValidateReport(&LocalToolReport{Host: "bad\nhost"}), ErrInvalidReport)
	assert.ErrorIs(t, ValidateReport(&LocalToolReport{
		Host:  "h",
		Tools: []LocalToolInput{{Agent: "cursor", Kind: "invalid_kind", Name: "x", Status: "enforced"}},
	}), ErrInvalidReport)
	assert.ErrorIs(t, ValidateReport(&LocalToolReport{
		Host:  "h",
		Tools: []LocalToolInput{{Agent: "cursor", Kind: LocalToolKindMCPServer, Name: "x", Status: "unknown"}},
	}), ErrInvalidReport)

	tooMany := make([]LocalToolInput, MaxLocalToolsPerReport+1)
	for i := range tooMany {
		tooMany[i] = LocalToolInput{Agent: "cursor", Kind: LocalToolKindMCPServer, Name: "s", Status: "unenforced"}
	}
	assert.ErrorIs(t, ValidateReport(&LocalToolReport{Host: "h", Tools: tooMany}), ErrInvalidReport)
}
