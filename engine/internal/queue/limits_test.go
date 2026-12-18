package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func reviewFor(tenant, actor, fp string) ReviewRequest {
	return ReviewRequest{TenantID: tenant, Actor: actor, Action: "send_email", Reason: "needs sign-off", PayloadFingerprint: fp}
}

func mustEnqueue(t *testing.T, q *Queue, r ReviewRequest) string {
	t.Helper()
	id, err := q.EnqueueRequest(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// queuesUnderTest runs fn against every backend available here: in-memory,
// SQLite, and Redis when LELU_TEST_REDIS_ADDR is set. Each run gets its own
// tenant, so state left in a shared Redis can't leak between runs.
func queuesUnderTest(t *testing.T, fn func(t *testing.T, q *Queue, tenant string)) {
	t.Run("memory", func(t *testing.T) { fn(t, NewInMemory(), "t-"+uuid.NewString()) })
	t.Run("sqlite", func(t *testing.T) {
		q, err := NewSQLite(openTestDB(t, filepath.Join(t.TempDir(), "lelu.db")))
		if err != nil {
			t.Fatal(err)
		}
		fn(t, q, "t-"+uuid.NewString())
	})
	t.Run("redis", func(t *testing.T) {
		addr := os.Getenv("LELU_TEST_REDIS_ADDR")
		if addr == "" {
			t.Skip("set LELU_TEST_REDIS_ADDR to run against Redis")
		}
		q, err := New(redis.NewClient(&redis.Options{Addr: addr}))
		if err != nil {
			t.Fatal(err)
		}
		fn(t, q, "t-"+uuid.NewString())
	})
}

func pendingCount(t *testing.T, q *Queue, tenant string) int64 {
	t.Helper()
	page, err := q.ListPendingPageForTenant(context.Background(), tenant, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	return page.Total
}

func TestEnqueue_DeduplicatesIdenticalPendingReview(t *testing.T) {
	queuesUnderTest(t, func(t *testing.T, q *Queue, tenant string) {
		first := mustEnqueue(t, q, reviewFor(tenant, "bot", "fp-1"))
		for i := 0; i < 5; i++ {
			if id := mustEnqueue(t, q, reviewFor(tenant, "bot", "fp-1")); id != first {
				t.Fatalf("identical pending review got a new ID %s, want %s", id, first)
			}
		}
		if n := pendingCount(t, q, tenant); n != 1 {
			t.Fatalf("pending = %d, want 1", n)
		}
	})
}

// Anything that changes who asked, for what, or what an approval would
// mean is a different review.
func TestEnqueue_DedupKeepsDistinctRequestsApart(t *testing.T) {
	queuesUnderTest(t, func(t *testing.T, q *Queue, tenant string) {
		base := reviewFor(tenant, "bot", "fp-1")
		first := mustEnqueue(t, q, base)
		other := tenant + "-other"
		variants := map[string]func(r *ReviewRequest){
			"tenant":      func(r *ReviewRequest) { r.TenantID = other },
			"actor":       func(r *ReviewRequest) { r.Actor = "other-bot" },
			"fingerprint": func(r *ReviewRequest) { r.PayloadFingerprint = "fp-2" },
			"credential":  func(r *ReviewRequest) { r.CredentialName = "ci-key" },
			"verified":    func(r *ReviewRequest) { r.ActorVerified = true },
			"quorum":      func(r *ReviewRequest) { r.ApprovalsRequired = 2 },
			"grant":       func(r *ReviewRequest) { r.GrantEligible = true },
			"reputation":  func(r *ReviewRequest) { r.ReputationActor = "bot" },
		}
		for name, mutate := range variants {
			r := base
			mutate(&r)
			if id := mustEnqueue(t, q, r); id == first {
				t.Errorf("%s: a different request reused review %s", name, first)
			}
		}
	})
}

func TestEnqueue_NoDedupWithoutFingerprint(t *testing.T) {
	queuesUnderTest(t, func(t *testing.T, q *Queue, tenant string) {
		a := mustEnqueue(t, q, reviewFor(tenant, "bot", ""))
		b := mustEnqueue(t, q, reviewFor(tenant, "bot", ""))
		if a == b {
			t.Fatal("unbound reviews were merged")
		}
	})
}

// A resolved item is never handed out again: an approval buys one
// execution, and a denial is not a pending question.
func TestEnqueue_ResolvedReviewIsNotReused(t *testing.T) {
	queuesUnderTest(t, func(t *testing.T, q *Queue, tenant string) {
		ctx := context.Background()
		approved := mustEnqueue(t, q, reviewFor(tenant, "bot", "fp-1"))
		if err := q.Approve(ctx, approved, "alice", ""); err != nil {
			t.Fatal(err)
		}
		next := mustEnqueue(t, q, reviewFor(tenant, "bot", "fp-1"))
		if next == approved {
			t.Fatal("approved review reused for a new request")
		}
		if err := q.Deny(ctx, next, "alice", ""); err != nil {
			t.Fatal(err)
		}
		if again := mustEnqueue(t, q, reviewFor(tenant, "bot", "fp-1")); again == next || again == approved {
			t.Fatal("denied review reused for a new request")
		}
	})
}

func TestEnqueue_ExpiredReviewIsNotReused(t *testing.T) {
	q := NewInMemory()
	id := mustEnqueue(t, q, reviewFor("t", "bot", "fp-1"))
	q.inmem.mu.Lock()
	q.inmem.items[id].EnqueuedAt = time.Now().Add(-PendingMaxAge - time.Minute)
	q.inmem.mu.Unlock()
	if next := mustEnqueue(t, q, reviewFor("t", "bot", "fp-1")); next == id {
		t.Fatal("expired review reused")
	}
}

// Two callers sharing one review share one approval, and an approval is
// redeemable once.
func TestEnqueue_SharedApprovalRedeemsOnce(t *testing.T) {
	ctx := context.Background()
	q := NewInMemory()
	a := mustEnqueue(t, q, reviewFor("t", "bot", "fp-1"))
	b := mustEnqueue(t, q, reviewFor("t", "bot", "fp-1"))
	if a != b {
		t.Fatal("not deduplicated")
	}
	if err := q.Approve(ctx, a, "alice", ""); err != nil {
		t.Fatal(err)
	}
	if res, _ := q.Redeem(ctx, a, "fp-1", 0); !res.Allowed {
		t.Fatalf("first redeem refused: %s", res.Reason)
	}
	if res, _ := q.Redeem(ctx, b, "fp-1", 0); res.Allowed {
		t.Fatal("one approval redeemed twice")
	}
}

func TestEnqueue_ConcurrentIdenticalRequestsMakeOneReview(t *testing.T) {
	queuesUnderTest(t, func(t *testing.T, q *Queue, tenant string) {
		const n = 200
		ids := make([]string, n)
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				id, err := q.EnqueueRequest(context.Background(), reviewFor(tenant, "bot", "fp-1"))
				if err != nil {
					t.Error(err)
				}
				ids[i] = id
			}(i)
		}
		wg.Wait()
		for _, id := range ids {
			if id != ids[0] {
				t.Fatalf("concurrent identical requests got different IDs: %s, %s", ids[0], id)
			}
		}
		if got := pendingCount(t, q, tenant); got != 1 {
			t.Fatalf("pending = %d, want 1", got)
		}
	})
}

func TestEnqueue_CapsPendingPerActor(t *testing.T) {
	queuesUnderTest(t, func(t *testing.T, q *Queue, tenant string) {
		ctx := context.Background()
		q.SetMaxPendingPerActor(3)
		var ids []string
		for i := 0; i < 3; i++ {
			ids = append(ids, mustEnqueue(t, q, reviewFor(tenant, "bot", fmt.Sprintf("fp-%d", i))))
		}
		_, err := q.EnqueueRequest(ctx, reviewFor(tenant, "bot", "fp-3"))
		if !errors.Is(err, ErrPendingLimit) {
			t.Fatalf("4th pending review: err = %v, want ErrPendingLimit", err)
		}
		// A repeat of a pending review is not a new one, so the cap does
		// not refuse it.
		if id := mustEnqueue(t, q, reviewFor(tenant, "bot", "fp-0")); id != ids[0] {
			t.Fatalf("repeat at the cap got %s, want %s", id, ids[0])
		}
		// The cap is per tenant and actor.
		mustEnqueue(t, q, reviewFor(tenant, "other-bot", "fp-3"))
		mustEnqueue(t, q, reviewFor(tenant+"-other", "bot", "fp-3"))
		// Resolving one frees a slot.
		if err := q.Deny(ctx, ids[1], "alice", ""); err != nil {
			t.Fatal(err)
		}
		mustEnqueue(t, q, reviewFor(tenant, "bot", "fp-3"))
		if _, err := q.EnqueueRequest(ctx, reviewFor(tenant, "bot", "fp-4")); !errors.Is(err, ErrPendingLimit) {
			t.Fatalf("after refill: err = %v, want ErrPendingLimit", err)
		}
		// Unbound items count too.
		if _, err := q.EnqueueRequest(ctx, reviewFor(tenant, "bot", "")); !errors.Is(err, ErrPendingLimit) {
			t.Fatalf("unbound item over the cap: err = %v, want ErrPendingLimit", err)
		}
		// 0 turns the cap off.
		q.SetMaxPendingPerActor(0)
		mustEnqueue(t, q, reviewFor(tenant, "bot", "fp-4"))
	})
}

func TestEnqueue_CapHoldsUnderConcurrency(t *testing.T) {
	queuesUnderTest(t, func(t *testing.T, q *Queue, tenant string) {
		q.SetMaxPendingPerActor(10)
		const n = 100
		var wg sync.WaitGroup
		var mu sync.Mutex
		created, refused := 0, 0
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, err := q.EnqueueRequest(context.Background(), reviewFor(tenant, "bot", fmt.Sprintf("fp-%d", i)))
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err == nil:
					created++
				case errors.Is(err, ErrPendingLimit):
					refused++
				default:
					t.Error(err)
				}
			}(i)
		}
		wg.Wait()
		if created != 10 || refused != n-10 {
			t.Fatalf("created %d, refused %d; want 10 and %d", created, refused, n-10)
		}
		if got := pendingCount(t, q, tenant); got != 10 {
			t.Fatalf("pending = %d, want 10", got)
		}
	})
}

// The dedup and cap indexes are rebuilt from SQLite on restart.
func TestSQLiteQueue_DedupAndCapSurviveRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lelu.db")
	q1, err := NewSQLite(openTestDB(t, path))
	if err != nil {
		t.Fatal(err)
	}
	q1.SetMaxPendingPerActor(2)
	first := mustEnqueue(t, q1, reviewFor("t", "bot", "fp-1"))
	mustEnqueue(t, q1, reviewFor("t", "bot", "fp-2"))

	q2, err := NewSQLite(openTestDB(t, path))
	if err != nil {
		t.Fatal(err)
	}
	q2.SetMaxPendingPerActor(2)
	if id := mustEnqueue(t, q2, reviewFor("t", "bot", "fp-1")); id != first {
		t.Fatalf("after restart got %s, want %s", id, first)
	}
	if _, err := q2.EnqueueRequest(context.Background(), reviewFor("t", "bot", "fp-3")); !errors.Is(err, ErrPendingLimit) {
		t.Fatalf("after restart: err = %v, want ErrPendingLimit", err)
	}
}

func TestMaxPendingPerActorFromEnv(t *testing.T) {
	for v, want := range map[string]int{"": DefaultMaxPendingPerActor, "5": 5, "0": 0, "-1": DefaultMaxPendingPerActor, "lots": DefaultMaxPendingPerActor} {
		t.Setenv(MaxPendingPerActorEnv, v)
		if got := NewInMemory().MaxPendingPerActor(); got != want {
			t.Errorf("%s=%q: got %d, want %d", MaxPendingPerActorEnv, v, got, want)
		}
	}
}

// A stored item comes back through JSON with an empty resource dropped, and
// must still match a new request that sends one.
func TestDedupKey_EmptyResourceMatchesNone(t *testing.T) {
	a := reviewFor("t", "bot", "fp-1")
	b := a
	b.Resource = map[string]string{}
	if dedupKeyOf(&a) != dedupKeyOf(&b) {
		t.Fatal("empty and missing resource give different keys")
	}
}

// GHSA-vwwr-g87q-xhcv: the actor is a name the caller chose, so changing it
// must not get past the cap.
func TestEnqueue_CapsPendingPerCredential(t *testing.T) {
	queuesUnderTest(t, func(t *testing.T, q *Queue, tenant string) {
		ctx := context.Background()
		q.SetMaxPendingPerCredential(3)
		pooled := func(i int) ReviewRequest {
			r := reviewFor(fmt.Sprintf("%s-%d", tenant, i), fmt.Sprintf("bot-%d", i), fmt.Sprintf("fp-%d", i))
			r.PendingPool = "agent:" + tenant
			return r
		}
		var ids []string
		for i := 0; i < 3; i++ {
			ids = append(ids, mustEnqueue(t, q, pooled(i)))
		}
		_, err := q.EnqueueRequest(ctx, pooled(3))
		if !errors.Is(err, ErrCredentialPendingLimit) || !errors.Is(err, ErrPendingLimit) {
			t.Fatalf("new actor over the cap: err = %v", err)
		}
		if id := mustEnqueue(t, q, pooled(0)); id != ids[0] {
			t.Fatalf("repeat at the cap got %s, want %s", id, ids[0])
		}
		// A verified actor is in no pool.
		mustEnqueue(t, q, reviewFor(tenant, "verified", "fp"))
		if err := q.Deny(ctx, ids[1], "alice", ""); err != nil {
			t.Fatal(err)
		}
		mustEnqueue(t, q, pooled(3))
		q.SetMaxPendingPerCredential(0)
		mustEnqueue(t, q, pooled(4))
	})
}

func TestMaxPendingPerCredentialFromEnv(t *testing.T) {
	for _, c := range []struct {
		actor, cred string
		want        int
	}{
		{"", "", DefaultMaxPendingPerCredential}, {"0", "", 0}, {"2000", "", 2000}, {"0", "7", 7}, {"", "0", 0}, {"", "x", DefaultMaxPendingPerCredential},
	} {
		t.Setenv(MaxPendingPerActorEnv, c.actor)
		t.Setenv(MaxPendingPerCredentialEnv, c.cred)
		if got := NewInMemory().MaxPendingPerCredential(); got != c.want {
			t.Errorf("actor=%q credential=%q: got %d, want %d", c.actor, c.cred, got, c.want)
		}
	}
}

// A stored item keeps the digits a float64 would lose.
func TestQueue_LargeIntegerSurvivesStorage(t *testing.T) {
	queuesUnderTest(t, func(t *testing.T, q *Queue, tenant string) {
		r := reviewFor(tenant, "bot", "fp-big")
		if err := json.Unmarshal([]byte(`{"n":1234567890123456789,"x":10}`), &r.Args); err != nil {
			t.Fatal(err)
		}
		got, err := q.Get(context.Background(), mustEnqueue(t, q, r))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(got.Args)
		if want := `{"n":1234567890123456789,"x":10}`; string(b) != want || got.ArgsExact != want {
			t.Errorf("args %s, exact %q", b, got.ArgsExact)
		}
	})
}
