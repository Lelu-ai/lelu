package server_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/queue"
)

// A refused redemption names the fields that differ from the approved request
// (#415), and never their values.
func TestRedeem_MismatchNamesTheFields(t *testing.T) {
	t.Setenv("LELU_REVIEWER_KEYS", "human_reviewer_1:test-reviewer-secret-12345")
	srv := newTestHTTPServerWithConfig(t, samplePolicy, "", queue.NewInMemory())
	defer srv.Close()

	request := func(change map[string]any) map[string]any {
		req := map[string]any{
			"actor":             "invoice_bot",
			"action":            "approve_refunds",
			"acting_for":        "user_123",
			"resource":          map[string]any{"invoice": "INV-1"},
			"args":              map[string]any{"amount_usd": 100},
			"confidence_signal": map[string]any{"provider": "openai", "token_logprobs": []float64{-0.001, -0.001, -0.001}},
		}
		for k, v := range change {
			if v == nil {
				delete(req, k)
				continue
			}
			req[k] = v
		}
		return req
	}
	resp := postJSON(t, srv, "/v1/agent/authorize", request(nil))
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var auth struct {
		ReviewID string `json:"review_id"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&auth))
	require.NotEmpty(t, auth.ReviewID)
	require.Equal(t, http.StatusOK, postApproveWithReviewer(t, srv, auth.ReviewID, "ok").StatusCode)

	for _, c := range []struct {
		change map[string]any
		want   string
	}{
		{map[string]any{"actor": "other_bot"}, "actor"},
		{map[string]any{"action": "approve_refund"}, "action"},
		{map[string]any{"acting_for": nil}, "acting_for"},
		{map[string]any{"scope": "wide"}, "scope"},
		{map[string]any{"resource": map[string]any{"invoice": "INV-2"}}, "resource"},
		{map[string]any{"args": map[string]any{"amount_usd": 98765}}, "args"},
		{map[string]any{"args": nil, "actor": "other_bot"}, "actor, args"},
	} {
		resp := postJSON(t, srv, "/v1/queue/"+auth.ReviewID+"/redeem", request(c.change))
		assert.Equal(t, http.StatusForbidden, resp.StatusCode)
		var out struct {
			Allowed bool   `json:"allowed"`
			Reason  string `json:"reason"`
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
		assert.False(t, out.Allowed)
		assert.Equal(t, "payload does not match what was approved (different: "+c.want+")", out.Reason)
	}
	// None of the refusals spent the approval.
	assert.Equal(t, http.StatusOK, postJSON(t, srv, "/v1/queue/"+auth.ReviewID+"/redeem", request(nil)).StatusCode)
}

// A wait ends at its timeout, not at the next 500 ms check after it (#415).
func TestQueueWait_EndsAtTheTimeout(t *testing.T) {
	q := queue.NewInMemory()
	id, err := q.EnqueueRequest(t.Context(), queue.ReviewRequest{Actor: "bot", Action: "send"})
	require.NoError(t, err)
	srv := newTestHTTPServerWithConfig(t, samplePolicy, "", q)
	defer srv.Close()

	start := time.Now()
	resp, err := http.Get(srv.URL + "/v1/queue/" + id + "/wait?timeout_ms=50")
	require.NoError(t, err)
	defer resp.Body.Close()
	elapsed := time.Since(start)
	assert.Equal(t, http.StatusRequestTimeout, resp.StatusCode)
	assert.GreaterOrEqual(t, elapsed, 50*time.Millisecond)
	assert.Less(t, elapsed, 450*time.Millisecond)
}
