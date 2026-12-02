package queue

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func enqueueN(t *testing.T, q *Queue, required int) string {
	t.Helper()
	id, err := q.EnqueueRequest(context.Background(), ReviewRequest{
		Actor: "agent", Action: "wire_transfer", PayloadFingerprint: "fp-1", ApprovalsRequired: required,
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestApproveVote_Quorum(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name     string
		required int
		voters   []string
		wantErr  []error // per vote, nil = ok
		approved []bool
	}{
		{"single approval approves at once", 0, []string{"alice"}, []error{nil}, []bool{true}},
		{"two of two", 2, []string{"alice", "bob"}, []error{nil, nil}, []bool{false, true}},
		{"same reviewer twice does not count", 2, []string{"alice", "alice"}, []error{nil, ErrDuplicateApprover}, []bool{false, false}},
		{"a vote after approval is refused", 1, []string{"alice", "bob"}, []error{nil, ErrAlreadyResolved}, []bool{true, false}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := NewInMemory()
			id := enqueueN(t, q, tt.required)
			for i, who := range tt.voters {
				res, err := q.ApproveVote(ctx, id, who, "ok")
				if tt.wantErr[i] == nil && err != nil {
					t.Fatalf("vote %d: %v", i, err)
				}
				if tt.wantErr[i] != nil && !errors.Is(err, tt.wantErr[i]) {
					t.Fatalf("vote %d: want %v, got %v", i, tt.wantErr[i], err)
				}
				if err == nil && res.Approved != tt.approved[i] {
					t.Fatalf("vote %d: approved=%v, want %v", i, res.Approved, tt.approved[i])
				}
			}
		})
	}
}

func TestApproveVote_PartialQuorumThenDenyIsDenied(t *testing.T) {
	ctx := context.Background()
	q := NewInMemory()
	id := enqueueN(t, q, 2)
	if res, err := q.ApproveVote(ctx, id, "alice", ""); err != nil || res.Approved {
		t.Fatalf("first vote: %+v %v", res, err)
	}
	item, _ := q.Get(ctx, id)
	if item.Status != StatusPending || len(item.Approvals) != 1 || item.Approvals[0].By != "alice" {
		t.Fatalf("after one vote: %+v", item)
	}
	if err := q.Deny(ctx, id, "bob", "no"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.ApproveVote(ctx, id, "carol", ""); !errors.Is(err, ErrAlreadyResolved) {
		t.Fatalf("vote after deny: %v", err)
	}
	item, _ = q.Get(ctx, id)
	if item.Status != StatusDenied {
		t.Fatalf("status %s, want denied", item.Status)
	}
	// A partially approved item can't be redeemed.
	if res, _ := q.Redeem(ctx, id, "fp-1", 0); res.Allowed {
		t.Fatal("denied item redeemed")
	}
}

func TestApproveVote_RecordsApproversOnResolution(t *testing.T) {
	ctx := context.Background()
	q := NewInMemory()
	id := enqueueN(t, q, 2)
	_, _ = q.ApproveVote(ctx, id, "alice", "")
	if _, err := q.ApproveVote(ctx, id, "bob", "looks right"); err != nil {
		t.Fatal(err)
	}
	item, _ := q.Get(ctx, id)
	if item.Status != StatusApproved || item.ResolvedBy != "alice,bob" || len(item.Approvals) != 2 {
		t.Fatalf("resolved item: %+v", item)
	}
}

func TestGrants_Matching(t *testing.T) {
	ctx := context.Background()
	future := time.Now().Add(time.Hour)
	base := GrantQuery{TenantID: "t1", Actor: "bot", Action: "send_email", Fingerprint: "fp-a"}
	tests := []struct {
		name  string
		grant Grant
		query GrantQuery
		want  bool
	}{
		{"action grant matches any args", Grant{TenantID: "t1", Actor: "bot", Action: "send_email", Scope: GrantAction, ExpiresAt: future}, GrantQuery{TenantID: "t1", Actor: "bot", Action: "send_email", Fingerprint: "other"}, true},
		{"same_call needs the same fingerprint", Grant{TenantID: "t1", Actor: "bot", Action: "send_email", Scope: GrantSameCall, Fingerprint: "fp-a", ExpiresAt: future}, base, true},
		{"same_call refuses other args", Grant{TenantID: "t1", Actor: "bot", Action: "send_email", Scope: GrantSameCall, Fingerprint: "fp-a", ExpiresAt: future}, GrantQuery{TenantID: "t1", Actor: "bot", Action: "send_email", Fingerprint: "fp-b"}, false},
		{"other actor", Grant{TenantID: "t1", Actor: "bot", Action: "send_email", Scope: GrantAction, ExpiresAt: future}, GrantQuery{TenantID: "t1", Actor: "other", Action: "send_email"}, false},
		{"other action", Grant{TenantID: "t1", Actor: "bot", Action: "send_email", Scope: GrantAction, ExpiresAt: future}, GrantQuery{TenantID: "t1", Actor: "bot", Action: "delete_user"}, false},
		{"other tenant", Grant{TenantID: "t1", Actor: "bot", Action: "send_email", Scope: GrantAction, ExpiresAt: future}, GrantQuery{TenantID: "t2", Actor: "bot", Action: "send_email"}, false},
		{"verified grant refuses unverified caller", Grant{TenantID: "t1", Actor: "bot", ActorVerified: true, Action: "send_email", Scope: GrantAction, ExpiresAt: future}, base, false},
		{"verified grant accepts verified caller", Grant{TenantID: "t1", Actor: "bot", ActorVerified: true, Action: "send_email", Scope: GrantAction, ExpiresAt: future}, GrantQuery{TenantID: "t1", Actor: "bot", ActorVerified: true, Action: "send_email"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := NewInMemory()
			if _, err := q.CreateGrant(ctx, tt.grant); err != nil {
				t.Fatal(err)
			}
			g, err := q.FindGrant(ctx, tt.query)
			if err != nil {
				t.Fatal(err)
			}
			if (g != nil) != tt.want {
				t.Fatalf("match=%v, want %v", g != nil, tt.want)
			}
		})
	}
}

func TestGrants_ExpiryAndRevocation(t *testing.T) {
	ctx := context.Background()
	q := NewInMemory()
	query := GrantQuery{Actor: "bot", Action: "send_email"}

	if _, err := q.CreateGrant(ctx, Grant{Actor: "bot", Action: "send_email", Scope: GrantAction, ExpiresAt: time.Now().Add(-time.Second)}); err == nil {
		t.Fatal("a grant that has already expired was accepted")
	}
	g, err := q.CreateGrant(ctx, Grant{Actor: "bot", Action: "send_email", Scope: GrantAction, ExpiresAt: time.Now().Add(50 * time.Millisecond)})
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := q.FindGrant(ctx, query); m == nil || m.ID != g.ID {
		t.Fatal("fresh grant did not match")
	}
	time.Sleep(80 * time.Millisecond)
	if m, _ := q.FindGrant(ctx, query); m != nil {
		t.Fatal("expired grant matched")
	}

	g2, _ := q.CreateGrant(ctx, Grant{TenantID: "t1", Actor: "bot", Action: "send_email", Scope: GrantAction, ExpiresAt: time.Now().Add(time.Hour)})
	other := "t2"
	if _, err := q.RevokeGrant(ctx, g2.ID, &other, "x"); !errors.Is(err, ErrGrantNotFound) {
		t.Fatalf("revoke from another tenant: %v", err)
	}
	mine := "t1"
	rev, err := q.RevokeGrant(ctx, g2.ID, &mine, "alice")
	if err != nil || rev.RevokedAt == nil || rev.RevokedBy != "alice" {
		t.Fatalf("revoke: %+v %v", rev, err)
	}
	if m, _ := q.FindGrant(ctx, GrantQuery{TenantID: "t1", Actor: "bot", Action: "send_email"}); m != nil {
		t.Fatal("revoked grant matched")
	}
	list, _ := q.ListGrants(ctx, &mine)
	if len(list) != 1 || list[0].ID != g2.ID {
		t.Fatalf("tenant listing: %+v", list)
	}
}

func TestGrantsAndExecution_SurviveSQLiteRestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "lelu.db")
	q1, err := NewSQLite(openTestDB(t, path))
	if err != nil {
		t.Fatal(err)
	}
	g, err := q1.CreateGrant(ctx, Grant{Actor: "bot", Action: "send_email", Scope: GrantAction, ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	id := enqueueN(t, q1, 2)
	_, _ = q1.ApproveVote(ctx, id, "alice", "")

	q2, err := NewSQLite(openTestDB(t, path))
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := q2.FindGrant(ctx, GrantQuery{Actor: "bot", Action: "send_email"}); m == nil || m.ID != g.ID {
		t.Fatal("grant lost on restart")
	}
	item, _ := q2.Get(ctx, id)
	if len(item.Approvals) != 1 || item.ApprovalsRequired != 2 {
		t.Fatalf("partial quorum lost on restart: %+v", item)
	}
}

func TestRecordExecution(t *testing.T) {
	ctx := context.Background()
	q := NewInMemory()
	id := enqueueN(t, q, 1)
	rep := ExecutionReport{Status: "succeeded", OutputHash: "h"}

	if _, err := q.RecordExecution(ctx, id, rep); !errors.Is(err, ErrNotRedeemed) {
		t.Fatalf("before approval: %v", err)
	}
	if _, err := q.ApproveVote(ctx, id, "alice", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := q.RecordExecution(ctx, id, rep); !errors.Is(err, ErrNotRedeemed) {
		t.Fatalf("approved but not redeemed: %v", err)
	}
	if res, err := q.Redeem(ctx, id, "fp-1", 0); err != nil || !res.Allowed {
		t.Fatalf("redeem: %+v %v", res, err)
	}
	item, err := q.RecordExecution(ctx, id, rep)
	if err != nil || item.Execution == nil || item.Execution.Status != "succeeded" || item.Execution.ReportedAt.IsZero() {
		t.Fatalf("record: %+v %v", item, err)
	}
	if _, err := q.RecordExecution(ctx, id, rep); !errors.Is(err, ErrExecutionReported) {
		t.Fatalf("second report: %v", err)
	}
}

func TestMarkEscalated_Once(t *testing.T) {
	ctx := context.Background()
	q := NewInMemory()
	id := enqueueN(t, q, 1)
	if won, err := q.MarkEscalated(ctx, id); err != nil || !won {
		t.Fatalf("first mark: %v %v", won, err)
	}
	if won, _ := q.MarkEscalated(ctx, id); won {
		t.Fatal("escalated twice")
	}
	item, _ := q.Get(ctx, id)
	if item.EscalatedAt == nil {
		t.Fatal("EscalatedAt not recorded")
	}
}
