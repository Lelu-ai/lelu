package server_test

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/queue"
)

// #237: reviewer workload metrics — queue depth, time to decision, and
// decisions per reviewer.

// scrapeMetric returns the value of the sample whose name and labels start
// with prefix (e.g. `lelu_review_decisions_total{decision="approved"`), or 0.
// The registry is process-wide, so tests compare before and after.
func scrapeMetric(t *testing.T, prefix string) float64 {
	t.Helper()
	rec := httptest.NewRecorder()
	promhttp.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	sc := bufio.NewScanner(rec.Body)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, prefix) {
			fields := strings.Fields(line)
			v, err := strconv.ParseFloat(fields[len(fields)-1], 64)
			require.NoError(t, err, line)
			return v
		}
	}
	return 0
}

func TestReviewMetrics_AuthenticatedReviewer(t *testing.T) {
	t.Setenv("LELU_REVIEWER_KEYS", "reviewer_1:test-reviewer-secret-12345")
	q := queue.NewInMemory()
	srv := newTestHTTPServerWithConfig(t, samplePolicy, "", q)
	defer srv.Close()

	approvedBefore := scrapeMetric(t, `lelu_review_decisions_total{decision="approved",reviewer="reviewer_1"}`)
	deniedBefore := scrapeMetric(t, `lelu_review_decisions_total{decision="denied",reviewer="reviewer_1"}`)
	timedBefore := scrapeMetric(t, `lelu_review_time_to_decision_seconds_count{decision="approved"}`)

	approveID, err := q.Enqueue(context.Background(), "t1", "bot", "act", nil, 0.5, "r", "u", "")
	require.NoError(t, err)
	denyID, err := q.Enqueue(context.Background(), "t1", "bot", "act2", nil, 0.5, "r", "u", "")
	require.NoError(t, err)
	assert.Equal(t, 2.0, scrapeMetric(t, "lelu_review_queue_pending "), "two items waiting")

	resp := postApproveWithReviewer(t, srv, approveID, "ok")
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	// resolved_by in the body is ignored: the credential names the reviewer.
	resp = postJSONWithReviewer(t, srv, "/v1/queue/"+denyID+"/deny", map[string]any{
		"resolved_by": "someone-else", "note": "no",
	}, "test-reviewer-secret-12345")
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	assert.Equal(t, approvedBefore+1, scrapeMetric(t, `lelu_review_decisions_total{decision="approved",reviewer="reviewer_1"}`))
	assert.Equal(t, deniedBefore+1, scrapeMetric(t, `lelu_review_decisions_total{decision="denied",reviewer="reviewer_1"}`))
	assert.Equal(t, timedBefore+1, scrapeMetric(t, `lelu_review_time_to_decision_seconds_count{decision="approved"}`))
	assert.Equal(t, 0.0, scrapeMetric(t, "lelu_review_queue_pending "), "nothing left waiting")
	assert.Equal(t, 0.0, scrapeMetric(t, `lelu_review_decisions_total{decision="denied",reviewer="someone-else"}`))
}

func TestReviewMetrics_SelfAssertedResolverIsNotALabel(t *testing.T) {
	// No reviewer credentials: approvals are refused, but a denial with a
	// self-asserted resolved_by still goes through. That name must not
	// become a label, or request bodies could create unbounded series.
	q := queue.NewInMemory()
	srv := newTestHTTPServerWithConfig(t, samplePolicy, "", q)
	defer srv.Close()

	before := scrapeMetric(t, `lelu_review_decisions_total{decision="denied",reviewer="unauthenticated"}`)
	id, err := q.Enqueue(context.Background(), "t1", "bot", "act", nil, 0.5, "r", "u", "")
	require.NoError(t, err)
	resp := postJSON(t, srv, "/v1/queue/"+id+"/deny", map[string]any{
		"resolved_by": "made-up-name-12345", "note": "no",
	})
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	assert.Equal(t, before+1, scrapeMetric(t, `lelu_review_decisions_total{decision="denied",reviewer="unauthenticated"}`))
	assert.Equal(t, 0.0, scrapeMetric(t, `lelu_review_decisions_total{decision="denied",reviewer="made-up-name-12345"}`))
}
