package server

import (
	"bytes"
	"encoding/json"
	"fmt"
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
	"github.com/lelu-ai/lelu/engine/internal/tokens"
)

// #112: 1,500 identical human_review requests created 1,500 queue items.
// Identical pending requests now share one review, and an actor with
// LELU_QUEUE_MAX_PENDING_PER_ACTOR reviews pending is denied.

func newQueueCapEnv(t *testing.T, limit int) (*httptest.Server, *queue.Queue, *audit.Writer, *lockedBuffer) {
	t.Helper()
	clearRiskEnv(t)
	t.Setenv("LELU_REVIEWER_KEYS", "")
	t.Setenv("LELU_REVIEW_ESCALATE_AFTER", "")
	buf := &lockedBuffer{}
	aw := audit.New(audit.Config{Sink: buf, FlushEvery: time.Hour})
	t.Cleanup(aw.Close)
	eval := evaluator.New()
	require.NoError(t, eval.LoadPolicyBytes([]byte(reviewArgsPolicy)))
	q := queue.NewInMemory()
	q.SetMaxPendingPerActor(limit)
	h, err := New(eval, tokens.New(tokens.Config{SigningKey: "k"}), confidence.New(), aw,
		q, reviewArgsKey, ConfidenceConfig{AllowUnverifiedConfidence: true},
		EnforcementModeEnforce, nil, nil, nil, nil, nil)
	require.NoError(t, err)
	srv := httptest.NewServer(NewHTTPServer("", h).Handler)
	t.Cleanup(srv.Close)
	return srv, q, aw, buf
}

func postAuthorize(t *testing.T, srv *httptest.Server, body map[string]any) map[string]any {
	t.Helper()
	b, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/agent/authorize", bytes.NewReader(b))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+reviewArgsKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	out := map[string]any{}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	return out
}

func TestAuthorize_IdenticalReviewsShareOneQueueItem(t *testing.T) {
	srv, q, _, _ := newQueueCapEnv(t, 100)
	first := postAuthorize(t, srv, emailCall("pat@example.com"))
	id, _ := first["review_id"].(string)
	require.NotEmpty(t, id, first)
	for i := 0; i < 20; i++ {
		out := postAuthorize(t, srv, emailCall("pat@example.com"))
		assert.Equal(t, true, out["requires_human_review"])
		assert.Equal(t, id, out["review_id"], "identical pending request must get the same review")
	}
	other := postAuthorize(t, srv, emailCall("sam@example.com"))
	assert.NotEqual(t, id, other["review_id"], "different args are a different review")

	page, err := q.ListPendingPage(t.Context(), 50, 0)
	require.NoError(t, err)
	assert.EqualValues(t, 2, page.Total)
}

func TestAuthorize_DeniesOverPendingCapAndAuditsIt(t *testing.T) {
	srv, q, aw, buf := newQueueCapEnv(t, 2)
	for i := 0; i < 2; i++ {
		out := postAuthorize(t, srv, emailCall(fmt.Sprintf("c%d@example.com", i)))
		require.NotEmpty(t, out["review_id"], out)
	}
	out := postAuthorize(t, srv, emailCall("c2@example.com"))
	assert.Equal(t, false, out["allowed"])
	assert.NotEqual(t, true, out["requires_human_review"])
	assert.Empty(t, out["review_id"])
	reason, _ := out["reason"].(string)
	assert.Contains(t, reason, "2 reviews awaiting a human decision")
	assert.Contains(t, reason, queue.MaxPendingPerActorEnv)

	page, err := q.ListPendingPage(t.Context(), 50, 0)
	require.NoError(t, err)
	assert.EqualValues(t, 2, page.Total)

	aw.Close()
	var denied bool
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var evt map[string]any
		if json.Unmarshal([]byte(line), &evt) != nil {
			continue
		}
		if evt["trace_id"] == out["trace_id"] {
			assert.Equal(t, "denied", evt["decision"], evt)
			assert.Equal(t, reason, evt["reason"])
			denied = true
		}
	}
	assert.True(t, denied, "the cap denial must be in the audit log")
}
