package nhi

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"
)

// Local tool kind constants.
const (
	LocalToolKindMCPServer = "mcp_server"
	LocalToolKindSkill     = "skill"
	LocalToolKindHook      = "hook"
)

// Validation limits for incoming host inventory reports.
const (
	MaxLocalToolsPerReport = 500
	MaxHostLength          = 255
	MaxAgentLength         = 128
	MaxNameLength          = 255
	MaxTargetLength        = 512
)

// ErrInvalidReport indicates a client-supplied inventory report failed validation.
var ErrInvalidReport = errors.New("invalid inventory report")

// LocalToolInput represents a single sanitized local tool entry reported by a host.
// Secret fields (env, headers, tokens, passwords) are intentionally excluded.
type LocalToolInput struct {
	Agent   string `json:"agent"`
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Target  string `json:"target,omitempty"`
	Command string `json:"command,omitempty"`
	URL     string `json:"url,omitempty"`
	Status  string `json:"status"`
}

// LocalToolReport is the request payload for POST /v1/nhi/inventory.
type LocalToolReport struct {
	Host       string           `json:"host"`
	Tools      []LocalToolInput `json:"tools"`
	ReportedAt *time.Time       `json:"reported_at,omitempty"`
}

// ReportSummary is returned after upserting a host's local tool report.
type ReportSummary struct {
	Host       string    `json:"host"`
	TenantID   string    `json:"tenant_id"`
	Upserted   int       `json:"upserted"`
	Enforced   int       `json:"enforced"`
	Unenforced int       `json:"unenforced"`
	ReportedAt time.Time `json:"reported_at"`
}

// HostToolCounts summarizes enforced vs. unenforced local tools on a single host.
type HostToolCounts struct {
	Enforced   int `json:"enforced"`
	Unenforced int `json:"unenforced"`
	Total      int `json:"total"`
}

const localToolsDDL = `
CREATE TABLE IF NOT EXISTS local_tools (
	id               TEXT PRIMARY KEY,
	tenant_id        TEXT NOT NULL DEFAULT 'default',
	host             TEXT NOT NULL,
	agent            TEXT NOT NULL,
	kind             TEXT NOT NULL,
	name             TEXT NOT NULL,
	target           TEXT NOT NULL DEFAULT '',
	status           TEXT NOT NULL,
	created_at       INTEGER NOT NULL,
	last_reported_at INTEGER NOT NULL,
	UNIQUE(tenant_id, host, agent, kind, name)
);
CREATE INDEX IF NOT EXISTS idx_local_tools_tenant_host ON local_tools(tenant_id, host);
`

func initLocalToolsTable(db *sql.DB) error {
	_, err := db.Exec(localToolsDDL)
	return err
}

func localToolID(tenantID, host, agent, kind, name string) string {
	h := sha256.New()
	for _, part := range []string{tenantID, host, agent, kind, name} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return "lt_" + hex.EncodeToString(h.Sum(nil))[:16]
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func validLocalToolKind(kind string) bool {
	switch kind {
	case LocalToolKindMCPServer, LocalToolKindSkill, LocalToolKindHook:
		return true
	default:
		return false
	}
}

func validLocalToolStatus(status string) bool {
	switch status {
	case string(NHIStatusEnforced), string(NHIStatusUnenforced):
		return true
	default:
		return false
	}
}

// sensitiveFlags are CLI flags whose values commonly hold credentials or env vars.
var sensitiveFlags = map[string]bool{
	"-h":              true,
	"--header":        true,
	"--headers":       true,
	"-e":              true,
	"--env":           true,
	"--token":         true,
	"--api-key":       true,
	"--apikey":        true,
	"--auth":          true,
	"--authorization": true,
	"--password":      true,
	"--passwd":        true,
	"--secret":        true,
	"--bearer":        true,
	"--key":           true,
	"--proxy-api-key": true,
	"--client-secret": true,
}

// SanitizeTarget strips URL credentials/query strings and sensitive CLI flags or
// inline environment assignments from a target command or URL as defense-in-depth.
func SanitizeTarget(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if looksLikeURL(s) {
		return sanitizeURLString(s)
	}

	tokens := strings.Fields(s)
	if len(tokens) == 0 {
		return ""
	}

	// Drop leading KEY=VALUE environment assignments before the executable.
	start := 0
	for start < len(tokens) && isEnvAssignment(tokens[start]) {
		start++
	}
	tokens = tokens[start:]

	out := make([]string, 0, len(tokens))
	skipNext := false
	for _, tok := range tokens {
		if skipNext {
			skipNext = false
			continue
		}
		lower := strings.ToLower(tok)

		// Handle --flag=value where flag is sensitive.
		if eq := strings.IndexByte(lower, '='); eq > 0 && strings.HasPrefix(lower, "-") {
			flagName := lower[:eq]
			if sensitiveFlags[flagName] {
				continue
			}
			// If value side is a URL, sanitize it.
			val := tok[eq+1:]
			if looksLikeURL(val) {
				out = append(out, tok[:eq+1]+sanitizeURLString(val))
				continue
			}
			if looksLikeSecretValue(val) {
				continue
			}
		}

		// Handle --flag value where flag is sensitive.
		if sensitiveFlags[lower] && tok != "-h" {
			// Note: -H is header in curl/etc., whereas lowercase -h is usually help.
			skipNext = true
			continue
		}
		if tok == "-H" {
			skipNext = true
			continue
		}

		// Strip inline KEY=VALUE if it looks like an env var or secret.
		if isEnvAssignment(tok) {
			continue
		}

		// Sanitize URL arguments.
		if looksLikeURL(tok) {
			out = append(out, sanitizeURLString(tok))
			continue
		}

		// Drop raw token/secret-looking arguments.
		if looksLikeSecretValue(tok) {
			continue
		}

		out = append(out, tok)
	}

	joined := strings.Join(out, " ")
	if len(joined) > MaxTargetLength {
		joined = joined[:MaxTargetLength]
	}
	return joined
}

func looksLikeURL(s string) bool {
	lower := strings.ToLower(s)
	for _, prefix := range []string{
		"http://", "https://", "ws://", "wss://", "sse://",
		"postgres://", "postgresql://", "mysql://", "redis://",
		"mongodb://", "mongodb+srv://", "amqp://", "amqps://",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func sanitizeURLString(raw string) string {
	u, err := url.Parse(raw)
	if err == nil && u.Scheme != "" && u.Host != "" {
		u.User = nil
		u.RawQuery = ""
		u.Fragment = ""
		res := u.String()
		if len(res) > MaxTargetLength {
			return res[:MaxTargetLength]
		}
		return res
	}
	// Fallback stripping for malformed URLs.
	s := raw
	if idx := strings.Index(s, "://"); idx >= 0 {
		rest := s[idx+3:]
		if at := strings.IndexByte(rest, '@'); at >= 0 {
			slash := strings.IndexByte(rest, '/')
			if slash == -1 || at < slash {
				s = s[:idx+3] + rest[at+1:]
			}
		}
	}
	if q := strings.IndexAny(s, "?#"); q >= 0 {
		s = s[:q]
	}
	if len(s) > MaxTargetLength {
		s = s[:MaxTargetLength]
	}
	return s
}

func isEnvAssignment(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	key := tok[:eq]
	if strings.HasPrefix(key, "-") {
		return false
	}
	for i, r := range key {
		if i == 0 && !(r >= 'A' && r <= 'Z') && r != '_' {
			return false
		}
		if !((r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_') {
			return false
		}
	}
	return true
}

func looksLikeSecretValue(tok string) bool {
	lower := strings.ToLower(tok)
	for _, prefix := range []string{
		"bearer ", "basic ", "ghp_", "gho_", "ghu_", "ghs_", "ghr_",
		"github_pat_", "sk-", "sk_live_", "sk_test_", "xoxb-", "xoxp-",
		"xoxa-", "akia", "lelu_sk_", "lelu_live_", "lelu_test_",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

// ValidateReport validates a LocalToolReport before persistence.
func ValidateReport(report *LocalToolReport) error {
	if report == nil {
		return fmt.Errorf("%w: report body is required", ErrInvalidReport)
	}
	host := strings.TrimSpace(report.Host)
	if host == "" {
		return fmt.Errorf("%w: host is required", ErrInvalidReport)
	}
	if len(host) > MaxHostLength || hasControlChars(host) {
		return fmt.Errorf("%w: host must be <= %d characters without control characters", ErrInvalidReport, MaxHostLength)
	}
	if len(report.Tools) > MaxLocalToolsPerReport {
		return fmt.Errorf("%w: too many tools (%d > max %d)", ErrInvalidReport, len(report.Tools), MaxLocalToolsPerReport)
	}

	for i, t := range report.Tools {
		agent := strings.TrimSpace(t.Agent)
		if agent == "" || len(agent) > MaxAgentLength || hasControlChars(agent) {
			return fmt.Errorf("%w: tools[%d].agent is required and must be <= %d characters", ErrInvalidReport, i, MaxAgentLength)
		}
		if !validLocalToolKind(t.Kind) {
			return fmt.Errorf("%w: tools[%d].kind %q must be one of mcp_server, skill, hook", ErrInvalidReport, i, t.Kind)
		}
		name := strings.TrimSpace(t.Name)
		if name == "" || len(name) > MaxNameLength || hasControlChars(name) {
			return fmt.Errorf("%w: tools[%d].name is required and must be <= %d characters", ErrInvalidReport, i, MaxNameLength)
		}
		if !validLocalToolStatus(t.Status) {
			return fmt.Errorf("%w: tools[%d].status %q must be enforced or unenforced", ErrInvalidReport, i, t.Status)
		}
		rawTarget := t.Target
		if rawTarget == "" {
			rawTarget = t.Command
		}
		if rawTarget == "" {
			rawTarget = t.URL
		}
		if len(rawTarget) > MaxTargetLength*2 || hasControlChars(rawTarget) {
			return fmt.Errorf("%w: tools[%d].target is invalid or too long", ErrInvalidReport, i)
		}
	}
	return nil
}

// UpsertLocalTools validates, sanitizes, and upserts all tools in report by
// (tenant_id, host, agent, kind, name) so repeated reports update in place.
func (inv *Inventory) UpsertLocalTools(ctx context.Context, tenantID string, report *LocalToolReport) (*ReportSummary, error) {
	if err := ValidateReport(report); err != nil {
		return nil, err
	}
	if tenantID == "" {
		tenantID = "default"
	}
	host := strings.TrimSpace(report.Host)
	now := time.Now().UTC()
	if report.ReportedAt != nil && !report.ReportedAt.IsZero() {
		now = report.ReportedAt.UTC()
	}
	nowUnix := now.Unix()

	tx, err := inv.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("nhi: begin local_tools tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO local_tools (
			id, tenant_id, host, agent, kind, name, target, status, created_at, last_reported_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(tenant_id, host, agent, kind, name) DO UPDATE SET
			target = excluded.target,
			status = excluded.status,
			last_reported_at = excluded.last_reported_at
	`)
	if err != nil {
		return nil, fmt.Errorf("nhi: prepare local_tools upsert: %w", err)
	}
	defer stmt.Close()

	// Deduplicate within a single report payload by (agent, kind, name).
	type toolKey struct {
		agent string
		kind  string
		name  string
	}
	deduped := make(map[toolKey]LocalToolInput, len(report.Tools))
	order := make([]toolKey, 0, len(report.Tools))
	for _, t := range report.Tools {
		k := toolKey{
			agent: strings.TrimSpace(t.Agent),
			kind:  t.Kind,
			name:  strings.TrimSpace(t.Name),
		}
		if _, exists := deduped[k]; !exists {
			order = append(order, k)
		}
		deduped[k] = t
	}

	summary := &ReportSummary{
		Host:       host,
		TenantID:   tenantID,
		ReportedAt: now,
	}

	for _, k := range order {
		t := deduped[k]
		rawTarget := t.Target
		if rawTarget == "" {
			rawTarget = t.Command
		}
		if rawTarget == "" {
			rawTarget = t.URL
		}
		target := SanitizeTarget(rawTarget)
		id := localToolID(tenantID, host, k.agent, k.kind, k.name)
		if _, err := stmt.ExecContext(ctx, id, tenantID, host, k.agent, k.kind, k.name, target, t.Status, nowUnix, nowUnix); err != nil {
			return nil, fmt.Errorf("nhi: upsert local_tool %q: %w", k.name, err)
		}
		summary.Upserted++
		if t.Status == string(NHIStatusEnforced) {
			summary.Enforced++
		} else {
			summary.Unenforced++
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("nhi: commit local_tools tx: %w", err)
	}
	return summary, nil
}

func (inv *Inventory) listLocalTools(ctx context.Context, tenantID string) ([]*NHIEntry, error) {
	q := `SELECT id, tenant_id, host, agent, kind, name, target, status, created_at, last_reported_at
	      FROM local_tools`
	args := []any{}
	if tenantID != "" {
		q += " WHERE tenant_id = ?"
		args = append(args, tenantID)
	}
	rows, err := inv.db.QueryContext(ctx, q, args...)
	if err != nil {
		// local_tools may not exist in an older read-only snapshot — treat as empty.
		return nil, nil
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
	row := inv.db.QueryRowContext(ctx,
		`SELECT id, tenant_id, host, agent, kind, name, target, status, created_at, last_reported_at
		 FROM local_tools WHERE id = ?`, id)
	return scanLocalTool(row)
}

func scanLocalTool(s scanner) (*NHIEntry, error) {
	var (
		e              NHIEntry
		statusStr      string
		createdAt      int64
		lastReportedAt int64
	)
	if err := s.Scan(
		&e.ID, &e.TenantID, &e.Host, &e.Agent, &e.Kind,
		&e.Name, &e.Target, &statusStr, &createdAt, &lastReportedAt,
	); err != nil {
		if err == sql.ErrNoRows {
			return nil, fmt.Errorf("not found")
		}
		return nil, err
	}
	e.Type = NHITypeLocalTool
	if statusStr == string(NHIStatusEnforced) {
		e.Status = NHIStatusEnforced
	} else {
		e.Status = NHIStatusUnenforced
	}
	e.Scopes = []string{}
	e.CreatedAt = time.Unix(createdAt, 0).UTC()
	reported := time.Unix(lastReportedAt, 0).UTC()
	e.LastSeen = reported
	e.LastReportedAt = &reported
	return &e, nil
}

// HostCounts computes per-host enforced and unenforced counts for local_tool entries.
func HostCounts(entries []*NHIEntry) map[string]HostToolCounts {
	out := make(map[string]HostToolCounts)
	for _, e := range entries {
		if e.Type != NHITypeLocalTool || e.Host == "" {
			continue
		}
		c := out[e.Host]
		if e.Status == NHIStatusEnforced {
			c.Enforced++
		} else {
			c.Unenforced++
		}
		c.Total++
		out[e.Host] = c
	}
	return out
}
