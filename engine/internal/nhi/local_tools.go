package nhi

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Local tools are the MCP servers and Skills that `lelu-mcp audit --report`
// found in the coding agents' configs on a machine. Most of them never call the
// engine, so this is the only way they reach the inventory.

// Kinds of local tool.
const (
	LocalToolMCPServer = "mcp_server"
	LocalToolSkill     = "skill"
)

// What stands between the agent and a local tool.
const (
	CoverageProxy      = "proxy"       // lelu-mcp proxy or gateway: policy decides every call
	CoverageHook       = "hook"        // Lelu's hook, in enforce mode
	CoverageHookShadow = "hook_shadow" // Lelu's hook, which only records
	CoverageLelu       = "lelu"        // Lelu's own MCP server
	CoverageNone       = "none"
)

const (
	maxLocalTools  = 1000
	maxToolName    = 255
	maxToolSource  = 1024
	localToolIDTag = "lt_"
)

// ErrInvalidReport is returned for a report that was refused. Nothing was stored.
var ErrInvalidReport = errors.New("invalid inventory report")

// LocalTool is one tool of a report. It has no field for arguments, environment
// values or headers, and the endpoint refuses fields that aren't here.
type LocalTool struct {
	Agent     string `json:"agent"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Source    string `json:"source"`     // the config file it was found in
	InProject bool   `json:"in_project"` // found only because the command ran in the report's project
	Launch    string `json:"launch,omitempty"`
	Coverage  string `json:"coverage"`
}

// LocalToolReport is everything found by one run on one machine: the tools that
// are there from any directory, and those of the project it ran in.
type LocalToolReport struct {
	Host    string `json:"host"`
	Project string `json:"project"`
	// Complete is false when a config file couldn't be read. What an earlier
	// report found is then kept, since it may only be out of sight.
	Complete bool        `json:"complete"`
	Tools    []LocalTool `json:"tools"`
}

// LocalToolSummary says what a report changed.
type LocalToolSummary struct {
	Host       string    `json:"host"`
	Enforced   int       `json:"enforced"`
	Unenforced int       `json:"unenforced"`
	Removed    int       `json:"removed"`
	ReportedAt time.Time `json:"reported_at"`
}

// HostCounts counts the local tools of one machine.
type HostCounts struct {
	Enforced   int `json:"enforced"`
	Unenforced int `json:"unenforced"`
	Stale      int `json:"stale"` // not in any report for 30 days
}

// A tool is keyed by the file it is in as well as its name: a server of the same
// name in the user's and a project's config are two servers, and one of them
// may be unenforced.
const localToolsDDL = `
CREATE TABLE IF NOT EXISTS local_tools (
	id          TEXT PRIMARY KEY,
	tenant_id   TEXT NOT NULL,
	host        TEXT NOT NULL,
	project     TEXT NOT NULL,
	agent       TEXT NOT NULL,
	kind        TEXT NOT NULL,
	name        TEXT NOT NULL,
	source      TEXT NOT NULL,
	launch      TEXT NOT NULL,
	coverage    TEXT NOT NULL,
	created_at  INTEGER NOT NULL,
	reported_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_local_tools_host ON local_tools(tenant_id, host, project);
`

func localToolID(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s", len(p), p)
	}
	return localToolIDTag + hex.EncodeToString(h.Sum(nil))[:32]
}

// launchShape is every launch lelu-mcp describes: a package runner and a package
// name, a bare program name, a URL without user, path or query, or a fixed text.
var launchShape = regexp.MustCompile(
	`^(?:(?:npx|bunx|uvx|npm exec|pnpm dlx|yarn dlx|bun x|uv tool run|pipx run) (?:a package from a URL|(?:@[A-Za-z0-9~][\w.~-]*/)?[A-Za-z0-9~][\w.~-]*)` +
		`|[\w.+-]{1,64}` +
		`|[a-z][a-z0-9+.-]*://[A-Za-z0-9.\-\[\]:]+` +
		`|a remote server|a local command)$`)

// safeLaunch drops a launch of any other shape, so arguments, and the secrets in
// them, aren't stored even if a client sends them.
func safeLaunch(s string) string {
	if len(s) > maxToolName || !launchShape.MatchString(s) {
		return ""
	}
	return s
}

func checkText(field, s string, limit int) error {
	if s == "" || utf8.RuneCountInString(s) > limit {
		return fmt.Errorf("%w: %s must have 1 to %d characters", ErrInvalidReport, field, limit)
	}
	if strings.ContainsFunc(s, func(r rune) bool { return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) }) {
		return fmt.Errorf("%w: %s has a control character", ErrInvalidReport, field)
	}
	return nil
}

func (t *LocalTool) validate(i int) error {
	field := func(name string) string { return fmt.Sprintf("tools[%d].%s", i, name) }
	if t.Kind != LocalToolMCPServer && t.Kind != LocalToolSkill {
		return fmt.Errorf("%w: %s must be %s or %s", ErrInvalidReport, field("kind"), LocalToolMCPServer, LocalToolSkill)
	}
	switch t.Coverage {
	case CoverageProxy, CoverageHook, CoverageHookShadow, CoverageLelu, CoverageNone:
	default:
		return fmt.Errorf("%w: %s must be proxy, hook, hook_shadow, lelu or none", ErrInvalidReport, field("coverage"))
	}
	return errors.Join(
		checkText(field("agent"), t.Agent, 64),
		checkText(field("name"), t.Name, maxToolName),
		checkText(field("source"), t.Source, maxToolSource),
	)
}

func coverageEnforces(coverage string) bool {
	return coverage == CoverageProxy || coverage == CoverageHook || coverage == CoverageLelu
}

// ReportLocalTools stores a report. Running it twice updates the entries, and a
// complete report removes those that are gone: the machine-wide ones and those
// of the project it ran in, never another project's.
func (inv *Inventory) ReportLocalTools(ctx context.Context, tenantID string, report *LocalToolReport) (*LocalToolSummary, error) {
	if err := errors.Join(checkText("host", report.Host, maxToolName), checkText("project", report.Project, maxToolSource)); err != nil {
		return nil, err
	}
	if len(report.Tools) > maxLocalTools {
		return nil, fmt.Errorf("%w: at most %d tools, got %d", ErrInvalidReport, maxLocalTools, len(report.Tools))
	}
	if tenantID == "" {
		tenantID = "default"
	}

	type row struct {
		LocalTool
		project string
	}
	rows := make(map[string]row, len(report.Tools))
	for i := range report.Tools {
		t := report.Tools[i]
		if err := t.validate(i); err != nil {
			return nil, err
		}
		t.Launch = safeLaunch(t.Launch)
		project := ""
		if t.InProject {
			project = report.Project
		}
		id := localToolID(tenantID, report.Host, project, t.Agent, t.Kind, t.Name, t.Source)
		// One file can list a name twice (OpenCode). Keep the unenforced one, so it isn't hidden.
		if prev, ok := rows[id]; ok && !coverageEnforces(prev.Coverage) {
			continue
		}
		rows[id] = row{t, project}
	}

	now := time.Now().UTC().Truncate(time.Second)
	summary := &LocalToolSummary{Host: report.Host, ReportedAt: now}

	tx, err := inv.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("nhi: store local tools: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for id, r := range rows {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO local_tools (id, tenant_id, host, project, agent, kind, name, source, launch, coverage, created_at, reported_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET launch = excluded.launch, coverage = excluded.coverage, reported_at = excluded.reported_at`,
			id, tenantID, report.Host, r.project, r.Agent, r.Kind, r.Name, r.Source, r.Launch, r.Coverage, now.Unix(), now.Unix(),
		); err != nil {
			return nil, fmt.Errorf("nhi: store local tool: %w", err)
		}
		if coverageEnforces(r.Coverage) {
			summary.Enforced++
		} else {
			summary.Unenforced++
		}
	}

	if report.Complete {
		stored, err := localToolIDs(ctx, tx, tenantID, report.Host, report.Project)
		if err != nil {
			return nil, fmt.Errorf("nhi: list stored local tools: %w", err)
		}
		for _, id := range stored {
			if _, ok := rows[id]; ok {
				continue
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM local_tools WHERE id = ?`, id); err != nil {
				return nil, fmt.Errorf("nhi: remove local tool: %w", err)
			}
			summary.Removed++
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("nhi: store local tools: %w", err)
	}
	return summary, nil
}

// localToolIDs lists what is stored for a machine and one project on it.
func localToolIDs(ctx context.Context, tx *sql.Tx, tenantID, host, project string) ([]string, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT id FROM local_tools WHERE tenant_id = ? AND host = ? AND project IN ('', ?)`, tenantID, host, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

const selectLocalTools = `SELECT id, tenant_id, host, agent, kind, name, source, launch, coverage, created_at, reported_at FROM local_tools`

func (inv *Inventory) listLocalTools(ctx context.Context, tenantID string) ([]*NHIEntry, error) {
	q := selectLocalTools
	args := []any{}
	if tenantID != "" {
		q += " WHERE tenant_id = ?"
		args = append(args, tenantID)
	}
	rows, err := inv.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*NHIEntry
	for rows.Next() {
		e, err := scanLocalTool(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (inv *Inventory) getLocalTool(ctx context.Context, id string) (*NHIEntry, error) {
	return scanLocalTool(inv.db.QueryRowContext(ctx, selectLocalTools+` WHERE id = ?`, id))
}

func scanLocalTool(s scanner) (*NHIEntry, error) {
	e := NHIEntry{Type: NHITypeLocalTool, Scopes: []string{}}
	var createdAt, reportedAt int64
	if err := s.Scan(
		&e.ID, &e.TenantID, &e.Host, &e.Agent, &e.Kind, &e.Name, &e.Source, &e.Launch, &e.Coverage, &createdAt, &reportedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("not found")
		}
		return nil, err
	}
	e.CreatedAt = time.Unix(createdAt, 0).UTC()
	e.LastSeen = time.Unix(reportedAt, 0).UTC()
	switch {
	case time.Since(e.LastSeen) > staleIdentityDays*24*time.Hour:
		e.Status = NHIStatusStale
	case coverageEnforces(e.Coverage):
		e.Status = NHIStatusEnforced
	default:
		e.Status = NHIStatusUnenforced
	}
	return &e, nil
}

// CountByHost counts the local tools among entries, per machine.
func CountByHost(entries []*NHIEntry) map[string]HostCounts {
	out := make(map[string]HostCounts)
	for _, e := range entries {
		if e.Type != NHITypeLocalTool {
			continue
		}
		c := out[e.Host]
		switch e.Status {
		case NHIStatusEnforced:
			c.Enforced++
		case NHIStatusUnenforced:
			c.Unenforced++
		default:
			c.Stale++
		}
		out[e.Host] = c
	}
	return out
}

// checkLOCAL01 flags a local tool that nothing of Lelu's checks. The ID is
// Lelu's own: the OWASP NHI top 10 has no risk for it.
func checkLOCAL01(e *NHIEntry) []OWASPFinding {
	if e.Type != NHITypeLocalTool || coverageEnforces(e.Coverage) {
		return nil
	}
	what, severity := "MCP server", "medium"
	remediation := "Put it behind `lelu-mcp proxy`, or install Lelu's hook with `lelu-mcp setup` (Claude Code and Codex CLI)."
	if e.Kind == LocalToolSkill {
		what, severity = "Skill", "low"
		remediation = "Install Lelu's hook with `lelu-mcp setup`, which checks the tool calls an agent makes when it follows a Skill."
	}
	why := "Nothing of Lelu's checks it."
	if e.Coverage == CoverageHookShadow {
		why = "Lelu's hook is in shadow mode there: it records calls and blocks none."
		remediation = "Turn blocking on: `echo enforce > ~/.lelu/claude-plugin/mode`."
	}
	return []OWASPFinding{{
		CheckID:     "LOCAL-01",
		Title:       "Unenforced Local Tool",
		Severity:    severity,
		Description: fmt.Sprintf("The %s %q of %s on %q is unenforced. %s", what, e.Name, e.Agent, e.Host, why),
		Remediation: remediation,
	}}
}
