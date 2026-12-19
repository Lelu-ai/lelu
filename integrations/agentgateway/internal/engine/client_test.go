package engine

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestAuthorizeSendsBodyKeyAndToken(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/agent/authorize" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer k" || r.Header.Get(AgentTokenHeader) != "tok" {
			t.Errorf("headers = %v", r.Header)
		}
		json.NewDecoder(r.Body).Decode(&got)
		w.Write([]byte(`{"allowed":false,"requires_human_review":true,"review_id":"r1","reason":"why","trace_id":"t"}`))
	}))
	defer srv.Close()

	c := New(srv.URL+"/", "k", time.Second)
	d, err := c.Authorize(context.Background(), AuthorizeRequest{
		Actor: "a", Action: "push", Args: map[string]any{"x": 1.0}, SessionID: "s",
		MCPTool: &ToolDefinition{Server: "gh", Name: "push"},
	}, "tok")
	if err != nil {
		t.Fatal(err)
	}
	if !d.RequiresHumanReview || d.ReviewID != "r1" {
		t.Fatalf("decision = %+v", d)
	}
	if got["action"] != "push" || got["session_id"] != "s" || got["mcp_tool"].(map[string]any)["server"] != "gh" {
		t.Fatalf("body = %v", got)
	}
	if _, ok := got["confidence"]; ok {
		t.Fatal("confidence must be left out when unset")
	}
}

func TestWaitReviewPendingAndResolved(t *testing.T) {
	status := http.StatusRequestTimeout
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/queue/r 1/wait" || r.URL.EscapedPath() != "/v1/queue/r%201/wait" {
			t.Errorf("path = %s (%s), want the ID escaped", r.URL.Path, r.URL.EscapedPath())
		}
		if r.URL.Query().Get("timeout_ms") != "250" {
			t.Errorf("timeout_ms = %s", r.URL.Query().Get("timeout_ms"))
		}
		w.WriteHeader(status)
		if status == http.StatusOK {
			w.Write([]byte(`{"status":"approved"}`))
		} else {
			w.Write([]byte(`{"status":"pending"}`))
		}
	}))
	defer srv.Close()

	c := New(srv.URL, "", time.Second)
	s, err := c.WaitReview(context.Background(), "r 1", 250*time.Millisecond)
	if err != nil || s.Status != "pending" {
		t.Fatalf("state = %+v, %v", s, err)
	}
	status = http.StatusOK
	s, err = c.WaitReview(context.Background(), "r 1", 250*time.Millisecond)
	if err != nil || s.Status != "approved" {
		t.Fatalf("state = %+v, %v", s, err)
	}
}

func TestRedeemRefusedIsNotAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"allowed":false,"reason":"payload does not match what was approved"}`))
	}))
	defer srv.Close()
	res, err := New(srv.URL, "", time.Second).Redeem(context.Background(), "r", AuthorizeRequest{}, "")
	if err != nil || res.Allowed || res.Reason == "" {
		t.Fatalf("redeem = %+v, %v", res, err)
	}
}

func TestErrorsNameTheRequest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/scan/output" {
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte("<!DOCTYPE html><p>not here</p>"))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":"invalid api key"}`))
	}))
	defer srv.Close()
	c := New(srv.URL, "", time.Second)

	_, err := c.ScanOutput(context.Background(), "x", "a", "t")
	var e *Error
	if !errors.As(err, &e) || e.Status != 404 || e.Path != "/v1/scan/output" {
		t.Fatalf("err = %v", err)
	}
	_, err = c.Authorize(context.Background(), AuthorizeRequest{}, "")
	if !errors.As(err, &e) || e.Message != "invalid api key" {
		t.Fatalf("err = %v", err)
	}
}
