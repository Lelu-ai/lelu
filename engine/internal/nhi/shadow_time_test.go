package nhi

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// shadowAgentsDDL is the SQLite schema internal/shadow creates (and
// cmd/engine's initDatabase repeats).
const shadowAgentsDDL = `
CREATE TABLE IF NOT EXISTS shadow_agents (
	id              TEXT PRIMARY KEY,
	tenant_id       TEXT NOT NULL DEFAULT '',
	fingerprint_hash TEXT NOT NULL UNIQUE,
	user_agent      TEXT NOT NULL DEFAULT '',
	api_key_prefix  TEXT NOT NULL DEFAULT '',
	first_seen      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	last_seen       TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	request_count   INTEGER NOT NULL DEFAULT 1,
	risk_score      REAL NOT NULL DEFAULT 0.0,
	status          TEXT NOT NULL DEFAULT 'unreviewed',
	endpoints_hit   TEXT NOT NULL DEFAULT '[]',
	created_at      TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);`

func openShadowDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "nhi.db"))
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(shadowAgentsDDL)
	require.NoError(t, err)
	return db
}

// The shadow detector writes first_seen and last_seen with CURRENT_TIMESTAMP;
// the inventory must report those times, not the time of the query.
func TestShadowAgentTimestampsAreRead(t *testing.T) {
	db := openShadowDB(t)
	_, err := db.Exec(`INSERT INTO shadow_agents (id, fingerprint_hash, first_seen, last_seen)
		VALUES ('s1', 'abcdef0123456789', '2020-01-02 03:04:05', '2021-06-07 08:09:10')`)
	require.NoError(t, err)

	inv, err := New(db)
	require.NoError(t, err)
	e, err := inv.Get(context.Background(), "s1")
	require.NoError(t, err)
	assert.Equal(t, time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC), e.CreatedAt)
	assert.Equal(t, time.Date(2021, 6, 7, 8, 9, 10, 0, time.UTC), e.LastSeen)
}

func TestParseShadowTime(t *testing.T) {
	want := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, raw := range []string{"2020-01-02T03:04:05Z", "2020-01-02 03:04:05", "2020-01-02T05:04:05+02:00"} {
		got, ok := parseShadowTime(raw)
		require.True(t, ok, raw)
		assert.True(t, want.Equal(got), raw)
		assert.Equal(t, time.UTC, got.Location(), raw)
	}
	_, ok := parseShadowTime("yesterday")
	assert.False(t, ok)
}
