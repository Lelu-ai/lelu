package nhi

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// findingIDs returns "CheckID/severity" for each finding, for compact asserts.
func findingIDs(fs []OWASPFinding) []string {
	out := []string{}
	for _, f := range fs {
		out = append(out, f.CheckID+"/"+f.Severity)
	}
	return out
}

func timePtr(t time.Time) *time.Time { return &t }

func TestNHI01ImproperOffboarding(t *testing.T) {
	cases := []struct {
		name  string
		entry NHIEntry
		want  []string
	}{
		{"active", NHIEntry{Type: NHITypeRegisteredAgent, Status: NHIStatusActive}, []string{}},
		{"suspended", NHIEntry{Type: NHITypeRegisteredAgent, Status: NHIStatusSuspended}, []string{"NHI-01/critical"}},
		{"revoked", NHIEntry{Type: NHITypeRegisteredAgent, Status: NHIStatusRevoked}, []string{"NHI-01/critical"}},
		{"stale agent", NHIEntry{Type: NHITypeRegisteredAgent, Status: NHIStatusStale, LastSeen: time.Now().Add(-40 * 24 * time.Hour)}, []string{"NHI-01/medium"}},
		// Stale credentials are expired, which is not an offboarding finding.
		{"stale credential", NHIEntry{Type: NHITypeCredential, Status: NHIStatusStale}, []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, findingIDs(checkNHI01ImproperOffboarding(&c.entry)))
		})
	}
}

func TestNHI01StaleReportsDaysSinceActivity(t *testing.T) {
	e := NHIEntry{Name: "bot", Type: NHITypeRegisteredAgent, Status: NHIStatusStale, LastSeen: time.Now().Add(-45*24*time.Hour - time.Hour)}
	fs := checkNHI01ImproperOffboarding(&e)
	require.Len(t, fs, 1)
	assert.Contains(t, fs[0].Description, "45 days")
}

func TestNHI05Overprivileged(t *testing.T) {
	cases := []struct {
		name   string
		scopes []string
		want   []string
	}{
		{"no scopes", nil, []string{}},
		{"narrow", []string{"read:invoices"}, []string{}},
		{"star", []string{"*"}, []string{"NHI-05/critical"}},
		{"colon wildcard", []string{"repo:*"}, []string{"NHI-05/critical"}},
		{"slash wildcard", []string{"files/*"}, []string{"NHI-05/critical"}},
		{"admin", []string{"Admin:users"}, []string{"NHI-05/high"}},
		{"write", []string{"repo:write"}, []string{"NHI-05/high"}},
		{"delete", []string{"repo:DELETE"}, []string{"NHI-05/high"}},
		{"manage", []string{"org:manage"}, []string{"NHI-05/high"}},
		{"root", []string{"rootaccess"}, []string{"NHI-05/high"}},
		{"admin wildcard", []string{"admin:*"}, []string{"NHI-05/critical", "NHI-05/high"}},
		{"five scopes", []string{"a", "b", "c", "d", "e"}, []string{}},
		{"six scopes", []string{"a", "b", "c", "d", "e", "f"}, []string{"NHI-05/medium"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := NHIEntry{Name: "x", Scopes: c.scopes}
			assert.Equal(t, c.want, findingIDs(checkNHI05Overprivileged(&e)))
		})
	}
}

func TestNHI07LongLivedSecret(t *testing.T) {
	now := time.Now().UTC()
	cases := []struct {
		name  string
		entry NHIEntry
		want  []string
	}{
		{"not a credential", NHIEntry{Type: NHITypeRegisteredAgent}, []string{}},
		{"no expiry", NHIEntry{Type: NHITypeCredential}, []string{"NHI-07/high"}},
		{"expires in 30 days", NHIEntry{Type: NHITypeCredential, ExpiresAt: timePtr(now.Add(30 * 24 * time.Hour))}, []string{}},
		{"expires in 89 days", NHIEntry{Type: NHITypeCredential, ExpiresAt: timePtr(now.Add(89 * 24 * time.Hour))}, []string{}},
		{"expires in 91 days", NHIEntry{Type: NHITypeCredential, ExpiresAt: timePtr(now.Add(91 * 24 * time.Hour))}, []string{"NHI-07/medium"}},
		{"already expired", NHIEntry{Type: NHITypeCredential, ExpiresAt: timePtr(now.Add(-time.Hour))}, []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, findingIDs(checkNHI07LongLivedSecret(&c.entry)))
		})
	}
}

func TestNHI08EnvironmentIsolation(t *testing.T) {
	cases := []struct {
		name  string
		entry NHIEntry
		want  []string
	}{
		{"prod only", NHIEntry{Scopes: []string{"prod:read"}}, []string{}},
		{"test only", NHIEntry{Scopes: []string{"sandbox:read"}}, []string{}},
		{"prod and staging", NHIEntry{Scopes: []string{"Production:read", "staging:write"}}, []string{"NHI-08/high"}},
		{"prod and test in one scope", NHIEntry{Scopes: []string{"prod-test"}}, []string{"NHI-08/high"}},
		{"shadow in named tenant", NHIEntry{Type: NHITypeShadowAgent, TenantID: "acme"}, []string{"NHI-08/high"}},
		{"shadow in default tenant", NHIEntry{Type: NHITypeShadowAgent, TenantID: "default"}, []string{}},
		{"shadow with no tenant", NHIEntry{Type: NHITypeShadowAgent}, []string{}},
		{"registered agent in named tenant", NHIEntry{Type: NHITypeRegisteredAgent, TenantID: "acme"}, []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, findingIDs(checkNHI08EnvironmentIsolation(&c.entry)))
		})
	}
}

func TestNHI10HumanAccess(t *testing.T) {
	cases := []struct {
		name  string
		entry NHIEntry
		want  []string
	}{
		{"registered with owner", NHIEntry{Type: NHITypeRegisteredAgent, OwnerEmail: "a@b.c"}, []string{}},
		{"registered without owner", NHIEntry{Type: NHITypeRegisteredAgent}, []string{"NHI-10/medium"}},
		{"credential without owner", NHIEntry{Type: NHITypeCredential}, []string{}},
		{"shadow at threshold", NHIEntry{Type: NHITypeShadowAgent, RequestCount: highVolumeShadowRequestThreshold}, []string{}},
		{"shadow over threshold", NHIEntry{Type: NHITypeShadowAgent, RequestCount: highVolumeShadowRequestThreshold + 1}, []string{"NHI-10/medium"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, findingIDs(checkNHI10HumanAccess(&c.entry)))
		})
	}
}

// NHI-09 counts distinct tenants per fingerprint. The production SQLite
// schema makes fingerprint_hash UNIQUE, so one fingerprint can only ever have
// one row and the check cannot fire there; this test uses a table without
// that constraint to exercise the counting itself.
func TestNHI09CrossTenantReuse(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "nhi09.db"))
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(`CREATE TABLE shadow_agents (id TEXT, tenant_id TEXT, fingerprint_hash TEXT)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO shadow_agents VALUES
		('s1', 'acme', 'fp-shared'), ('s2', 'globex', 'fp-shared'), ('s3', 'acme', 'fp-solo'), ('s4', '', 'fp-blank'), ('s5', 'acme', 'fp-blank')`)
	require.NoError(t, err)

	shadow := func(id string) *NHIEntry { return &NHIEntry{ID: id, Name: "shadow:" + id, Type: NHITypeShadowAgent} }

	assert.Equal(t, []string{"NHI-09/high"}, findingIDs(checkNHI09CrossTenantReuse(ctx, db, shadow("s1"))))
	assert.Equal(t, []string{"NHI-09/high"}, findingIDs(checkNHI09CrossTenantReuse(ctx, db, shadow("s2"))))
	assert.Equal(t, []string{}, findingIDs(checkNHI09CrossTenantReuse(ctx, db, shadow("s3"))))
	// Rows with an empty tenant are not counted.
	assert.Equal(t, []string{}, findingIDs(checkNHI09CrossTenantReuse(ctx, db, shadow("s5"))))
	// Unknown ID, and non-shadow entries, never match.
	assert.Equal(t, []string{}, findingIDs(checkNHI09CrossTenantReuse(ctx, db, shadow("nope"))))
	assert.Equal(t, []string{}, findingIDs(checkNHI09CrossTenantReuse(ctx, db, &NHIEntry{ID: "s1", Type: NHITypeRegisteredAgent})))
}

func TestNHI09WithProductionSchemaFindsNothing(t *testing.T) {
	db := openShadowDB(t)
	_, err := db.Exec(`INSERT INTO shadow_agents (id, tenant_id, fingerprint_hash) VALUES ('s1', 'acme', 'fp')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO shadow_agents (id, tenant_id, fingerprint_hash) VALUES ('s2', 'globex', 'fp')`)
	require.Error(t, err, "fingerprint_hash is UNIQUE")
	assert.Empty(t, checkNHI09CrossTenantReuse(context.Background(), db, &NHIEntry{ID: "s1", Type: NHITypeShadowAgent}))
}

func TestRunChecksCombinesChecksAndSkipsDBChecksWithoutDB(t *testing.T) {
	e := &NHIEntry{
		Type:   NHITypeRegisteredAgent,
		Status: NHIStatusRevoked,
		Scopes: []string{"*", "prod:read", "test:read"},
	}
	assert.Equal(t,
		[]string{"NHI-01/critical", "NHI-05/critical", "NHI-08/high", "NHI-10/medium"},
		findingIDs(RunChecks(context.Background(), nil, e)))

	// A shadow agent with no db gets no NHI-09 and no panic.
	s := &NHIEntry{Type: NHITypeShadowAgent, TenantID: "acme"}
	assert.Equal(t, []string{"NHI-08/high"}, findingIDs(RunChecks(context.Background(), nil, s)))
}

func TestFindingsCarryRemediation(t *testing.T) {
	e := &NHIEntry{Name: "bot", Type: NHITypeRegisteredAgent, Status: NHIStatusRevoked, Scopes: []string{"*", "admin", "prod", "test", "a", "b"}}
	fs := RunChecks(context.Background(), nil, e)
	require.NotEmpty(t, fs)
	for _, f := range fs {
		assert.NotEmpty(t, f.Title, f.CheckID)
		assert.NotEmpty(t, f.Description, f.CheckID)
		assert.NotEmpty(t, f.Remediation, f.CheckID)
		assert.Contains(t, f.Description, `"bot"`, f.CheckID)
	}
}

func TestComputeRiskScore(t *testing.T) {
	f := func(sev ...string) []OWASPFinding {
		out := []OWASPFinding{}
		for _, s := range sev {
			out = append(out, OWASPFinding{Severity: s})
		}
		return out
	}
	cases := []struct {
		name  string
		entry NHIEntry
		want  float64
	}{
		{"no findings", NHIEntry{Type: NHITypeRegisteredAgent}, 0},
		// A stale entry with no findings still scores 0: the early return wins.
		{"stale, no findings", NHIEntry{Type: NHITypeCredential, Status: NHIStatusStale}, 0},
		{"one critical", NHIEntry{Findings: f("critical")}, 1.0},
		{"one low", NHIEntry{Findings: f("low")}, 0.15},
		// (avg 0.55 + max 0.7) / 2
		{"high and medium", NHIEntry{Findings: f("high", "medium")}, 0.625},
		{"unknown severity", NHIEntry{Findings: f("bogus")}, 0},
		{"shadow, no findings", NHIEntry{Type: NHITypeShadowAgent}, 0.30},
		{"shadow with medium", NHIEntry{Type: NHITypeShadowAgent, Findings: f("medium")}, 0.70},
		{"stale with low", NHIEntry{Status: NHIStatusStale, Findings: f("low")}, 0.30},
		{"capped at 1", NHIEntry{Type: NHITypeShadowAgent, Status: NHIStatusStale, Findings: f("critical")}, 1.0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.InDelta(t, c.want, computeRiskScore(&c.entry), 1e-9)
		})
	}
}

func TestRiskLevel(t *testing.T) {
	cases := map[float64]string{
		0:     "none",
		0.01:  "low",
		0.29:  "low",
		0.30:  "medium",
		0.549: "medium",
		0.55:  "high",
		0.79:  "high",
		0.8:   "critical",
		1:     "critical",
	}
	for score, want := range cases {
		assert.Equal(t, want, riskLevel(score), score)
	}
}

func TestSplitScopes(t *testing.T) {
	assert.Equal(t, []string{"a", "b", "c", "d"}, splitScopes("a b,c  d"))
	assert.Equal(t, []string{"read"}, splitScopes(",read,"))
	assert.Nil(t, splitScopes(""))
	assert.Nil(t, splitScopes(" , "))
}
