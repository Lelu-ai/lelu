package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/incident"
)

// Deciding a review closes the PagerDuty incident it opened (#416).
func TestReviewDecisionResolvesItsPagerDutyIncident(t *testing.T) {
	for _, verb := range []string{"approve", "deny"} {
		t.Run(verb, func(t *testing.T) {
			e := newReviewArgsEnv(t, string(audit.PayloadModeFull))
			events := make(chan map[string]any, 4)
			pd := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				var ev map[string]any
				_ = json.NewDecoder(r.Body).Decode(&ev)
				events <- ev
			}))
			t.Cleanup(pd.Close)
			e.h.incident = incident.New(incident.Config{WebhookURL: pd.URL, PagerDutyMode: true, PagerDutyRoutingKey: "rk"})
			next := func() map[string]any {
				select {
				case ev := <-events:
					return ev
				case <-time.After(5 * time.Second):
					t.Fatal("no PagerDuty event")
					return nil
				}
			}

			id := e.authorizeForReview(emailCall("a@example.com"))
			opened := next()
			require.Equal(t, "trigger", opened["event_action"])

			status, out := e.call(http.MethodPost, "/v1/queue/"+id+"/"+verb, map[string]any{})
			require.Equal(t, http.StatusOK, status, out)
			closed := next()
			require.Equal(t, "resolve", closed["event_action"])
			require.Equal(t, opened["dedup_key"], closed["dedup_key"])
		})
	}
}
