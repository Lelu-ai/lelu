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

const testDecisionPathPolicy = `
version: "1.0"
rules:
  - id: deny-sql-ddl
    match: "sql:ddl:*"
    decision: deny
    reason: "DDL forbidden"
roles:
  reader:
    allow: ["get_user"]
agent_scopes:
  triage:
    inherits: reader
`

func TestDecisionPath_AuditRecordsPath(t *testing.T) {
	clearRiskEnv(t)
	eval := evaluator.New()
	if err := eval.LoadPolicyBytes([]byte(testDecisionPathPolicy)); err != nil {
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
		ConfidenceConfig{MissingSignalMode: MissingConfidenceReview},
		EnforcementModeEnforce,
		nil, nil, nil, nil, nil,
	)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	handler := NewHTTPServer(":0", h).Handler

	post := func(body string) {
		req := httptest.NewRequest(http.MethodPost, "/v1/agent/authorize", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer test-api-key-12345678")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
	}

	// 1. Top-level rule deny with provider signal
	post(`{"actor":"triage","action":"sql:ddl:drop","confidence_signal":{"provider":"openai","token_logprobs":[-0.01,-0.01]}}`)
	// 2. Missing signal fallback
	post(`{"actor":"triage","action":"get_user"}`)

	auditWriter.Close()
	lines := strings.Split(strings.TrimSpace(auditBuf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 audit events, got %d:\n%s", len(lines), auditBuf.String())
	}

	var ev1, ev2 audit.Event
	if err := json.Unmarshal([]byte(lines[0]), &ev1); err != nil {
		t.Fatalf("unmarshal ev1: %v", err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &ev2); err != nil {
		t.Fatalf("unmarshal ev2: %v", err)
	}

	if ev1.DecisionPath == nil || ev1.DecisionPath.MatchedRule != "deny-sql-ddl" || ev1.DecisionPath.ConfidenceSource != "provider_signal" {
		t.Fatalf("unexpected ev1 DecisionPath: %+v", ev1.DecisionPath)
	}
	if len(ev1.DecisionPath.Checks) == 0 || ev1.DecisionPath.Checks[0] != "rule:deny-sql-ddl" {
		t.Fatalf("expected rule:deny-sql-ddl in ev1 checks, got %+v", ev1.DecisionPath.Checks)
	}

	if ev2.DecisionPath == nil || ev2.DecisionPath.ConfidenceSource != "missing" || ev2.DecisionPath.MissingSignalMode != "review" {
		t.Fatalf("unexpected ev2 DecisionPath: %+v", ev2.DecisionPath)
	}
	if len(ev2.DecisionPath.Checks) == 0 || ev2.DecisionPath.Checks[0] != "missing_signal:review" {
		t.Fatalf("expected missing_signal:review in ev2 checks, got %+v", ev2.DecisionPath.Checks)
	}
}
