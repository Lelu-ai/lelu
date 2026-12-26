package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const guidanceTestPolicy = `
version: "1.0"
rules:
  - id: deny-force-push
    match: "*force*"
    decision: deny
    reason: "Force operations rewrite shared history."
    guidance: "Push to a new branch and open a pull request instead."
  - id: deny-wipe
    match: "*wipe*"
    decision: deny
    reason: "Wipe is blocked."
roles:
  dev:
    allow: ["*"]
agent_scopes:
  coder:
    inherits: dev
`

func newGuidanceHandler(t *testing.T, policy []byte, auditSink *bytes.Buffer) *Handler {
	t.Helper()
	clearRiskEnv(t)
	h := newDecisionHandler(t, ConfidenceConfig{
		AllowUnverifiedConfidence: true,
		MissingSignalMode:         MissingConfidenceReview,
	})
	h.audit = audit.New(audit.Config{
		Sink:       auditSink,
		BatchSize:  1,
		FlushEvery: 5 * time.Millisecond,
	})
	require.NoError(t, h.eval.LoadPolicyBytes(policy))
	return h
}

func TestAgentAuthorize_DenyGuidanceInResponseAndAudit(t *testing.T) {
	var auditBuf bytes.Buffer
	h := newGuidanceHandler(t, []byte(guidanceTestPolicy), &auditBuf)

	// 1. With confidence signal (main pipeline).
	reqBody := `{"actor":"coder","action":"git_force_push","confidence":0.95}`
	rec := httptest.NewRecorder()
	h.handleAgentAuthorize(rec, httptest.NewRequest(http.MethodPost, "/v1/agent/authorize", strings.NewReader(reqBody)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, false, resp["allowed"])
	assert.Equal(t, "Force operations rewrite shared history.", resp["reason"])
	assert.Equal(t, "Push to a new branch and open a pull request instead.", resp["guidance"])

	// 2. Without confidence signal (missing-signal path).
	reqNoConf := `{"actor":"coder","action":"git_force_push"}`
	rec2 := httptest.NewRecorder()
	h.handleAgentAuthorize(rec2, httptest.NewRequest(http.MethodPost, "/v1/agent/authorize", strings.NewReader(reqNoConf)))
	require.Equal(t, http.StatusOK, rec2.Code, rec2.Body.String())

	var resp2 map[string]any
	require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &resp2))
	assert.Equal(t, false, resp2["allowed"])
	assert.Equal(t, "Push to a new branch and open a pull request instead.", resp2["guidance"])

	// 3. Deny without guidance omits the field.
	reqNoGuide := `{"actor":"coder","action":"wipe_disk","confidence":0.95}`
	rec3 := httptest.NewRecorder()
	h.handleAgentAuthorize(rec3, httptest.NewRequest(http.MethodPost, "/v1/agent/authorize", strings.NewReader(reqNoGuide)))
	require.Equal(t, http.StatusOK, rec3.Code, rec3.Body.String())
	assert.NotContains(t, rec3.Body.String(), `"guidance"`)

	// Flush audit writer and verify all 3 events.
	h.audit.Close()
	lines := strings.Split(strings.TrimSpace(auditBuf.String()), "\n")
	require.Len(t, lines, 3)

	var ev1, ev2, ev3 audit.Event
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &ev1))
	require.NoError(t, json.Unmarshal([]byte(lines[1]), &ev2))
	require.NoError(t, json.Unmarshal([]byte(lines[2]), &ev3))

	assert.Equal(t, "denied", ev1.Decision)
	assert.Equal(t, "Push to a new branch and open a pull request instead.", ev1.Guidance)
	assert.Equal(t, "denied", ev2.Decision)
	assert.Equal(t, "Push to a new branch and open a pull request instead.", ev2.Guidance)
	assert.Equal(t, "denied", ev3.Decision)
	assert.Empty(t, ev3.Guidance)
	assert.NotContains(t, lines[2], `"guidance"`)
}

func TestStarterCodingAgentPolicy_ForcePushGuidance(t *testing.T) {
	policy, err := os.ReadFile("../../../sdk/mcp/testdata/starter-policy.coding-agent.yaml")
	require.NoError(t, err)
	var auditBuf bytes.Buffer
	h := newGuidanceHandler(t, policy, &auditBuf)
	defer h.audit.Close()

	rec := httptest.NewRecorder()
	h.handleAgentAuthorize(rec, httptest.NewRequest(http.MethodPost, "/v1/agent/authorize", strings.NewReader(`{"actor":"coder","action":"git_force_push","confidence":0.95}`)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var resp map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, false, resp["allowed"])
	assert.Equal(t, "Push to a new branch and open a pull request instead.", resp["guidance"])
}
