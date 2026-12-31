package lelu

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWaitForReview_LongPollsPastThe408AndTheClientTimeout(t *testing.T) {
	var polls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/queue/rev-1/wait" || r.URL.Query().Get("timeout_ms") == "" {
			t.Errorf("unexpected request %s", r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		if polls.Add(1) == 1 {
			// Longer than the client's 50ms Timeout: the wait must not use it.
			time.Sleep(150 * time.Millisecond)
			w.WriteHeader(http.StatusRequestTimeout)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "rev-1", "status": "pending"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "rev-1", "status": "approved", "resolved_by": "alice"})
	}))
	defer ts.Close()

	c := NewClient(ClientConfig{BaseURL: ts.URL, Timeout: 50 * time.Millisecond})
	item, err := c.WaitForReview(context.Background(), "rev-1", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !item.Approved() || item.ResolvedBy != "alice" || polls.Load() != 2 {
		t.Fatalf("got %+v after %d polls", item, polls.Load())
	}
}

func TestWaitAndRedeem_PendingAndDenied(t *testing.T) {
	status := "pending"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/redeem") {
			t.Errorf("must not redeem a %s review", status)
		}
		w.Header().Set("Content-Type", "application/json")
		if status == "pending" {
			w.WriteHeader(http.StatusRequestTimeout)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "rev-1", "status": status})
	}))
	defer ts.Close()
	c := NewClient(ClientConfig{BaseURL: ts.URL})

	res, err := c.WaitAndRedeem(context.Background(), "rev-1", AuthorizeRequest{Tool: "x"}, 20*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if res.Allowed || !strings.Contains(res.Reason, "still pending") {
		t.Fatalf("pending: got %+v", res)
	}

	status = "denied"
	res, err = c.WaitAndRedeem(context.Background(), "rev-1", AuthorizeRequest{Tool: "x"}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if res.Allowed || res.Reason != "review was denied" {
		t.Fatalf("denied: got %+v", res)
	}
}

func TestRedeemReview_RefusalIsAResult(t *testing.T) {
	var body map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/queue/rev-1/redeem" {
			t.Errorf("unexpected route %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]any{"allowed": false, "reason": "payload does not match", "review_id": "rev-1", "trace_id": "t"})
	}))
	defer ts.Close()

	c := NewClient(ClientConfig{BaseURL: ts.URL})
	res, err := c.RedeemReview(context.Background(), "rev-1", AuthorizeRequest{Tool: "git_push", Actor: "bot", Args: map[string]interface{}{"branch": "main"}})
	if err != nil {
		t.Fatalf("a 403 refusal must not be an error: %v", err)
	}
	if res.Allowed || res.Reason != "payload does not match" || res.ReviewID != "rev-1" {
		t.Fatalf("got %+v", res)
	}
	if body["action"] != "git_push" || body["actor"] != "bot" {
		t.Fatalf("redeem must send the authorize body: %v", body)
	}
}

func TestReviewHelpers_RequireAReviewID(t *testing.T) {
	c := NewClient(ClientConfig{BaseURL: "http://127.0.0.1:1"})
	if _, err := c.RedeemReview(context.Background(), "", AuthorizeRequest{Tool: "x"}); err == nil || !strings.Contains(err.Error(), "ReviewID") {
		t.Fatalf("expected a review ID error, got %v", err)
	}
	if _, err := c.WaitForReview(context.Background(), " ", 0); err == nil {
		t.Fatal("expected a review ID error")
	}
}

// The bodies, headers and answers are those of engine/internal/server/review.go
// and approvals.go. engine_integration_test.go runs the same calls for real.
func TestReviewerCalls_RequestsAndAnswers(t *testing.T) {
	const grant = `{"id":"g-1","actor":"bot","actor_verified":true,"action":"send_email","scope":"action","review_id":"rev-1","granted_by":"alice","created_at":"2026-12-02T10:00:00Z","expires_at":"2026-12-02T11:00:00Z"}`
	var got, answer string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = strings.TrimSpace(r.Method + " " + r.URL.String() + " key=" + r.Header.Get("X-Lelu-Reviewer-Key") + " " + string(body))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, answer)
	}))
	defer ts.Close()
	c := NewClient(ClientConfig{BaseURL: ts.URL, APIKey: "k"})
	ctx := context.Background()
	check := func(err error, want string) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("sent %s\nwant %s", got, want)
		}
	}

	answer = `{"items":[{"id":"rev-1","status":"pending"}],"count":1,"total":7}`
	page, err := c.ListPendingReviews(ctx)
	check(err, "GET /v1/queue/pending key=")
	if len(page.Items) != 1 || !page.Items[0].Pending() || page.Count != 1 || page.Total != 7 {
		t.Fatalf("got %+v", page)
	}

	answer = `{"success":true,"resolved_by":"alice","reviewer_authenticated":true,"approvals":1,"approvals_required":1,"grant":` + grant + `}`
	res, err := c.ApproveReview(ctx, "rev-1", ApproveOptions{
		ResolveOptions: ResolveOptions{ReviewerKey: "secret", ResolvedBy: "alice", Note: "ok"},
		Scope:          ApproveAction, TTL: 10 * time.Minute,
	})
	check(err, `POST /v1/queue/rev-1/approve key=secret {"note":"ok","resolved_by":"alice","scope":"action","ttl_seconds":600}`)
	if !res.Success || !res.ReviewerAuthenticated || res.Grant == nil || res.Grant.ID != "g-1" || res.Grant.Scope != ApproveAction || res.Grant.ExpiresAt.IsZero() {
		t.Fatalf("got %+v", res)
	}

	answer = `{"success":true,"status":"pending","approvals":1,"approvals_required":2}`
	res, err = c.ApproveReview(ctx, "rev-1", ApproveOptions{})
	check(err, `POST /v1/queue/rev-1/approve key= {"note":"","resolved_by":""}`)
	if res.Status != ReviewPending || res.ApprovalsRequired != 2 || res.Grant != nil {
		t.Fatalf("got %+v", res)
	}

	answer = `{"success":true}`
	err = c.DenyReview(ctx, "rev-1", ResolveOptions{ReviewerKey: "secret", Note: "no"})
	check(err, `POST /v1/queue/rev-1/deny key=secret {"note":"no","resolved_by":""}`)

	answer = `{"grants":[` + grant + `],"count":1}`
	grants, err := c.ListGrants(ctx, true)
	check(err, "GET /v1/grants?active=true key=")
	if len(grants) != 1 || grants[0].GrantedBy != "alice" {
		t.Fatalf("got %+v", grants)
	}

	answer = `{"grant":` + grant + `}`
	revoked, err := c.RevokeGrant(ctx, "g-1")
	check(err, "DELETE /v1/grants/g-1 key=")
	if revoked.ID != "g-1" {
		t.Fatalf("got %+v", revoked)
	}

	answer = `{"review_id":"rev-1","execution":{"status":"failed","error":"timeout","reported_at":"2026-12-02T10:00:00Z"},"trace_id":"t"}`
	report, err := c.ReportExecution(ctx, "rev-1", ExecutionReport{Status: ExecutionFailed, Error: "timeout"})
	check(err, `POST /v1/queue/rev-1/executed key= {"status":"failed","error":"timeout"}`)
	if report.Status != ExecutionFailed || report.ReportedAt == nil {
		t.Fatalf("got %+v", report)
	}
}

func TestReviewerCalls_NeedAnID(t *testing.T) {
	c := NewClient(ClientConfig{BaseURL: "http://127.0.0.1:1"})
	ctx := context.Background()
	_, approve := c.ApproveReview(ctx, "", ApproveOptions{})
	_, revoke := c.RevokeGrant(ctx, " ")
	_, report := c.ReportExecution(ctx, "", ExecutionReport{Status: ExecutionSucceeded})
	for name, err := range map[string]error{"approve": approve, "deny": c.DenyReview(ctx, "", ResolveOptions{}), "revoke": revoke, "report": report} {
		if err == nil || !strings.Contains(err.Error(), "is required") {
			t.Errorf("%s: want an error about the missing ID, got %v", name, err)
		}
	}
}
