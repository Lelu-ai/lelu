package queue

// Approval workflows on top of the review queue: quorum votes, standing
// grants, escalation marks and execution receipts. See docs/APPROVALS.md.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	// ItemLockKey serialises read-modify-write updates of one item in Redis.
	ItemLockKey = "lelu:review:item-lock:"
	// EscalatedKey marks an item whose escalation event has been sent.
	EscalatedKey = "lelu:review:escalated:"
	// ExecutedKey marks an item whose execution has been reported.
	ExecutedKey = "lelu:review:executed:"
	// GrantKey holds one standing grant as JSON.
	GrantKey = "lelu:review:grant:"
	// GrantIndexKey is the set of grant IDs.
	GrantIndexKey = "lelu:review:grants"

	// grantHistory is how long an expired or revoked grant stays listed.
	grantHistory = 24 * time.Hour
)

var (
	// ErrDuplicateApprover is returned when a reviewer approves an item they
	// already approved. A quorum counts people, not requests.
	ErrDuplicateApprover = errors.New("queue: this reviewer has already approved this item")
	// ErrNotRedeemed is returned when an execution is reported for an
	// approval that was never redeemed.
	ErrNotRedeemed = errors.New("queue: approval has not been redeemed")
	// ErrExecutionReported is returned when an execution is reported twice.
	ErrExecutionReported = errors.New("queue: execution has already been reported")
	// ErrGrantNotFound is returned for an unknown (or another tenant's) grant.
	ErrGrantNotFound = errors.New("queue: grant not found")
)

// Approval is one reviewer's approval of an item.
type Approval struct {
	By   string    `json:"by"`
	At   time.Time `json:"at"`
	Note string    `json:"note,omitempty"`
}

// ExecutionReport is what the agent says happened when it ran a redeemed call.
type ExecutionReport struct {
	Status     string    `json:"status"` // succeeded | failed
	OutputHash string    `json:"output_hash,omitempty"`
	Error      string    `json:"error,omitempty"`
	ReportedAt time.Time `json:"reported_at"`
}

// VoteResult reports a quorum vote.
type VoteResult struct {
	Approved bool `json:"approved"`
	Count    int  `json:"approvals"`
	Required int  `json:"approvals_required"`
}

// ─── Redis item lock ──────────────────────────────────────────────────────────

// withItemLock runs fn while holding a short-lived per-item lock in Redis.
func (q *Queue) withItemLock(ctx context.Context, id string, fn func() error) error {
	return q.withLock(ctx, ItemLockKey+id, fn)
}

// withLock runs fn while holding a short-lived lock on key in Redis.
func (q *Queue) withLock(ctx context.Context, key string, fn func() error) error {
	token := uuid.NewString()
	for i := 0; ; i++ {
		won, err := q.rdb.SetNX(ctx, key, token, 5*time.Second).Result()
		if err != nil {
			return fmt.Errorf("queue: item lock: %w", err)
		}
		if won {
			break
		}
		if i >= 100 {
			return fmt.Errorf("queue: %q is busy, retry", key)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	defer func() {
		// Release only our own lock: if fn overran the TTL, another holder
		// may own the key now.
		if v, err := q.rdb.Get(context.Background(), key).Result(); err == nil && v == token {
			_ = q.rdb.Del(context.Background(), key).Err()
		}
	}()
	return fn()
}

// putRedisItem rewrites an item's payload, keeping its TTL.
func (q *Queue) putRedisItem(ctx context.Context, req *ReviewRequest) error {
	payload, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("queue: marshal: %w", err)
	}
	if err := q.rdb.Set(ctx, PendingKey+req.ID, payload, redis.KeepTTL).Err(); err != nil {
		return fmt.Errorf("queue: update: %w", err)
	}
	return nil
}

// ─── Quorum votes ─────────────────────────────────────────────────────────────

// ApproveVote records one reviewer's approval. The item becomes approved when
// ApprovalsRequired distinct reviewers have approved; until then it stays
// pending. A deny at any point resolves the item denied (Deny is unchanged).
// For an item that needs one approval this is the same as Approve.
func (q *Queue) ApproveVote(ctx context.Context, id, by, note string) (VoteResult, error) {
	if strings.TrimSpace(by) == "" {
		return VoteResult{}, errors.New("queue: an approval needs a reviewer name")
	}
	if q.rdb == nil {
		return q.inmem.voteIfPending(id, by, note)
	}
	var res VoteResult
	err := q.withItemLock(ctx, id, func() error {
		req, err := q.Get(ctx, id)
		if err != nil {
			return err
		}
		switch req.expiredIfStale() {
		case StatusPending:
		case StatusExpired:
			return fmt.Errorf("queue: item %q expired without a decision", id)
		default:
			return fmt.Errorf("%w: %q is %s", ErrAlreadyResolved, id, req.Status)
		}
		if err := addApproval(req, by, note); err != nil {
			return err
		}
		res = VoteResult{Count: len(req.Approvals), Required: req.requiredApprovals()}
		if err := q.putRedisItem(ctx, req); err != nil {
			return err
		}
		if res.Count < res.Required {
			return nil
		}
		if err := q.resolveRedisLocked(ctx, id, StatusApproved, approverNames(req), note); err != nil {
			return err
		}
		res.Approved = true
		return nil
	})
	return res, err
}

func addApproval(req *ReviewRequest, by, note string) error {
	for _, a := range req.Approvals {
		if a.By == by {
			return ErrDuplicateApprover
		}
	}
	req.Approvals = append(req.Approvals, Approval{By: by, At: time.Now().UTC(), Note: note})
	return nil
}

func approverNames(req *ReviewRequest) string {
	names := make([]string, 0, len(req.Approvals))
	for _, a := range req.Approvals {
		names = append(names, a.By)
	}
	return strings.Join(names, ",")
}

func (s *inMemoryStore) voteIfPending(id, by, note string) (VoteResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.items[id]
	if !ok {
		return VoteResult{}, fmt.Errorf("queue: item %q not found", id)
	}
	if eff := r.expiredIfStale(); eff != StatusPending {
		if eff == StatusExpired {
			return VoteResult{}, fmt.Errorf("queue: item %q expired without a decision", id)
		}
		return VoteResult{}, fmt.Errorf("%w: %q is %s", ErrAlreadyResolved, id, r.Status)
	}
	prev := *r
	prev.Approvals = append([]Approval(nil), r.Approvals...)
	if err := addApproval(r, by, note); err != nil {
		return VoteResult{}, err
	}
	res := VoteResult{Count: len(r.Approvals), Required: r.requiredApprovals()}
	if res.Count >= res.Required {
		now := time.Now().UTC()
		r.Status = StatusApproved
		r.ResolvedAt = &now
		r.ResolvedBy = approverNames(r)
		r.ResolutionNote = note
		clearResolvedArgs(r, s.clearArgs)
		res.Approved = true
	}
	if err := s.persist(r); err != nil {
		*r = prev
		return VoteResult{}, err
	}
	if res.Approved {
		s.unindex(r)
	}
	return res, nil
}

// ─── Escalation ───────────────────────────────────────────────────────────────

// MarkEscalated records that an escalation was sent for a pending item. It
// returns true only for the one caller that made the mark, so each item
// escalates once even with several engine processes on one Redis.
func (q *Queue) MarkEscalated(ctx context.Context, id string) (bool, error) {
	if q.rdb == nil {
		return q.inmem.markEscalated(id)
	}
	won, err := q.rdb.SetNX(ctx, EscalatedKey+id, time.Now().UTC().Format(time.RFC3339Nano), PendingMaxAge+ResolvedRetention).Result()
	if err != nil || !won {
		return false, err
	}
	// Best effort: the marker key above is what makes escalation once-only.
	_ = q.withItemLock(ctx, id, func() error {
		req, err := q.Get(ctx, id)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		req.EscalatedAt = &now
		return q.putRedisItem(ctx, req)
	})
	return true, nil
}

func (s *inMemoryStore) markEscalated(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.items[id]
	if !ok {
		return false, fmt.Errorf("queue: item %q not found", id)
	}
	if r.EscalatedAt != nil {
		return false, nil
	}
	now := time.Now().UTC()
	r.EscalatedAt = &now
	if err := s.persist(r); err != nil {
		r.EscalatedAt = nil
		return false, err
	}
	return true, nil
}

// ─── Execution receipts ───────────────────────────────────────────────────────

// RecordExecution stores what happened when the redeemed call ran. It is
// accepted once, and only after the approval was redeemed, so the item reads
// proposed → approved → redeemed → executed.
func (q *Queue) RecordExecution(ctx context.Context, id string, rep ExecutionReport) (*ReviewRequest, error) {
	rep.ReportedAt = time.Now().UTC()
	if q.rdb == nil {
		return q.inmem.recordExecution(id, rep)
	}
	var out *ReviewRequest
	err := q.withItemLock(ctx, id, func() error {
		n, err := q.rdb.Exists(ctx, RedeemLockKey+id).Result()
		if err != nil {
			return fmt.Errorf("queue: redeem check: %w", err)
		}
		if n == 0 {
			return ErrNotRedeemed
		}
		won, err := q.rdb.SetNX(ctx, ExecutedKey+id, rep.Status, ResolvedRetention).Result()
		if err != nil {
			return fmt.Errorf("queue: executed lock: %w", err)
		}
		if !won {
			return ErrExecutionReported
		}
		req, err := q.Get(ctx, id)
		if err != nil {
			return err
		}
		req.Execution = &rep
		if err := q.putRedisItem(ctx, req); err != nil {
			_ = q.rdb.Del(ctx, ExecutedKey+id).Err()
			return err
		}
		out = req
		return nil
	})
	return out, err
}

func (s *inMemoryStore) recordExecution(id string, rep ExecutionReport) (*ReviewRequest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.items[id]
	if !ok {
		return nil, fmt.Errorf("queue: item %q not found", id)
	}
	if r.RedeemedAt == nil {
		return nil, ErrNotRedeemed
	}
	if r.Execution != nil {
		return nil, ErrExecutionReported
	}
	r.Execution = &rep
	if err := s.persist(r); err != nil {
		r.Execution = nil
		return nil, err
	}
	cp := *r
	return &cp, nil
}

// ─── Standing grants ──────────────────────────────────────────────────────────

// GrantScope says what a standing grant covers.
type GrantScope string

const (
	// GrantSameCall covers calls with the same effect fingerprint as the
	// approved one: same actor, action, resource, arguments, acting_for and
	// scope.
	GrantSameCall GrantScope = "same_call"
	// GrantAction covers any call by the same actor to the same action, with
	// any arguments.
	GrantAction GrantScope = "action"
)

// Grant is a reviewer's standing approval, made when approving a review. It
// lets matching later calls that would otherwise go to review run without
// one, until it expires or is revoked. It never overrides a deny.
type Grant struct {
	ID            string     `json:"id"`
	TenantID      string     `json:"tenant_id,omitempty"`
	Actor         string     `json:"actor"`
	ActorVerified bool       `json:"actor_verified"`
	Action        string     `json:"action"`
	Scope         GrantScope `json:"scope"`
	Fingerprint   string     `json:"fingerprint,omitempty"`
	ReviewID      string     `json:"review_id"`
	GrantedBy     string     `json:"granted_by"`
	CreatedAt     time.Time  `json:"created_at"`
	ExpiresAt     time.Time  `json:"expires_at"`
	RevokedAt     *time.Time `json:"revoked_at,omitempty"`
	RevokedBy     string     `json:"revoked_by,omitempty"`
}

// Active reports whether the grant is unrevoked and unexpired at now.
func (g *Grant) Active(now time.Time) bool {
	return g.RevokedAt == nil && now.Before(g.ExpiresAt)
}

// GrantQuery describes a call looking for a grant.
type GrantQuery struct {
	TenantID      string
	Actor         string
	ActorVerified bool
	Action        string
	Fingerprint   string
}

func (g *Grant) matches(q GrantQuery, now time.Time) bool {
	if !g.Active(now) || g.TenantID != q.TenantID || g.Actor != q.Actor || g.Action != q.Action {
		return false
	}
	// A grant made for a proven agent needs a proven caller.
	if g.ActorVerified && !q.ActorVerified {
		return false
	}
	switch g.Scope {
	case GrantAction:
		return true
	case GrantSameCall:
		return g.Fingerprint != "" && g.Fingerprint == q.Fingerprint
	default:
		return false
	}
}

const sqliteGrantSchema = `CREATE TABLE IF NOT EXISTS review_grants (
	id         TEXT PRIMARY KEY,
	payload    TEXT NOT NULL,
	expires_at TEXT NOT NULL
)`

func (s *inMemoryStore) persistGrant(g *Grant) error {
	if s.db == nil {
		return nil
	}
	payload, err := json.Marshal(g)
	if err != nil {
		return fmt.Errorf("queue: marshal grant: %w", err)
	}
	_, err = s.db.Exec(`INSERT INTO review_grants (id, payload, expires_at) VALUES (?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET payload = excluded.payload`,
		g.ID, string(payload), g.ExpiresAt.Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("queue: persist grant %q: %w", g.ID, err)
	}
	return nil
}

func loadGrants(db *sql.DB, into map[string]*Grant) error {
	if _, err := db.Exec(sqliteGrantSchema); err != nil {
		return fmt.Errorf("queue: create grants table: %w", err)
	}
	rows, err := db.Query(`SELECT id, payload FROM review_grants`)
	if err != nil {
		return fmt.Errorf("queue: load grants: %w", err)
	}
	defer rows.Close()
	var drop []string
	for rows.Next() {
		var id, payload string
		if err := rows.Scan(&id, &payload); err != nil {
			return fmt.Errorf("queue: load grants: %w", err)
		}
		var g Grant
		if err := json.Unmarshal([]byte(payload), &g); err != nil || time.Since(g.ExpiresAt) > grantHistory {
			drop = append(drop, id)
			continue
		}
		into[g.ID] = &g
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("queue: load grants: %w", err)
	}
	for _, id := range drop {
		_, _ = db.Exec(`DELETE FROM review_grants WHERE id = ?`, id)
	}
	return nil
}

// CreateGrant stores a new grant. ID and CreatedAt are assigned here.
func (q *Queue) CreateGrant(ctx context.Context, g Grant) (Grant, error) {
	g.ID = uuid.NewString()
	g.CreatedAt = time.Now().UTC()
	if g.Scope != GrantAction && g.Scope != GrantSameCall {
		return Grant{}, fmt.Errorf("queue: unknown grant scope %q", g.Scope)
	}
	if g.Scope == GrantSameCall && g.Fingerprint == "" {
		return Grant{}, errors.New("queue: a same_call grant needs a payload fingerprint")
	}
	if !g.ExpiresAt.After(g.CreatedAt) {
		return Grant{}, errors.New("queue: a grant must expire in the future")
	}
	if q.rdb == nil {
		s := q.inmem
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := s.persistGrant(&g); err != nil {
			return Grant{}, err
		}
		cp := g
		s.grants[g.ID] = &cp
		return g, nil
	}
	payload, err := json.Marshal(g)
	if err != nil {
		return Grant{}, fmt.Errorf("queue: marshal grant: %w", err)
	}
	if err := q.rdb.Set(ctx, GrantKey+g.ID, payload, time.Until(g.ExpiresAt)+grantHistory).Err(); err != nil {
		return Grant{}, fmt.Errorf("queue: store grant: %w", err)
	}
	if err := q.rdb.SAdd(ctx, GrantIndexKey, g.ID).Err(); err != nil {
		_ = q.rdb.Del(ctx, GrantKey+g.ID).Err()
		return Grant{}, fmt.Errorf("queue: index grant: %w", err)
	}
	return g, nil
}

// allGrants returns every stored grant (active, expired within history, or
// revoked), oldest first.
func (q *Queue) allGrants(ctx context.Context) ([]Grant, error) {
	var out []Grant
	if q.rdb == nil {
		s := q.inmem
		s.mu.Lock()
		for _, g := range s.grants {
			out = append(out, *g)
		}
		s.mu.Unlock()
	} else {
		ids, err := q.rdb.SMembers(ctx, GrantIndexKey).Result()
		if err != nil {
			return nil, fmt.Errorf("queue: list grants: %w", err)
		}
		var gone []any
		for _, id := range ids {
			raw, err := q.rdb.Get(ctx, GrantKey+id).Result()
			if errors.Is(err, redis.Nil) {
				gone = append(gone, id)
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("queue: read grant: %w", err)
			}
			var g Grant
			if err := json.Unmarshal([]byte(raw), &g); err != nil {
				continue
			}
			out = append(out, g)
		}
		if len(gone) > 0 {
			_ = q.rdb.SRem(ctx, GrantIndexKey, gone...).Err()
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

// FindGrant returns the active grant that covers a call, or nil. When several
// match, the one expiring soonest is returned.
func (q *Queue) FindGrant(ctx context.Context, query GrantQuery) (*Grant, error) {
	all, err := q.allGrants(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	var best *Grant
	for i := range all {
		if !all[i].matches(query, now) {
			continue
		}
		if best == nil || all[i].ExpiresAt.Before(best.ExpiresAt) {
			best = &all[i]
		}
	}
	return best, nil
}

// ListGrants returns grants, restricted to one tenant when tenantID is non-nil.
func (q *Queue) ListGrants(ctx context.Context, tenantID *string) ([]Grant, error) {
	all, err := q.allGrants(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Grant, 0, len(all))
	for _, g := range all {
		if tenantID != nil && g.TenantID != *tenantID {
			continue
		}
		out = append(out, g)
	}
	return out, nil
}

// RevokeGrant ends a grant now. A non-nil tenantID restricts it to that
// tenant's grants; another tenant's grant reports ErrGrantNotFound.
func (q *Queue) RevokeGrant(ctx context.Context, id string, tenantID *string, by string) (Grant, error) {
	now := time.Now().UTC()
	revoke := func(g *Grant) error {
		if tenantID != nil && g.TenantID != *tenantID {
			return ErrGrantNotFound
		}
		if g.RevokedAt == nil {
			g.RevokedAt = &now
			g.RevokedBy = by
		}
		return nil
	}
	if q.rdb == nil {
		s := q.inmem
		s.mu.Lock()
		defer s.mu.Unlock()
		g, ok := s.grants[id]
		if !ok {
			return Grant{}, ErrGrantNotFound
		}
		prev := *g
		if err := revoke(g); err != nil {
			return Grant{}, err
		}
		if err := s.persistGrant(g); err != nil {
			*g = prev
			return Grant{}, err
		}
		return *g, nil
	}
	var out Grant
	err := q.withItemLock(ctx, "grant:"+id, func() error {
		raw, err := q.rdb.Get(ctx, GrantKey+id).Result()
		if errors.Is(err, redis.Nil) {
			return ErrGrantNotFound
		}
		if err != nil {
			return fmt.Errorf("queue: read grant: %w", err)
		}
		var g Grant
		if err := json.Unmarshal([]byte(raw), &g); err != nil {
			return fmt.Errorf("queue: read grant: %w", err)
		}
		if err := revoke(&g); err != nil {
			return err
		}
		payload, err := json.Marshal(g)
		if err != nil {
			return err
		}
		if err := q.rdb.Set(ctx, GrantKey+id, payload, redis.KeepTTL).Err(); err != nil {
			return fmt.Errorf("queue: revoke grant: %w", err)
		}
		out = g
		return nil
	})
	return out, err
}
