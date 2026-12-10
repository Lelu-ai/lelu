package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
	"github.com/lelu-ai/lelu/engine/internal/vault"
)

const testVaultInjectPolicy = `
version: "1.0"
roles:
  gh_user:
    allow: ["create_issue"]
agent_scopes:
  bot:
    inherits: gh_user
`

func TestVaultInject_ScopedProxyCredentialAndDecisionBinding(t *testing.T) {
	clearRiskEnv(t)
	eval := evaluator.New()
	if err := eval.LoadPolicyBytes([]byte(testVaultInjectPolicy)); err != nil {
		t.Fatalf("load policy: %v", err)
	}
	var auditBuf bytes.Buffer
	auditWriter := audit.New(audit.Config{Sink: &auditBuf, BatchSize: 1})
	h, err := New(
		eval,
		tokens.New(tokens.Config{SigningKey: "test-signing-key-at-least-32-chars!!"}),
		confidence.New(),
		auditWriter,
		queue.NewInMemory(),
		"",
		ConfidenceConfig{},
		EnforcementModeEnforce,
		nil, nil, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}

	vdb, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer vdb.Close()
	vSvc, err := vault.New(vault.Config{DB: vdb, VaultKey: "test-vault-encryption-key-32chars!!"})
	if err != nil {
		t.Fatalf("vault.New: %v", err)
	}
	h.SetVault(vSvc)
	h.SetCredentialStore(NewCredentialStore(&CredentialConfig{
		Agents:    []CredentialEntry{{Name: "bot", Secret: "agent-bot-secret-123456"}},
		Reviewers: []CredentialEntry{{Name: "alice", Secret: "reviewer-alice-secret-1"}},
		ProxyKeys: []CredentialEntry{{Name: "mcp-proxy", Secret: "proxy-key-secret-123456"}},
		AdminKey:  "admin-proxy-secret-123456",
	}), true)

	const secretTok = "ghp_super_secret_token_do_not_log"
	if _, err := vSvc.Store(context.Background(), vault.StoreRequest{
		AgentID:     "bot",
		UserID:      "default",
		Provider:    "github",
		AccessToken: secretTok,
	}); err != nil {
		t.Fatalf("vault store: %v", err)
	}
	if _, err := vSvc.Store(context.Background(), vault.StoreRequest{
		AgentID:     "bot",
		UserID:      "user-a",
		Provider:    "github",
		AccessToken: "ghp_user_a_secret",
	}); err != nil {
		t.Fatalf("vault store user-a: %v", err)
	}
	if _, err := vSvc.Store(context.Background(), vault.StoreRequest{
		AgentID:     "bot",
		UserID:      "user-b",
		Provider:    "github",
		AccessToken: "ghp_user_b_secret",
	}); err != nil {
		t.Fatalf("vault store user-b: %v", err)
	}

	handler := NewHTTPServer(":0", h).Handler

	// 1. Agent key cannot call /v1/vault/inject or /v1/vault/token (403).
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, "/v1/vault/inject", `{"agent_id":"bot","user_id":"default","provider":"github","trace_id":"tr-1"}`},
		{http.MethodGet, "/v1/vault/token?agent_id=bot&user_id=default&provider=github", ""},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer agent-bot-secret-123456")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("agent %s %s: expected 403, got %d (%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 2. Proxy key cannot call admin or agent endpoints (403).
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/v1/vault/token?agent_id=bot&user_id=default&provider=github", ""},
		{http.MethodPut, "/v1/policy", `{"policy":"version: \"1.0\""}`},
		{http.MethodPost, "/v1/agent/authorize", `{"actor":"bot","action":"create_issue"}`},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer proxy-key-secret-123456")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("proxy %s %s: expected 403, got %d (%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 3. Proxy key cannot inject without an approved trace_id (403).
	unapproved := httptest.NewRequest(http.MethodPost, "/v1/vault/inject", strings.NewReader(`{"agent_id":"bot","user_id":"default","provider":"github","server":"github-mcp","trace_id":"fabricated-trace"}`))
	unapproved.Header.Set("Authorization", "Bearer proxy-key-secret-123456")
	unapprovedRec := httptest.NewRecorder()
	handler.ServeHTTP(unapprovedRec, unapproved)
	if unapprovedRec.Code != http.StatusForbidden {
		t.Fatalf("unapproved trace_id: expected 403, got %d (%s)", unapprovedRec.Code, unapprovedRec.Body.String())
	}

	// 4. Authorize call as agent -> get real trace_id -> proxy injects once -> replay is rejected (403).
	authReq := httptest.NewRequest(http.MethodPost, "/v1/agent/authorize", strings.NewReader(`{
		"tenant_id":"default",
		"actor":"bot",
		"action":"create_issue",
		"confidence_signal":{"provider":"openai","token_logprobs":[-0.01,-0.01]},
		"mcp_tool":{"server":"github-mcp","name":"create_issue"}
	}`))
	authReq.Header.Set("Authorization", "Bearer agent-bot-secret-123456")
	authRec := httptest.NewRecorder()
	handler.ServeHTTP(authRec, authReq)
	if authRec.Code != http.StatusOK {
		t.Fatalf("authorize: expected 200, got %d (%s)", authRec.Code, authRec.Body.String())
	}
	var authOut struct {
		Allowed bool   `json:"allowed"`
		TraceID string `json:"trace_id"`
	}
	if err := json.NewDecoder(authRec.Body).Decode(&authOut); err != nil || !authOut.Allowed || authOut.TraceID == "" {
		t.Fatalf("expected allowed with trace_id, got %+v (err=%v)", authOut, err)
	}

	injectBody, _ := json.Marshal(map[string]string{
		"agent_id": "bot",
		"user_id":  "default",
		"provider": "github",
		"server":   "github-mcp",
		"trace_id": authOut.TraceID,
	})
	injReq := httptest.NewRequest(http.MethodPost, "/v1/vault/inject", bytes.NewReader(injectBody))
	injReq.Header.Set("Authorization", "Bearer proxy-key-secret-123456")
	injRec := httptest.NewRecorder()
	handler.ServeHTTP(injRec, injReq)
	if injRec.Code != http.StatusOK {
		t.Fatalf("proxy /v1/vault/inject: expected 200, got %d (%s)", injRec.Code, injRec.Body.String())
	}
	if injRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", injRec.Header().Get("Cache-Control"))
	}
	var out map[string]any
	if err := json.NewDecoder(injRec.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out["access_token"] != secretTok {
		t.Fatalf("expected access_token, got %+v", out)
	}

	// Replaying the same trace_id + provider must fail (403).
	replayReq := httptest.NewRequest(http.MethodPost, "/v1/vault/inject", bytes.NewReader(injectBody))
	replayReq.Header.Set("Authorization", "Bearer proxy-key-secret-123456")
	replayRec := httptest.NewRecorder()
	handler.ServeHTTP(replayRec, replayReq)
	if replayRec.Code != http.StatusForbidden {
		t.Fatalf("replay /v1/vault/inject: expected 403, got %d", replayRec.Code)
	}

	// 4b. Allowed decision for user-a must NOT allow injecting user-b's credential (403).
	authUserAReq := httptest.NewRequest(http.MethodPost, "/v1/agent/authorize", strings.NewReader(`{
		"acting_for":"user-a",
		"actor":"bot",
		"action":"create_issue",
		"confidence_signal":{"provider":"openai","token_logprobs":[-0.01,-0.01]},
		"mcp_tool":{"server":"github-mcp","name":"create_issue"}
	}`))
	authUserAReq.Header.Set("Authorization", "Bearer agent-bot-secret-123456")
	authUserARec := httptest.NewRecorder()
	handler.ServeHTTP(authUserARec, authUserAReq)
	if authUserARec.Code != http.StatusOK {
		t.Fatalf("authorize user-a: expected 200, got %d (%s)", authUserARec.Code, authUserARec.Body.String())
	}
	var authUserAOut struct {
		Allowed bool   `json:"allowed"`
		TraceID string `json:"trace_id"`
	}
	if err := json.NewDecoder(authUserARec.Body).Decode(&authUserAOut); err != nil || !authUserAOut.Allowed || authUserAOut.TraceID == "" {
		t.Fatalf("expected user-a allowed with trace_id, got %+v (err=%v)", authUserAOut, err)
	}
	crossUserBody, _ := json.Marshal(map[string]string{
		"agent_id": "bot",
		"user_id":  "user-b",
		"provider": "github",
		"server":   "github-mcp",
		"trace_id": authUserAOut.TraceID,
	})
	crossUserReq := httptest.NewRequest(http.MethodPost, "/v1/vault/inject", bytes.NewReader(crossUserBody))
	crossUserReq.Header.Set("Authorization", "Bearer proxy-key-secret-123456")
	crossUserRec := httptest.NewRecorder()
	handler.ServeHTTP(crossUserRec, crossUserReq)
	if crossUserRec.Code != http.StatusForbidden {
		t.Fatalf("cross-user /v1/vault/inject (user-a grant used for user-b): expected 403, got %d (%s)", crossUserRec.Code, crossUserRec.Body.String())
	}

	// 4c. Allowed decision with empty acting_for and tenant_id must NOT match user-b (403).
	authEmptyUserReq := httptest.NewRequest(http.MethodPost, "/v1/agent/authorize", strings.NewReader(`{
		"actor":"bot",
		"action":"create_issue",
		"confidence_signal":{"provider":"openai","token_logprobs":[-0.01,-0.01]},
		"mcp_tool":{"server":"github-mcp","name":"create_issue"}
	}`))
	authEmptyUserReq.Header.Set("Authorization", "Bearer agent-bot-secret-123456")
	authEmptyUserRec := httptest.NewRecorder()
	handler.ServeHTTP(authEmptyUserRec, authEmptyUserReq)
	if authEmptyUserRec.Code != http.StatusOK {
		t.Fatalf("authorize empty user: expected 200, got %d (%s)", authEmptyUserRec.Code, authEmptyUserRec.Body.String())
	}
	var authEmptyUserOut struct {
		Allowed bool   `json:"allowed"`
		TraceID string `json:"trace_id"`
	}
	if err := json.NewDecoder(authEmptyUserRec.Body).Decode(&authEmptyUserOut); err != nil || !authEmptyUserOut.Allowed || authEmptyUserOut.TraceID == "" {
		t.Fatalf("expected empty user allowed with trace_id, got %+v (err=%v)", authEmptyUserOut, err)
	}
	emptyGrantBody, _ := json.Marshal(map[string]string{
		"agent_id": "bot",
		"user_id":  "user-b",
		"provider": "github",
		"server":   "github-mcp",
		"trace_id": authEmptyUserOut.TraceID,
	})
	emptyGrantReq := httptest.NewRequest(http.MethodPost, "/v1/vault/inject", bytes.NewReader(emptyGrantBody))
	emptyGrantReq.Header.Set("Authorization", "Bearer proxy-key-secret-123456")
	emptyGrantRec := httptest.NewRecorder()
	handler.ServeHTTP(emptyGrantRec, emptyGrantReq)
	if emptyGrantRec.Code != http.StatusForbidden {
		t.Fatalf("empty-user grant /v1/vault/inject for user-b: expected 403, got %d (%s)", emptyGrantRec.Code, emptyGrantRec.Body.String())
	}

	// 5. Audit log records vault:inject without the secret value.
	auditWriter.Close()
	logs := auditBuf.String()
	if !strings.Contains(logs, `"action":"vault:inject"`) {
		t.Fatalf("expected vault:inject audit event, got:\n%s", logs)
	}
	if strings.Contains(logs, secretTok) {
		t.Fatalf("secret token leaked into audit log")
	}
}
