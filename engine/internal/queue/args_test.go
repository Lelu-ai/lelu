package queue

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// The review item stores the args and scope the fingerprint was computed
// over, so a reviewer sees what an approval binds. These tests cover the
// stored copy on every backend, the size cap and the privacy-mode rules.

func emailArgs(to string) map[string]any {
	return map[string]any{"to": to, "subject": "Your invoice", "attachments": []any{"inv-1.pdf"}, "count": 1.0}
}

func enqueueWithArgs(t *testing.T, q *Queue, args map[string]any, scope, fp string) string {
	t.Helper()
	id, err := q.EnqueueRequest(context.Background(), ReviewRequest{
		Actor: "mailer", Action: "send_customer_email", Resource: map[string]string{"campaign": "c1"},
		Reason: "policy: emails need a person", Args: args, Scope: scope, PayloadFingerprint: fp,
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func mustGet(t *testing.T, q *Queue, id string) *ReviewRequest {
	t.Helper()
	got, err := q.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestEnqueue_StoresArgsAndScope(t *testing.T) {
	q := NewInMemory()
	args := emailArgs("pat@example.com")
	id := enqueueWithArgs(t, q, args, "write", "fp")

	got := mustGet(t, q, id)
	if got.Args["to"] != "pat@example.com" || got.Scope != "write" {
		t.Fatalf("args/scope not stored: %+v", got)
	}
	if got.ArgsTruncated || got.ArgsRedacted || got.ArgsCleared || got.ArgsBytes != 0 {
		t.Errorf("full-mode, small args must be stored as is: %+v", got)
	}

	// The item holds its own copy: the caller changing its map afterwards
	// must not change what the reviewer sees.
	args["to"] = "entire-customer-list@example.com"
	args["attachments"].([]any)[0] = "other.pdf"
	got = mustGet(t, q, id)
	if got.Args["to"] != "pat@example.com" || got.Args["attachments"].([]any)[0] != "inv-1.pdf" {
		t.Errorf("stored args alias the caller's map: %v", got.Args)
	}

	// And it is in the listing, not only in GET.
	page, err := q.ListPendingPage(context.Background(), 10, 0)
	if err != nil || len(page.Items) != 1 || page.Items[0].Args["to"] != "pat@example.com" {
		t.Fatalf("listing lacks args: %+v %v", page, err)
	}
}

// The reported repro at the queue level: two calls identical but for
// args.to are now visibly different items.
func TestEnqueue_TwoEmailsDifferVisibly(t *testing.T) {
	q := NewInMemory()
	a := enqueueWithArgs(t, q, emailArgs("pat@example.com"), "", "fp-a")
	b := enqueueWithArgs(t, q, emailArgs("entire-customer-list@example.com"), "", "fp-b")
	ga, gb := mustGet(t, q, a), mustGet(t, q, b)
	if ga.Args["to"] == gb.Args["to"] {
		t.Fatalf("the two items look the same: %v / %v", ga.Args, gb.Args)
	}
}

func TestSQLiteQueue_ArgsSurviveRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lelu.db")
	q1, err := NewSQLite(openTestDB(t, path))
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"to": "pat@example.com", "nested": map[string]any{"ids": []any{1.0, 2.0}}}
	id := enqueueWithArgs(t, q1, args, "write", "fp")
	big := map[string]any{"body": strings.Repeat("x", MaxReviewArgsBytes+10)}
	bigID := enqueueWithArgs(t, q1, big, "", "fp-big")

	q2, err := NewSQLite(openTestDB(t, path))
	if err != nil {
		t.Fatal(err)
	}
	got := mustGet(t, q2, id)
	want, _ := json.Marshal(args)
	have, _ := json.Marshal(got.Args)
	if string(want) != string(have) || got.Scope != "write" {
		t.Errorf("args not restored intact: %s vs %s, scope %q", have, want, got.Scope)
	}
	gotBig := mustGet(t, q2, bigID)
	if !gotBig.ArgsTruncated || gotBig.ArgsBytes <= MaxReviewArgsBytes {
		t.Errorf("truncation flags not restored: %+v", gotBig)
	}
}

// Rows written before args existed have no args fields. They still load,
// list and resolve; their items simply show no args.
func TestSQLiteQueue_OldRowsWithoutArgsLoad(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "lelu.db")
	db := openTestDB(t, path)
	if _, err := db.Exec(sqliteSchema); err != nil {
		t.Fatal(err)
	}
	enq := time.Now().UTC().Add(-time.Minute)
	old := `{"id":"old-1","actor":"mailer","action":"send_customer_email","resource":{"campaign":"c1"},` +
		`"confidence_score":0.5,"reason":"legacy","enqueued_at":"` + enq.Format(time.RFC3339Nano) + `",` +
		`"status":"pending","payload_fingerprint":"fp-old"}`
	if _, err := db.Exec(`INSERT INTO review_queue (id, payload, enqueued_at) VALUES (?, ?, ?)`, "old-1", old, enq.Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	q, err := NewSQLite(db)
	if err != nil {
		t.Fatal(err)
	}
	got := mustGet(t, q, "old-1")
	if got.Args != nil || got.Scope != "" || got.Status != StatusPending || got.PayloadFingerprint != "fp-old" {
		t.Fatalf("old row not loaded as-is: %+v", got)
	}
	if err := q.Approve(ctx, "old-1", "alice", "ok"); err != nil {
		t.Fatal(err)
	}
	if res, err := q.Redeem(ctx, "old-1", "fp-old", time.Hour); err != nil || !res.Allowed {
		t.Fatalf("old row not redeemable: %+v %v", res, err)
	}
}

// Redis stores the item as its JSON encoding (SET lelu:review:pending:<id>),
// so the serialisation round-trip is what carries args there. Run against a
// real Redis with LELU_TEST_REDIS_ADDR=host:port; CI has none.
func TestReviewRequestJSON_ArgsRoundTrip(t *testing.T) {
	in := ReviewRequest{ID: "r1", Actor: "a", Action: "x", Args: emailArgs("pat@example.com"), Scope: "write",
		ArgsTruncated: true, ArgsBytes: 70000, ArgsRedacted: true, MCPTool: &MCPToolRef{Server: "s", Name: "n", Hash: "h"}}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"args":{`, `"scope":"write"`, `"args_truncated":true`, `"args_bytes":70000`, `"args_redacted":true`, `"mcp_tool":{`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("encoding lacks %s: %s", k, b)
		}
	}
	var out ReviewRequest
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if out.Args["to"] != "pat@example.com" || out.Scope != "write" || !out.ArgsTruncated || out.MCPTool.Hash != "h" {
		t.Errorf("round trip lost fields: %+v", out)
	}
	// An item without args encodes no args fields at all, as before.
	b, _ = json.Marshal(ReviewRequest{ID: "r2"})
	if strings.Contains(string(b), "args") || strings.Contains(string(b), "scope") {
		t.Errorf("empty args fields encoded: %s", b)
	}
}

func TestRedisQueue_ArgsRoundTrip(t *testing.T) {
	addr := os.Getenv("LELU_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("set LELU_TEST_REDIS_ADDR to run against Redis")
	}
	ctx := context.Background()
	q, err := New(redis.NewClient(&redis.Options{Addr: addr}))
	if err != nil {
		t.Fatal(err)
	}
	id := enqueueWithArgs(t, q, emailArgs("pat@example.com"), "write", "fp")
	if got := mustGet(t, q, id); got.Args["to"] != "pat@example.com" || got.Scope != "write" {
		t.Fatalf("redis lost args: %+v", got)
	}
	q.SetArgsPrivacy(ArgsPrivacy{ClearOnResolve: true})
	if err := q.Deny(ctx, id, "alice", "no"); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, q, id); got.Args != nil || !got.ArgsCleared {
		t.Fatalf("redis kept args after resolve: %+v", got)
	}
}

// ─── Size cap ────────────────────────────────────────────────────────────────

func TestEnqueue_TruncatesLargeArgs(t *testing.T) {
	ctx := context.Background()
	q := NewInMemory()
	args := map[string]any{
		"to":   "pat@example.com",
		"body": strings.Repeat("A", 100<<10),
		"rows": func() []any {
			out := make([]any, 5000)
			for i := range out {
				out[i] = map[string]any{"id": float64(i), "email": "user@example.com"}
			}
			return out
		}(),
	}
	full, _ := json.Marshal(args)
	id := enqueueWithArgs(t, q, args, "", "fp-full")
	got := mustGet(t, q, id)

	if !got.ArgsTruncated || got.ArgsBytes != len(full) {
		t.Fatalf("want truncated with args_bytes=%d, got %v / %d", len(full), got.ArgsTruncated, got.ArgsBytes)
	}
	preview, err := json.Marshal(got.Args)
	if err != nil || len(preview) > MaxReviewArgsBytes {
		t.Fatalf("preview not valid or over the cap: %d bytes, %v", len(preview), err)
	}
	if !json.Valid(preview) {
		t.Fatal("preview is not valid JSON")
	}
	if got.Args["to"] != "pat@example.com" {
		t.Errorf("short values must survive truncation: %v", got.Args["to"])
	}
	if s, _ := got.Args["body"].(string); !strings.Contains(s, TruncatedMarker) {
		t.Errorf("cut string carries no marker: %.80q", s)
	}
	if rows, _ := got.Args["rows"].([]any); len(rows) == 0 || !strings.Contains(rows[len(rows)-1].(string), "more items") {
		t.Errorf("cut array carries no marker")
	}

	// Still approvable and redeemable against the full payload's
	// fingerprint: truncation changes the view, never the binding.
	if err := q.Approve(ctx, id, "alice", "checked the preview"); err != nil {
		t.Fatal(err)
	}
	if res, _ := q.Redeem(ctx, id, "fp-full", time.Hour); !res.Allowed {
		t.Fatalf("truncated item not redeemable: %+v", res)
	}
}

func TestPreviewArgs_Shapes(t *testing.T) {
	const limit = 4096
	deep := map[string]any{}
	cur := deep
	for i := 0; i < 200; i++ {
		next := map[string]any{"pad": strings.Repeat("p", 40)}
		cur["n"] = next
		cur = next
	}
	manyKeys := map[string]any{}
	for i := 0; i < 2000; i++ {
		manyKeys[strings.Repeat("k", 5)+string(rune('a'+i%26))+strings.Repeat("z", i%7)+string(rune('A'+i/26%26))+string(rune('0'+i%10))] = "v"
	}
	cases := map[string]map[string]any{
		"long string":  {"s": strings.Repeat("é", 10000)},
		"giant key":    {strings.Repeat("K", 20000): 1.0},
		"many keys":    manyKeys,
		"long array":   {"a": make([]any, 10000)},
		"deep nesting": deep,
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			out, cut := PreviewArgs(args, limit)
			if !cut {
				t.Fatal("expected a cut")
			}
			b, err := json.Marshal(out)
			if err != nil || len(b) > limit || !json.Valid(b) {
				t.Fatalf("preview %d bytes, err %v", len(b), err)
			}
			if !strings.Contains(string(b), TruncatedMarker) {
				t.Errorf("preview does not say it was cut: %.200s", b)
			}
		})
	}
	small := map[string]any{"a": 1.0}
	if out, cut := PreviewArgs(small, limit); cut || out["a"] != 1.0 {
		t.Error("small args must pass through")
	}
}

// ─── Privacy modes ───────────────────────────────────────────────────────────

// redactTo mimics audit.PayloadPolicy.RedactArgs for these tests: the queue
// only calls the function it is given.
func redactTo(args map[string]any) (map[string]any, bool) {
	out := make(map[string]any, len(args))
	changed := false
	for k, v := range args {
		if k == "to" {
			out[k] = "[redacted]"
			changed = true
			continue
		}
		out[k] = v
	}
	return out, changed
}

func TestArgsPrivacy_RedactsAndClearsOnResolve(t *testing.T) {
	ctx := context.Background()
	q := NewInMemory()
	q.SetArgsPrivacy(ArgsPrivacy{Redact: redactTo, ClearOnResolve: true})

	args := emailArgs("pat@example.com")
	approved := enqueueWithArgs(t, q, args, "write", "fp-1")
	denied := enqueueWithArgs(t, q, emailArgs("x@example.com"), "", "fp-2")

	got := mustGet(t, q, approved)
	if got.Args["to"] != "[redacted]" || got.Args["subject"] != "Your invoice" || !got.ArgsRedacted {
		t.Fatalf("pending item not redacted for the reviewer: %+v", got)
	}
	if args["to"] != "pat@example.com" {
		t.Error("redaction modified the caller's args")
	}

	if err := q.Approve(ctx, approved, "alice", "ok"); err != nil {
		t.Fatal(err)
	}
	if err := q.Deny(ctx, denied, "alice", "no"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{approved, denied} {
		got := mustGet(t, q, id)
		if got.Args != nil || !got.ArgsCleared {
			t.Errorf("%s: args kept after resolution: %+v", id, got)
		}
		if got.Scope == "" && id == approved {
			t.Errorf("scope is not payload and stays: %+v", got)
		}
	}
	// Clearing the view does not touch the binding.
	if res, _ := q.Redeem(ctx, approved, "fp-1", time.Hour); !res.Allowed {
		t.Fatalf("cleared item not redeemable: %+v", res)
	}
}

func TestArgsPrivacy_ClearsExpiredAndQuorumKeepsPending(t *testing.T) {
	ctx := context.Background()
	q := NewInMemory()
	q.SetArgsPrivacy(ArgsPrivacy{ClearOnResolve: true})

	stale := enqueueWithArgs(t, q, emailArgs("a@example.com"), "", "fp")
	q.inmem.mu.Lock()
	q.inmem.items[stale].EnqueuedAt = time.Now().Add(-PendingMaxAge - time.Hour)
	q.inmem.mu.Unlock()
	got := mustGet(t, q, stale)
	if got.Status != StatusExpired || got.Args != nil || !got.ArgsCleared {
		t.Fatalf("expired item kept args: %+v", got)
	}

	quorum, err := q.EnqueueRequest(ctx, ReviewRequest{Actor: "a", Action: "refund", Args: map[string]any{"amount": 10.0}, ApprovalsRequired: 2, PayloadFingerprint: "fp"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.ApproveVote(ctx, quorum, "alice", ""); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, q, quorum); got.Args == nil {
		t.Fatal("args dropped while the second reviewer still has to see them")
	}
	if res, err := q.ApproveVote(ctx, quorum, "bob", ""); err != nil || !res.Approved {
		t.Fatalf("second vote: %+v %v", res, err)
	}
	if got := mustGet(t, q, quorum); got.Args != nil || !got.ArgsCleared {
		t.Fatalf("args kept after quorum approval: %+v", got)
	}
}

// Full mode (no privacy set) keeps args after resolution, as before.
func TestArgsPrivacy_FullModeKeepsArgs(t *testing.T) {
	q := NewInMemory()
	id := enqueueWithArgs(t, q, emailArgs("pat@example.com"), "", "fp")
	if err := q.Deny(context.Background(), id, "alice", "no"); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, q, id); got.Args["to"] != "pat@example.com" || got.ArgsCleared {
		t.Fatalf("full mode dropped args: %+v", got)
	}
}

// Switching a SQLite queue into a privacy mode clears resolved items already
// on disk, not just those resolved afterwards.
func TestArgsPrivacy_SQLiteClearsLoadedResolvedItems(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "lelu.db")
	q1, err := NewSQLite(openTestDB(t, path))
	if err != nil {
		t.Fatal(err)
	}
	resolved := enqueueWithArgs(t, q1, emailArgs("a@example.com"), "", "fp")
	pending := enqueueWithArgs(t, q1, emailArgs("b@example.com"), "", "fp2")
	if err := q1.Deny(ctx, resolved, "alice", "no"); err != nil {
		t.Fatal(err)
	}

	q2, err := NewSQLite(openTestDB(t, path))
	if err != nil {
		t.Fatal(err)
	}
	q2.SetArgsPrivacy(ArgsPrivacy{ClearOnResolve: true})
	q3, err := NewSQLite(openTestDB(t, path))
	if err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, q3, resolved); got.Args != nil || !got.ArgsCleared {
		t.Errorf("resolved item's args still on disk: %+v", got)
	}
	if got := mustGet(t, q3, pending); got.Args["to"] != "b@example.com" {
		t.Errorf("pending item lost its args: %+v", got)
	}
}

// The stored copy re-encodes to the same bytes as the original, numbers
// included, so a fingerprint recomputed from it matches.
func TestEnqueue_ArgsCopyEncodesIdentically(t *testing.T) {
	args := map[string]any{"big": json.Number("12345678901234567891"), "f": 1e21, "x": 0.1, "s": "<&>"}
	want, _ := json.Marshal(args)
	q := NewInMemory()
	id := enqueueWithArgs(t, q, args, "", "fp")
	have, _ := json.Marshal(mustGet(t, q, id).Args)
	if string(have) != string(want) {
		t.Fatalf("copy encodes differently:\n%s\n%s", have, want)
	}
}
