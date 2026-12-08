package server

import (
	"bytes"
	"context"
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
	"github.com/lelu-ai/lelu/engine/internal/vault"
)

func TestVaultInject_AdminOnlyAndAuditsWithoutSecret(t *testing.T) {
	clearRiskEnv(t)
	eval := evaluator.New()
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
	vSvc := vault.NewService(vault.Config{EncryptionKey: "test-vault-encryption-key-32chars!!"})
	h.SetVault(vSvc)
	h.SetCredentialStore(NewCredentialStore(&CredentialConfig{
		Agents:    []CredentialEntry{{Name: "bot", Secret: "agent-bot-secret-123456"}},
		Reviewers: []CredentialEntry{{Name: "alice", Secret: "reviewer-alice-secret-1"}},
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

	handler := NewHTTPServer(":0", h).Handler

	// 1. Agent key cannot call /v1/vault/inject or /v1/vault/token (403).
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, "/v1/vault/inject", `{"agent_id":"bot","user_id":"default","provider":"github"}`},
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

	// 2. Proxy/admin key can inject and receives access_token with Cache-Control: no-store.
	req := httptest.NewRequest(http.MethodPost, "/v1/vault/inject", strings.NewReader(`{"agent_id":"bot","user_id":"default","provider":"github","server":"github-mcp","trace_id":"tr-1"}`))
	req.Header.Set("Authorization", "Bearer admin-proxy-secret-123456")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin /v1/vault/inject: expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", rec.Header().Get("Cache-Control"))
	}
	var out map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out["access_token"] != secretTok {
		t.Fatalf("expected access_token, got %+v", out)
	}

	// 3. format=handle returns opaque handle without secret.
	hReq := httptest.NewRequest(http.MethodGet, "/v1/vault/token?agent_id=bot&user_id=default&provider=github&format=handle", nil)
	hReq.Header.Set("Authorization", "Bearer admin-proxy-secret-123456")
	hRec := httptest.NewRecorder()
	handler.ServeHTTP(hRec, hReq)
	if hRec.Code != http.StatusOK || strings.Contains(hRec.Body.String(), secretTok) || !strings.Contains(hRec.Body.String(), "vault_handle:github:bot:default") {
		t.Fatalf("unexpected handle response (%d): %s", hRec.Code, hRec.Body.String())
	}

	// 4. Audit log records vault:inject without the secret value.
	auditWriter.Close()
	logs := auditBuf.String()
	if !strings.Contains(logs, `"action":"vault:inject"`) {
		t.Fatalf("expected vault:inject audit event, got:\n%s", logs)
	}
	if strings.Contains(logs, secretTok) {
		t.Fatalf("secret token leaked into audit log")
	}
}
