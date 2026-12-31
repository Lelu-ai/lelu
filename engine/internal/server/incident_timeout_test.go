package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/incident"
)

// #411: a timeout above the old fixed 3 s limit was cut short, so a slow sink
// never got to answer.
func TestNotifyIncident_WaitsForASinkSlowerThanThreeSeconds(t *testing.T) {
	t.Parallel()
	answered := make(chan error, 3)
	sink := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		// The server notices a client that hangs up only once the body is read.
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-time.After(3500 * time.Millisecond):
			answered <- nil
		case <-r.Context().Done():
			answered <- r.Context().Err()
		}
	}))
	defer sink.Close()

	h := &Handler{incident: incident.New(incident.Config{WebhookURL: sink.URL, Timeout: 10 * time.Second})}
	h.notifyIncident(context.Background(), incident.Event{Type: "authorization.denied"}, false, false)
	select {
	case err := <-answered:
		if err != nil {
			t.Fatalf("the engine hung up before the sink answered: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the sink was never called")
	}
}
