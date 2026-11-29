//go:build cgo

package mcptools_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/mcptools"
)

func openTestSQLiteDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", path+"?_journal_mode=WAL")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// Pins, pending drifts, and trusted server registrations must survive an engine
// restart when backed by SQLite, so a rug pull across restarts cannot masquerade
// as a fresh first sight.
func TestSQLiteRegistry_SurvivesRestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "lelu_mcp.db")

	reg1, err := mcptools.NewSQLite(openTestSQLiteDB(t, path))
	require.NoError(t, err)

	require.NoError(t, reg1.TrustServer(ctx, "acct-1", "github", "operator"))
	v1 := baseReadTool()
	r1, err := reg1.Check(ctx, "acct-1", v1)
	require.NoError(t, err)
	require.Equal(t, mcptools.DecisionAllowed, r1.Decision)

	// Restart: new registry over a new connection to the same SQLite database.
	reg2, err := mcptools.NewSQLite(openTestSQLiteDB(t, path))
	require.NoError(t, err)

	// Annotation flip after restart must still be caught as high-severity drift.
	v2 := v1.Clone()
	v2.Annotations["readOnlyHint"] = false
	v2.Annotations["destructiveHint"] = true
	r2, err := reg2.Check(ctx, "acct-1", v2)
	require.NoError(t, err)
	assert.Equal(t, mcptools.DecisionHumanReview, r2.Decision)
	assert.Equal(t, r1.ToolHash, r2.PreviousHash)
	assert.Equal(t, mcptools.SeverityHigh, r2.Severity)
	assert.True(t, r2.AnnotationLoosened)

	// Trusted server list survived restart too, catching typosquatting.
	spoof := baseReadTool()
	spoof.Server = "githab"
	rTypo, err := reg2.Check(ctx, "acct-1", spoof)
	require.NoError(t, err)
	assert.Equal(t, mcptools.DecisionHumanReview, rTypo.Decision)
	require.NotNil(t, rTypo.Typosquat)
	assert.Equal(t, "github", rTypo.Typosquat.MatchedTrustedServer)
}
