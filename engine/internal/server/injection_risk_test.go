package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// #217: a classifier score below the screen's review band used to be thrown
// away. It now reaches the response, the risk score and the policy.

var injectionScorePolicy = []byte(`
version: "1.0"
rules:
  - id: suspicious-exports-need-review
    match: "export_reports"
    when: "context.injection_score > 0.2"
    decision: human_review
    reason: possible-injection-needs-review
roles:
  reports_agent:
    allow: [view_reports, export_reports]
agent_scopes:
  reports_bot:
    inherits: reports_agent
`)

// classifierStub is an http injection backend that answers a fixed score.
func classifierStub(t *testing.T, score *atomic.Value) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"score": score.Load().(float64), "label": "stub"})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("LELU_INJECTION_DETECTORS", "heuristic,http")
	t.Setenv("LELU_INJECTION_HTTP_URL", srv.URL)
	t.Setenv("LELU_INJECTION_DENY_SCORE", "")
	t.Setenv("LELU_INJECTION_REVIEW_SCORE", "")
}

func TestAgentAuthorize_InjectionScoreBelowReviewBand(t *testing.T) {
	var score atomic.Value
	score.Store(0.0)
	classifierStub(t, &score)
	srv := newConformanceServer(t, injectionScorePolicy)

	authorize := func(action string) map[string]any {
		t.Helper()
		resp := postJSON(t, srv, "/v1/agent/authorize", map[string]any{
			"actor": "reports_bot", "action": action, "confidence": 0.9,
			"args": map[string]any{"note": "quarterly numbers"},
		})
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var out map[string]any
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
		return out
	}

	clean := authorize("view_reports")
	assert.Equal(t, true, clean["allowed"], "reason: %v", clean["reason"])
	assert.NotContains(t, clean, "injection_score")
	cleanExport := authorize("export_reports")
	assert.Equal(t, true, cleanExport["allowed"], "reason: %v", cleanExport["reason"])

	score.Store(0.3)
	low := authorize("view_reports")
	assert.Equal(t, true, low["allowed"], "0.3 is under the review band: reason %v", low["reason"])
	assert.Equal(t, 0.3, low["injection_score"])
	assert.InDelta(t, 1.3, low["risk_injection_factor"], 1e-9)
	assert.InDelta(t, clean["risk_score"].(float64)*1.3, low["risk_score"], 1e-9)

	export := authorize("export_reports")
	assert.Equal(t, false, export["allowed"])
	assert.Equal(t, true, export["requires_human_review"])
	assert.Contains(t, export["reason"], "possible-injection-needs-review")
}

// A review that the injection score raised is about the request's content,
// like an injection review: a standing grant for the action doesn't cover it.
func TestStandingGrant_NotForInjectionRaisedRisk(t *testing.T) {
	var score atomic.Value
	score.Store(0.0)
	classifierStub(t, &score)
	e := newApprovalsEnv(t, "alice:"+aliceKey)

	call := func(conf float64) map[string]any {
		return map[string]any{"actor": "bot", "action": "sync_reports", "confidence": conf}
	}

	// Confidence 0.75 is under the gate's full-permission threshold (0.9):
	// a review from the agent's own confidence, which a grant can cover.
	id := e.reviewFor(call(0.75))
	code, out := e.do(http.MethodPost, "/v1/queue/"+id+"/approve", map[string]any{"scope": "action", "ttl_seconds": 60}, aliceKey)
	require.Equal(t, http.StatusOK, code, out)
	covered := e.authorize(call(0.75))
	assert.Equal(t, true, covered["allowed"], "the grant covers a confidence review: %v", covered["reason"])

	// Confidence 0.5 on default criticality 0.5: risk 0.25, read_only (mid
	// band: allow 0.15, read_only 0.35, review 0.55). A score of 0.45, under
	// the review band, makes it 0.3625: review, and the grant must not
	// cover it. (The read_only control runs last: it counts as a denial, and
	// a denial spike alone would already keep the grant off.)
	score.Store(0.45)
	raised := e.authorize(call(0.5))
	assert.Equal(t, false, raised["allowed"], raised)
	assert.Equal(t, true, raised["requires_human_review"], raised)
	assert.Equal(t, 1.0, raised["risk_anomaly_factor"], "no denial spike: only the injection score keeps the grant off")
	assert.Contains(t, raised["reason"], "possible prompt injection (score 0.45) raised the risk")
	rid, _ := raised["review_id"].(string)
	require.NotEmpty(t, rid)
	code, out = e.do(http.MethodPost, "/v1/queue/"+rid+"/approve", map[string]any{"scope": "action", "ttl_seconds": 60}, aliceKey)
	assert.Equal(t, http.StatusBadRequest, code, out)
	assert.Contains(t, out["error"], "can't cover")

	score.Store(0.0)
	plain := e.authorize(call(0.5))
	assert.Equal(t, "read_only", plain["downgraded_scope"], plain)
	assert.Equal(t, false, plain["requires_human_review"], plain)
}
