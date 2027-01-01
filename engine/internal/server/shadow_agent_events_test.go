package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/shadow"
)

// An unregistered agent is logged once, not beside each of its calls (#418).
// Every call keeps its own decision record, and shadow_agents counts them all.
func TestShadowAgent_LoggedOnceNotPerCall(t *testing.T) {
	db := openReputationDB(t)
	det, err := shadow.NewWithDB(db)
	require.NoError(t, err)
	h := newReputationHandler(t, nil)
	h.shadowDetector = det
	var sink bytes.Buffer
	aw := audit.New(audit.Config{Sink: &sink})
	h.audit = aw
	handler := NewHTTPServer(":0", h).Handler

	for _, actor := range []string{"bot", "bot", "bot", "other"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/agent/authorize",
			strings.NewReader(`{"actor":"`+actor+`","action":"purge_all","confidence":0.9}`)))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	aw.Close()

	found, decided := map[string]int{}, map[string]int{}
	for dec := json.NewDecoder(&sink); dec.More(); {
		var e audit.Event
		require.NoError(t, dec.Decode(&e))
		switch {
		case e.Decision == "shadow_detected":
			found[e.Actor]++
		case e.Action == "purge_all":
			decided[e.Actor]++
		}
	}
	assert.Equal(t, map[string]int{"bot": 1, "other": 1}, found)
	assert.Equal(t, map[string]int{"bot": 3, "other": 1}, decided)

	var calls int
	require.NoError(t, db.QueryRow(`SELECT SUM(request_count) FROM shadow_agents`).Scan(&calls))
	assert.Equal(t, 4, calls)
}
