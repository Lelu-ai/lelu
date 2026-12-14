package nhi

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// registeredAgentsDDL and credentialVaultDDL are the SQLite schemas that
// internal/identity and internal/vault create.
const registeredAgentsDDL = `
CREATE TABLE IF NOT EXISTS registered_agents (
	id          TEXT PRIMARY KEY,
	tenant_id   TEXT NOT NULL DEFAULT 'default',
	name        TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	agent_type  TEXT NOT NULL DEFAULT 'autonomous',
	owner_email TEXT NOT NULL DEFAULT '',
	status      TEXT NOT NULL DEFAULT 'active',
	scopes      TEXT NOT NULL DEFAULT '[]',
	metadata    TEXT NOT NULL DEFAULT '{}',
	created_at  INTEGER NOT NULL,
	updated_at  INTEGER NOT NULL
);`

const credentialVaultDDL = `
CREATE TABLE IF NOT EXISTS credential_vault (
	id          TEXT PRIMARY KEY,
	agent_id    TEXT NOT NULL,
	user_id     TEXT NOT NULL,
	provider    TEXT NOT NULL,
	access_enc  TEXT NOT NULL,
	refresh_enc TEXT,
	scopes      TEXT NOT NULL DEFAULT '',
	expires_at  INTEGER,
	created_at  INTEGER NOT NULL,
	updated_at  INTEGER NOT NULL,
	UNIQUE(agent_id, user_id, provider)
);`

type fixture struct {
	t   *testing.T
	db  *sql.DB
	inv *Inventory
}

func newFixture(t *testing.T, withVault bool) *fixture {
	t.Helper()
	db := openShadowDB(t)
	_, err := db.Exec(registeredAgentsDDL)
	require.NoError(t, err)
	if withVault {
		_, err = db.Exec(credentialVaultDDL)
		require.NoError(t, err)
	}
	inv, err := New(db)
	require.NoError(t, err)
	return &fixture{t: t, db: db, inv: inv}
}

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	_, err := f.db.Exec(q, args...)
	require.NoError(f.t, err)
}

func (f *fixture) agent(id, tenant, owner, status, scopesJSON string, updated time.Time) {
	f.exec(`INSERT INTO registered_agents (id, tenant_id, name, owner_email, status, scopes, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, tenant, "agent-"+id, owner, status, scopesJSON, updated.Unix(), updated.Unix())
}

func (f *fixture) shadow(id, tenant, fp string, requests int) {
	f.exec(`INSERT INTO shadow_agents (id, tenant_id, fingerprint_hash, request_count) VALUES (?, ?, ?, ?)`, id, tenant, fp, requests)
}

func (f *fixture) credential(id, agentID, provider, scopes string, expires *time.Time) {
	var exp any
	if expires != nil {
		exp = expires.Unix()
	}
	now := time.Now().Unix()
	f.exec(`INSERT INTO credential_vault (id, agent_id, user_id, provider, access_enc, scopes, expires_at, created_at, updated_at)
		VALUES (?, ?, 'u1', ?, 'enc', ?, ?, ?, ?)`, id, agentID, provider, scopes, exp, now, now)
}

func byID(entries []*NHIEntry) map[string]*NHIEntry {
	m := map[string]*NHIEntry{}
	for _, e := range entries {
		m[e.ID] = e
	}
	return m
}

func TestNewRequiresDB(t *testing.T) {
	_, err := New(nil)
	require.Error(t, err)
}

func TestListMergesAllSources(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, true)
	now := time.Now()
	f.agent("a1", "acme", "owner@acme.test", "active", `["read:x"]`, now)
	f.shadow("s1", "acme", "0123456789abcdef", 3)
	f.credential("c1", "a1", "github", "repo read:org", timePtr(now.Add(24*time.Hour)))

	all, err := f.inv.List(ctx, "")
	require.NoError(t, err)
	require.Len(t, all, 3)
	m := byID(all)

	a := m["a1"]
	require.NotNil(t, a)
	assert.Equal(t, NHITypeRegisteredAgent, a.Type)
	assert.Equal(t, NHIStatusActive, a.Status)
	assert.Equal(t, "agent-a1", a.Name)
	assert.Equal(t, "acme", a.TenantID)
	assert.Equal(t, "owner@acme.test", a.OwnerEmail)
	assert.Equal(t, "autonomous", a.AgentType)
	assert.Equal(t, []string{"read:x"}, a.Scopes)
	assert.Equal(t, now.Unix(), a.LastSeen.Unix())

	s := m["s1"]
	require.NotNil(t, s)
	assert.Equal(t, NHITypeShadowAgent, s.Type)
	assert.Equal(t, NHIStatusShadow, s.Status)
	assert.Equal(t, "shadow:01234567", s.Name)
	assert.Equal(t, 3, s.RequestCount)
	assert.Equal(t, []string{}, s.Scopes)

	c := m["c1"]
	require.NotNil(t, c)
	assert.Equal(t, NHITypeCredential, c.Type)
	assert.Equal(t, NHIStatusActive, c.Status)
	assert.Equal(t, "github credential for a1", c.Name)
	assert.Equal(t, "github", c.Provider)
	assert.Equal(t, "acme", c.TenantID, "tenant comes from the owning agent")
	assert.Equal(t, []string{"repo", "read:org"}, c.Scopes)
	require.NotNil(t, c.ExpiresAt)

	// Every entry is scored, and the list is sorted riskiest first.
	for _, e := range all {
		assert.Equal(t, riskLevel(e.RiskScore), e.RiskLevel, e.ID)
	}
	for i := 1; i < len(all); i++ {
		assert.GreaterOrEqual(t, all[i-1].RiskScore, all[i].RiskScore)
	}
	// The shadow agent in a named tenant carries the base shadow risk plus NHI-08.
	assert.Equal(t, "s1", all[0].ID)
}

func TestListFiltersByTenant(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, true)
	now := time.Now()
	f.agent("a1", "acme", "o@x", "active", `[]`, now)
	f.agent("b1", "globex", "o@x", "active", `[]`, now)
	f.shadow("s1", "acme", "fp-acme", 1)
	f.shadow("s2", "globex", "fp-globex", 1)
	f.credential("c1", "a1", "github", "", nil)
	f.credential("c2", "b1", "github", "", nil)
	// A credential whose agent is not registered falls into "default".
	f.credential("c3", "ghost", "slack", "", nil)

	ids := func(tenant string) []string {
		es, err := f.inv.List(ctx, tenant)
		require.NoError(t, err)
		out := []string{}
		for _, e := range es {
			out = append(out, e.ID)
		}
		return out
	}
	assert.ElementsMatch(t, []string{"a1", "s1", "c1"}, ids("acme"))
	assert.ElementsMatch(t, []string{"b1", "s2", "c2"}, ids("globex"))
	assert.ElementsMatch(t, []string{"c3"}, ids("default"))
	assert.Len(t, ids(""), 7)
}

func TestRegisteredAgentStatusMapping(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, true)
	now := time.Now()
	old := now.Add(-40 * 24 * time.Hour)
	f.agent("active", "t", "o@x", "active", `[]`, now)
	f.agent("old", "t", "o@x", "active", `[]`, old)
	f.agent("susp", "t", "o@x", "suspended", `[]`, now)
	// Suspended and revoked agents keep that status even when long idle.
	f.agent("rev", "t", "o@x", "revoked", `[]`, old)
	f.agent("badscopes", "t", "o@x", "active", `not json`, now)

	m := byID(must(f.inv.List(ctx, "")))
	assert.Equal(t, NHIStatusActive, m["active"].Status)
	assert.Equal(t, NHIStatusStale, m["old"].Status)
	assert.Equal(t, NHIStatusSuspended, m["susp"].Status)
	assert.Equal(t, NHIStatusRevoked, m["rev"].Status)
	assert.Equal(t, []string{}, m["badscopes"].Scopes)

	assert.Contains(t, findingIDs(m["old"].Findings), "NHI-01/medium")
	assert.Contains(t, findingIDs(m["rev"].Findings), "NHI-01/critical")
	assert.Equal(t, "critical", m["rev"].RiskLevel)
}

func TestCredentialExpiry(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, true)
	now := time.Now()
	f.credential("expired", "a", "google", "", timePtr(now.Add(-time.Hour)))
	f.credential("short", "a", "slack", "", timePtr(now.Add(7*24*time.Hour)))
	f.credential("long", "a", "github", "", timePtr(now.Add(365*24*time.Hour)))
	f.credential("forever", "a", "salesforce", "", nil)

	m := byID(must(f.inv.List(ctx, "")))
	assert.Equal(t, NHIStatusStale, m["expired"].Status)
	assert.Equal(t, NHIStatusActive, m["short"].Status)
	assert.Empty(t, m["short"].Findings)
	assert.Equal(t, "none", m["short"].RiskLevel)
	assert.Equal(t, []string{"NHI-07/medium"}, findingIDs(m["long"].Findings))
	assert.Nil(t, m["forever"].ExpiresAt)
	assert.Equal(t, []string{"NHI-07/high"}, findingIDs(m["forever"].Findings))
	assert.Equal(t, []string{}, m["forever"].Scopes)
}

// A deployment that never enabled the vault has no credential_vault table;
// the inventory still lists everything else.
func TestListWithoutVaultTable(t *testing.T) {
	f := newFixture(t, false)
	f.agent("a1", "t", "o@x", "active", `[]`, time.Now())
	all, err := f.inv.List(context.Background(), "")
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, "a1", all[0].ID)

	_, err = f.inv.Get(context.Background(), "c1")
	require.Error(t, err)
}

func TestListFailsWithoutRegistryTable(t *testing.T) {
	inv, err := New(openShadowDB(t))
	require.NoError(t, err)
	_, err = inv.List(context.Background(), "")
	require.Error(t, err)
}

func TestGetSearchesEverySource(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, true)
	f.agent("a1", "acme", "", "active", `["*"]`, time.Now())
	f.shadow("s1", "default", "fp", 1)
	f.credential("c1", "a1", "github", "", nil)

	a, err := f.inv.Get(ctx, "a1")
	require.NoError(t, err)
	assert.Equal(t, NHITypeRegisteredAgent, a.Type)
	assert.Equal(t, []string{"NHI-05/critical", "NHI-10/medium"}, findingIDs(a.Findings))
	assert.Equal(t, "critical", a.RiskLevel)

	s, err := f.inv.Get(ctx, "s1")
	require.NoError(t, err)
	assert.Equal(t, NHITypeShadowAgent, s.Type)
	assert.InDelta(t, 0.30, s.RiskScore, 1e-9)

	c, err := f.inv.Get(ctx, "c1")
	require.NoError(t, err)
	assert.Equal(t, NHITypeCredential, c.Type)
	assert.Equal(t, "acme", c.TenantID)

	_, err = f.inv.Get(ctx, "nope")
	require.Error(t, err)
}

func TestTopRisks(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, true)
	for i := 0; i < 12; i++ {
		f.shadow("s"+string(rune('a'+i)), "default", "fp"+string(rune('a'+i)), 1)
	}
	f.agent("worst", "t", "", "revoked", `["*"]`, time.Now())

	top, err := f.inv.TopRisks(ctx, "", 0)
	require.NoError(t, err)
	assert.Len(t, top, 10, "limit <= 0 means 10")
	assert.Equal(t, "worst", top[0].ID)

	top, err = f.inv.TopRisks(ctx, "", 3)
	require.NoError(t, err)
	assert.Len(t, top, 3)

	top, err = f.inv.TopRisks(ctx, "", 100)
	require.NoError(t, err)
	assert.Len(t, top, 13)
}

func TestScanAndStats(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, true)
	now := time.Now()
	f.agent("a1", "acme", "o@x", "active", `["read"]`, now)
	f.agent("a2", "acme", "", "revoked", `["*"]`, now)
	for i := 0; i < 5; i++ {
		f.shadow("s"+string(rune('a'+i)), "acme", "fp"+string(rune('a'+i)), 1)
	}
	f.credential("c1", "a1", "github", "", nil)

	res, err := f.inv.Scan(ctx, "acme")
	require.NoError(t, err)
	assert.Equal(t, "acme", res.TenantID)
	assert.Equal(t, 8, res.TotalNHIs)
	assert.Equal(t, map[string]int{"registered_agent": 2, "shadow_agent": 5, "credential": 1}, res.ByType)
	assert.Equal(t, map[string]int{"active": 2, "revoked": 1, "shadow": 5}, res.ByStatus)
	assert.Len(t, res.TopRisks, 5, "scan keeps the top five")
	// A shadow agent in a named tenant (base 0.30 plus a high NHI-08) caps
	// at 1.0, above the revoked wildcard agent's 0.9.
	assert.Equal(t, NHITypeShadowAgent, res.TopRisks[0].Type)
	assert.InDelta(t, 1.0, res.TopRisks[0].RiskScore, 1e-9)
	assert.InDelta(t, 0.9, byID(must(f.inv.List(ctx, "acme")))["a2"].RiskScore, 1e-9)
	assert.Equal(t, 5, res.FindingCounts["NHI-08"], "each shadow agent in a named tenant")
	assert.Equal(t, 1, res.FindingCounts["NHI-07"])
	assert.Equal(t, 1, res.FindingCounts["NHI-01"])
	assert.Equal(t, 1, res.FindingCounts["NHI-10"])
	assert.WithinDuration(t, time.Now(), res.ScannedAt, time.Minute)

	total := 0
	for _, n := range res.ByRiskLevel {
		total += n
	}
	assert.Equal(t, res.TotalNHIs, total)

	st, err := f.inv.Stats(ctx, "acme")
	require.NoError(t, err)
	assert.Equal(t, res.TotalNHIs, st.TotalNHIs)
	assert.Equal(t, res.ByType, st.ByType)
	assert.Equal(t, res.ByStatus, st.ByStatus)
	assert.Equal(t, res.ByRiskLevel, st.ByRiskLevel)

	empty, err := f.inv.Stats(ctx, "nobody")
	require.NoError(t, err)
	assert.Equal(t, 0, empty.TotalNHIs)
	assert.Empty(t, empty.ByType)
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
