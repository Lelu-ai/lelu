package lelu

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// engineServer answers POST /v1/agent/authorize with resp and records the
// request body it got.
func engineServer(t *testing.T, resp map[string]any, got *map[string]any) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/agent/authorize" {
			t.Errorf("unexpected route: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if got != nil {
			_ = json.NewDecoder(r.Body).Decode(got)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestAuthorize(t *testing.T) {
	var body map[string]any
	ts := engineServer(t, map[string]any{
		"allowed":                 true,
		"reason":                  "ok",
		"trace_id":                "trace-123",
		"requires_human_review":   false,
		"confidence_used":         0.91,
		"provider_signal_present": true,
		"effective_scope":         "billing",
		"policy_digest":           "sha256:abc",
	}, &body)

	c := NewClient(ClientConfig{BaseURL: ts.URL})
	res, err := c.Authorize(context.Background(), AuthorizeRequest{
		Tool:      "view",
		Actor:     "invoice_bot",
		Resource:  map[string]string{"invoice": "42"},
		Args:      map[string]interface{}{"id": 42},
		Signal:    &ConfidenceSignal{Provider: "openai", TokenLogProbs: []float64{-0.05, -0.1}},
		ActingFor: "alice",
		Scope:     "billing",
		SessionID: "s-1",
	})
	if err != nil {
		t.Fatalf("authorize failed: %v", err)
	}
	if !res.Allowed() || res.Decision != "allow" {
		t.Fatalf("expected allowed, got decision=%s", res.Decision)
	}
	if res.RequestID != "trace-123" || res.TraceID != "trace-123" {
		t.Fatalf("unexpected request/trace id: %s / %s", res.RequestID, res.TraceID)
	}
	if res.ConfidenceUsed != 0.91 || !res.ProviderSignalPresent || res.EffectiveScope != "billing" || res.PolicyDigest != "sha256:abc" {
		t.Fatalf("engine fields not mapped: %+v", res)
	}
	if res.Rule != "engine" || res.Mode != "live" || res.Tool != "view" {
		t.Fatalf("unexpected rule/mode/tool: %s/%s/%s", res.Rule, res.Mode, res.Tool)
	}

	if body["action"] != "view" || body["actor"] != "invoice_bot" || body["acting_for"] != "alice" ||
		body["scope"] != "billing" || body["session_id"] != "s-1" {
		t.Fatalf("unexpected body: %v", body)
	}
	if _, ok := body["tool"]; ok {
		t.Fatalf("tool must be sent as action, body: %v", body)
	}
	if _, ok := body["confidence"]; ok {
		t.Fatalf("confidence must not be sent when unset, body: %v", body)
	}
	if r, _ := body["resource"].(map[string]any); r["invoice"] != "42" {
		t.Fatalf("resource not sent: %v", body)
	}
	sig, _ := body["confidence_signal"].(map[string]any)
	if sig["provider"] != "openai" || len(sig["token_logprobs"].([]any)) != 2 {
		t.Fatalf("confidence_signal not sent in the engine's shape: %v", body)
	}
	if _, ok := sig["entropy"]; ok {
		t.Fatalf("unset signal fields must be omitted: %v", sig)
	}
}

func TestAuthorize_Deny(t *testing.T) {
	ts := engineServer(t, map[string]any{
		"allowed": false, "reason": "not permitted", "trace_id": "trace-456",
	}, nil)

	c := NewClient(ClientConfig{BaseURL: ts.URL})
	res, err := c.Authorize(context.Background(), AuthorizeRequest{Tool: "delete_db"})
	if err != nil {
		t.Fatalf("authorize failed: %v", err)
	}
	if res.Allowed() || res.Decision != "deny" {
		t.Fatalf("expected denied, got %s", res.Decision)
	}
	if res.RequiresHumanReview() {
		t.Fatalf("expected not human review")
	}
	if res.Reason != "not permitted" {
		t.Fatalf("unexpected reason: %s", res.Reason)
	}
}

func TestAuthorize_HumanReview(t *testing.T) {
	ts := engineServer(t, map[string]any{
		"allowed": false, "requires_human_review": true, "reason": "high risk action",
		"trace_id": "trace-789", "review_id": "rev-1",
	}, nil)

	c := NewClient(ClientConfig{BaseURL: ts.URL})
	res, err := c.Authorize(context.Background(), AuthorizeRequest{Tool: "wire_transfer"})
	if err != nil {
		t.Fatalf("authorize failed: %v", err)
	}
	if res.Allowed() {
		t.Fatalf("expected not allowed")
	}
	if !res.RequiresHumanReview() || res.ReviewID != "rev-1" {
		t.Fatalf("expected human review with review id, got %s %q", res.Decision, res.ReviewID)
	}
}

func TestAuthorize_Compute(t *testing.T) {
	cases := []struct {
		name     string
		resp     map[string]any
		decision string
		safeTool string
	}{
		{"redirect", map[string]any{"allowed": false, "redirect": map[string]any{"tool": "read_only", "args": map[string]any{"x": 1}}}, "compute", "read_only"},
		{"legacy compute", map[string]any{"allowed": true, "compute": true, "safe_tool": "read_only"}, "compute", "read_only"},
		{"no safe tool", map[string]any{"allowed": true, "compute": true, "reason": "r"}, "deny", ""},
		{"safe_tool echoed on review", map[string]any{"requires_human_review": true, "safe_tool": "x"}, "human_review", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := engineServer(t, tc.resp, nil)
			res, err := NewClient(ClientConfig{BaseURL: ts.URL}).Authorize(context.Background(), AuthorizeRequest{Tool: "write"})
			if err != nil {
				t.Fatal(err)
			}
			if res.Decision != tc.decision {
				t.Fatalf("decision = %s, want %s", res.Decision, tc.decision)
			}
			if res.Allowed() {
				t.Fatalf("a %s decision must not be Allowed()", tc.decision)
			}
			got := ""
			if res.SafeTool != nil {
				got = *res.SafeTool
			}
			if got != tc.safeTool {
				t.Fatalf("safe tool = %q, want %q", got, tc.safeTool)
			}
		})
	}
}

func TestAuthorize_Validation(t *testing.T) {
	c := NewClient(ClientConfig{BaseURL: "http://127.0.0.1:1"})
	if _, err := c.Authorize(context.Background(), AuthorizeRequest{}); err == nil {
		t.Fatal("expected an error for a missing tool")
	}
	bad := 1.5
	if _, err := c.Authorize(context.Background(), AuthorizeRequest{Tool: "x", Confidence: &bad}); err == nil {
		t.Fatal("expected an error for confidence > 1")
	}
}

func TestAgentAuthorize(t *testing.T) {
	var body map[string]any
	ts := engineServer(t, map[string]any{
		"allowed": true, "reason": "allowed", "trace_id": "trace-456",
		"downgraded_scope": "read",
	}, &body)

	c := NewClient(ClientConfig{BaseURL: ts.URL})
	res, err := c.AgentAuthorize(context.Background(), AgentAuthRequest{
		Actor:      "invoice_bot",
		Action:     "approve_refunds",
		Confidence: 0.95,
		Resource:   map[string]string{"refund": "7"},
	})
	if err != nil {
		t.Fatalf("agent authorize failed: %v", err)
	}
	if !res.Allowed() {
		t.Fatalf("expected allowed, got decision=%s", res.Decision)
	}
	if res.ConfidenceUsed != 0.95 {
		t.Fatalf("unexpected confidence_used: %v", res.ConfidenceUsed)
	}
	if res.TraceID != "trace-456" || res.DowngradedScope == nil || *res.DowngradedScope != "read" {
		t.Fatalf("unexpected trace/downgrade: %+v", res)
	}
	if body["actor"] != "invoice_bot" || body["action"] != "approve_refunds" || body["confidence"] != 0.95 {
		t.Fatalf("actor, action and confidence must be sent: %v", body)
	}
	if r, _ := body["resource"].(map[string]any); r["refund"] != "7" {
		t.Fatalf("resource not sent: %v", body)
	}
}

func TestMintAndRevokeToken(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/tokens/mint":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":      "jwt-token",
				"token_id":   "tid-1",
				"expires_at": 1700000000,
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/tokens/tid-1":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
		default:
			t.Fatalf("unexpected route: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer ts.Close()

	c := NewClient(ClientConfig{BaseURL: ts.URL})
	minted, err := c.MintToken(context.Background(), MintTokenRequest{Scope: "invoice_bot"})
	if err != nil {
		t.Fatalf("mint failed: %v", err)
	}
	if minted.TokenID != "tid-1" {
		t.Fatalf("unexpected token id: %s", minted.TokenID)
	}
	if minted.ExpiresAt.Unix() != 1700000000 {
		t.Fatalf("unexpected expires at: %v", minted.ExpiresAt)
	}

	revoked, err := c.RevokeToken(context.Background(), minted.TokenID)
	if err != nil {
		t.Fatalf("revoke failed: %v", err)
	}
	if !revoked.Success {
		t.Fatalf("expected success=true")
	}
}

func TestIsHealthy(t *testing.T) {
	cases := []struct {
		name   string
		routes map[string]int // path -> status; anything else is 404
		want   bool
	}{
		{"engine", map[string]int{"/healthz": 200}, true},
		{"platform without /healthz", map[string]int{"/api/config-check": 200}, true},
		{"unhealthy engine is not masked by the fallback", map[string]int{"/healthz": 503, "/api/config-check": 200}, false},
		{"neither route", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				status, ok := tc.routes[r.URL.Path]
				if !ok {
					status = http.StatusNotFound
				}
				w.WriteHeader(status)
			}))
			defer ts.Close()

			c := NewClient(ClientConfig{BaseURL: ts.URL, Timeout: 2 * time.Second})
			if got := c.IsHealthy(context.Background()); got != tc.want {
				t.Fatalf("IsHealthy = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestIsHealthy_Unreachable(t *testing.T) {
	c := NewClient(ClientConfig{BaseURL: "http://127.0.0.1:1", Timeout: 200 * time.Millisecond})
	if c.IsHealthy(context.Background()) {
		t.Fatalf("expected healthy=false for unreachable server")
	}
}

func TestDelegateScope(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/agent/delegate" {
			t.Fatalf("unexpected route: %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token":          "child.jwt.token",
			"token_id":       "dtid-1",
			"expires_at":     1700000120,
			"delegator":      "orchestrator",
			"delegatee":      "research_bot",
			"granted_scopes": []string{"research"},
			"trace_id":       "td-1",
		})
	}))
	defer ts.Close()

	c := NewClient(ClientConfig{BaseURL: ts.URL})
	res, err := c.DelegateScope(context.Background(), DelegateScopeRequest{
		Delegator:  "orchestrator",
		Delegatee:  "research_bot",
		ScopedTo:   []string{"research"},
		Confidence: 0.92,
	})
	if err != nil {
		t.Fatalf("delegate failed: %v", err)
	}
	if res.Token != "child.jwt.token" {
		t.Fatalf("unexpected token: %s", res.Token)
	}
	if res.TokenID != "dtid-1" {
		t.Fatalf("unexpected token_id: %s", res.TokenID)
	}
	if res.TraceID != "td-1" {
		t.Fatalf("unexpected trace_id: %s", res.TraceID)
	}
	if len(res.GrantedScopes) != 1 || res.GrantedScopes[0] != "research" {
		t.Fatalf("unexpected granted_scopes: %v", res.GrantedScopes)
	}
	if res.ExpiresAt.Unix() != 1700000120 {
		t.Fatalf("unexpected expires_at: %v", res.ExpiresAt)
	}
}

func TestDelegateScope_Validation(t *testing.T) {
	c := NewClient(ClientConfig{BaseURL: "http://localhost"})
	_, err := c.DelegateScope(context.Background(), DelegateScopeRequest{
		Delegatee: "bot",
	})
	if err == nil || err.Error() != "delegator is required" {
		t.Fatalf("expected delegator required error, got: %v", err)
	}

	_, err = c.DelegateScope(context.Background(), DelegateScopeRequest{
		Delegator:  "orch",
		Delegatee:  "bot",
		Confidence: 1.5,
	})
	if err == nil || err.Error() != "confidence must be between 0 and 1" {
		t.Fatalf("expected confidence validation error, got: %v", err)
	}
}

func TestEngineError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "unauthorized"})
	}))
	defer ts.Close()

	c := NewClient(ClientConfig{BaseURL: ts.URL})
	_, err := c.Authorize(context.Background(), AuthorizeRequest{Tool: "view"})
	if err == nil {
		t.Fatalf("expected an error")
	}
	engErr, ok := err.(*EngineError)
	if !ok {
		t.Fatalf("expected *EngineError, got %T", err)
	}
	if engErr.Status != http.StatusUnauthorized {
		t.Fatalf("unexpected status: %d", engErr.Status)
	}
}

func TestNewClient_DefaultURL(t *testing.T) {
	// No lelu-mcp engine recorded, whatever runs on this machine.
	t.Setenv("LELU_HOME", t.TempDir())

	// No API key → localhost
	c := NewClient(ClientConfig{})
	if c.baseURL != "http://localhost:8080" {
		t.Fatalf("expected localhost, got %s", c.baseURL)
	}

	// With an API key alone the default is still the local engine, not the cloud.
	c2 := NewClient(ClientConfig{APIKey: "lelu_sk_test_123"})
	if c2.baseURL != "http://localhost:8080" {
		t.Fatalf("expected localhost for a key with no BaseURL, got %s", c2.baseURL)
	}
	if c2.apiKey != "lelu_sk_test_123" {
		t.Fatalf("the caller's API key must be kept, got %q", c2.apiKey)
	}

	// The cloud is reachable only by asking for it.
	cloud := NewClient(ClientConfig{BaseURL: LeluCloudURL, APIKey: "lelu_sk_test_123"})
	if cloud.baseURL != LeluCloudURL {
		t.Fatalf("expected cloud URL %s with explicit BaseURL, got %s", LeluCloudURL, cloud.baseURL)
	}

	// Explicit base URL overrides default
	c3 := NewClient(ClientConfig{APIKey: "lelu_sk_test", BaseURL: "http://custom:9090"})
	if c3.baseURL != "http://custom:9090" {
		t.Fatalf("expected custom URL, got %s", c3.baseURL)
	}
}

// #378: a Claude-based agent sends a consistency signal and reads where the
// engine's confidence came from.
func TestAuthorize_ConsistencySignal(t *testing.T) {
	var body map[string]any
	ts := engineServer(t, map[string]any{
		"allowed":                 false,
		"reason":                  "lower-assurance consistency signal: confidence 80% requires human approval (threshold 95%)",
		"trace_id":                "trace-c",
		"requires_human_review":   true,
		"confidence_used":         0.8,
		"provider_signal_present": false,
		"confidence_source":       "consistency",
	}, &body)

	c := NewClient(ClientConfig{BaseURL: ts.URL})
	res, err := c.Authorize(context.Background(), AuthorizeRequest{Tool: "send_email", Signal: ConsistencySignalFor(5, 4)})
	if err != nil {
		t.Fatalf("authorize failed: %v", err)
	}
	sig, _ := body["confidence_signal"].(map[string]any)
	cons, _ := sig["consistency"].(map[string]any)
	if sig["provider"] != "anthropic" || cons["method"] != "self_consistency" || cons["samples"] != float64(5) || cons["agreeing"] != float64(4) {
		t.Fatalf("unexpected confidence_signal: %v", body["confidence_signal"])
	}
	if _, ok := sig["token_logprobs"]; ok {
		t.Fatalf("token_logprobs must not be sent with consistency: %v", sig)
	}
	if res.ConfidenceSource != "consistency" || res.ProviderSignalPresent {
		t.Fatalf("confidence source not mapped: %+v", res)
	}

	v := VerifierSignalFor(0.9)
	if v.Consistency.Method != "verifier" || *v.Consistency.Score != 0.9 {
		t.Fatalf("unexpected verifier signal: %+v", v.Consistency)
	}
}

// #380: original_request goes to the engine, and the auto-approve fields
// come back.
func TestAuthorize_OriginalRequestAndTaskAlignment(t *testing.T) {
	var body map[string]any
	ts := engineServer(t, map[string]any{
		"allowed": true, "reason": "auto-approved: task-aligned", "trace_id": "t-1",
		"auto_approved": true,
		"task_alignment": map[string]any{
			"mode": "task_aligned", "rule": "issue-reads", "auto_approved": true,
			"original_request_bytes": 20,
			"judgment": map[string]any{"judge": "lexical-v1", "aligned": true, "reason": "ok",
				"fields": []any{map[string]any{"field": "action", "grounded": true, "how": "word"}}},
		},
	}, &body)
	c := NewClient(ClientConfig{BaseURL: ts.URL})
	res, err := c.Authorize(context.Background(), AuthorizeRequest{Tool: "list_issues", OriginalRequest: "list the open issues"})
	if err != nil {
		t.Fatal(err)
	}
	if body["original_request"] != "list the open issues" {
		t.Fatalf("original_request not sent: %v", body)
	}
	if !res.AutoApproved || res.TaskAlignment == nil || res.TaskAlignment.Rule != "issue-reads" ||
		res.TaskAlignment.Judgment == nil || !res.TaskAlignment.Judgment.Aligned || len(res.TaskAlignment.Judgment.Fields) != 1 {
		t.Fatalf("task alignment not mapped: %+v", res)
	}

	body = nil
	if _, err := c.Authorize(context.Background(), AuthorizeRequest{Tool: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := body["original_request"]; ok {
		t.Fatalf("original_request sent when unset: %v", body)
	}
}
