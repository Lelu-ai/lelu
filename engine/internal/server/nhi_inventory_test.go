package server

import (
	"bytes"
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

func setupNHITestServer(t *testing.T, strict bool) (*httptest.Server, *Handler, *identity.Registry) {
	t.Helper()
	db := openReputationDB(t)
	reg, err := identity.New(identity.Config{DB: db})
	require.NoError(t, err)
	_, err = shadow.NewWithDB(db)
	require.NoError(t, err)
	inv, err := nhi.New(db)
	require.NoError(t, err)

	h := newReputationHandler(t, nil)
	h.apiKey = "admin-static-key"
	h.SetIdentityRegistry(reg)
	h.SetNHIInventory(inv)
	if strict {
		store := NewCredentialStore(&CredentialConfig{
			Agents:    []CredentialEntry{{Name: "agent", Secret: "agent-secret-123456"}},
			Reviewers: []CredentialEntry{{Name: "reviewer", Secret: "reviewer-secret-1234"}},
			AdminKey:  "admin-secret-123456",
		})
		h.SetCredentialStore(store, true)
	}
	srv := httptest.NewServer(NewHTTPServer(":0", h).Handler)
	t.Cleanup(srv.Close)
	return srv, h, reg
}

func TestNHIInventoryReport_UpsertAndList(t *testing.T) {
	srv, _, reg := setupNHITestServer(t, false)

	_, err := reg.Register(context.Background(), identity.RegisterRequest{
		TenantID: "default",
		Name:     "billing-agent",
	})
	require.NoError(t, err)

	doReq := func(method, path, key, body string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		require.NoError(t, err)
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		return resp
	}

	payload1 := `{
		"host": "workstation-1",
		"tools": [
			{"agent": "claude-code", "kind": "mcp_server", "name": "github", "target": "npx -y @modelcontextprotocol/server-github", "status": "unenforced"},
			{"agent": "cursor", "kind": "mcp_server", "name": "stripe", "target": "npx lelu-mcp proxy -- npx @stripe/mcp", "status": "enforced"},
			{"agent": "claude-code", "kind": "skill", "name": "release", "target": "~/.claude/skills/release/SKILL.md", "status": "unenforced"}
		]
	}`

	resp := doReq(http.MethodPost, "/v1/nhi/inventory", "admin-static-key", payload1)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var sum1 nhi.ReportSummary
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&sum1))
	assert.Equal(t, "workstation-1", sum1.Host)
	assert.Equal(t, 3, sum1.Upserted)
	assert.Equal(t, 1, sum1.Enforced)
	assert.Equal(t, 2, sum1.Unenforced)

	// Re-report same host with github now enforced — must update in place, not duplicate.
	payload2 := `{
		"host": "workstation-1",
		"tools": [
			{"agent": "claude-code", "kind": "mcp_server", "name": "github", "target": "npx lelu-mcp proxy -- npx -y @modelcontextprotocol/server-github", "status": "enforced"}
		]
	}`
	resp2 := doReq(http.MethodPost, "/v1/nhi/inventory", "admin-static-key", payload2)
	defer resp2.Body.Close()
	require.Equal(t, http.StatusOK, resp2.StatusCode)

	// GET /v1/nhi/inventory returns registered agent + 3 local_tool entries + per-host counts.
	listResp := doReq(http.MethodGet, "/v1/nhi/inventory", "admin-static-key", "")
	defer listResp.Body.Close()
	require.Equal(t, http.StatusOK, listResp.StatusCode)
	var listOut struct {
		NHIs   []*nhi.NHIEntry               `json:"nhis"`
		Count  int                           `json:"count"`
		ByHost map[string]nhi.HostToolCounts `json:"by_host"`
	}
	require.NoError(t, json.NewDecoder(listResp.Body).Decode(&listOut))
	assert.Equal(t, 4, listOut.Count)
	assert.Equal(t, nhi.HostToolCounts{Enforced: 2, Unenforced: 1, Total: 3}, listOut.ByHost["workstation-1"])

	var localCount, regCount int
	for _, e := range listOut.NHIs {
		if e.Type == nhi.NHITypeLocalTool {
			localCount++
		}
		if e.Type == nhi.NHITypeRegisteredAgent {
			regCount++
		}
	}
	assert.Equal(t, 3, localCount)
	assert.Equal(t, 1, regCount)

	// GET /v1/nhi/stats includes local_tool counts and by_host.
	statsResp := doReq(http.MethodGet, "/v1/nhi/stats", "admin-static-key", "")
	defer statsResp.Body.Close()
	require.Equal(t, http.StatusOK, statsResp.StatusCode)
	var stats nhi.Stats
	require.NoError(t, json.NewDecoder(statsResp.Body).Decode(&stats))
	assert.Equal(t, 4, stats.TotalNHIs)
	assert.Equal(t, 3, stats.ByType["local_tool"])
	assert.Equal(t, nhi.HostToolCounts{Enforced: 2, Unenforced: 1, Total: 3}, stats.ByHost["workstation-1"])
}

func TestNHIInventoryReport_ValidationAndSecretRejection(t *testing.T) {
	srv, _, _ := setupNHITestServer(t, false)

	post := func(body string) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/nhi/inventory", bytes.NewBufferString(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer admin-static-key")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		return resp.StatusCode
	}

	// Rejects secret/env/header fields via DisallowUnknownFields.
	assert.Equal(t, http.StatusBadRequest, post(`{
		"host": "laptop",
		"tools": [{"agent": "cursor", "kind": "mcp_server", "name": "gh", "status": "unenforced", "env": {"TOKEN": "secret"}}]
	}`))
	assert.Equal(t, http.StatusBadRequest, post(`{
		"host": "laptop",
		"tools": [{"agent": "cursor", "kind": "mcp_server", "name": "gh", "status": "unenforced", "headers": {"Authorization": "Bearer secret"}}]
	}`))

	// Rejects malformed JSON, missing host, invalid kind/status.
	assert.Equal(t, http.StatusBadRequest, post(`{not-json`))
	assert.Equal(t, http.StatusBadRequest, post(`{"host": "", "tools": []}`))
	assert.Equal(t, http.StatusBadRequest, post(`{"host": "laptop", "tools": [{"agent": "cursor", "kind": "bogus", "name": "x", "status": "enforced"}]}`))
	assert.Equal(t, http.StatusBadRequest, post(`{"host": "laptop", "tools": [{"agent": "cursor", "kind": "mcp_server", "name": "x", "status": "maybe"}]}`))

	// Rejects oversized body (> 512 KiB).
	oversized := `{"host":"laptop","tools":[{"agent":"cursor","kind":"mcp_server","name":"` + strings.Repeat("a", maxInventoryReportBytes+1024) + `","status":"enforced"}]}`
	assert.Equal(t, http.StatusRequestEntityTooLarge, post(oversized))
}

func TestNHIInventoryReport_AuthEnforcement(t *testing.T) {
	srv, _, _ := setupNHITestServer(t, true)
	validBody := `{"host":"host-1","tools":[{"agent":"cursor","kind":"mcp_server","name":"fs","target":"npx fs","status":"unenforced"}]}`

	call := func(key string) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/nhi/inventory", strings.NewReader(validBody))
		require.NoError(t, err)
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		return resp.StatusCode
	}

	assert.Equal(t, http.StatusUnauthorized, call(""))
	assert.Equal(t, http.StatusForbidden, call("agent-secret-123456"))
	assert.Equal(t, http.StatusForbidden, call("reviewer-secret-1234"))
	assert.Equal(t, http.StatusOK, call("admin-secret-123456"))
}
