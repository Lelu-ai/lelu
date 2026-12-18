package queue

// Bounds on queue growth: identical pending reviews are deduplicated, and the
// number of reviews one actor may have pending at once is capped (#112).
// Without either, 1,500 identical human_review requests created 1,500 queue
// items in eight seconds, burying every other item a reviewer had to see.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// MaxPendingPerActorEnv overrides DefaultMaxPendingPerActor.
	MaxPendingPerActorEnv = "LELU_QUEUE_MAX_PENDING_PER_ACTOR"
	// DefaultMaxPendingPerActor is how many reviews one actor in one tenant
	// may have awaiting a human at once.
	DefaultMaxPendingPerActor = 100

	// MaxPendingPerCredentialEnv overrides the per-credential cap.
	MaxPendingPerCredentialEnv = "LELU_QUEUE_MAX_PENDING_PER_CREDENTIAL"
	// DefaultMaxPendingPerCredential is how many reviews all the unverified
	// actors behind one credential may have awaiting a human together. An
	// unverified actor is a name the caller chose, so the per-actor cap alone
	// was sidestepped by changing it (GHSA-vwwr-g87q-xhcv). It is higher than
	// the per-actor default because several agents may share a key.
	DefaultMaxPendingPerCredential = 500

	// DedupKeyPrefix maps a dedup key to the ID of the pending item it was
	// last enqueued as: lelu:review:dedup:<key>.
	DedupKeyPrefix = "lelu:review:dedup:"
	// ActorPendingKey is a sorted set per tenant+actor of the IDs enqueued
	// as pending, scored by enqueue time: lelu:review:actor-pending:<hash>.
	ActorPendingKey = "lelu:review:actor-pending:"
	// ActorLockKey serialises enqueues for one tenant+actor, so the dedup
	// check and the cap count can't both pass for two concurrent requests.
	ActorLockKey = "lelu:review:actor-lock:"
)

// ErrPendingLimit is returned by EnqueueRequest when the actor already has
// MaxPendingPerActor reviews pending. Nothing is enqueued: the caller should
// deny the request rather than report a review nobody can find.
var ErrPendingLimit = errors.New("queue: actor has too many pending reviews")

// ErrCredentialPendingLimit is the ErrPendingLimit returned when it is the
// credential's pending reviews, over all its actors, that are at the cap.
var ErrCredentialPendingLimit = fmt.Errorf("%w under its credential", ErrPendingLimit)

// maxPendingPerActorFromEnv reads MaxPendingPerActorEnv. 0 turns the cap off.
func maxPendingPerActorFromEnv() int {
	v := strings.TrimSpace(os.Getenv(MaxPendingPerActorEnv))
	if v == "" {
		return DefaultMaxPendingPerActor
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		log.Printf("warning: ignoring %s=%q (want a non-negative integer; 0 turns the cap off)", MaxPendingPerActorEnv, v)
		return DefaultMaxPendingPerActor
	}
	return n
}

// SetMaxPendingPerActor sets the per-actor pending cap; 0 or less turns it
// off. The constructors set it from LELU_QUEUE_MAX_PENDING_PER_ACTOR.
func (q *Queue) SetMaxPendingPerActor(n int) {
	if n < 0 {
		n = 0
	}
	q.maxPending.Store(int64(n))
}

// MaxPendingPerActor is the per-actor pending cap, 0 when off.
func (q *Queue) MaxPendingPerActor() int {
	return int(q.maxPending.Load())
}

// maxPendingPerCredentialFromEnv reads MaxPendingPerCredentialEnv. 0 turns
// the cap off. Unset, it follows the per-actor cap: off when that is off, and
// never below it.
func maxPendingPerCredentialFromEnv(perActor int) int {
	def := DefaultMaxPendingPerCredential
	if perActor == 0 {
		def = 0
	} else if perActor > def {
		def = perActor
	}
	v := strings.TrimSpace(os.Getenv(MaxPendingPerCredentialEnv))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		log.Printf("warning: ignoring %s=%q (want a non-negative integer; 0 turns the cap off)", MaxPendingPerCredentialEnv, v)
		return def
	}
	return n
}

// setLimitsFromEnv sets both caps from the environment.
func (q *Queue) setLimitsFromEnv() {
	perActor := maxPendingPerActorFromEnv()
	q.SetMaxPendingPerActor(perActor)
	q.SetMaxPendingPerCredential(maxPendingPerCredentialFromEnv(perActor))
}

// SetMaxPendingPerCredential sets the per-credential pending cap; 0 or less
// turns it off.
func (q *Queue) SetMaxPendingPerCredential(n int) {
	if n < 0 {
		n = 0
	}
	q.maxPendingCred.Store(int64(n))
}

// MaxPendingPerCredential is the per-credential pending cap, 0 when off.
func (q *Queue) MaxPendingPerCredential() int {
	return int(q.maxPendingCred.Load())
}

// dedupKeyOf identifies the review a request would create. Two requests with
// the same key are the same question for a reviewer, so the second is given
// the first's ID while it is still pending.
//
// The key is the payload fingerprint (which already covers tenant, actor,
// action, resource, args, acting_for, scope and the MCP tool definition)
// plus the stored effect fields again — so a fingerprint scheme that ever
// left one out still could not merge two accounts', two agents' or two
// actions' reviews — and every field that changes what an approval of the
// item means: the credential that asked, whether the actor was verified, the
// quorum, whether a standing grant may be made from it, and whose reputation
// the verdict counts toward.
//
// An item with no fingerprint can never be redeemed, and has nothing to
// compare, so it is never deduplicated.
func dedupKeyOf(r *ReviewRequest) string {
	if r.PayloadFingerprint == "" {
		return ""
	}
	// An empty resource is stored as no resource (omitempty), so treat the
	// two alike or a stored item would never match a new request.
	resource := r.Resource
	if len(resource) == 0 {
		resource = nil
	}
	b, _ := json.Marshal(struct {
		TenantID          string            `json:"t"`
		Actor             string            `json:"a"`
		Action            string            `json:"x"`
		Resource          map[string]string `json:"res"`
		ActingFor         string            `json:"af"`
		Scope             string            `json:"s"`
		Fingerprint       string            `json:"f"`
		CredentialName    string            `json:"c"`
		ActorVerified     bool              `json:"v"`
		ApprovalsRequired int               `json:"q"`
		GrantEligible     bool              `json:"g"`
		ReputationActor   string            `json:"r"`
	}{r.TenantID, r.Actor, r.Action, resource, r.ActingFor, r.Scope, r.PayloadFingerprint, r.CredentialName, r.ActorVerified,
		r.requiredApprovals(), r.GrantEligible, r.ReputationActor})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// actorKeyOf identifies the tenant+actor the pending cap counts against.
func actorKeyOf(tenantID, actor string) string {
	sum := sha256.Sum256([]byte(tenantID + "\x00" + actor))
	return hex.EncodeToString(sum[:])
}

// poolKeyOf identifies the credential pool the per-credential cap counts
// against, or "" for an item that is in none.
func poolKeyOf(r *ReviewRequest) string {
	if r.PendingPool == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("pool\x00" + r.PendingPool))
	return hex.EncodeToString(sum[:])
}

func credentialLimitError(limit int) error {
	return fmt.Errorf("%w (limit %d)", ErrCredentialPendingLimit, limit)
}

func pendingLimitError(limit int) error {
	return fmt.Errorf("%w (limit %d)", ErrPendingLimit, limit)
}

// ─── In-memory ────────────────────────────────────────────────────────────────

// enqueue stores req, or returns the ID of the pending item with the same
// dedup key. The lookup, the cap count and the insert happen under one lock.
func (s *inMemoryStore) enqueue(req *ReviewRequest, key string, limit, poolLimit int) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if key != "" {
		if id, ok := s.dedup[key]; ok {
			if r, ok := s.items[id]; ok && r.expiredIfStale() == StatusPending {
				return id, nil
			}
			delete(s.dedup, key)
		}
	}
	ak := actorKeyOf(req.TenantID, req.Actor)
	if n := s.pendingFor(ak); limit > 0 && n >= limit {
		return "", pendingLimitError(limit)
	}
	if pk := poolKeyOf(req); pk != "" && poolLimit > 0 && s.pendingFor(pk) >= poolLimit {
		return "", credentialLimitError(poolLimit)
	}
	if err := s.persist(req); err != nil {
		return "", err
	}
	s.items[req.ID] = req
	s.index(req)
	return req.ID, nil
}

// countKeysOf lists the caps' keys an item counts against.
func countKeysOf(r *ReviewRequest) []string {
	keys := []string{actorKeyOf(r.TenantID, r.Actor)}
	if pk := poolKeyOf(r); pk != "" {
		keys = append(keys, pk)
	}
	return keys
}

// index records a pending item in the dedup and per-actor indexes. Called
// with s.mu held.
func (s *inMemoryStore) index(r *ReviewRequest) {
	if key := dedupKeyOf(r); key != "" {
		s.dedup[key] = r.ID
	}
	for _, k := range countKeysOf(r) {
		if s.byActor[k] == nil {
			s.byActor[k] = make(map[string]struct{})
		}
		s.byActor[k][r.ID] = struct{}{}
	}
}

// unindex drops a no-longer-pending item from both indexes. Called with s.mu
// held.
func (s *inMemoryStore) unindex(r *ReviewRequest) {
	if key := dedupKeyOf(r); key != "" && s.dedup[key] == r.ID {
		delete(s.dedup, key)
	}
	for _, k := range countKeysOf(r) {
		delete(s.byActor[k], r.ID)
		if len(s.byActor[k]) == 0 {
			delete(s.byActor, k)
		}
	}
}

// pendingFor counts the actor's pending items, dropping ones that resolved or
// aged out since they were indexed. Called with s.mu held.
func (s *inMemoryStore) pendingFor(ak string) int {
	for id := range s.byActor[ak] {
		if r, ok := s.items[id]; !ok || r.expiredIfStale() != StatusPending {
			delete(s.byActor[ak], id)
		}
	}
	return len(s.byActor[ak])
}

// ─── Redis ────────────────────────────────────────────────────────────────────

// pendingDuplicate returns the ID the dedup key points at when that item is
// still pending and really has the same key, or "".
func (q *Queue) pendingDuplicate(ctx context.Context, key string) (string, error) {
	id, err := q.rdb.Get(ctx, DedupKeyPrefix+key).Result()
	if errors.Is(err, redis.Nil) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("queue: dedup lookup: %w", err)
	}
	item, err := q.Get(ctx, id)
	if err != nil {
		// Gone or unreadable: not something to hand a caller.
		return "", nil
	}
	if item.Status != StatusPending || dedupKeyOf(item) != key {
		return "", nil
	}
	return id, nil
}

// actorPendingCount counts the actor's pending items. The set is pruned of
// aged-out entries on every call; entries that resolved are removed at
// resolve, best effort, so the set is only re-checked item by item when it
// reaches the limit — a missed removal can then never deny an actor wrongly.
func (q *Queue) actorPendingCount(ctx context.Context, ak string, limit int) (int, error) {
	key := ActorPendingKey + ak
	cutoff := time.Now().Add(-PendingMaxAge).UnixNano()
	if err := q.rdb.ZRemRangeByScore(ctx, key, "-inf", strconv.FormatInt(cutoff, 10)).Err(); err != nil {
		return 0, fmt.Errorf("queue: actor index prune: %w", err)
	}
	n, err := q.rdb.ZCard(ctx, key).Result()
	if err != nil {
		return 0, fmt.Errorf("queue: actor index size: %w", err)
	}
	if int(n) < limit {
		return int(n), nil
	}
	ids, err := q.rdb.ZRange(ctx, key, 0, -1).Result()
	if err != nil {
		return 0, fmt.Errorf("queue: actor index range: %w", err)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	pending, stale, err := q.fetchIndexed(ctx, ids)
	if err != nil {
		return 0, err
	}
	if len(stale) > 0 {
		members := make([]any, len(stale))
		for i, id := range stale {
			members[i] = id
		}
		if err := q.rdb.ZRem(ctx, key, members...).Err(); err != nil {
			return 0, fmt.Errorf("queue: actor index prune: %w", err)
		}
	}
	return len(pending), nil
}
