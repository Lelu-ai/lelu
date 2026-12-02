package main

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The fixture is a real signed audit log from the engine handler; see
// evidence_fixtures_test.go for the workflow it records.
var (
	evidenceLog  = filepath.Join("testdata", "evidence", "audit.jsonl")
	evidenceJWKS = filepath.Join("testdata", "evidence", "jwks.json")
)

func runEvidence(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := runAudit(append([]string{"evidence"}, args...), &out, &errb)
	return code, out.String(), errb.String()
}

func readJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(b, v), path)
}

func TestAuditEvidence_Bundle(t *testing.T) {
	out := t.TempDir()
	code, stdout, stderr := runEvidence(t, "--audit", evidenceLog, "--jwks", evidenceJWKS, "--high-water", "18", "--out", out)
	require.Equal(t, exitVerified, code, "stdout=%s stderr=%s", stdout, stderr)

	names, err := os.ReadDir(out)
	require.NoError(t, err)
	var got []string
	for _, n := range names {
		got = append(got, n.Name())
	}
	assert.Equal(t, []string{"README.txt", "counts.json", "events.csv", "grants.csv", "grants.json",
		"manifest.json", "policies.json", "reviews.csv", "reviews.json", "summary.md", "verification.json"}, got)

	var ver struct {
		Verified, Complete, SignaturesChecked bool
		Events                                int
	}
	readJSONFile(t, filepath.Join(out, "verification.json"), &ver)
	assert.True(t, ver.Verified)
	assert.True(t, ver.Complete, "signatures checked and the high-water mark matches")
	assert.Equal(t, 18, ver.Events)

	var counts evidenceCounts
	readJSONFile(t, filepath.Join(out, "counts.json"), &counts)
	assert.Equal(t, 18, counts.Events)
	assert.Equal(t, map[string]int{"authorize": 7, "review_resolution": 3, "review_vote": 1, "redemption": 2,
		"execution": 2, "grant_create": 1, "grant_revoke": 1, "policy_update": 1}, counts.ByKind)
	assert.Equal(t, map[string]int{"allowed": 3, "denied": 1, "human_review": 3}, counts.ByDecision)

	var reviews []reviewRow
	readJSONFile(t, filepath.Join(out, "reviews.json"), &reviews)
	require.Len(t, reviews, 3)
	byAction := map[string]reviewRow{}
	for _, r := range reviews {
		byAction[r.ReviewedAction] = r
	}

	email := byAction["send_email"]
	assert.Equal(t, "approved", email.Outcome)
	assert.Equal(t, []string{"alice"}, email.Reviewers)
	assert.Equal(t, "true", email.ReviewerAuthenticated)
	assert.Equal(t, 1, email.ApprovalVotes)
	assert.Equal(t, []string{"allowed"}, email.Redemptions)
	assert.Equal(t, "succeeded", email.ExecutionStatus)
	assert.Equal(t, "sha256:mail-1", email.ExecutionOutputHash)
	require.Len(t, email.GrantIDs, 1)

	refund := byAction["refund_payment"]
	assert.Equal(t, "approved", refund.Outcome)
	assert.Equal(t, []string{"alice", "bob"}, refund.Reviewers)
	assert.Equal(t, 2, refund.ApprovalsRequired)
	assert.Equal(t, 2, refund.ApprovalVotes)
	assert.Equal(t, "failed", refund.ExecutionStatus)

	update := byAction["update_record"]
	assert.Equal(t, "denied", update.Outcome)
	assert.Equal(t, []string{"bob"}, update.Reviewers)
	assert.Empty(t, update.Redemptions)

	var grants []grantRow
	readJSONFile(t, filepath.Join(out, "grants.json"), &grants)
	require.Len(t, grants, 1)
	g := grants[0]
	assert.Equal(t, email.GrantIDs[0], g.GrantID)
	assert.Equal(t, "action", g.Scope)
	assert.Equal(t, "support_bot", g.Actor)
	assert.Equal(t, "send_email", g.Action)
	assert.Equal(t, "alice", g.GrantedBy)
	assert.NotEmpty(t, g.RevokedAt)
	assert.Equal(t, 1, g.Uses)

	var pol struct {
		Versions []policyRow
		Updates  []policyUpdateRow
	}
	readJSONFile(t, filepath.Join(out, "policies.json"), &pol)
	require.Len(t, pol.Versions, 2, "one digest before the update, one after")
	assert.Equal(t, 6, pol.Versions[0].Decisions)
	assert.Equal(t, 1, pol.Versions[1].Decisions)
	require.Len(t, pol.Updates, 1)
	assert.Contains(t, pol.Updates[0].Change, "replaced")

	// The CSVs parse and agree with the JSON.
	f, err := os.Open(filepath.Join(out, "reviews.csv"))
	require.NoError(t, err)
	rows, err := csv.NewReader(f).ReadAll()
	f.Close()
	require.NoError(t, err)
	assert.Len(t, rows, 4)
	f, err = os.Open(filepath.Join(out, "events.csv"))
	require.NoError(t, err)
	rows, err = csv.NewReader(f).ReadAll()
	f.Close()
	require.NoError(t, err)
	assert.Len(t, rows, 19)

	summary, err := os.ReadFile(filepath.Join(out, "summary.md"))
	require.NoError(t, err)
	assert.Contains(t, string(summary), "Verified and complete")
	assert.Contains(t, string(summary), "| refund_payment | approved | alice, bob | 2 of 2 |")

	// The manifest hashes every other file.
	var man struct {
		Files []struct{ File, SHA256 string }
	}
	readJSONFile(t, filepath.Join(out, "manifest.json"), &man)
	assert.Len(t, man.Files, 10)
}

func TestAuditEvidence_DeterministicZip(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.zip"), filepath.Join(dir, "b.zip")
	for _, p := range []string{a, b} {
		code, _, stderr := runEvidence(t, "--audit", evidenceLog, "--jwks", evidenceJWKS, "--out", p)
		require.Equal(t, exitVerified, code, stderr)
	}
	ab, err := os.ReadFile(a)
	require.NoError(t, err)
	bb, err := os.ReadFile(b)
	require.NoError(t, err)
	assert.Equal(t, ab, bb, "the same log and flags must give the same bytes")

	zr, err := zip.NewReader(bytes.NewReader(ab), int64(len(ab)))
	require.NoError(t, err)
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	assert.True(t, sort.StringsAreSorted(names))
	assert.Contains(t, names, "summary.md")
}

func TestAuditEvidence_EditedLogStillWritesBundleAndFails(t *testing.T) {
	raw, err := os.ReadFile(evidenceLog)
	require.NoError(t, err)
	// Flip the denied delete to allowed without re-signing.
	const from, to = `"decision":"denied","reason":"deletes are never allowed"`, `"decision":"allowed","reason":"deletes are never allowed"`
	require.True(t, strings.Contains(string(raw), from), "fixture changed; update the replacement")
	edited := strings.Replace(string(raw), from, to, 1)
	logPath := filepath.Join(t.TempDir(), "edited.jsonl")
	require.NoError(t, os.WriteFile(logPath, []byte(edited), 0o644))

	out := t.TempDir()
	code, stdout, _ := runEvidence(t, "--audit", logPath, "--jwks", evidenceJWKS, "--out", out)
	assert.Equal(t, exitFailed, code)
	assert.Contains(t, stdout, "Verification FAILED")
	var ver struct {
		Verified     bool
		FailureCount int `json:"failure_count"`
	}
	readJSONFile(t, filepath.Join(out, "verification.json"), &ver)
	assert.False(t, ver.Verified)
	summary, err := os.ReadFile(filepath.Join(out, "summary.md"))
	require.NoError(t, err)
	assert.Contains(t, string(summary), "**FAILED.**")
}

func TestAuditEvidence_WindowNarrowsReportsNotVerification(t *testing.T) {
	// Every fixture event shares one generation run; a window after the last
	// event reports nothing but still verifies the whole log.
	out := t.TempDir()
	code, _, stderr := runEvidence(t, "--audit", evidenceLog, "--jwks", evidenceJWKS,
		"--from", "2099-01-01T00:00:00Z", "--out", out)
	require.Equal(t, exitVerified, code, stderr)
	var counts evidenceCounts
	readJSONFile(t, filepath.Join(out, "counts.json"), &counts)
	assert.Equal(t, 0, counts.Events)
	var ver struct{ Events int }
	readJSONFile(t, filepath.Join(out, "verification.json"), &ver)
	assert.Equal(t, 18, ver.Events)
}

func TestAuditEvidence_UsageErrors(t *testing.T) {
	tmp := t.TempDir()
	cases := map[string][]string{
		"no audit":         {"--out", tmp, "--jwks", evidenceJWKS},
		"no out":           {"--audit", evidenceLog, "--jwks", evidenceJWKS},
		"no keys":          {"--audit", evidenceLog, "--out", tmp},
		"keys and no-sigs": {"--audit", evidenceLog, "--out", tmp, "--jwks", evidenceJWKS, "--no-signatures"},
		"bad from":         {"--audit", evidenceLog, "--out", tmp, "--no-signatures", "--from", "yesterday"},
		"from after to":    {"--audit", evidenceLog, "--out", tmp, "--no-signatures", "--from", "2026-12-02T00:00:00Z", "--to", "2026-12-01T00:00:00Z"},
		"positional":       {"--audit", evidenceLog, "--out", tmp, "--no-signatures", "extra"},
		"missing log":      {"--audit", filepath.Join(tmp, "nope.jsonl"), "--out", tmp, "--no-signatures"},
		"high-water+state": {"--audit", evidenceLog, "--out", tmp, "--no-signatures", "--high-water", "3", "--state", "x"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			code, _, _ := runEvidence(t, args...)
			assert.Equal(t, exitUsage, code)
		})
	}
}
