package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
)

func getHealth(t *testing.T, handler http.Handler, set func(*http.Request)) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	if set != nil {
		set(req)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode /healthz body %q: %v", rec.Body.String(), err)
	}
	return rec.Code, body
}

func bearer(key string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+key) }
}

func assertLivenessOnly(t *testing.T, code int, body map[string]any, wantCode int, wantStatus string) {
	t.Helper()
	if code != wantCode {
		t.Fatalf("status code = %d, want %d", code, wantCode)
	}
	if len(body) != 1 || body["status"] != wantStatus {
		t.Fatalf("anonymous body = %v, want only {\"status\":%q}", body, wantStatus)
	}
	for _, k := range []string{"dependencies", "version", "service"} {
		if _, ok := body[k]; ok {
			t.Fatalf("anonymous body has %q: %v", k, body)
		}
	}
}

func assertDetailed(t *testing.T, code int, body map[string]any, wantCode int, wantStatus string) {
	t.Helper()
	if code != wantCode {
		t.Fatalf("status code = %d, want %d", code, wantCode)
	}
	if body["status"] != wantStatus {
		t.Fatalf("status = %v, want %q", body["status"], wantStatus)
	}
	if body["version"] != Version {
		t.Fatalf("authenticated body has no version: %v", body)
	}
	deps, ok := body["dependencies"].(map[string]any)
	if !ok {
		t.Fatalf("authenticated body has no dependencies: %v", body)
	}
	if _, ok := deps["auth_mode"]; !ok {
		t.Fatalf("authenticated dependencies have no auth_mode: %v", deps)
	}
}

// #82: anonymous callers learn only whether the engine is up; every
// credential the engine accepts gets the detailed body; an invalid one is
// treated as anonymous rather than rejected, so a probe never goes 401.
func TestHealth_AnonymousGetsLivenessOnly(t *testing.T) {
	_, handler := newStrictTestServer(t)

	code, body := getHealth(t, handler, nil)
	assertLivenessOnly(t, code, body, http.StatusOK, "ok")

	for name, set := range map[string]func(*http.Request){
		"agent key":       bearer("agent-a-secret-123456"),
		"admin key":       bearer("admin-secret-1234567890"),
		"reviewer bearer": bearer("reviewer-alice-secret-1"),
		"reviewer header": func(r *http.Request) { r.Header.Set(reviewerHeader, "reviewer-alice-secret-1") },
	} {
		t.Run(name, func(t *testing.T) {
			code, body := getHealth(t, handler, set)
			assertDetailed(t, code, body, http.StatusOK, "ok")
		})
	}

	for name, set := range map[string]func(*http.Request){
		"wrong bearer":          bearer("not-a-real-key-1234567"),
		"legacy key in strict":  bearer("legacy-api-key-123456"),
		"wrong reviewer header": func(r *http.Request) { r.Header.Set(reviewerHeader, "not-a-real-key-1234567") },
		"malformed header":      func(r *http.Request) { r.Header.Set("Authorization", "Basic Zm9vOmJhcg==") },
	} {
		t.Run(name, func(t *testing.T) {
			code, body := getHealth(t, handler, set)
			assertLivenessOnly(t, code, body, http.StatusOK, "ok")
		})
	}
}

func TestHealth_LegacyAPIKeyGetsDetail(t *testing.T) {
	clearRiskEnv(t)
	h, err := New(evaluator.New(), tokens.New(tokens.Config{SigningKey: "test-signing-key-at-least-32-chars!!"}), confidence.New(), audit.New(audit.Config{Sink: &discard{}}), queue.NewInMemory(), "legacy-api-key-123456", ConfidenceConfig{}, EnforcementModeEnforce, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	handler := NewHTTPServer(":0", h).Handler

	code, body := getHealth(t, handler, nil)
	assertLivenessOnly(t, code, body, http.StatusOK, "ok")
	code, body = getHealth(t, handler, bearer("legacy-api-key-123456"))
	assertDetailed(t, code, body, http.StatusOK, "ok")
}

// An unhealthy engine answers 503 to everyone, with "degraded" and nothing
// else for an anonymous caller.
func TestHealth_DegradedStatusCodeIsTheSameForEveryone(t *testing.T) {
	clearRiskEnv(t)
	aw := audit.New(audit.Config{Sink: failingSink{}})
	h, err := New(evaluator.New(), tokens.New(tokens.Config{SigningKey: "test-signing-key-at-least-32-chars!!"}), confidence.New(), aw, queue.NewInMemory(), "legacy-api-key-123456", ConfidenceConfig{}, EnforcementModeEnforce, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	aw.Log(audit.Event{Actor: "a", Action: "b"})
	aw.Close()
	if aw.WriteErrors() == 0 && aw.Dropped() == 0 {
		t.Fatal("failing sink did not record a write error")
	}
	handler := NewHTTPServer(":0", h).Handler

	code, body := getHealth(t, handler, nil)
	assertLivenessOnly(t, code, body, http.StatusServiceUnavailable, "degraded")
	code, body = getHealth(t, handler, bearer("legacy-api-key-123456"))
	assertDetailed(t, code, body, http.StatusServiceUnavailable, "degraded")
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

type failingSink struct{}

func (failingSink) Write([]byte) (int, error) { return 0, errors.New("disk full") }
