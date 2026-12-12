package db_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrationFilesPresentAndNonEmpty(t *testing.T) {
	entries, err := os.ReadDir("migrations")
	require.NoError(t, err)

	var sqlFiles []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			sqlFiles = append(sqlFiles, e.Name())
		}
	}
	sort.Strings(sqlFiles)
	require.Equal(t, []string{
		"004_shadow_agents.sql",
		"005_credential_vault.sql",
	}, sqlFiles)

	for _, name := range sqlFiles {
		raw, err := os.ReadFile(filepath.Join("migrations", name))
		require.NoError(t, err)
		assert.NotEmpty(t, strings.TrimSpace(string(raw)), "migration %s should not be empty", name)
	}
}

func TestShadowAgentsMigrationDDL(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("migrations", "004_shadow_agents.sql"))
	require.NoError(t, err)
	ddl := string(raw)

	assert.Contains(t, ddl, "CREATE TABLE IF NOT EXISTS shadow_agents")
	assert.Contains(t, ddl, "fingerprint_hash TEXT NOT NULL UNIQUE")
	assert.Contains(t, ddl, "CREATE INDEX IF NOT EXISTS idx_shadow_agents_tenant")
	assert.Contains(t, ddl, "CREATE INDEX IF NOT EXISTS idx_shadow_agents_status")
	assert.Contains(t, ddl, "CREATE INDEX IF NOT EXISTS idx_shadow_agents_fingerprint")
}

func TestCredentialVaultMigrationExecutesInSQLite(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("migrations", "005_credential_vault.sql"))
	require.NoError(t, err)
	ddl := string(raw)

	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })

	// Applying the migration twice must be idempotent.
	_, err = db.Exec(ddl)
	require.NoError(t, err)
	_, err = db.Exec(ddl)
	require.NoError(t, err)

	// Insert a credential row and verify UNIQUE(agent_id, user_id, provider).
	_, err = db.Exec(`
		INSERT INTO credential_vault
			(id, agent_id, user_id, provider, access_enc, scopes, created_at, updated_at)
		VALUES
			('c1', 'agent-1', 'user-1', 'github', 'enc-blob', 'repo:read', 1000, 1000)
	`)
	require.NoError(t, err)

	// Duplicate (agent_id, user_id, provider) must fail the UNIQUE constraint.
	_, err = db.Exec(`
		INSERT INTO credential_vault
			(id, agent_id, user_id, provider, access_enc, scopes, created_at, updated_at)
		VALUES
			('c2', 'agent-1', 'user-1', 'github', 'enc-blob-2', 'repo:read', 1001, 1001)
	`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "UNIQUE")

	// Different provider for same agent+user succeeds.
	_, err = db.Exec(`
		INSERT INTO credential_vault
			(id, agent_id, user_id, provider, access_enc, scopes, created_at, updated_at)
		VALUES
			('c3', 'agent-1', 'user-1', 'slack', 'enc-blob-3', 'chat:read', 1002, 1002)
	`)
	require.NoError(t, err)

	// Verify both expected indexes exist.
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'index' AND tbl_name = 'credential_vault'`)
	require.NoError(t, err)
	defer rows.Close()

	indexes := map[string]bool{}
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		indexes[name] = true
	}
	require.NoError(t, rows.Err())
	assert.True(t, indexes["idx_vault_agent"])
	assert.True(t, indexes["idx_vault_agent_user"])
}
