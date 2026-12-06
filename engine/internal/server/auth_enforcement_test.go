package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
)

const testAuthPolicy = `
version: "1.0"
roles:
  finance_manager:
    allow: [view_invoices, approve_refunds]
    deny: [delete_invoices]
agent_scopes:
  invoice_bot:
    inherits: finance_manager
    constraints:
      - require_human_approval_if_confidence_below: 0.90
      - downgrade_to_read_only_if_confidence_below: 0.70
      - hard_deny_if_confidence_below: 0.50
    deny: [delete_invoices]
`

func newStrictTestServer(t *testing.T) (*Handler, http.Handler) {
	t.Helper()
	clearRiskEnv(t)
	eval := evaluator.New()
	if err := eval.LoadPolicyBytes([]byte(testAuthPolicy)); err != nil {
		t.Fatalf("load policy: %v", err)
	}
	tokSvc := tokens.New(tokens.Config{SigningKey: "test-signing-key-at-least-32-chars!!"})
	auditWriter := audit.New(audit.Config{Sink: &bytes.Buffer{}})
	q := queue.NewInMemory()
	h, err := New(eval, tokSvc, confidence.New(), auditWriter, q, "legacy-api-key-123456", ConfidenceConfig{}, EnforcementModeEnforce, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}

	store := NewCredentialStore(&CredentialConfig{
		Agents: []CredentialEntry{
			{Name: "agent-a", Secret: "agent-a-secret-123456"},
			{Name: "agent-b", Secret: "agent-b-secret-123456"},
		},
		Reviewers: []CredentialEntry{
			{Name: "alice", Secret: "reviewer-alice-secret-1"},
		},
		AdminKey: "admin-secret-1234567890",
	})
	h.SetCredentialStore(store, true)
	srv := NewHTTPServer(":0", h)
	return h, srv.Handler
}

func concretePathForPattern(pattern string) (method, path string) {
	parts := strings.SplitN(pattern, " ", 2)
	method, path = parts[0], parts[1]
	replacer := strings.NewReplacer(
		"{id}", "item-1",
		"{session_id}", "sess-1",
		"{tokenID}", "tok-1",
		"{agentID}", "agent-1",
		"{alertID}", "alert-1",
	)
	return method, replacer.Replace(path)
}

func TestStrictAuth_FullRouteMatrix(t *testing.T) {
	_, handler := newStrictTestServer(t)

	creds := map[string]string{
		"agent":    "agent-a-secret-123456",
		"reviewer": "reviewer-alice-secret-1",
		"admin":    "admin-secret-1234567890",
		"invalid":  "wrong-secret-value-1234",
		"none":     "",
	}

	for pattern, policy := range routePolicies {
		if strings.HasPrefix(pattern, "GET /.well-known/o") || strings.HasPrefix(pattern, "POST /oauth/") || strings.HasPrefix(pattern, "DELETE /oauth/") || pattern == "GET /oauth/authorize" {
			continue
		}
		method, path := concretePathForPattern(pattern)

		t.Run(pattern, func(t *testing.T) {
			for roleName, secret := range creds {
				req := httptest.NewRequest(method, path, bytes.NewBufferString(`{}`))
				if secret != "" {
					req.Header.Set("Authorization", "Bearer "+secret)
				}
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)

				if policy.Public {
					if rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
						t.Errorf("public route %s with %s returned %d", pattern, roleName, rec.Code)
					}
					continue
				}

				if roleName == "none" || roleName == "invalid" {
					if rec.Code != http.StatusUnauthorized {
						t.Errorf("%s with %s: got %d, want 401", pattern, roleName, rec.Code)
					}
					continue
				}

				wantAllowed := false
				for _, c := range policy.AllowedClasses {
					if string(c) == roleName {
						wantAllowed = true
						break
					}
				}
				if !wantAllowed {
					if rec.Code != http.StatusForbidden {
						t.Errorf("%s with %s: got %d, want 403", pattern, roleName, rec.Code)
					}
					if strings.Contains(rec.Body.String(), secret) {
						t.Errorf("response leaked secret for %s", roleName)
					}
				} else if rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
					t.Errorf("%s with authorized %s: unexpectedly got %d (%s)", pattern, roleName, rec.Code, rec.Body.String())
				}
			}
		})
	}
}

// Reproduces the maintainer's reported vulnerability on a bare engine with
// LELU_REVIEWER_KEYS unset: an agent holding the single API_KEY must NOT be
// able to approve its own single "once" review.
func TestBareEngine_RejectsSingleOnceApprovalWithoutReviewerKey(t *testing.T) {
	clearRiskEnv(t)
	t.Setenv("LELU_REVIEWER_KEYS", "")
	eval := evaluator.New()
	if err := eval.LoadPolicyBytes([]byte(testAuthPolicy)); err != nil {
		t.Fatalf("load policy: %v", err)
	}
	q := queue.NewInMemory()
	h, err := New(eval, tokens.New(tokens.Config{SigningKey: "test-signing-key-at-least-32-chars!!"}), confidence.New(),
		audit.New(audit.Config{Sink: &bytes.Buffer{}}), q, "bare-engine-api-key-1234", ConfidenceConfig{}, EnforcementModeEnforce, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	handler := NewHTTPServer(":0", h).Handler

	authBody := `{"actor":"invoice_bot","action":"approve_refunds","confidence_signal":{"provider":"openai","token_logprobs":[-0.25,-0.25,-0.25]},"resource":{"id":"inv-bare"}}`
	rAuth := httptest.NewRequest(http.MethodPost, "/v1/agent/authorize", bytes.NewBufferString(authBody))
	rAuth.Header.Set("Authorization", "Bearer bare-engine-api-key-1234")
	recAuth := httptest.NewRecorder()
	handler.ServeHTTP(recAuth, rAuth)
	if recAuth.Code != http.StatusOK {
		t.Fatalf("authorize failed: %d %s", recAuth.Code, recAuth.Body.String())
	}
	var out struct {
		ReviewID string `json:"review_id"`
	}
	_ = json.Unmarshal(recAuth.Body.Bytes(), &out)
	if out.ReviewID == "" {
		t.Fatalf("expected review_id, got %s", recAuth.Body.String())
	}

	// Attempt single "once" self-approval under a different claimed name.
	rApp := httptest.NewRequest(http.MethodPost, "/v1/queue/"+out.ReviewID+"/approve", bytes.NewBufferString(`{"resolved_by":"alice","scope":"once"}`))
	rApp.Header.Set("Authorization", "Bearer bare-engine-api-key-1234")
	recApp := httptest.NewRecorder()
	handler.ServeHTTP(recApp, rApp)
	if recApp.Code != http.StatusForbidden {
		t.Fatalf("bare engine allowed single once approval without reviewer key: got %d (%s)", recApp.Code, recApp.Body.String())
	}
}

func TestStrictAuth_ReviewOwnershipAndAntiSelfApproval(t *testing.T) {
	_, handler := newStrictTestServer(t)

	authBody := `{"actor":"invoice_bot","action":"approve_refunds","confidence_signal":{"provider":"openai","token_logprobs":[-0.25,-0.25,-0.25]},"resource":{"id":"inv-1"}}`
	req := httptest.NewRequest(http.MethodPost, "/v1/agent/authorize", bytes.NewBufferString(authBody))
	req.Header.Set("Authorization", "Bearer agent-a-secret-123456")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("agent authorize failed: %d %s", rec.Code, rec.Body.String())
	}
	var authResp struct {
		RequiresHumanReview bool   `json:"requires_human_review"`
		ReviewID            string `json:"review_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &authResp)
	if !authResp.RequiresHumanReview || authResp.ReviewID == "" {
		t.Fatalf("expected human_review with review_id, got %+v", authResp)
	}

	// Agent B cannot read or redeem Agent A's review (404).
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/v1/queue/" + authResp.ReviewID, ""},
		{http.MethodPost, "/v1/queue/" + authResp.ReviewID + "/redeem", authBody},
	} {
		r2 := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
		r2.Header.Set("Authorization", "Bearer agent-b-secret-123456")
		rec2 := httptest.NewRecorder()
		handler.ServeHTTP(rec2, r2)
		if rec2.Code != http.StatusNotFound {
			t.Fatalf("agent-b %s %s: expected 404, got %d (%s)", tc.method, tc.path, rec2.Code, rec2.Body.String())
		}
	}

	// Agent B cannot enumerate pending reviews (403).
	rList := httptest.NewRequest(http.MethodGet, "/v1/queue/pending", nil)
	rList.Header.Set("Authorization", "Bearer agent-b-secret-123456")
	recList := httptest.NewRecorder()
	handler.ServeHTTP(recList, rList)
	if recList.Code != http.StatusForbidden {
		t.Fatalf("agent-b GET /v1/queue/pending: expected 403, got %d", recList.Code)
	}

	// Agent A and Admin cannot approve or deny (403).
	for _, secret := range []string{"agent-a-secret-123456", "admin-secret-1234567890"} {
		rApp := httptest.NewRequest(http.MethodPost, "/v1/queue/"+authResp.ReviewID+"/approve", bytes.NewBufferString(`{"resolved_by":"bob"}`))
		rApp.Header.Set("Authorization", "Bearer "+secret)
		recApp := httptest.NewRecorder()
		handler.ServeHTTP(recApp, rApp)
		if recApp.Code != http.StatusForbidden {
			t.Fatalf("expected 403 approving review with non-reviewer key, got %d", recApp.Code)
		}
	}

	// Reviewer (alice) approves; body's resolved_by="spoofed" is ignored.
	rRev := httptest.NewRequest(http.MethodPost, "/v1/queue/"+authResp.ReviewID+"/approve", bytes.NewBufferString(`{"resolved_by":"spoofed"}`))
	rRev.Header.Set("Authorization", "Bearer reviewer-alice-secret-1")
	recRev := httptest.NewRecorder()
	handler.ServeHTTP(recRev, rRev)
	if recRev.Code != http.StatusOK {
		t.Fatalf("reviewer approve failed: %d %s", recRev.Code, recRev.Body.String())
	}
	var revResp struct {
		Success               bool   `json:"success"`
		ResolvedBy            string `json:"resolved_by"`
		ReviewerAuthenticated bool   `json:"reviewer_authenticated"`
	}
	_ = json.Unmarshal(recRev.Body.Bytes(), &revResp)
	if !revResp.Success || revResp.ResolvedBy != "alice" || !revResp.ReviewerAuthenticated {
		t.Fatalf("unexpected reviewer response: %+v", revResp)
	}

	// Agent A redeems its own approved review.
	rRedeem := httptest.NewRequest(http.MethodPost, "/v1/queue/"+authResp.ReviewID+"/redeem", bytes.NewBufferString(authBody))
	rRedeem.Header.Set("Authorization", "Bearer agent-a-secret-123456")
	recRedeem := httptest.NewRecorder()
	handler.ServeHTTP(recRedeem, rRedeem)
	if recRedeem.Code != http.StatusOK {
		t.Fatalf("agent-a redeem failed: %d %s", recRedeem.Code, recRedeem.Body.String())
	}
}

func TestStrictAuth_RejectsLegacyAPIKeyAndDevInsecure(t *testing.T) {
	t.Setenv("LELU_DEV_INSECURE", "true")
	_, handler := newStrictTestServer(t)

	req := httptest.NewRequest(http.MethodGet, "/v1/policy", nil)
	req.Header.Set("Authorization", "Bearer legacy-api-key-123456")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for legacy API_KEY in strict mode, got %d", rec.Code)
	}
}

func TestLegacyMode_AllowsAPIKey(t *testing.T) {
	clearRiskEnv(t)
	eval := evaluator.New()
	tokSvc := tokens.New(tokens.Config{SigningKey: "test-signing-key-at-least-32-chars!!"})
	h, err := New(eval, tokSvc, confidence.New(), audit.New(audit.Config{Sink: &bytes.Buffer{}}), queue.NewInMemory(), "legacy-api-key-123456", ConfidenceConfig{}, EnforcementModeEnforce, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	srv := NewHTTPServer(":0", h)

	req := httptest.NewRequest(http.MethodGet, "/v1/policy", nil)
	req.Header.Set("Authorization", "Bearer legacy-api-key-123456")
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 in legacy mode, got %d", rec.Code)
	}
}

func TestStrictAuth_ReviewerStandaloneAndHeaderCompat(t *testing.T) {
	_, handler := newStrictTestServer(t)

	enqueue := func() string {
		body := `{"actor":"invoice_bot","action":"approve_refunds","confidence_signal":{"provider":"openai","token_logprobs":[-0.25,-0.25,-0.25]},"resource":{"id":"inv-2"}}`
		req := httptest.NewRequest(http.MethodPost, "/v1/agent/authorize", bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer agent-a-secret-123456")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var out struct {
			ReviewID string `json:"review_id"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if out.ReviewID == "" {
			t.Fatalf("expected review_id, got %s", rec.Body.String())
		}
		return out.ReviewID
	}

	id1 := enqueue()
	id2 := enqueue()

	// Standalone X-Lelu-Reviewer-Key without Authorization header succeeds.
	r1 := httptest.NewRequest(http.MethodPost, "/v1/queue/"+id1+"/approve", bytes.NewBufferString(`{"resolved_by":"ignored"}`))
	r1.Header.Set("X-Lelu-Reviewer-Key", "reviewer-alice-secret-1")
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, r1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("standalone X-Lelu-Reviewer-Key approve: expected 200, got %d (%s)", rec1.Code, rec1.Body.String())
	}

	// Authorization: Bearer <agent> + valid X-Lelu-Reviewer-Key (TS SDK pattern) succeeds.
	r2 := httptest.NewRequest(http.MethodPost, "/v1/queue/"+id2+"/deny", bytes.NewBufferString(`{"resolved_by":"ignored"}`))
	r2.Header.Set("Authorization", "Bearer agent-a-secret-123456")
	r2.Header.Set("X-Lelu-Reviewer-Key", "reviewer-alice-secret-1")
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, r2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("TS SDK dual-header deny: expected 200, got %d (%s)", rec2.Code, rec2.Body.String())
	}
}

func TestStrictAuth_ReviewOwnershipSurvivesRestart(t *testing.T) {
	clearRiskEnv(t)
	eval := evaluator.New()
	_ = eval.LoadPolicyBytes([]byte(testAuthPolicy))
	tokSvc := tokens.New(tokens.Config{SigningKey: "test-signing-key-at-least-32-chars!!"})
	sharedQueue := queue.NewInMemory()
	store := NewCredentialStore(&CredentialConfig{
		Agents: []CredentialEntry{
			{Name: "agent-a", Secret: "agent-a-secret-123456"},
			{Name: "agent-b", Secret: "agent-b-secret-123456"},
		},
		Reviewers: []CredentialEntry{{Name: "alice", Secret: "reviewer-alice-secret-1"}},
		AdminKey:  "admin-secret-1234567890",
	})

	h1, _ := New(eval, tokSvc, confidence.New(), audit.New(audit.Config{Sink: &bytes.Buffer{}}), sharedQueue, "", ConfidenceConfig{}, EnforcementModeEnforce, nil, nil, nil, nil, nil)
	h1.SetCredentialStore(store, true)
	srv1 := NewHTTPServer(":0", h1).Handler

	body := `{"actor":"invoice_bot","action":"approve_refunds","confidence_signal":{"provider":"openai","token_logprobs":[-0.25,-0.25,-0.25]},"resource":{"id":"inv-restart"}}`
	req := httptest.NewRequest(http.MethodPost, "/v1/agent/authorize", bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer agent-a-secret-123456")
	rec := httptest.NewRecorder()
	srv1.ServeHTTP(rec, req)
	var out struct {
		ReviewID string `json:"review_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.ReviewID == "" {
		t.Fatalf("expected review_id")
	}

	// Simulate engine restart: fresh Handler & HTTPServer backed by the same queue.
	h2, _ := New(eval, tokSvc, confidence.New(), audit.New(audit.Config{Sink: &bytes.Buffer{}}), sharedQueue, "", ConfidenceConfig{}, EnforcementModeEnforce, nil, nil, nil, nil, nil)
	h2.SetCredentialStore(store, true)
	srv2 := NewHTTPServer(":0", h2).Handler

	rB := httptest.NewRequest(http.MethodGet, "/v1/queue/"+out.ReviewID, nil)
	rB.Header.Set("Authorization", "Bearer agent-b-secret-123456")
	recB := httptest.NewRecorder()
	srv2.ServeHTTP(recB, rB)
	if recB.Code != http.StatusNotFound {
		t.Fatalf("after restart, agent-b expected 404, got %d", recB.Code)
	}

	rA := httptest.NewRequest(http.MethodGet, "/v1/queue/"+out.ReviewID, nil)
	rA.Header.Set("Authorization", "Bearer agent-a-secret-123456")
	recA := httptest.NewRecorder()
	srv2.ServeHTTP(recA, rA)
	if recA.Code != http.StatusOK {
		t.Fatalf("after restart, agent-a expected 200, got %d", recA.Code)
	}
}

func TestStrictAuth_UnknownRouteAndMethodMismatch(t *testing.T) {
	_, handler := newStrictTestServer(t)

	r1 := httptest.NewRequest(http.MethodGet, "/v1/does-not-exist", nil)
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, r1)
	if rec1.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated unknown route: expected 401, got %d", rec1.Code)
	}

	r2 := httptest.NewRequest(http.MethodGet, "/v1/does-not-exist", nil)
	r2.Header.Set("Authorization", "Bearer admin-secret-1234567890")
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, r2)
	if rec2.Code != http.StatusNotFound {
		t.Fatalf("authenticated unknown route: expected 404, got %d", rec2.Code)
	}

	r3 := httptest.NewRequest(http.MethodDelete, "/v1/policy", nil)
	r3.Header.Set("Authorization", "Bearer agent-a-secret-123456")
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, r3)
	if rec3.Code != http.StatusMethodNotAllowed {
		t.Fatalf("method mismatch on /v1/policy: expected 405, got %d", rec3.Code)
	}
}
