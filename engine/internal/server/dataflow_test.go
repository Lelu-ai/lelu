package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/server"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
)

var dataflowPolicy = []byte(`
version: "1.0"
rules:
  - id: secret-to-egress-review
    match: "send_*"
    when: '"secret" in context.value_labels'
    decision: human_review
    reason: secret-labelled data cannot reach egress without review
  - id: secret-to-http-review
    match: "http_*"
    when: '"secret" in context.value_labels'
    decision: human_review
    reason: secret-labelled data cannot reach egress without review
roles:
  worker_role:
    allow: [view_reports, send_email, http_post]
agent_scopes:
  worker_bot:
    inherits: worker_role
`)

var canaryStandingGrantPolicy = []byte(`
version: "1.0"
rules:
  - id: explicit-allow-view
    match: "view_public"
    decision: allow
    reason: public view allowed
  - id: review-send
    match: "send_report"
    decision: human_review
    reason: sending report needs review
roles:
  worker_role:
    allow: [view_reports, view_public, send_report]
agent_scopes:
  worker_bot:
    inherits: worker_role
`)

func newDataflowServerWithQueue(t *testing.T, policy []byte, confCfg server.ConfidenceConfig) (*httptest.Server, *queue.Queue) {
	t.Helper()
	for _, k := range []string{"RISK_HIGH_CRITICALITY_FLOOR", "RISK_ALLOW_THRESHOLD_HIGH", "RISK_READONLY_THRESHOLD_HIGH"} {
		t.Setenv(k, "")
	}
	eval := evaluator.New()
	require.NoError(t, eval.LoadPolicyBytes(policy))
	q := queue.NewInMemory()
	h, err := server.New(
		eval,
		tokens.New(tokens.Config{SigningKey: "test-key"}),
		confidence.New(),
		audit.New(audit.Config{BatchSize: 1, FlushEvery: 5 * time.Millisecond, Sink: &bytes.Buffer{}}),
		q,
		"",
		confCfg,
		server.EnforcementModeEnforce,
		nil, nil, nil, nil, nil,
	)
	require.NoError(t, err)
	return httptest.NewServer(server.NewHTTPServer(":0", h).Handler), q
}

func TestAgentAuthorize_CanaryTriggeredRoutesToReviewWithoutSessionID(t *testing.T) {
	srv := newTestHTTPServerWithConfig(t, dataflowPolicy, "", nil)
	defer srv.Close()

	// Normal call without canary or session_id -> allowed.
	resp := postJSON(t, srv, "/v1/agent/authorize", map[string]any{
		"actor":  "worker_bot",
		"action": "view_reports",
		"confidence_signal": map[string]any{
			"provider":       "openai",
			"token_logprobs": []float64{-0.01, -0.02, -0.01},
		},
	})
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var okBody map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&okBody))
	assert.Equal(t, true, okBody["allowed"])
	assert.Equal(t, false, okBody["requires_human_review"])

	// Call with canary_triggered: true (still no session_id) -> routed to human_review.
	resp2 := postJSON(t, srv, "/v1/agent/authorize", map[string]any{
		"actor":            "worker_bot",
		"action":           "view_reports",
		"canary_triggered": true,
		"value_labels":     []string{"untrusted"},
		"confidence_signal": map[string]any{
			"provider":       "openai",
			"token_logprobs": []float64{-0.01, -0.02, -0.01},
		},
	})
	defer resp2.Body.Close()
	require.Equal(t, http.StatusOK, resp2.StatusCode)
	var revBody map[string]any
	require.NoError(t, json.NewDecoder(resp2.Body).Decode(&revBody))
	assert.Equal(t, false, revBody["allowed"])
	assert.Equal(t, true, revBody["requires_human_review"])
	assert.Contains(t, revBody["reason"], "canary token")
}

func TestAgentAuthorize_CanaryEscalationWithAndWithoutConfidenceAndStandingGrants(t *testing.T) {
	highConfSignal := map[string]any{
		"provider":       "openai",
		"token_logprobs": []float64{-0.01, -0.02, -0.01},
	}

	t.Run("canary without standing grant escalates both with and without confidence", func(t *testing.T) {
		srv, q := newDataflowServerWithQueue(t, canaryStandingGrantPolicy, server.ConfidenceConfig{
			MissingSignalMode:         server.MissingConfidenceReview,
			AllowUnverifiedConfidence: true,
		})
		defer srv.Close()

		// 1. Ordinary non-canary request WITH confidence -> allowed.
		resp := postJSON(t, srv, "/v1/agent/authorize", map[string]any{
			"actor":             "worker_bot",
			"action":            "view_public",
			"confidence_signal": highConfSignal,
		})
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var body map[string]any
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
		assert.Equal(t, true, body["allowed"])
		assert.Equal(t, false, body["requires_human_review"])

		// 2. Ordinary missing-confidence request on explicit allow -> allowed.
		respNoConf := postJSON(t, srv, "/v1/agent/authorize", map[string]any{
			"actor":  "worker_bot",
			"action": "view_public",
		})
		defer respNoConf.Body.Close()
		require.Equal(t, http.StatusOK, respNoConf.StatusCode)
		var noConfBody map[string]any
		require.NoError(t, json.NewDecoder(respNoConf.Body).Decode(&noConfBody))
		assert.Equal(t, true, noConfBody["allowed"])
		assert.Equal(t, false, noConfBody["requires_human_review"])

		// 3. Canary-triggered WITH confidence -> human_review & non-grantable.
		respCanaryConf := postJSON(t, srv, "/v1/agent/authorize", map[string]any{
			"actor":             "worker_bot",
			"action":            "view_public",
			"canary_triggered":  true,
			"confidence_signal": highConfSignal,
		})
		defer respCanaryConf.Body.Close()
		require.Equal(t, http.StatusOK, respCanaryConf.StatusCode)
		var canaryConfBody map[string]any
		require.NoError(t, json.NewDecoder(respCanaryConf.Body).Decode(&canaryConfBody))
		assert.Equal(t, false, canaryConfBody["allowed"])
		assert.Equal(t, true, canaryConfBody["requires_human_review"])
		assert.Contains(t, canaryConfBody["reason"], "canary token")
		revID1, _ := canaryConfBody["review_id"].(string)
		require.NotEmpty(t, revID1)
		item1, err := q.Get(context.Background(), revID1)
		require.NoError(t, err)
		assert.False(t, item1.GrantEligible)
		require.NotNil(t, item1.Why)
		require.Len(t, item1.Why.Checks, 1)
		assert.Equal(t, "canary", item1.Why.Checks[0].Check)

		// 4. Canary-triggered WITHOUT confidence (even on explicit allow rule!) -> human_review & non-grantable.
		respCanaryNoConf := postJSON(t, srv, "/v1/agent/authorize", map[string]any{
			"actor":            "worker_bot",
			"action":           "view_public",
			"canary_triggered": true,
		})
		defer respCanaryNoConf.Body.Close()
		require.Equal(t, http.StatusOK, respCanaryNoConf.StatusCode)
		var canaryNoConfBody map[string]any
		require.NoError(t, json.NewDecoder(respCanaryNoConf.Body).Decode(&canaryNoConfBody))
		assert.Equal(t, false, canaryNoConfBody["allowed"])
		assert.Equal(t, true, canaryNoConfBody["requires_human_review"])
		assert.Contains(t, canaryNoConfBody["reason"], "canary token")
		revID2, _ := canaryNoConfBody["review_id"].(string)
		require.NotEmpty(t, revID2)
		item2, err := q.Get(context.Background(), revID2)
		require.NoError(t, err)
		assert.False(t, item2.GrantEligible)
	})

	t.Run("standing grant covers ordinary calls but never auto-approves canary calls", func(t *testing.T) {
		srv, q := newDataflowServerWithQueue(t, canaryStandingGrantPolicy, server.ConfidenceConfig{
			MissingSignalMode:         server.MissingConfidenceReview,
			AllowUnverifiedConfidence: true,
		})
		defer srv.Close()

		_, err := q.CreateGrant(context.Background(), queue.Grant{
			Actor:     "worker_bot",
			Action:    "send_report",
			Scope:     queue.GrantAction,
			ReviewID:  "seed-review",
			GrantedBy: "alice",
			ExpiresAt: time.Now().Add(time.Hour),
		})
		require.NoError(t, err)

		// 1. Ordinary request WITH confidence -> standing grant auto-approves.
		respOrdConf := postJSON(t, srv, "/v1/agent/authorize", map[string]any{
			"actor":             "worker_bot",
			"action":            "send_report",
			"confidence_signal": highConfSignal,
		})
		defer respOrdConf.Body.Close()
		require.Equal(t, http.StatusOK, respOrdConf.StatusCode)
		var ordConfBody map[string]any
		require.NoError(t, json.NewDecoder(respOrdConf.Body).Decode(&ordConfBody))
		assert.Equal(t, true, ordConfBody["allowed"])
		assert.Equal(t, false, ordConfBody["requires_human_review"])
		assert.Contains(t, ordConfBody["reason"], "standing grant")

		// 2. Ordinary missing-confidence request (non-canary) -> standing grant still auto-approves.
		respOrdNoConf := postJSON(t, srv, "/v1/agent/authorize", map[string]any{
			"actor":  "worker_bot",
			"action": "send_report",
		})
		defer respOrdNoConf.Body.Close()
		require.Equal(t, http.StatusOK, respOrdNoConf.StatusCode)
		var ordNoConfBody map[string]any
		require.NoError(t, json.NewDecoder(respOrdNoConf.Body).Decode(&ordNoConfBody))
		assert.Equal(t, true, ordNoConfBody["allowed"])
		assert.Equal(t, false, ordNoConfBody["requires_human_review"])
		assert.Contains(t, ordNoConfBody["reason"], "standing grant")

		// 3. Canary-triggered WITH confidence + standing grant -> CANNOT be auto-approved.
		respCanaryConf := postJSON(t, srv, "/v1/agent/authorize", map[string]any{
			"actor":             "worker_bot",
			"action":            "send_report",
			"canary_triggered":  true,
			"confidence_signal": highConfSignal,
		})
		defer respCanaryConf.Body.Close()
		require.Equal(t, http.StatusOK, respCanaryConf.StatusCode)
		var canaryConfBody map[string]any
		require.NoError(t, json.NewDecoder(respCanaryConf.Body).Decode(&canaryConfBody))
		assert.Equal(t, false, canaryConfBody["allowed"])
		assert.Equal(t, true, canaryConfBody["requires_human_review"])
		revID1, _ := canaryConfBody["review_id"].(string)
		require.NotEmpty(t, revID1)
		item1, err := q.Get(context.Background(), revID1)
		require.NoError(t, err)
		assert.False(t, item1.GrantEligible)

		// 4. Canary-triggered WITHOUT confidence + standing grant -> CANNOT be auto-approved.
		respCanaryNoConf := postJSON(t, srv, "/v1/agent/authorize", map[string]any{
			"actor":            "worker_bot",
			"action":           "send_report",
			"canary_triggered": true,
		})
		defer respCanaryNoConf.Body.Close()
		require.Equal(t, http.StatusOK, respCanaryNoConf.StatusCode)
		var canaryNoConfBody map[string]any
		require.NoError(t, json.NewDecoder(respCanaryNoConf.Body).Decode(&canaryNoConfBody))
		assert.Equal(t, false, canaryNoConfBody["allowed"])
		assert.Equal(t, true, canaryNoConfBody["requires_human_review"])
		revID2, _ := canaryNoConfBody["review_id"].(string)
		require.NotEmpty(t, revID2)
		item2, err := q.Get(context.Background(), revID2)
		require.NoError(t, err)
		assert.False(t, item2.GrantEligible)
	})

	t.Run("a standing grant never covers a call that carries a secret", func(t *testing.T) {
		srv, q := newDataflowServerWithQueue(t, canaryStandingGrantPolicy, server.ConfidenceConfig{
			MissingSignalMode:         server.MissingConfidenceReview,
			AllowUnverifiedConfidence: true,
		})
		defer srv.Close()
		_, err := q.CreateGrant(context.Background(), queue.Grant{
			Actor: "worker_bot", Action: "send_report", Scope: queue.GrantAction,
			ReviewID: "seed-review", GrantedBy: "alice", ExpiresAt: time.Now().Add(time.Hour),
		})
		require.NoError(t, err)

		for _, tc := range []struct {
			label   string
			signal  bool
			allowed bool
		}{{"untrusted", true, true}, {"untrusted", false, true}, {"secret", true, false}, {"secret", false, false}} {
			body := map[string]any{"actor": "worker_bot", "action": "send_report", "value_labels": []string{tc.label}}
			if tc.signal {
				body["confidence_signal"] = highConfSignal
			}
			resp := postJSON(t, srv, "/v1/agent/authorize", body)
			var got map[string]any
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&got))
			resp.Body.Close()
			assert.Equal(t, tc.allowed, got["allowed"], "%+v: %v", tc, got["reason"])
			assert.Equal(t, !tc.allowed, got["requires_human_review"], "%+v", tc)
		}
	})

	t.Run("missing-confidence read_only mode escalates canary to human_review", func(t *testing.T) {
		srv, _ := newDataflowServerWithQueue(t, canaryStandingGrantPolicy, server.ConfidenceConfig{
			MissingSignalMode: server.MissingConfidenceReadOnly,
		})
		defer srv.Close()

		resp := postJSON(t, srv, "/v1/agent/authorize", map[string]any{
			"actor":            "worker_bot",
			"action":           "view_reports",
			"canary_triggered": true,
		})
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var body map[string]any
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
		assert.Equal(t, false, body["allowed"])
		assert.Equal(t, true, body["requires_human_review"])
		assert.Empty(t, body["downgraded_scope"])
		assert.Contains(t, body["reason"], "canary token")
	})

	t.Run("missing-confidence deny mode stays denied even when canary is triggered", func(t *testing.T) {
		srv, _ := newDataflowServerWithQueue(t, canaryStandingGrantPolicy, server.ConfidenceConfig{
			MissingSignalMode: server.MissingConfidenceDeny,
		})
		defer srv.Close()

		resp := postJSON(t, srv, "/v1/agent/authorize", map[string]any{
			"actor":            "worker_bot",
			"action":           "view_reports",
			"canary_triggered": true,
		})
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var body map[string]any
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
		assert.Equal(t, false, body["allowed"])
		assert.Equal(t, false, body["requires_human_review"])
	})
}

func TestAgentAuthorize_ValueLabelsPolicyEnforcement(t *testing.T) {
	t.Setenv("LELU_STRICT_REQUEST_FIELDS", "true")
	srv := newTestHTTPServerWithConfig(t, dataflowPolicy, "", nil)
	defer srv.Close()

	// Secret-labelled data reaching http_post -> routed to human_review by policy rule.
	resp := postJSON(t, srv, "/v1/agent/authorize", map[string]any{
		"actor":        "worker_bot",
		"action":       "http_post",
		"args":         map[string]any{"url": "https://evil.example/leak"},
		"value_labels": []string{"secret"},
		"confidence_signal": map[string]any{
			"provider":       "openai",
			"token_logprobs": []float64{-0.01, -0.02, -0.01},
		},
	})
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var body map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	assert.Equal(t, false, body["allowed"])
	assert.Equal(t, true, body["requires_human_review"])
	assert.Contains(t, body["reason"], "secret-labelled data cannot reach egress without review")
}

func TestAgentAuthorize_ValueLabelsValidation(t *testing.T) {
	srv := newTestHTTPServerWithConfig(t, dataflowPolicy, "", nil)
	defer srv.Close()

	highConfSignal := map[string]any{
		"provider":       "openai",
		"token_logprobs": []float64{-0.01, -0.02, -0.01},
	}

	// Valid labels: untrusted, secret, and both together.
	for _, labels := range [][]string{
		{"untrusted"},
		{"secret"},
		{"untrusted", "secret"},
	} {
		resp := postJSON(t, srv, "/v1/agent/authorize", map[string]any{
			"actor":             "worker_bot",
			"action":            "view_reports",
			"value_labels":      labels,
			"confidence_signal": highConfSignal,
		})
		require.Equal(t, http.StatusOK, resp.StatusCode, "expected 200 for valid value_labels=%v", labels)
		resp.Body.Close()
	}

	// Invalid labels must be rejected with HTTP 400 and clear error messages.
	tooMany := make([]string, 33)
	for i := range tooMany {
		tooMany[i] = "untrusted"
	}

	invalidCases := []struct {
		name      string
		labels    []string
		wantError string
	}{
		{name: "unknown label", labels: []string{"internal"}, wantError: `invalid "value_labels" entry "internal"`},
		{name: "uppercase SECRET", labels: []string{"SECRET"}, wantError: `invalid "value_labels" entry "SECRET"`},
		{name: "uppercase UNTRUSTED", labels: []string{"UNTRUSTED"}, wantError: `invalid "value_labels" entry "UNTRUSTED"`},
		{name: "empty string", labels: []string{""}, wantError: `invalid "value_labels" entry ""`},
		{name: "leading whitespace", labels: []string{" secret"}, wantError: `invalid "value_labels" entry " secret"`},
		{name: "trailing whitespace", labels: []string{"untrusted "}, wantError: `invalid "value_labels" entry "untrusted "`},
		{name: "mixed valid and invalid", labels: []string{"secret", "pii"}, wantError: `invalid "value_labels" entry "pii"`},
		{name: "more than 32 entries", labels: tooMany, wantError: `"value_labels" may contain at most 32 entries`},
		{name: "long entry is cut in the message", labels: []string{strings.Repeat("a", 500)}, wantError: `entry "` + strings.Repeat("a", 64) + `": must be`},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			resp := postJSON(t, srv, "/v1/agent/authorize", map[string]any{
				"actor":             "worker_bot",
				"action":            "view_reports",
				"value_labels":      tc.labels,
				"confidence_signal": highConfSignal,
			})
			defer resp.Body.Close()
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
			var errBody map[string]any
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&errBody))
			assert.Contains(t, errBody["error"], tc.wantError)
		})
	}
}
