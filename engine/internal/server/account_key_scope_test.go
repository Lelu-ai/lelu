package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/identity"
	"github.com/lelu-ai/lelu/engine/internal/nhi"
	"github.com/lelu-ai/lelu/engine/internal/shadow"
	"github.com/lelu-ai/lelu/engine/internal/vault"
)

// Account-bound lelu_sk_ keys belong to different customers of one engine.
// Outside strict mode they used to skip the route table, because they carry no
// explicit credential class: any customer's key reached the admin routes, and
// the vault and inventory handlers took the account from the request.

// accountKeyRoutes is every non-public route an account key may call outside
// strict mode. Before adding one, check that its handler confines the caller
// to Principal.UserID.
var accountKeyRoutes = []string{
	"DELETE /oauth/clients/{id}",
	"DELETE /v1/agents/{agentID}",
	"DELETE /v1/grants/{id}",
	"DELETE /v1/tokens/{tokenID}",
	"DELETE /v1/vault/credential",
	"GET /oauth/authorize",
	"GET /v1/agents",
	"GET /v1/agents/{agentID}",
	"GET /v1/grants",
	"GET /v1/mcp/servers",
	"GET /v1/mcp/tools",
	"GET /v1/queue/pending",
	"GET /v1/queue/{id}",
	"GET /v1/queue/{id}/wait",
	"GET /v1/vault/list",
	"GET /v1/vault/providers",
	"GET /v1/vault/token",
	"POST /oauth/clients",
	"POST /v1/agent/authorize",
	"POST /v1/agent/delegate",
	"POST /v1/agents",
	"POST /v1/agents/{agentID}/suspend",
	"POST /v1/agents/{agentID}/token",
	"POST /v1/authorize",
	"POST /v1/mcp/servers/trust",
	"POST /v1/mcp/tools/accept",
	"POST /v1/mcp/tools/check",
	"POST /v1/mcp/tools/visible",
	"POST /v1/queue/{id}/approve",
	"POST /v1/queue/{id}/deny",
	"POST /v1/queue/{id}/executed",
	"POST /v1/queue/{id}/redeem",
	"POST /v1/scan/output",
	"POST /v1/sessions/{session_id}/taint",
	"POST /v1/tokens/mint",
	"POST /v1/vault/inject",
	"POST /v1/vault/store",
}

func TestAccountKeys_RouteAccess(t *testing.T) {
	reached := func(h *Handler, pattern string, p Principal) bool {
		ok := false
		next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { ok = true })
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		h.requireRouteAccess(pattern, next).ServeHTTP(httptest.NewRecorder(), req.WithContext(withPrincipal(context.Background(), p)))
		return ok
	}
	account := Principal{UserID: "acct-b", CredentialID: "key:b"}
	lenient, strict := &Handler{}, &Handler{strictAuth: true}

	var got []string
	for pattern, policy := range routePolicies {
		if policy.Public {
			continue
		}
		if reached(lenient, pattern, account) {
			got = append(got, pattern)
		}
		agent := false
		for _, c := range policy.AllowedClasses {
			agent = agent || c == ClassAgent
		}
		assert.Equal(t, agent, reached(strict, pattern, account), "strict mode: %s", pattern)
		assert.True(t, reached(lenient, pattern, Principal{IsStaticAdminKey: true}), "operator key: %s", pattern)
		assert.False(t, reached(lenient, pattern, Principal{}), "principal with no identity: %s", pattern)
	}
	sort.Strings(got)
	assert.Equal(t, accountKeyRoutes, got)
}

func TestAccountKeys_CannotReachAnotherAccountsData(t *testing.T) {
	const keyA, keyB, staticKey = "lelu_sk_a_secret", "lelu_sk_b_secret", "static-admin-key"
	accounts := map[string]string{keyA: "acct-a", keyB: "acct-b", "lelu_sk_noowner": ""}
	platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Key string `json:"key"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		id, ok := accounts[body.Key]
		_ = json.NewEncoder(w).Encode(map[string]any{"valid": ok, "userId": id})
	}))
	t.Cleanup(platform.Close)
	t.Setenv("PLATFORM_URL", platform.URL)

	h := newReputationHandler(t, nil)
	h.apiKey = staticKey
	db := openReputationDB(t)
	reg, err := identity.New(identity.Config{DB: db})
	require.NoError(t, err)
	h.SetIdentityRegistry(reg)
	v, err := vault.New(vault.Config{DB: db, VaultKey: "test-vault-key"})
	require.NoError(t, err)
	h.SetVault(v)
	_, err = shadow.NewWithDB(db) // creates shadow_agents, as the engine does
	require.NoError(t, err)
	inv, err := nhi.New(db)
	require.NoError(t, err)
	h.SetNHIInventory(inv)
	srv := httptest.NewServer(NewHTTPServer(":0", h).Handler)
	t.Cleanup(srv.Close)

	do := func(key, method, path string, body any) (int, map[string]any) {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			require.NoError(t, json.NewEncoder(&buf).Encode(body))
		}
		req, err := http.NewRequest(method, srv.URL+path, &buf)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	store := func(user, token string) map[string]any {
		return map[string]any{"agent_id": "bot", "user_id": user, "provider": "github", "access_token": token}
	}
	const tokenOfA = "/v1/vault/token?agent_id=bot&user_id=acct-a&provider=github"

	status, out := do(keyA, http.MethodPost, "/v1/vault/store", store("acct-a", "token-a"))
	require.Equal(t, http.StatusCreated, status, out)
	status, out = do(keyB, http.MethodPost, "/v1/vault/store", store("acct-b", "token-b"))
	require.Equal(t, http.StatusCreated, status, out)

	// B can't replace A's token, and A still reads its own.
	status, _ = do(keyB, http.MethodPost, "/v1/vault/store", store("acct-a", "planted"))
	assert.Equal(t, http.StatusForbidden, status)
	status, out = do(keyA, http.MethodGet, tokenOfA, nil)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, "token-a", out["access_token"])

	// Both accounts use an agent called "bot"; each lists only its own.
	listed := func(key string) (users []string) {
		status, out := do(key, http.MethodGet, "/v1/vault/list?agent_id=bot", nil)
		require.Equal(t, http.StatusOK, status)
		for _, c := range out["credentials"].([]any) {
			users = append(users, c.(map[string]any)["user_id"].(string))
		}
		return users
	}
	assert.Equal(t, []string{"acct-a"}, listed(keyA))
	assert.Equal(t, []string{"acct-b"}, listed(keyB))
	assert.ElementsMatch(t, []string{"acct-a", "acct-b"}, listed(staticKey))

	// Engine-wide data is the operator's.
	for _, path := range []string{
		"/v1/nhi/inventory", "/v1/nhi/inventory?tenant_id=acct-a", "/v1/nhi/risks", "/v1/nhi/stats",
		"/v1/policy", "/metrics", "/v1/shadow/summary", "/v1/fallback/status", "/v1/analytics/alerts",
	} {
		status, _ := do(keyB, http.MethodGet, path, nil)
		assert.Equal(t, http.StatusForbidden, status, path)
	}
	status, _ = do(staticKey, http.MethodGet, "/v1/nhi/inventory", nil)
	assert.Equal(t, http.StatusOK, status)

	// Tokens: no admin scope, no long life, and only its own can be revoked.
	mint := func(key, scope string, ttl int) (int, map[string]any) {
		return do(key, http.MethodPost, "/v1/tokens/mint", map[string]any{"scope": scope, "acting_for": "acct-a", "ttl_seconds": ttl})
	}
	status, _ = mint(keyB, "admin:all *", 315360000)
	assert.Equal(t, http.StatusForbidden, status)
	status, _ = mint(keyB, "read_invoices", 315360000)
	assert.Equal(t, http.StatusForbidden, status)
	status, out = mint(keyA, "read_invoices", 60)
	require.Equal(t, http.StatusOK, status, out)
	tokenPath := "/v1/tokens/" + out["token_id"].(string)
	status, _ = do(keyB, http.MethodDelete, tokenPath, nil)
	assert.Equal(t, http.StatusForbidden, status)
	status, _ = do(keyA, http.MethodDelete, tokenPath, nil)
	assert.Equal(t, http.StatusOK, status)

	// A key the platform reports without an owner is refused.
	status, _ = do("lelu_sk_noowner", http.MethodGet, "/v1/agents", nil)
	assert.Equal(t, http.StatusUnauthorized, status)
}

// The inventory handlers hold on their own, without the route table.
func TestNHIHandlers_ScopeToAccount(t *testing.T) {
	db := openReputationDB(t)
	reg, err := identity.New(identity.Config{DB: db})
	require.NoError(t, err)
	_, err = shadow.NewWithDB(db) // creates shadow_agents, as the engine does
	require.NoError(t, err)
	inv, err := nhi.New(db)
	require.NoError(t, err)
	h := &Handler{nhiInventory: inv}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := reg.Register(ctx, identity.RegisterRequest{TenantID: "acct-a", Name: "a_bot"})
	require.NoError(t, err)
	_, err = reg.Register(ctx, identity.RegisterRequest{TenantID: "acct-b", Name: "b_bot"})
	require.NoError(t, err)

	call := func(fn http.HandlerFunc, query string, p *Principal) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/x"+query, nil)
		req.SetPathValue("id", a.ID)
		if p != nil {
			req = req.WithContext(withPrincipal(ctx, *p))
		}
		rec := httptest.NewRecorder()
		fn(rec, req)
		return rec
	}
	b, admin := &Principal{UserID: "acct-b"}, &Principal{IsStaticAdminKey: true}
	for name, fn := range map[string]http.HandlerFunc{
		"list": h.handleNHIList, "risks": h.handleNHITopRisks, "scan": h.handleNHIScan, "stats": h.handleNHIStats,
	} {
		for _, q := range []string{"", "?tenant_id=acct-a"} {
			rec := call(fn, q, b)
			assert.Equal(t, http.StatusOK, rec.Code, name)
			assert.NotContains(t, rec.Body.String(), "acct-a", "%s%s", name, q)
			assert.NotContains(t, rec.Body.String(), "a_bot", "%s%s", name, q)
		}
		assert.Equal(t, http.StatusForbidden, call(fn, "", nil).Code, name)
		assert.Equal(t, http.StatusForbidden, call(fn, "", &Principal{}).Code, name)
	}
	assert.Contains(t, call(h.handleNHIList, "", admin).Body.String(), "a_bot")
	assert.Equal(t, http.StatusNotFound, call(h.handleNHIGet, "", b).Code)
	assert.Equal(t, http.StatusForbidden, call(h.handleNHIGet, "", nil).Code)
	assert.Equal(t, http.StatusOK, call(h.handleNHIGet, "", admin).Code)
}
