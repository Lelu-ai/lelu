package nhi

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupNHIDB(t *testing.T, withVault bool) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })

	_, err = db.Exec(`
		CREATE TABLE registered_agents (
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
		);
		CREATE TABLE shadow_agents (
			id               TEXT PRIMARY KEY,
			tenant_id        TEXT NOT NULL DEFAULT 'default',
			fingerprint_hash TEXT NOT NULL,
			user_agent       TEXT NOT NULL DEFAULT '',
			status           TEXT NOT NULL DEFAULT 'unreviewed',
			request_count    INTEGER NOT NULL DEFAULT 1,
			first_seen       TEXT NOT NULL,
			last_seen        TEXT NOT NULL
		);
	`)
	require.NoError(t, err)

	if withVault {
		_, err = db.Exec(`
			CREATE TABLE credential_vault (
				id          TEXT PRIMARY KEY,
				agent_id    TEXT NOT NULL,
				user_id     TEXT NOT NULL,
				provider    TEXT NOT NULL,
				access_enc  TEXT NOT NULL DEFAULT 'enc',
				refresh_enc TEXT,
				scopes      TEXT NOT NULL DEFAULT '',
				expires_at  INTEGER,
				created_at  INTEGER NOT NULL,
				updated_at  INTEGER NOT NULL
			);
		`)
		require.NoError(t, err)
	}
	return db
}

func TestNewRequiresDB(t *testing.T) {
	inv, err := New(nil)
	assert.Nil(t, inv)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "db is required")

	inv, err = New(setupNHIDB(t, true))
	require.NoError(t, err)
	assert.NotNil(t, inv)
}

func TestRunChecksAllOWASPRules(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	t.Run("NHI-01 suspended, revoked, and stale registered agent", func(t *testing.T) {
		for _, status := range []NHIStatus{NHIStatusSuspended, NHIStatusRevoked} {
			findings := RunChecks(ctx, nil, &NHIEntry{
				Type:       NHITypeRegisteredAgent,
				Name:       "deactivated-agent",
				Status:     status,
				OwnerEmail: "owner@test.local",
			})
			require.Len(t, findings, 1)
			assert.Equal(t, "NHI-01", findings[0].CheckID)
			assert.Equal(t, "critical", findings[0].Severity)
		}

		stale := RunChecks(ctx, nil, &NHIEntry{
			Type:       NHITypeRegisteredAgent,
			Name:       "stale-agent",
			Status:     NHIStatusStale,
			OwnerEmail: "owner@test.local",
			LastSeen:   now.Add(-45 * 24 * time.Hour),
		})
		require.Len(t, stale, 1)
		assert.Equal(t, "NHI-01", stale[0].CheckID)
		assert.Equal(t, "medium", stale[0].Severity)
	})

	t.Run("NHI-05 wildcards, admin scopes, and scope sprawl", func(t *testing.T) {
		findings := RunChecks(ctx, nil, &NHIEntry{
			Type:       NHITypeRegisteredAgent,
			Name:       "overpriv-agent",
			Status:     NHIStatusActive,
			OwnerEmail: "owner@test.local",
			Scopes:     []string{"*", "admin:users", "db:write", "files:read", "logs:read", "metrics:read"},
		})
		require.Len(t, findings, 3)
		severities := map[string]bool{}
		for _, f := range findings {
			assert.Equal(t, "NHI-05", f.CheckID)
			severities[f.Severity] = true
		}
		assert.True(t, severities["critical"])
		assert.True(t, severities["high"])
		assert.True(t, severities["medium"])

		// Benign read-only scopes trigger zero findings.
		clean := RunChecks(ctx, nil, &NHIEntry{
			Type:       NHITypeRegisteredAgent,
			Name:       "clean-agent",
			Status:     NHIStatusActive,
			OwnerEmail: "owner@test.local",
			Scopes:     []string{"tickets:read", "kb:read"},
		})
		assert.Empty(t, clean)
	})

	t.Run("NHI-07 long-lived and non-expiring credentials", func(t *testing.T) {
		noExpiry := RunChecks(ctx, nil, &NHIEntry{
			Type:     NHITypeCredential,
			Name:     "github cred",
			Provider: "github",
			Status:   NHIStatusActive,
		})
		require.Len(t, noExpiry, 1)
		assert.Equal(t, "NHI-07", noExpiry[0].CheckID)
		assert.Equal(t, "high", noExpiry[0].Severity)

		farExpiry := now.Add(180 * 24 * time.Hour)
		longLived := RunChecks(ctx, nil, &NHIEntry{
			Type:      NHITypeCredential,
			Name:      "slack cred",
			Provider:  "slack",
			Status:    NHIStatusActive,
			ExpiresAt: &farExpiry,
		})
		require.Len(t, longLived, 1)
		assert.Equal(t, "NHI-07", longLived[0].CheckID)
		assert.Equal(t, "medium", longLived[0].Severity)

		shortExpiry := now.Add(24 * time.Hour)
		okCred := RunChecks(ctx, nil, &NHIEntry{
			Type:      NHITypeCredential,
			Name:      "google cred",
			Provider:  "google",
			Status:    NHIStatusActive,
			ExpiresAt: &shortExpiry,
		})
		assert.Empty(t, okCred)
	})

	t.Run("NHI-08 mixed prod/test scopes and shadow agent in named tenant", func(t *testing.T) {
		mixed := RunChecks(ctx, nil, &NHIEntry{
			Type:       NHITypeRegisteredAgent,
			Name:       "mixed-env-agent",
			Status:     NHIStatusActive,
			OwnerEmail: "owner@test.local",
			Scopes:     []string{"prod:read", "sandbox:read"},
		})
		require.Len(t, mixed, 1)
		assert.Equal(t, "NHI-08", mixed[0].CheckID)
		assert.Equal(t, "high", mixed[0].Severity)

		shadowProd := RunChecks(ctx, nil, &NHIEntry{
			Type:         NHITypeShadowAgent,
			Name:         "shadow:abcd1234",
			TenantID:     "acme-prod",
			Status:       NHIStatusShadow,
			RequestCount: 10,
		})
		require.Len(t, shadowProd, 1)
		assert.Equal(t, "NHI-08", shadowProd[0].CheckID)

		shadowDefault := RunChecks(ctx, nil, &NHIEntry{
			Type:         NHITypeShadowAgent,
			Name:         "shadow:abcd1234",
			TenantID:     "default",
			Status:       NHIStatusShadow,
			RequestCount: 10,
		})
		assert.Empty(t, shadowDefault)
	})

	t.Run("NHI-09 cross-tenant shadow fingerprint reuse", func(t *testing.T) {
		db := setupNHIDB(t, true)
		ts := now.Format("2006-01-02 15:04:05")
		_, err := db.Exec(`
			INSERT INTO shadow_agents (id, tenant_id, fingerprint_hash, user_agent, status, request_count, first_seen, last_seen)
			VALUES
				('sh-1', 'tenant-a', 'fp-shared-hash', 'curl/8.0', 'unreviewed', 5, ?, ?),
				('sh-2', 'tenant-b', 'fp-shared-hash', 'curl/8.0', 'unreviewed', 7, ?, ?)
		`, ts, ts, ts, ts)
		require.NoError(t, err)

		findings := RunChecks(ctx, db, &NHIEntry{
			ID:           "sh-1",
			Type:         NHITypeShadowAgent,
			Name:         "shadow:fp-share",
			TenantID:     "default",
			Status:       NHIStatusShadow,
			RequestCount: 5,
		})
		require.Len(t, findings, 1)
		assert.Equal(t, "NHI-09", findings[0].CheckID)
		assert.Equal(t, "high", findings[0].Severity)
	})

	t.Run("NHI-10 missing owner email and high-volume shadow agent", func(t *testing.T) {
		unowned := RunChecks(ctx, nil, &NHIEntry{
			Type:   NHITypeRegisteredAgent,
			Name:   "orphan-agent",
			Status: NHIStatusActive,
		})
		require.Len(t, unowned, 1)
		assert.Equal(t, "NHI-10", unowned[0].CheckID)
		assert.Equal(t, "medium", unowned[0].Severity)

		highVol := RunChecks(ctx, nil, &NHIEntry{
			Type:         NHITypeShadowAgent,
			Name:         "shadow:11223344",
			TenantID:     "default",
			Status:       NHIStatusShadow,
			RequestCount: highVolumeShadowRequestThreshold + 1,
		})
		require.Len(t, highVol, 1)
		assert.Equal(t, "NHI-10", highVol[0].CheckID)
		assert.Equal(t, "medium", highVol[0].Severity)
	})
}

func TestInventoryListGetTopRisksScanAndStats(t *testing.T) {
	ctx := context.Background()
	db := setupNHIDB(t, true)
	now := time.Now().UTC()
	ts := now.Format("2006-01-02 15:04:05")
	staleUnix := now.Add(-45 * 24 * time.Hour).Unix()
	expiredUnix := now.Add(-2 * time.Hour).Unix()

	// Seed registered agents: active clean, revoked, suspended, stale, and another tenant.
	_, err := db.Exec(`
		INSERT INTO registered_agents (id, tenant_id, name, description, agent_type, owner_email, status, scopes, metadata, created_at, updated_at)
		VALUES
			('ag-clean', 'tenant-a', 'clean-bot', '', 'autonomous', 'ops@a.test', 'active', '["read"]', '{}', ?, ?),
			('ag-revoked', 'tenant-a', 'revoked-bot', '', 'autonomous', 'ops@a.test', 'revoked', '["*"]', '{}', ?, ?),
			('ag-suspended', 'tenant-a', 'suspended-bot', '', 'assistant', 'ops@a.test', 'suspended', '[]', '{}', ?, ?),
			('ag-stale', 'tenant-a', 'stale-bot', '', 'workflow', 'ops@a.test', 'active', '[]', '{}', ?, ?),
			('ag-other', 'tenant-b', 'other-bot', '', 'autonomous', 'ops@b.test', 'active', '["read"]', '{}', ?, ?)
	`, now.Unix(), now.Unix(), now.Unix(), now.Unix(), now.Unix(), now.Unix(), staleUnix, staleUnix, now.Unix(), now.Unix())
	require.NoError(t, err)

	// Seed shadow agents (including one with invalid timestamp to exercise fallback).
	_, err = db.Exec(`
		INSERT INTO shadow_agents (id, tenant_id, fingerprint_hash, user_agent, status, request_count, first_seen, last_seen)
		VALUES
			('sh-a', 'tenant-a', 'abcdef123456', 'python-requests', 'unreviewed', 600, ?, ?),
			('sh-short', 'default', 'abc', 'custom', 'unreviewed', 3, 'bad-ts', 'bad-ts')
	`, ts, ts)
	require.NoError(t, err)

	// Seed credentials: non-expiring with comma+space scopes and expired credential.
	_, err = db.Exec(`
		INSERT INTO credential_vault (id, agent_id, user_id, provider, scopes, expires_at, created_at, updated_at)
		VALUES
			('cred-1', 'ag-clean', 'u1', 'github', 'repo:read, org:read', NULL, ?, ?),
			('cred-2', 'ag-clean', 'u2', 'slack', 'chat:read', ?, ?, ?)
	`, now.Unix(), now.Unix(), expiredUnix, now.Unix(), now.Unix())
	require.NoError(t, err)

	inv, err := New(db)
	require.NoError(t, err)

	// List all tenants.
	all, err := inv.List(ctx, "")
	require.NoError(t, err)
	assert.Len(t, all, 9)
	// Verify descending risk_score order.
	for i := 1; i < len(all); i++ {
		assert.GreaterOrEqual(t, all[i-1].RiskScore, all[i].RiskScore)
	}

	// List filtered by tenant-a (4 registered + 1 shadow + 2 creds = 7).
	tenantA, err := inv.List(ctx, "tenant-a")
	require.NoError(t, err)
	assert.Len(t, tenantA, 7)

	// Get each type by ID.
	gotReg, err := inv.Get(ctx, "ag-stale")
	require.NoError(t, err)
	assert.Equal(t, NHITypeRegisteredAgent, gotReg.Type)
	assert.Equal(t, NHIStatusStale, gotReg.Status)

	gotShadow, err := inv.Get(ctx, "sh-a")
	require.NoError(t, err)
	assert.Equal(t, NHITypeShadowAgent, gotShadow.Type)
	assert.Equal(t, "shadow:abcdef12", gotShadow.Name)
	assert.Equal(t, 600, gotShadow.RequestCount)

	gotCred, err := inv.Get(ctx, "cred-1")
	require.NoError(t, err)
	assert.Equal(t, NHITypeCredential, gotCred.Type)
	assert.Equal(t, []string{"repo:read", "org:read"}, gotCred.Scopes)

	gotExpiredCred, err := inv.Get(ctx, "cred-2")
	require.NoError(t, err)
	assert.Equal(t, NHIStatusStale, gotExpiredCred.Status)

	// Get unknown ID returns error.
	_, err = inv.Get(ctx, "unknown-id")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")

	// TopRisks with explicit limit and default limit (<= 0).
	top2, err := inv.TopRisks(ctx, "tenant-a", 2)
	require.NoError(t, err)
	assert.Len(t, top2, 2)

	topDefault, err := inv.TopRisks(ctx, "tenant-a", 0)
	require.NoError(t, err)
	assert.Len(t, topDefault, 7)

	// Scan caps TopRisks at 5 and populates counts.
	scan, err := inv.Scan(ctx, "tenant-a")
	require.NoError(t, err)
	assert.Equal(t, "tenant-a", scan.TenantID)
	assert.Equal(t, 7, scan.TotalNHIs)
	assert.Len(t, scan.TopRisks, 5)
	assert.Equal(t, 4, scan.ByType[string(NHITypeRegisteredAgent)])
	assert.Equal(t, 1, scan.ByType[string(NHITypeShadowAgent)])
	assert.Equal(t, 2, scan.ByType[string(NHITypeCredential)])
	assert.Greater(t, scan.FindingCounts["NHI-01"], 0)

	// Stats aggregates counts.
	stats, err := inv.Stats(ctx, "tenant-a")
	require.NoError(t, err)
	assert.Equal(t, 7, stats.TotalNHIs)
	assert.Equal(t, 4, stats.ByType[string(NHITypeRegisteredAgent)])
}

func TestInventoryGracefulWithoutVaultTableAndErrorOnClosedDB(t *testing.T) {
	ctx := context.Background()
	db := setupNHIDB(t, false)
	inv, err := New(db)
	require.NoError(t, err)

	entries, err := inv.List(ctx, "")
	require.NoError(t, err)
	assert.Empty(t, entries)

	require.NoError(t, db.Close())
	_, err = inv.List(ctx, "")
	require.Error(t, err)
	_, err = inv.TopRisks(ctx, "", 5)
	require.Error(t, err)
	_, err = inv.Scan(ctx, "")
	require.Error(t, err)
	_, err = inv.Stats(ctx, "")
	require.Error(t, err)
}

func TestRiskScoringAndHelpers(t *testing.T) {
	assert.Equal(t, 0.0, computeRiskScore(&NHIEntry{Type: NHITypeRegisteredAgent}))
	assert.Equal(t, 0.30, computeRiskScore(&NHIEntry{Type: NHITypeShadowAgent}))

	// Score clamps at 1.0.
	clamped := computeRiskScore(&NHIEntry{
		Type:   NHITypeShadowAgent,
		Status: NHIStatusStale,
		Findings: []OWASPFinding{
			{Severity: "critical"},
		},
	})
	assert.Equal(t, 1.0, clamped)

	cases := []struct {
		score float64
		level string
	}{
		{0.9, "critical"},
		{0.8, "critical"},
		{0.6, "high"},
		{0.55, "high"},
		{0.4, "medium"},
		{0.30, "medium"},
		{0.1, "low"},
		{0.0, "none"},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%.2f->%s", tc.score, tc.level), func(t *testing.T) {
			assert.Equal(t, tc.level, riskLevel(tc.score))
		})
	}

	assert.Equal(t, []string{"a", "b", "c"}, splitScopes("a, b  c,"))
	assert.Equal(t, 2, min(2, 5))
	assert.Equal(t, 2, min(5, 2))
}
