package lelu

import (
	"context"
	"encoding/json"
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
