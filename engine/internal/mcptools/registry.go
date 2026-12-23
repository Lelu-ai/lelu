package mcptools

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/injection"
)

// Sentinel errors returned by Registry operations.
var (
	ErrInvalidTool     = errors.New("mcptools: tool server and name are required")
	ErrPinNotFound     = errors.New("mcptools: tool pin not found")
	ErrNoPendingChange = errors.New("mcptools: tool has no pending change to accept")
	ErrHashMismatch    = errors.New("mcptools: expected_hash does not match pending tool definition")
	ErrPoisonedTool    = errors.New("mcptools: cannot accept tool definition containing prompt injection")
)

// PinStatus describes the lifecycle state of a tracked MCP tool definition.
type PinStatus string

const (
	StatusFirstSightPinned PinStatus = "first_sight_pinned"
	StatusPinned           PinStatus = "pinned"
	StatusDriftPending     PinStatus = "drift_pending_review"
	StatusTyposquatPending PinStatus = "typosquat_pending_review"
	StatusPoisoned         PinStatus = "poisoned"
)

// PinRecord is the durable record for one (tenant, server, tool) entry.
type PinRecord struct {
	TenantID            string          `json:"tenant_id,omitempty"`
	Server              string          `json:"server"`
	ToolName            string          `json:"tool_name"`
	Status              PinStatus       `json:"status"`
	PinnedHash          string          `json:"pinned_hash,omitempty"`
	PinnedDef           *ToolDefinition `json:"pinned_definition,omitempty"`
	FirstSeenAt         time.Time       `json:"first_seen_at"`
	UpdatedAt           time.Time       `json:"updated_at"`
	AcceptedBy          string          `json:"accepted_by,omitempty"`
	AcceptedAt          *time.Time      `json:"accepted_at,omitempty"`
	PendingHash         string          `json:"pending_hash,omitempty"`
	PendingDef          *ToolDefinition `json:"pending_definition,omitempty"`
	PendingReviewID     string          `json:"pending_review_id,omitempty"`
	PendingReviewIDs    []string        `json:"pending_review_ids,omitempty"`
	PendingReviewHash   string          `json:"pending_review_hash,omitempty"`
	ChangedFields       []string        `json:"changed_fields,omitempty"`
	DriftSeverity       Severity        `json:"drift_severity,omitempty"`
	AnnotationLoosened  bool            `json:"annotation_loosened,omitempty"`
	LoosenedAnnotations []string        `json:"loosened_annotations,omitempty"`
	TyposquatMatch      string          `json:"typosquat_match,omitempty"`
	TyposquatReason     TyposquatReason `json:"typosquat_reason,omitempty"`
}

func (p *PinRecord) clone() PinRecord {
	cp := *p
	if p.PinnedDef != nil {
		d := p.PinnedDef.Clone()
		cp.PinnedDef = &d
	}
	if p.PendingDef != nil {
		d := p.PendingDef.Clone()
		cp.PendingDef = &d
	}
	if p.AcceptedAt != nil {
		t := *p.AcceptedAt
		cp.AcceptedAt = &t
	}
	if len(p.ChangedFields) > 0 {
		cp.ChangedFields = append([]string(nil), p.ChangedFields...)
	}
	if len(p.PendingReviewIDs) > 0 {
		cp.PendingReviewIDs = append([]string(nil), p.PendingReviewIDs...)
	}
	if len(p.LoosenedAnnotations) > 0 {
		cp.LoosenedAnnotations = append([]string(nil), p.LoosenedAnnotations...)
	}
	return cp
}

// CheckResult is returned by Registry.Check for a tool observation or call.
type CheckResult struct {
	Decision            Decision          `json:"decision"`
	Status              PinStatus         `json:"status"`
	Server              string            `json:"server"`
	ToolName            string            `json:"tool_name"`
	ToolHash            string            `json:"tool_hash"`
	PreviousHash        string            `json:"previous_hash,omitempty"`
	ChangedFields       []string          `json:"changed_fields,omitempty"`
	Severity            Severity          `json:"severity,omitempty"`
	AnnotationLoosened  bool              `json:"annotation_loosened,omitempty"`
	LoosenedAnnotations []string          `json:"loosened_annotations,omitempty"`
	Reason              string            `json:"reason"`
	Injection           *injection.Result `json:"injection,omitempty"`
	Typosquat           *TyposquatResult  `json:"typosquat,omitempty"`
}

// AcceptResult summarizes a human-approved pin update for audit logging.
type AcceptResult struct {
	TenantID           string    `json:"tenant_id,omitempty"`
	Server             string    `json:"server"`
	ToolName           string    `json:"tool_name"`
	OldHash            string    `json:"old_hash,omitempty"`
	NewHash            string    `json:"new_hash"`
	ChangedFields      []string  `json:"changed_fields,omitempty"`
	DriftSeverity      Severity  `json:"drift_severity,omitempty"`
	AnnotationLoosened bool      `json:"annotation_loosened,omitempty"`
	AcceptedBy         string    `json:"accepted_by"`
	AcceptedAt         time.Time `json:"accepted_at"`
}

type pinKey struct {
	tenantID string
	server   string
	toolName string
}

type trustedServerEntry struct {
	TenantID  string
	Server    string
	TrustedBy string
	TrustedAt time.Time
}

// Registry tracks MCP tool pins and trusted server names per tenant.
// When constructed with NewSQLite(db), every mutation writes through to SQLite
// and state is reloaded on startup so pins survive engine restarts.
type Registry struct {
	mu      sync.Mutex
	db      *sql.DB
	pins    map[pinKey]*PinRecord
	trusted map[string]map[string]trustedServerEntry // tenantID -> server -> entry
}

const sqliteSchema = `
CREATE TABLE IF NOT EXISTS mcp_tool_pins (
	tenant_id  TEXT NOT NULL,
	server     TEXT NOT NULL,
	tool_name  TEXT NOT NULL,
	payload    TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	PRIMARY KEY (tenant_id, server, tool_name)
);
CREATE TABLE IF NOT EXISTS mcp_trusted_servers (
	tenant_id  TEXT NOT NULL,
	server     TEXT NOT NULL,
	trusted_by TEXT NOT NULL,
	trusted_at TEXT NOT NULL,
	PRIMARY KEY (tenant_id, server)
);
`

// NewInMemory creates an in-memory Registry with no database backing.
func NewInMemory() *Registry {
	return &Registry{
		pins:    make(map[pinKey]*PinRecord),
		trusted: make(map[string]map[string]trustedServerEntry),
	}
}

// NewSQLite creates a Registry backed by db, creating its tables if absent and
// loading existing pins and trusted servers into memory.
func NewSQLite(db *sql.DB) (*Registry, error) {
	if db == nil {
		return nil, errors.New("mcptools: db is required")
	}
	if _, err := db.Exec(sqliteSchema); err != nil {
		return nil, fmt.Errorf("mcptools: init schema: %w", err)
	}
	r := &Registry{
		db:      db,
		pins:    make(map[pinKey]*PinRecord),
		trusted: make(map[string]map[string]trustedServerEntry),
	}
	if err := r.load(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Registry) load() error {
	rows, err := r.db.Query(`SELECT tenant_id, server, tool_name, payload FROM mcp_tool_pins`)
	if err != nil {
		return fmt.Errorf("mcptools: load pins: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var tenantID, server, toolName, payload string
		if err := rows.Scan(&tenantID, &server, &toolName, &payload); err != nil {
			return fmt.Errorf("mcptools: scan pin: %w", err)
		}
		var rec PinRecord
		if err := json.Unmarshal([]byte(payload), &rec); err != nil {
			return fmt.Errorf("mcptools: unmarshal pin (%s/%s): %w", server, toolName, err)
		}
		rec.TenantID = tenantID
		rec.Server = server
		rec.ToolName = toolName
		r.pins[pinKey{tenantID: tenantID, server: server, toolName: toolName}] = &rec
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("mcptools: iterate pins: %w", err)
	}

	srows, err := r.db.Query(`SELECT tenant_id, server, trusted_by, trusted_at FROM mcp_trusted_servers`)
	if err != nil {
		return fmt.Errorf("mcptools: load trusted servers: %w", err)
	}
	defer srows.Close()
	for srows.Next() {
		var tenantID, server, trustedBy, trustedAtRaw string
		if err := srows.Scan(&tenantID, &server, &trustedBy, &trustedAtRaw); err != nil {
			return fmt.Errorf("mcptools: scan trusted server: %w", err)
		}
		ts, _ := time.Parse(time.RFC3339Nano, trustedAtRaw)
		if r.trusted[tenantID] == nil {
			r.trusted[tenantID] = make(map[string]trustedServerEntry)
		}
		r.trusted[tenantID][server] = trustedServerEntry{
			TenantID:  tenantID,
			Server:    server,
			TrustedBy: trustedBy,
			TrustedAt: ts,
		}
	}
	if err := srows.Err(); err != nil {
		return fmt.Errorf("mcptools: iterate trusted servers: %w", err)
	}
	return nil
}

func (r *Registry) persistPinLocked(rec *PinRecord) error {
	if r.db == nil {
		return nil
	}
	payload, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("mcptools: marshal pin: %w", err)
	}
	_, err = r.db.Exec(`
		INSERT INTO mcp_tool_pins (tenant_id, server, tool_name, payload, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(tenant_id, server, tool_name) DO UPDATE SET
			payload = excluded.payload,
			updated_at = excluded.updated_at`,
		rec.TenantID, rec.Server, rec.ToolName, string(payload), rec.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("mcptools: persist pin: %w", err)
	}
	return nil
}

func (r *Registry) persistTrustedLocked(entry trustedServerEntry) error {
	if r.db == nil {
		return nil
	}
	_, err := r.db.Exec(`
		INSERT INTO mcp_trusted_servers (tenant_id, server, trusted_by, trusted_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(tenant_id, server) DO UPDATE SET
			trusted_by = excluded.trusted_by,
			trusted_at = excluded.trusted_at`,
		entry.TenantID, entry.Server, entry.TrustedBy, entry.TrustedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("mcptools: persist trusted server: %w", err)
	}
	return nil
}

// TrustServer registers an MCP server name as trusted for tenantID so that
// confusable or edit-distance-1 lookalike server names are flagged.
func (r *Registry) TrustServer(_ context.Context, tenantID, server, trustedBy string) error {
	srv := strings.TrimSpace(server)
	if srv == "" {
		return errors.New("mcptools: server name is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.addTrustedLocked(tenantID, srv, trustedBy)
}

func (r *Registry) addTrustedLocked(tenantID, server, trustedBy string) error {
	if trustedBy == "" {
		trustedBy = "operator"
	}
	entry := trustedServerEntry{
		TenantID:  tenantID,
		Server:    server,
		TrustedBy: trustedBy,
		TrustedAt: time.Now().UTC(),
	}
	if err := r.persistTrustedLocked(entry); err != nil {
		return err
	}
	if r.trusted[tenantID] == nil {
		r.trusted[tenantID] = make(map[string]trustedServerEntry)
	}
	r.trusted[tenantID][server] = entry
	return nil
}

// TrustedServers returns the sorted list of trusted server names for tenantID.
func (r *Registry) TrustedServers(tenantID string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.trustedListLocked(tenantID)
}

func (r *Registry) trustedListLocked(tenantID string) []string {
	m := r.trusted[tenantID]
	if len(m) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(m))
	for s := range m {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// Check evaluates an MCP tool definition for prompt injection, server-name
// typosquatting, first-sight pinning, and rug-pull drift.
func (r *Registry) Check(_ context.Context, tenantID string, def ToolDefinition) (CheckResult, error) {
	srv := strings.TrimSpace(def.Server)
	name := strings.TrimSpace(def.Name)
	if srv == "" || name == "" {
		return CheckResult{}, ErrInvalidTool
	}
	defCopy := def.Clone()
	defCopy.Server = srv
	defCopy.Name = name

	newHash, err := CanonicalHash(defCopy)
	if err != nil {
		return CheckResult{}, err
	}

	// 1. Prompt-injection scan across every tool metadata text surface.
	inj := injection.DetectToolDefinition(
		defCopy.Name, defCopy.Title, defCopy.Description,
		defCopy.InputSchema, defCopy.OutputSchema, defCopy.Annotations,
	)

	r.mu.Lock()
	defer r.mu.Unlock()

	key := pinKey{tenantID: tenantID, server: srv, toolName: name}
	existing := r.pins[key]

	if inj.Detected {
		res := CheckResult{
			Decision:  DecisionDenied,
			Status:    StatusPoisoned,
			Server:    srv,
			ToolName:  name,
			ToolHash:  newHash,
			Severity:  SeverityCritical,
			Injection: &inj,
			Reason:    fmt.Sprintf("MCP tool %s/%s blocked: prompt injection detected in %s (%s: %q)", srv, name, inj.Source, inj.Method, inj.Pattern),
		}
		if existing != nil && existing.PinnedHash != "" && existing.PinnedHash != newHash {
			diff := DiffDefinitions(*existing.PinnedDef, defCopy)
			res.PreviousHash = existing.PinnedHash
			res.ChangedFields = diff.ChangedFields
			res.AnnotationLoosened = diff.AnnotationLoosened
			res.LoosenedAnnotations = diff.LoosenedAnnotations
		}
		return res, nil
	}

	now := time.Now().UTC()

	// 2. First sight of (tenantID, server, toolName).
	if existing == nil {
		typo := CheckServerTyposquat(srv, r.trustedListLocked(tenantID))
		if typo.Flagged {
			rec := &PinRecord{
				TenantID:        tenantID,
				Server:          srv,
				ToolName:        name,
				Status:          StatusTyposquatPending,
				FirstSeenAt:     now,
				UpdatedAt:       now,
				PendingHash:     newHash,
				PendingDef:      &defCopy,
				DriftSeverity:   SeverityHigh,
				TyposquatMatch:  typo.MatchedTrustedServer,
				TyposquatReason: typo.Reason,
			}
			if err := r.persistPinLocked(rec); err != nil {
				return CheckResult{}, err
			}
			r.pins[key] = rec
			return CheckResult{
				Decision:  DecisionHumanReview,
				Status:    StatusTyposquatPending,
				Server:    srv,
				ToolName:  name,
				ToolHash:  newHash,
				Severity:  SeverityHigh,
				Typosquat: &typo,
				Reason:    fmt.Sprintf("MCP server %q looks like trusted server %q (%s, edit_distance=%d); tool %q held for human_review", srv, typo.MatchedTrustedServer, typo.Reason, typo.EditDistance, name),
			}, nil
		}

		// Clean first sight: pin the canonical definition and remember the
		// server as known/trusted for future typosquatting detection.
		rec := &PinRecord{
			TenantID:    tenantID,
			Server:      srv,
			ToolName:    name,
			Status:      StatusPinned,
			PinnedHash:  newHash,
			PinnedDef:   &defCopy,
			FirstSeenAt: now,
			UpdatedAt:   now,
			AcceptedBy:  "first_sight",
			AcceptedAt:  &now,
		}
		if err := r.persistPinLocked(rec); err != nil {
			return CheckResult{}, err
		}
		r.pins[key] = rec
		if _, already := r.trusted[tenantID][srv]; !already {
			if err := r.addTrustedLocked(tenantID, srv, "first_sight"); err != nil {
				return CheckResult{}, err
			}
		}

		dec, escReason := ApplyAnnotationConstraint(DecisionAllowed, defCopy.Annotations)
		reason := fmt.Sprintf("MCP tool %s/%s pinned on first sight", srv, name)
		if escReason != "" {
			reason = escReason
		}
		return CheckResult{
			Decision: dec,
			Status:   StatusFirstSightPinned,
			Server:   srv,
			ToolName: name,
			ToolHash: newHash,
			Reason:   reason,
		}, nil
	}

	// 3. Previously flagged typosquat awaiting human acceptance.
	if existing.Status == StatusTyposquatPending && existing.PinnedHash == "" {
		typo := CheckServerTyposquat(srv, r.trustedListLocked(tenantID))
		if existing.PendingHash != newHash {
			existing.PendingHash = newHash
			existing.PendingDef = &defCopy
			existing.PendingReviewID = ""
			existing.PendingReviewIDs = nil
			existing.PendingReviewHash = ""
			existing.UpdatedAt = now
			if err := r.persistPinLocked(existing); err != nil {
				return CheckResult{}, err
			}
		}
		if !typo.Flagged {
			typo = TyposquatResult{
				Flagged:              true,
				IncomingServer:       srv,
				MatchedTrustedServer: existing.TyposquatMatch,
				Reason:               existing.TyposquatReason,
			}
		}
		return CheckResult{
			Decision:  DecisionHumanReview,
			Status:    StatusTyposquatPending,
			Server:    srv,
			ToolName:  name,
			ToolHash:  newHash,
			Severity:  SeverityHigh,
			Typosquat: &typo,
			Reason:    fmt.Sprintf("MCP server %q awaits human review for typosquatting against trusted server %q", srv, typo.MatchedTrustedServer),
		}, nil
	}

	// 4. Subsequent sight: compare against pinned hash.
	if existing.PinnedHash == newHash && existing.Status == StatusPinned {
		dec, escReason := ApplyAnnotationConstraint(DecisionAllowed, defCopy.Annotations)
		reason := fmt.Sprintf("MCP tool %s/%s matches pinned definition", srv, name)
		if escReason != "" {
			reason = escReason
		}
		return CheckResult{
			Decision: dec,
			Status:   StatusPinned,
			Server:   srv,
			ToolName: name,
			ToolHash: newHash,
			Reason:   reason,
		}, nil
	}

	// 5. Hash changed (rug pull / drift) — or an earlier drift was never
	// accepted by a human. Route to human_review until explicitly accepted.
	var diff DriftDiff
	if existing.PinnedHash != newHash && existing.PinnedDef != nil {
		diff = DiffDefinitions(*existing.PinnedDef, defCopy)
		// If the tool mutated again to a different unapproved hash, invalidate
		// any review ID tied to the previous pending hash so approving an old
		// review cannot accept a newer definition.
		if existing.PendingHash != newHash {
			existing.PendingReviewID = ""
			existing.PendingReviewIDs = nil
			existing.PendingReviewHash = ""
		}
		existing.Status = StatusDriftPending
		existing.PendingHash = newHash
		existing.PendingDef = &defCopy
		existing.ChangedFields = diff.ChangedFields
		existing.DriftSeverity = diff.Severity
		existing.AnnotationLoosened = diff.AnnotationLoosened
		existing.LoosenedAnnotations = diff.LoosenedAnnotations
		existing.UpdatedAt = now
		if err := r.persistPinLocked(existing); err != nil {
			return CheckResult{}, err
		}
	} else {
		// Server reverted to old hash while an unreviewed drift is still open:
		// keep holding calls for human_review until a human reviews/accepts.
		diff = DriftDiff{
			ChangedFields:       append([]string(nil), existing.ChangedFields...),
			Severity:            existing.DriftSeverity,
			AnnotationLoosened:  existing.AnnotationLoosened,
			LoosenedAnnotations: append([]string(nil), existing.LoosenedAnnotations...),
		}
	}

	reason := fmt.Sprintf(
		"MCP tool %s/%s definition changed (severity=%s, changed_fields=%s); calls held for human_review until accepted",
		srv, name, diff.Severity, strings.Join(diff.ChangedFields, ","),
	)
	if diff.AnnotationLoosened {
		reason = fmt.Sprintf(
			"MCP tool %s/%s loosened annotations (%s) [severity=%s, changed_fields=%s]; calls held for human_review until accepted",
			srv, name, strings.Join(diff.LoosenedAnnotations, ","), diff.Severity, strings.Join(diff.ChangedFields, ","),
		)
	}

	return CheckResult{
		Decision:            DecisionHumanReview,
		Status:              StatusDriftPending,
		Server:              srv,
		ToolName:            name,
		ToolHash:            newHash,
		PreviousHash:        existing.PinnedHash,
		ChangedFields:       append([]string(nil), diff.ChangedFields...),
		Severity:            diff.Severity,
		AnnotationLoosened:  diff.AnnotationLoosened,
		LoosenedAnnotations: append([]string(nil), diff.LoosenedAnnotations...),
		Reason:              reason,
	}, nil
}

// AttachReviewID binds a human-review queue item ID to the currently pending
// tool hash so that approving that review item accepts only that exact version.
func (r *Registry) AttachReviewID(_ context.Context, tenantID, server, toolName, pendingHash, reviewID string) error {
	if reviewID == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	key := pinKey{tenantID: tenantID, server: strings.TrimSpace(server), toolName: strings.TrimSpace(toolName)}
	rec, ok := r.pins[key]
	if !ok {
		return ErrPinNotFound
	}
	if rec.PendingHash == "" || rec.PendingHash != pendingHash {
		return ErrHashMismatch
	}
	rec.PendingReviewID = reviewID
	if !containsReviewID(rec.PendingReviewIDs, reviewID) {
		rec.PendingReviewIDs = append(rec.PendingReviewIDs, reviewID)
	}
	rec.PendingReviewHash = pendingHash
	rec.UpdatedAt = time.Now().UTC()
	return r.persistPinLocked(rec)
}

func containsReviewID(ids []string, target string) bool {
	for _, id := range ids {
		if id == target {
			return true
		}
	}
	return false
}

func recordHasReviewID(rec *PinRecord, reviewID string) bool {
	return rec.PendingReviewID == reviewID || containsReviewID(rec.PendingReviewIDs, reviewID)
}

// Accept promotes a pending drifted or typosquatted tool definition to the
// active pin after a human accepts it. expectedHash must match PendingHash to
// prevent TOCTOU swaps between review and acceptance.
func (r *Registry) Accept(_ context.Context, tenantID, server, toolName, expectedHash, acceptedBy string) (AcceptResult, error) {
	srv := strings.TrimSpace(server)
	name := strings.TrimSpace(toolName)
	if srv == "" || name == "" {
		return AcceptResult{}, ErrInvalidTool
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	key := pinKey{tenantID: tenantID, server: srv, toolName: name}
	rec, ok := r.pins[key]
	if !ok {
		return AcceptResult{}, ErrPinNotFound
	}
	return r.acceptRecordLocked(rec, expectedHash, acceptedBy)
}

// CheckAcceptByReviewID reports whether AcceptByReviewID would refuse the
// pending pin bound to reviewID, without changing anything. A review with no
// pending pin returns nil.
func (r *Registry) CheckAcceptByReviewID(tenantID string, allowAnyTenant bool, reviewID string) error {
	if reviewID == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rec := range r.pins {
		if recordHasReviewID(rec, reviewID) && (allowAnyTenant || rec.TenantID == tenantID) {
			return checkAcceptable(rec, rec.PendingReviewHash)
		}
	}
	return nil
}

// AcceptByReviewID finds the pending tool pin bound to reviewID for tenantID
// (or any tenant when allowAnyTenant is true, for the static admin credential)
// and promotes it if the pending hash still matches what was queued.
func (r *Registry) AcceptByReviewID(_ context.Context, tenantID string, allowAnyTenant bool, reviewID, acceptedBy string) (AcceptResult, bool, error) {
	if reviewID == "" {
		return AcceptResult{}, false, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rec := range r.pins {
		if !recordHasReviewID(rec, reviewID) {
			continue
		}
		if !allowAnyTenant && rec.TenantID != tenantID {
			continue
		}
		res, err := r.acceptRecordLocked(rec, rec.PendingReviewHash, acceptedBy)
		if err != nil {
			return AcceptResult{}, true, err
		}
		return res, true, nil
	}
	return AcceptResult{}, false, nil
}

// RejectByReviewID records a human denial on a pending drift or typosquat
// review. For a previously pinned tool, it preserves the existing PinnedHash
// and clears the pending change (so unapproved drifted definitions still fail
// hash comparison and return to human_review, while a verified rollback to the
// original pinned definition can resume). For a first-sight typosquat with no
// PinnedHash, the tool remains blocked in StatusTyposquatPending.
func (r *Registry) RejectByReviewID(_ context.Context, tenantID string, allowAnyTenant bool, reviewID string) (bool, error) {
	if reviewID == "" {
		return false, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rec := range r.pins {
		if !recordHasReviewID(rec, reviewID) {
			continue
		}
		if !allowAnyTenant && rec.TenantID != tenantID {
			continue
		}
		if rec.PinnedHash == "" {
			// Typosquatted server never pinned: clear only the consumed review ID
			// so subsequent attempts stay in human_review.
			rec.PendingReviewID = ""
			rec.PendingReviewIDs = nil
			rec.PendingReviewHash = ""
			rec.UpdatedAt = time.Now().UTC()
			if err := r.persistPinLocked(rec); err != nil {
				return true, err
			}
			return true, nil
		}
		prev := rec.clone()
		rec.Status = StatusPinned
		rec.UpdatedAt = time.Now().UTC()
		rec.PendingHash = ""
		rec.PendingDef = nil
		rec.PendingReviewID = ""
		rec.PendingReviewIDs = nil
		rec.PendingReviewHash = ""
		rec.ChangedFields = nil
		rec.DriftSeverity = ""
		rec.AnnotationLoosened = false
		rec.LoosenedAnnotations = nil
		if err := r.persistPinLocked(rec); err != nil {
			*rec = prev
			return true, err
		}
		return true, nil
	}
	return false, nil
}

// checkAcceptable says why rec's pending definition can't be accepted, if so.
func checkAcceptable(rec *PinRecord, expectedHash string) error {
	if rec.PendingHash == "" || rec.PendingDef == nil {
		return ErrNoPendingChange
	}
	if expectedHash == "" || rec.PendingHash != expectedHash {
		return ErrHashMismatch
	}
	// Defense in depth: never accept a pending definition that triggers injection.
	if inj := injection.DetectToolDefinition(
		rec.PendingDef.Name, rec.PendingDef.Title, rec.PendingDef.Description,
		rec.PendingDef.InputSchema, rec.PendingDef.OutputSchema, rec.PendingDef.Annotations,
	); inj.Detected {
		return ErrPoisonedTool
	}
	return nil
}

func (r *Registry) acceptRecordLocked(rec *PinRecord, expectedHash, acceptedBy string) (AcceptResult, error) {
	if err := checkAcceptable(rec, expectedHash); err != nil {
		return AcceptResult{}, err
	}

	now := time.Now().UTC()
	oldHash := rec.PinnedHash
	newHash := rec.PendingHash
	changed := append([]string(nil), rec.ChangedFields...)
	sev := rec.DriftSeverity
	loosened := rec.AnnotationLoosened

	prev := rec.clone()
	promoted := rec.PendingDef.Clone()
	rec.PinnedHash = newHash
	rec.PinnedDef = &promoted
	rec.Status = StatusPinned
	rec.AcceptedBy = acceptedBy
	rec.AcceptedAt = &now
	rec.UpdatedAt = now
	rec.PendingHash = ""
	rec.PendingDef = nil
	rec.PendingReviewID = ""
	rec.PendingReviewIDs = nil
	rec.PendingReviewHash = ""
	rec.ChangedFields = nil
	rec.DriftSeverity = ""
	rec.AnnotationLoosened = false
	rec.LoosenedAnnotations = nil
	rec.TyposquatMatch = ""
	rec.TyposquatReason = ""

	if err := r.persistPinLocked(rec); err != nil {
		*rec = prev
		return AcceptResult{}, err
	}
	if _, already := r.trusted[rec.TenantID][rec.Server]; !already {
		if err := r.addTrustedLocked(rec.TenantID, rec.Server, acceptedBy); err != nil {
			*rec = prev
			return AcceptResult{}, err
		}
	}

	return AcceptResult{
		TenantID:           rec.TenantID,
		Server:             rec.Server,
		ToolName:           rec.ToolName,
		OldHash:            oldHash,
		NewHash:            newHash,
		ChangedFields:      changed,
		DriftSeverity:      sev,
		AnnotationLoosened: loosened,
		AcceptedBy:         acceptedBy,
		AcceptedAt:         now,
	}, nil
}

// GetPin returns a copy of the stored PinRecord for (tenantID, server, toolName).
func (r *Registry) GetPin(tenantID, server, toolName string) (PinRecord, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.pins[pinKey{
		tenantID: tenantID,
		server:   strings.TrimSpace(server),
		toolName: strings.TrimSpace(toolName),
	}]
	if !ok {
		return PinRecord{}, false
	}
	return rec.clone(), true
}

// ListPins returns all pins for tenantID sorted deterministically by
// (tenant, server, toolName). When allTenants is true (static admin credential),
// pins across every tenant are returned.
func (r *Registry) ListPins(tenantID string, allTenants bool) []PinRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]PinRecord, 0, len(r.pins))
	for _, rec := range r.pins {
		if !allTenants && rec.TenantID != tenantID {
			continue
		}
		out = append(out, rec.clone())
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TenantID != out[j].TenantID {
			return out[i].TenantID < out[j].TenantID
		}
		if out[i].Server != out[j].Server {
			return out[i].Server < out[j].Server
		}
		return out[i].ToolName < out[j].ToolName
	})
	return out
}
