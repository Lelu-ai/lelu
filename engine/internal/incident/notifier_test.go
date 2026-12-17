package incident_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/incident"
)

func TestNotifierEnabled(t *testing.T) {
	n := incident.New(incident.Config{})
	assert.False(t, n.Enabled())
}

func TestNotifierNotify(t *testing.T) {
	received := make(chan incident.Event, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		var event incident.Event
		require.NoError(t, json.NewDecoder(r.Body).Decode(&event))
		received <- event
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()

	n := incident.New(incident.Config{
		WebhookURL: ts.URL,
		Timeout:    time.Second,
	})
	require.True(t, n.Enabled())

	err := n.Notify(context.Background(), incident.Event{
		Type:     "authorization.denied",
		Severity: "high",
		Action:   "approve_refunds",
		TraceID:  "trace-1",
		Decision: "denied",
	})
	require.NoError(t, err)

	select {
	case evt := <-received:
		assert.Equal(t, "authorization.denied", evt.Type)
		assert.Equal(t, "high", evt.Severity)
		assert.Equal(t, "approve_refunds", evt.Action)
		assert.Equal(t, "trace-1", evt.TraceID)
		assert.Equal(t, "denied", evt.Decision)
		assert.NotEmpty(t, evt.Timestamp)
	case <-time.After(2 * time.Second):
		t.Fatal("expected webhook event")
	}
}

// hookServer answers with statuses in turn (the last one repeats) and counts
// the requests.
func hookServer(t *testing.T, statuses ...int) (string, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := int(calls.Add(1))
		w.WriteHeader(statuses[min(n, len(statuses))-1])
	}))
	t.Cleanup(ts.Close)
	return ts.URL, &calls
}

func TestNotifier_RetriesFailuresThatMayPass(t *testing.T) {
	cases := []struct {
		name     string
		statuses []int
		calls    int32
		ok       bool
	}{
		{"500 then ok", []int{500, 204}, 2, true},
		{"429 then ok", []int{429, 200}, 2, true},
		{"gives up", []int{503}, 3, false},
		{"a rejected payload is not retried", []int{400}, 1, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			url, calls := hookServer(t, tc.statuses...)
			err := incident.New(incident.Config{WebhookURL: url}).Notify(context.Background(), incident.Event{Type: "authorization.denied"})
			assert.Equal(t, tc.ok, err == nil, "%v", err)
			assert.Equal(t, tc.calls, calls.Load())
		})
	}
}

func TestNotifier_RetryStopsWithTheContext(t *testing.T) {
	url, calls := hookServer(t, 500)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := incident.New(incident.Config{WebhookURL: url}).Notify(ctx, incident.Event{Type: "authorization.denied"})
	require.ErrorContains(t, err, "status 500")
	assert.Equal(t, int32(1), calls.Load())
}

func TestNotifier_EventFilter(t *testing.T) {
	cases := []struct {
		name   string
		cfg    incident.Config
		event  string
		posted bool
	}{
		{"no filter sends all", incident.Config{}, "authorization.denied", true},
		{"listed", incident.Config{Events: []string{"review.escalated"}}, "review.escalated", true},
		{"not listed", incident.Config{Events: []string{"review.escalated"}}, "authorization.denied", false},
		{"resolve in pagerduty", incident.Config{PagerDutyMode: true}, incident.EventReviewResolved, true},
		{"resolve ignores the filter", incident.Config{PagerDutyMode: true, Events: []string{"mcp.tool.drift_detected"}}, incident.EventReviewResolved, true},
		{"resolve is pagerduty only", incident.Config{}, incident.EventReviewResolved, false},
		{"resolve when slack wins", incident.Config{SlackMode: true, PagerDutyMode: true}, incident.EventReviewResolved, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			url, calls := hookServer(t, 200)
			tc.cfg.WebhookURL = url
			require.NoError(t, incident.New(tc.cfg).Notify(context.Background(), incident.Event{Type: tc.event, ReviewID: "rev-1"}))
			assert.Equal(t, tc.posted, calls.Load() == 1)
		})
	}
}
