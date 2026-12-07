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

func TestHandleAgentAuthorize_FieldValidation(t *testing.T) {
	eval := evaluator.New()
	if err := eval.LoadPolicyBytes([]byte(testAuthPolicy)); err != nil {
		t.Fatalf("load policy: %v", err)
	}
	auditBuf := &bytes.Buffer{}
	h, err := New(eval, tokens.New(tokens.Config{SigningKey: "test-signing-key-at-least-32-chars!!"}), confidence.New(),
		audit.New(audit.Config{Sink: auditBuf}), queue.NewInMemory(), "test-key-1234567890",
		ConfidenceConfig{AllowUnverifiedConfidence: true}, EnforcementModeEnforce, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	handler := NewHTTPServer(":0", h).Handler

	cases := []struct {
		name     string
		body     string
		strict   bool
		wantCode int
		wantSub  string
	}{
		{
			name:     "missing actor",
			body:     `{"action":"view_invoices","confidence":0.95}`,
			wantCode: http.StatusBadRequest,
			wantSub:  `"actor" is required`,
		},
		{
			name:     "empty actor",
			body:     `{"actor":"   ","action":"view_invoices","confidence":0.95}`,
			wantCode: http.StatusBadRequest,
			wantSub:  `"actor" is required`,
		},
		{
			name:     "agent_id instead of actor",
			body:     `{"agent_id":"invoice_bot","action":"view_invoices","confidence":0.95}`,
			wantCode: http.StatusBadRequest,
			wantSub:  `use "actor"`,
		},
		{
			name:     "agent instead of actor",
			body:     `{"agent":"invoice_bot","action":"view_invoices","confidence":0.95}`,
			wantCode: http.StatusBadRequest,
			wantSub:  `use "actor"`,
		},
		{
			name:     "tool instead of action",
			body:     `{"actor":"invoice_bot","tool":"view_invoices","confidence":0.95}`,
			wantCode: http.StatusBadRequest,
			wantSub:  `use "action"`,
		},
		{
			name:     "context.confidence instead of top-level confidence",
			body:     `{"actor":"invoice_bot","action":"view_invoices","context":{"confidence":0.95}}`,
			wantCode: http.StatusBadRequest,
			wantSub:  `top-level field`,
		},
		{
			name:     "unknown field rejected in strict mode",
			body:     `{"actor":"invoice_bot","action":"view_invoices","confidence":0.95,"extra_field":1}`,
			strict:   true,
			wantCode: http.StatusBadRequest,
			wantSub:  `unknown field "extra_field"`,
		},
		{
			name:     "valid SDK request succeeds",
			body:     `{"actor":"invoice_bot","action":"view_invoices","confidence":0.95,"resource":{"id":"inv-1"}}`,
			wantCode: http.StatusOK,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.strict {
				t.Setenv("LELU_STRICT_REQUEST_FIELDS", "true")
			} else {
				t.Setenv("LELU_STRICT_REQUEST_FIELDS", "")
			}
			req := httptest.NewRequest(http.MethodPost, "/v1/agent/authorize", bytes.NewBufferString(tc.body))
			req.Header.Set("Authorization", "Bearer test-key-1234567890")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.wantCode {
				t.Fatalf("got %d, want %d (body: %s)", rec.Code, tc.wantCode, rec.Body.String())
			}
			if tc.wantSub != "" {
				var errResp struct {
					Error string `json:"error"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
					t.Fatalf("decode error response: %v (raw: %s)", err, rec.Body.String())
				}
				if !strings.Contains(errResp.Error, tc.wantSub) {
					t.Fatalf("expected error containing %q, got %q", tc.wantSub, errResp.Error)
				}
			}
			if tc.wantCode == http.StatusOK {
				var out map[string]any
				if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
					t.Fatalf("decode response: %v", err)
				}
				if out["allowed"] != true {
					t.Fatalf("expected allowed=true, got %v", out)
				}
			}
		})
	}
}
