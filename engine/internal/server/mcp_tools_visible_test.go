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

const testMCPVisiblePolicy = `
version: "1.0"
rules:
  - id: review-refund
    match: "refund_*"
    decision: human_review
    reason: "Refunds need approval"
  - id: deny-large-export
    match: "export_data"
    when: "args.limit > 1000"
    decision: deny
roles:
  customer_ops:
    allow: ["get_user", "refund_order", "export_data"]
agent_scopes:
  cloud_customer:
    inherits: customer_ops
    deny: ["*delete*"]
`

func TestMCPToolsVisible_FiltersAlwaysDeniedAndAuditsOnce(t *testing.T) {
	clearRiskEnv(t)
	eval := evaluator.New()
	if err := eval.LoadPolicyBytes([]byte(testMCPVisiblePolicy)); err != nil {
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
		"test-api-key-12345678",
		ConfidenceConfig{},
		EnforcementModeEnforce,
		nil, nil, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	handler := NewHTTPServer(":0", h).Handler

	body := `{"actor":"cloud_customer","server":"crm","tools":["delete_user","delete_account","get_user","refund_order","export_data"]}`
	req := httptest.NewRequest(http.MethodPost, "/v1/mcp/tools/visible", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer test-api-key-12345678")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp struct {
		Visible      []string `json:"visible"`
		Hidden       []struct {
			Name   string `json:"name"`
			Reason string `json:"reason"`
		} `json:"hidden"`
		PolicyDigest string `json:"policy_digest"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	wantVisible := []string{"get_user", "refund_order", "export_data"}
	if len(resp.Visible) != len(wantVisible) {
		t.Fatalf("expected visible=%v, got %v", wantVisible, resp.Visible)
	}
	for i, w := range wantVisible {
		if resp.Visible[i] != w {
			t.Fatalf("visible[%d]: expected %q, got %q", i, w, resp.Visible[i])
		}
	}
	if len(resp.Hidden) != 2 || resp.Hidden[0].Name != "delete_user" || resp.Hidden[1].Name != "delete_account" {
		t.Fatalf("unexpected hidden tools: %+v", resp.Hidden)
	}
	if resp.PolicyDigest == "" {
		t.Fatalf("expected non-empty policy_digest")
	}

	auditWriter.Close()
	lines := strings.Split(strings.TrimSpace(auditBuf.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected 1 audit event per listing (not per tool), got %d:\n%s", len(lines), auditBuf.String())
	}
	var ev audit.Event
	if err := json.Unmarshal([]byte(lines[0]), &ev); err != nil {
		t.Fatalf("unmarshal audit: %v", err)
	}
	if ev.Decision != "filtered" || ev.Action != "mcp:tools/list" || ev.Resource["hidden_tools"] != "delete_user,delete_account" {
		t.Fatalf("unexpected audit event: %+v", ev)
	}
}
