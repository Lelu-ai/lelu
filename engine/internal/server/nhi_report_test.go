package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/identity"
	"github.com/lelu-ai/lelu/engine/internal/nhi"
	"github.com/lelu-ai/lelu/engine/internal/shadow"
)

func TestNHIReport_HTTP(t *testing.T) {
	const adminKey, agentKey = "static-admin-key", "lelu_sk_agent"
	platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"valid": true, "userId": "acct"})
	}))
	t.Cleanup(platform.Close)
	t.Setenv("PLATFORM_URL", platform.URL)

	db := openReputationDB(t)
	_, err := identity.New(identity.Config{DB: db})
	require.NoError(t, err)
	_, err = shadow.NewWithDB(db)
	require.NoError(t, err)
	inv, err := nhi.New(db)
	require.NoError(t, err)
	h := newReputationHandler(t, nil)
	h.apiKey = adminKey
	h.SetNHIInventory(inv)
	handler := NewHTTPServer(":0", h).Handler

	do := func(key, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(context.Background(), method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+key)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	const server = `{"agent":"cursor","kind":"mcp_server","name":"gh","source":"~/.cursor/mcp.json","in_project":false,"launch":"npx srv","coverage":"none"`
	report := func(tools string) string {
		return `{"host":"laptop","project":"~/p","complete":true,"tools":[` + tools + `]}`
	}

	assert.Equal(t, http.StatusForbidden, do(agentKey, http.MethodPost, "/v1/nhi/inventory", report(server+`}`)).Code)

	// Anything the report has no place for is refused, and not quoted back.
	for name, body := range map[string]string{
		"env":         report(server + `,"env":{"TOKEN":"SECRET"}}`),
		"headers":     report(server + `,"headers":{"Authorization":"SECRET"}}`),
		"args":        report(server + `,"args":["SECRET"]}`),
		"client time": strings.Replace(report(server+`}`), `"host"`, `"reported_at":"2099-01-01T00:00:00Z","host"`, 1),
		"trailing":    report(server+`}`) + `{"SECRET":1}`,
		"not json":    `SECRET`,
	} {
		rec := do(adminKey, http.MethodPost, "/v1/nhi/inventory", body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, name)
		assert.NotContains(t, rec.Body.String(), "SECRET", name)
	}

	for range 2 {
		rec := do(adminKey, http.MethodPost, "/v1/nhi/inventory", report(server+`}`))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	rec := do(adminKey, http.MethodGet, "/v1/nhi", "")
	require.Equal(t, http.StatusOK, rec.Code)
	var got struct {
		NHIs   []nhi.NHIEntry            `json:"nhis"`
		ByHost map[string]nhi.HostCounts `json:"by_host"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Len(t, got.NHIs, 1)
	assert.Equal(t, nhi.NHITypeLocalTool, got.NHIs[0].Type)
	assert.Equal(t, nhi.NHIStatusUnenforced, got.NHIs[0].Status)
	assert.NotContains(t, rec.Body.String(), "null")
	assert.Equal(t, map[string]nhi.HostCounts{"laptop": {Unenforced: 1}}, got.ByHost)
}
