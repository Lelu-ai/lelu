package server

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/identity"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/ratelimit"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
	"github.com/lelu-ai/lelu/engine/internal/vault"
)

const (
	secAdminKey   = "admin-secret-1234567890"
	secAgentKey   = "agent-a-secret-123456"
	secBadKey     = "lelu_sk_wrong-guess-0123456789abcdef"
	secVaultToken = "ya29.vault-access-token-must-not-be-logged"
)

type securityAuditEnv struct {
	h       *Handler
	writer  *audit.Writer
	sink    *lockedBuffer
	handler http.Handler
}

func newSecurityAuditEnv(t *testing.T) *securityAuditEnv {
	t.Helper()
	eval := evaluator.New()
	require.NoError(t, eval.LoadPolicyBytes([]byte(testAuthPolicy)))
	sink := &lockedBuffer{}
	w := audit.New(audit.Config{BatchSize: 1, FlushEvery: 5 * time.Millisecond, Sink: sink, BlockOnFull: true})
	rl := ratelimit.New(ratelimit.Config{Defaults: ratelimit.TenantLimits{
		AuthChecksPerMinute: 1000,
		TokenMintsPerMinute: 1,
	}})
	h, err := New(eval, tokens.New(tokens.Config{SigningKey: "test-signing-key-at-least-32-chars!!"}),
		confidence.New(), w, queue.NewInMemory(), "", ConfidenceConfig{}, EnforcementModeEnforce,
		nil, rl, nil, nil, nil)
	require.NoError(t, err)
	h.SetCredentialStore(NewCredentialStore(&CredentialConfig{
		Agents:   []CredentialEntry{{Name: "agent-a", Secret: secAgentKey}},
		AdminKey: secAdminKey,
	}), true)

	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "lelu.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	reg, err := identity.New(identity.Config{DB: db})
	require.NoError(t, err)
	h.SetIdentityRegistry(reg)
	v, err := vault.New(vault.Config{DB: db, VaultKey: "test-vault-key"})
	require.NoError(t, err)
	h.SetVault(v)

	return &securityAuditEnv{h: h, writer: w, sink: sink, handler: NewHTTPServer(":0", h).Handler}
}

func (e *securityAuditEnv) do(t *testing.T, method, path, key, body string) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, r)
	return rec
}

// events shuts the handler down (flushing coalesced counts), closes the
// writer and returns every event it wrote, plus the raw log.
func (e *securityAuditEnv) events(t *testing.T) ([]audit.Event, []byte) {
	t.Helper()
	e.h.Shutdown()
	e.writer.Close()
	raw := []byte(e.sink.String())
	var out []audit.Event
	dec := json.NewDecoder(bytes.NewReader(raw))
	for dec.More() {
		var ev audit.Event
		require.NoError(t, dec.Decode(&ev))
		if ev.Action != "" {
			out = append(out, ev)
		}
	}
	return out, raw
}

// TestSecurityEventsAreAudited is the completeness check for issue #117: it
// drives every handler that must emit a security audit event and fails if
// any action in audit.SecurityActions is missing from the log, or if any
// secret the requests carried appears in it.
func TestSecurityEventsAreAudited(t *testing.T) {
	env := newSecurityAuditEnv(t)

	// 401
	require.Equal(t, http.StatusUnauthorized, env.do(t, http.MethodGet, "/v1/agents", secBadKey, "").Code)

	// Token mint and revoke, then a 429 on the second mint (limit 1/min).
	rec := env.do(t, http.MethodPost, "/v1/tokens/mint", secAdminKey, `{"scope":"read:invoices","ttl_seconds":60}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var minted mintTokenResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &minted))
	require.Equal(t, http.StatusTooManyRequests,
		env.do(t, http.MethodPost, "/v1/tokens/mint", secAdminKey, `{"scope":"read:invoices"}`).Code)
	require.Equal(t, http.StatusOK, env.do(t, http.MethodDelete, "/v1/tokens/"+minted.TokenID, secAdminKey, "").Code)

	// Agent registry.
	rec = env.do(t, http.MethodPost, "/v1/agents", secAdminKey, `{"name":"invoice_bot","agent_type":"autonomous","scopes":["read:invoices"]}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var agent struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &agent))
	rec = env.do(t, http.MethodPost, "/v1/agents/"+agent.ID+"/token", secAdminKey, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var workload identity.WorkloadToken
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &workload))
	require.Equal(t, http.StatusOK, env.do(t, http.MethodPost, "/v1/agents/"+agent.ID+"/suspend", secAdminKey, "").Code)
	require.Equal(t, http.StatusOK, env.do(t, http.MethodDelete, "/v1/agents/"+agent.ID, secAdminKey, "").Code)

	// Vault.
	rec = env.do(t, http.MethodPost, "/v1/vault/store", secAdminKey,
		`{"agent_id":"invoice_bot","user_id":"u1","provider":"google","access_token":"`+secVaultToken+`","refresh_token":"`+secVaultToken+`-refresh"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	q := "?agent_id=invoice_bot&user_id=u1&provider=google"
	rec = env.do(t, http.MethodGet, "/v1/vault/token"+q, secAdminKey, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), secVaultToken)
	require.Equal(t, http.StatusOK, env.do(t, http.MethodGet, "/v1/vault/list?agent_id=invoice_bot", secAdminKey, "").Code)
	require.Equal(t, http.StatusOK, env.do(t, http.MethodDelete, "/v1/vault/credential"+q, secAdminKey, "").Code)

	events, raw := env.events(t)
	seen := map[string]audit.Event{}
	for _, ev := range events {
		seen[ev.Action] = ev
	}
	for _, action := range audit.SecurityActions {
		assert.Contains(t, seen, action, "no %q audit event was written", action)
	}

	// The failed login is attributed to a fingerprint, never the key.
	failed := seen[audit.ActionAuthFailed]
	assert.Equal(t, "credential:"+credentialID("key", secBadKey), failed.Actor)
	assert.Equal(t, "denied", failed.Decision)
	assert.Equal(t, "admin:admin", seen[audit.ActionTokenMint].Actor)
	assert.Equal(t, minted.TokenID, seen[audit.ActionTokenMint].Resource["token_id"])
	assert.Equal(t, "token_mint", seen[audit.ActionRateLimited].Resource["limit"])

	for name, secret := range map[string]string{
		"rejected key":   secBadKey,
		"admin key":      secAdminKey,
		"minted token":   minted.Token,
		"workload token": workload.Token,
		"vault token":    secVaultToken,
	} {
		assert.NotContains(t, string(raw), secret, "the %s reached the audit log", name)
	}
}

// TestAuthFailedFloodIsCoalesced: a flood of bad logins from one source costs
// one audit event plus one summary, not one event per request, and the
// summary still accounts for every rejection.
func TestAuthFailedFloodIsCoalesced(t *testing.T) {
	env := newSecurityAuditEnv(t)
	const n = 500
	for i := 0; i < n; i++ {
		require.Equal(t, http.StatusUnauthorized,
			env.do(t, http.MethodGet, "/v1/agents", secBadKey+string(rune('a'+i%26)), "").Code)
	}
	events, _ := env.events(t)
	var failed []audit.Event
	for _, ev := range events {
		if ev.Action == audit.ActionAuthFailed {
			failed = append(failed, ev)
		}
	}
	require.Len(t, failed, 2, "expected the first event and one shutdown summary")
	assert.Empty(t, failed[0].Resource["suppressed_count"])
	assert.Equal(t, "499", failed[1].Resource["suppressed_count"])
}

func TestSecurityAuditCoalescer(t *testing.T) {
	var mu sync.Mutex
	var got []audit.Event
	c := newSecurityAuditCoalescer(func(e audit.Event) {
		mu.Lock()
		got = append(got, e)
		mu.Unlock()
	})
	now := time.Unix(1_700_000_000, 0)
	c.now = func() time.Time { return now }
	c.maxKeys = 2
	c.startOnce.Do(func() {}) // drive sweeps by hand
	ev := coalescedEvent{actor: "anonymous", action: audit.ActionAuthFailed, resource: map[string]string{"source": "x"}}

	for i := 0; i < 10; i++ {
		c.record("a", ev, "r")
	}
	require.Len(t, got, 1)

	// Past the cap, new sources share one overflow bucket.
	for _, k := range []string{"b", "c", "d", "e"} {
		c.record(k, ev, "r")
	}
	require.Len(t, got, 3, "a, b, then one overflow event")
	assert.Equal(t, "overflow", got[2].Resource["source"])

	// Nothing is summarised before the window ends.
	c.sweep(false)
	require.Len(t, got, 3)

	// After the window, a's 9 and the overflow bucket's 2 are written.
	now = now.Add(securityAuditWindow)
	c.sweep(false)
	require.Len(t, got, 5)
	counts := map[string]string{}
	for _, e := range got[3:] {
		counts[e.Resource["source"]] = e.Resource["suppressed_count"]
	}
	assert.Equal(t, map[string]string{"x": "9", "overflow": "2"}, counts)

	// A source seen again after its window carries the count it suppressed.
	c.record("a", ev, "r")
	for i := 0; i < 3; i++ {
		c.record("a", ev, "r")
	}
	now = now.Add(securityAuditWindow)
	c.record("a", ev, "r")
	last := got[len(got)-1]
	assert.Equal(t, "3", last.Resource["suppressed_count"])
	c.close()
}
