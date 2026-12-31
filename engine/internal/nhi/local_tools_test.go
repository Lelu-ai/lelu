package nhi

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func tool(name, source, coverage string) LocalTool {
	return LocalTool{Agent: "cursor", Kind: LocalToolMCPServer, Name: name, Source: source, Launch: "npx srv", Coverage: coverage}
}

func inProject(t LocalTool) LocalTool {
	t.InProject = true
	return t
}

func (f *fixture) report(project string, complete bool, tools ...LocalTool) *LocalToolSummary {
	f.t.Helper()
	s, err := f.inv.ReportLocalTools(context.Background(), "", &LocalToolReport{Host: "laptop", Project: project, Complete: complete, Tools: tools})
	require.NoError(f.t, err)
	return s
}

// localTools maps "name source" to status.
func (f *fixture) localTools() map[string]NHIStatus {
	f.t.Helper()
	entries, err := f.inv.List(context.Background(), "default")
	require.NoError(f.t, err)
	out := map[string]NHIStatus{}
	for _, e := range entries {
		if e.Type == NHITypeLocalTool {
			out[e.Name+" "+e.Source] = e.Status
		}
	}
	return out
}

func TestReportLocalTools_UpdatesInsteadOfDuplicating(t *testing.T) {
	f := newFixture(t, false)
	first := f.report("~/p", true, tool("a", "~/.cursor/mcp.json", CoverageNone), tool("b", "~/.cursor/mcp.json", CoverageProxy))
	assert.Equal(t, 1, first.Enforced)
	assert.Equal(t, 1, first.Unenforced)

	second := f.report("~/p", true, tool("a", "~/.cursor/mcp.json", CoverageProxy), tool("b", "~/.cursor/mcp.json", CoverageProxy))
	assert.Equal(t, 0, second.Removed)
	assert.Equal(t, map[string]NHIStatus{"a ~/.cursor/mcp.json": NHIStatusEnforced, "b ~/.cursor/mcp.json": NHIStatusEnforced}, f.localTools())
}

func TestReportLocalTools_StatusFromCoverage(t *testing.T) {
	f := newFixture(t, false)
	var tools []LocalTool
	for _, c := range []string{CoverageProxy, CoverageHook, CoverageLelu, CoverageHookShadow, CoverageNone} {
		tools = append(tools, tool(c, "f", c))
	}
	f.report("~", true, tools...)
	assert.Equal(t, map[string]NHIStatus{
		"proxy f": NHIStatusEnforced, "hook f": NHIStatusEnforced, "lelu f": NHIStatusEnforced,
		// The hook records there and blocks nothing.
		"hook_shadow f": NHIStatusUnenforced, "none f": NHIStatusUnenforced,
	}, f.localTools())
}

func TestReportLocalTools_SameNameInTwoFiles(t *testing.T) {
	f := newFixture(t, false)
	f.report("~/p", true, tool("db", "~/.cursor/mcp.json", CoverageProxy), inProject(tool("db", "~/p/.cursor/mcp.json", CoverageNone)))
	assert.Equal(t, map[string]NHIStatus{"db ~/.cursor/mcp.json": NHIStatusEnforced, "db ~/p/.cursor/mcp.json": NHIStatusUnenforced}, f.localTools())

	// Twice in one file: the unenforced one isn't hidden, whatever the order.
	for _, order := range [][]string{{CoverageProxy, CoverageNone}, {CoverageNone, CoverageProxy}} {
		f.report("~/p", true, tool("db", "f", order[0]), tool("db", "f", order[1]))
		assert.Equal(t, map[string]NHIStatus{"db f": NHIStatusUnenforced}, f.localTools())
	}
}

func TestReportLocalTools_RemovesWhatIsGone(t *testing.T) {
	f := newFixture(t, false)
	f.report("~/p", true, tool("a", "u", CoverageNone), tool("b", "u", CoverageNone), inProject(tool("p", "~/p/.mcp.json", CoverageNone)))
	_, err := f.inv.ReportLocalTools(context.Background(), "", &LocalToolReport{Host: "other", Project: "~/q", Complete: true, Tools: []LocalTool{tool("b", "u2", CoverageNone)}})
	require.NoError(t, err)

	// Another project's tools stay, and so do another machine's.
	s := f.report("~/q", true, tool("a", "u", CoverageNone))
	assert.Equal(t, 1, s.Removed)
	assert.Equal(t, map[string]NHIStatus{"a u": NHIStatusUnenforced, "p ~/p/.mcp.json": NHIStatusUnenforced, "b u2": NHIStatusUnenforced}, f.localTools())

	// A run that couldn't read a file can't tell what is gone.
	assert.Equal(t, 0, f.report("~/p", false).Removed)
	assert.Len(t, f.localTools(), 3)
	assert.Equal(t, 2, f.report("~/p", true).Removed)
	assert.Len(t, f.localTools(), 1)
}

func TestReportLocalTools_KeepsTenantsApart(t *testing.T) {
	f := newFixture(t, false)
	ctx := context.Background()
	for _, tenant := range []string{"t1", "t2"} {
		_, err := f.inv.ReportLocalTools(ctx, tenant, &LocalToolReport{Host: "h", Project: "~", Complete: true, Tools: []LocalTool{tool(tenant, "f", CoverageNone)}})
		require.NoError(t, err)
	}
	entries, err := f.inv.List(ctx, "t1")
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "t1", entries[0].Name)
}

// Only a launch without arguments is kept, whatever a client sends. These are
// the leaks found in review of an earlier version (#535).
func TestReportLocalTools_DropsArguments(t *testing.T) {
	for _, launch := range []string{
		"npx srv --access-token SECRET",
		"npx srv --github-token=SECRET",
		"docker run -eAPI_KEY=SECRET img",
		"Server=db;Password=SECRET",
		"https://mcp.example.test/s/SECRET/mcp",
		"https://mcp.example.test?key=SECRET",
		"https://u:SECRET@mcp.example.test",
		`curl -H "Authorization: Bearer SECRET" https://h.test`,
		`sh -c "srv --db=1 postgres://u:SECRET@db/x"`,
		"API_KEY=SECRET srv",
		"npx https://x.test/SECRET.tgz",
		"srv\nSECRET",
	} {
		assert.Empty(t, safeLaunch(launch), launch)
	}
	for _, launch := range []string{
		"npx @playwright/mcp", "uvx mcp-server-git", "npm exec pkg", "docker", "node", "https://mcp.example.com", "http://[::1]:3000",
		"npx a package from a URL", "a remote server", "a local command",
	} {
		assert.Equal(t, launch, safeLaunch(launch))
	}

	f := newFixture(t, false)
	leaky := tool("a", "f", CoverageNone)
	leaky.Launch = "npx srv --token SECRET"
	f.report("~", true, leaky)
	entries, err := f.inv.List(context.Background(), "")
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Empty(t, entries[0].Launch)
}

func TestReportLocalTools_RefusesInvalid(t *testing.T) {
	f := newFixture(t, false)
	ok := func() *LocalToolReport {
		return &LocalToolReport{Host: "h", Project: "~", Complete: true, Tools: []LocalTool{tool("a", "f", CoverageNone)}}
	}
	for name, change := range map[string]func(*LocalToolReport){
		"no host":         func(r *LocalToolReport) { r.Host = "" },
		"no project":      func(r *LocalToolReport) { r.Project = "" },
		"control in host": func(r *LocalToolReport) { r.Host = "h\x1b[2J" },
		"kind":            func(r *LocalToolReport) { r.Tools[0].Kind = "hook" },
		"coverage":        func(r *LocalToolReport) { r.Tools[0].Coverage = "enforced" },
		"no name":         func(r *LocalToolReport) { r.Tools[0].Name = "" },
		"long name":       func(r *LocalToolReport) { r.Tools[0].Name = strings.Repeat("é", 256) },
		"bidi in source":  func(r *LocalToolReport) { r.Tools[0].Source = "a\u202eb" },
		"too many":        func(r *LocalToolReport) { r.Tools = make([]LocalTool, maxLocalTools+1) },
	} {
		r := ok()
		change(r)
		_, err := f.inv.ReportLocalTools(context.Background(), "", r)
		assert.ErrorIs(t, err, ErrInvalidReport, name)
	}
	assert.Empty(t, f.localTools(), "a refused report stores nothing")
	_, err := f.inv.ReportLocalTools(context.Background(), "", ok())
	assert.NoError(t, err)
}

func TestLocalTools_FindingsCountsAndGet(t *testing.T) {
	f := newFixture(t, false)
	skill := tool("deploy", "s", CoverageHookShadow)
	skill.Kind = LocalToolSkill
	f.report("~", true, tool("open", "f", CoverageNone), tool("proxied", "f", CoverageProxy), skill)
	f.exec(`UPDATE local_tools SET reported_at = ? WHERE name = 'proxied'`, time.Now().AddDate(0, 0, -31).Unix())

	ctx := context.Background()
	stats, err := f.inv.Stats(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, map[string]HostCounts{"laptop": {Unenforced: 2, Stale: 1}}, stats.ByHost)
	assert.Equal(t, 3, stats.ByType["local_tool"])

	entries, err := f.inv.List(ctx, "")
	require.NoError(t, err)
	severity := map[string]string{}
	for _, e := range entries {
		for _, finding := range e.Findings {
			assert.Equal(t, "LOCAL-01", finding.CheckID)
			severity[e.Name] = finding.Severity
		}
		got, err := f.inv.Get(ctx, e.ID)
		require.NoError(t, err)
		assert.Equal(t, e, got)
	}
	assert.Equal(t, map[string]string{"open": "medium", "deploy": "low"}, severity)
}
