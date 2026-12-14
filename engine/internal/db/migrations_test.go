// Package db holds the engine's SQL migration files. Nothing in the engine
// runs them: the SQLite schema the engine uses is created at startup by each
// package's own initSchema (internal/shadow, internal/vault, ...). These tests
// keep the migration files well-formed and stop them drifting from the
// schema the engine really creates.
package db

import (
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/shadow"
	"github.com/lelu-ai/lelu/engine/internal/vault"
)

var migrationName = regexp.MustCompile(`^(\d{3})_[a-z0-9_]+\.sql$`)

func readMigration(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("migrations", name))
	require.NoError(t, err)
	return string(b)
}

func openDB(t *testing.T, name string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), name))
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	return db
}

type column struct {
	Name    string
	Type    string
	NotNull bool
	PK      bool
}

func tableColumns(t *testing.T, db *sql.DB, table string) []column {
	t.Helper()
	rows, err := db.Query(`SELECT name, type, "notnull", pk FROM pragma_table_info(?)`, table)
	require.NoError(t, err)
	defer rows.Close()
	var cols []column
	for rows.Next() {
		var c column
		var notNull, pk int
		require.NoError(t, rows.Scan(&c.Name, &c.Type, &notNull, &pk))
		c.NotNull, c.PK = notNull == 1, pk > 0
		cols = append(cols, c)
	}
	require.NoError(t, rows.Err())
	require.NotEmpty(t, cols, "table %s has no columns", table)
	return cols
}

func indexNames(t *testing.T, db *sql.DB, table string) []string {
	t.Helper()
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'index' AND tbl_name = ? AND sql IS NOT NULL`, table)
	require.NoError(t, err)
	defer rows.Close()
	var names []string
	for rows.Next() {
		var n string
		require.NoError(t, rows.Scan(&n))
		names = append(names, n)
	}
	require.NoError(t, rows.Err())
	sort.Strings(names)
	return names
}

func TestMigrationFilesAreNamedAndOrdered(t *testing.T) {
	entries, err := os.ReadDir("migrations")
	require.NoError(t, err)
	require.NotEmpty(t, entries)

	seen := map[string]string{}
	for _, e := range entries {
		require.False(t, e.IsDir(), e.Name())
		m := migrationName.FindStringSubmatch(e.Name())
		require.NotNil(t, m, "%s: want NNN_snake_case.sql", e.Name())
		if prev, dup := seen[m[1]]; dup {
			t.Fatalf("migrations %s and %s share number %s", prev, e.Name(), m[1])
		}
		seen[m[1]] = e.Name()

		src := readMigration(t, e.Name())
		first, _, _ := strings.Cut(src, "\n")
		assert.Equal(t, "-- Migration: "+e.Name(), strings.TrimSpace(first), "header names the file")
		assert.Contains(t, src, "CREATE TABLE IF NOT EXISTS", "%s should be re-runnable", e.Name())
	}
}

// 005 is plain SQL that SQLite accepts. Applying it must give the same table
// and indexes internal/vault creates, and the vault must start on a database
// the migration built.
func TestCredentialVaultMigrationMatchesRuntimeSchema(t *testing.T) {
	migrated := openDB(t, "migrated.db")
	_, err := migrated.Exec(readMigration(t, "005_credential_vault.sql"))
	require.NoError(t, err)

	runtime := openDB(t, "runtime.db")
	_, err = vault.New(vault.Config{DB: runtime, VaultKey: "k"})
	require.NoError(t, err)

	assert.Equal(t, tableColumns(t, runtime, "credential_vault"), tableColumns(t, migrated, "credential_vault"))
	assert.Equal(t, indexNames(t, runtime, "credential_vault"), indexNames(t, migrated, "credential_vault"))

	_, err = vault.New(vault.Config{DB: migrated, VaultKey: "k"})
	require.NoError(t, err)
}

var columnLine = regexp.MustCompile(`^\s*([a-z_]+)\s+[A-Z]`)

// createTableColumns lists the column names of the first CREATE TABLE in src.
func createTableColumns(t *testing.T, src string) []string {
	t.Helper()
	start := strings.Index(src, "CREATE TABLE")
	require.GreaterOrEqual(t, start, 0)
	body := src[start:]
	open := strings.Index(body, "(")
	end := strings.Index(body, ");")
	require.True(t, open >= 0 && end > open)
	var cols []string
	for _, line := range strings.Split(body[open+1:end], "\n") {
		if m := columnLine.FindStringSubmatch(line); m != nil {
			cols = append(cols, m[1])
		}
	}
	return cols
}

// 004 is Postgres DDL (UUID, TIMESTAMPTZ, TEXT[], gen_random_uuid(), and a
// reference to a tenants table no migration here creates), so it cannot be
// applied to SQLite. Its column list must still match the shadow_agents table
// internal/shadow creates.
func TestShadowAgentsMigrationColumnsMatchRuntimeSchema(t *testing.T) {
	want := createTableColumns(t, readMigration(t, "004_shadow_agents.sql"))
	require.Contains(t, want, "fingerprint_hash")

	runtime := openDB(t, "shadow.db")
	_, err := shadow.NewWithDB(runtime)
	require.NoError(t, err)

	var got []string
	for _, c := range tableColumns(t, runtime, "shadow_agents") {
		got = append(got, c.Name)
	}
	assert.Equal(t, want, got)
}
