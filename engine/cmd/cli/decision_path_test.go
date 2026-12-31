package main

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
)

func writeSignedDecisionPathLog(t *testing.T, events []audit.Event) (logPath, jwksPath string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	kid, err := audit.DeriveKeyID(&key.PublicKey)
	require.NoError(t, err)

	dir := t.TempDir()
	logPath = filepath.Join(dir, "audit.jsonl")
	f, err := os.Create(logPath)
	require.NoError(t, err)

	w := audit.New(audit.Config{BatchSize: 1, FlushEvery: time.Hour, Sink: f})
	w.SetSigner(key, kid)
	for _, e := range events {
		w.Log(e)
	}
	w.Close()
	require.NoError(t, f.Close())

	jwksDoc := map[string]any{
		"keys": []map[string]any{{
			"kty": "RSA",
			"kid": kid,
			"n":   base64.RawURLEncoding.EncodeToString(key.PublicKey.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.PublicKey.E)).Bytes()),
		}},
	}
	jb, err := json.Marshal(jwksDoc)
	require.NoError(t, err)
	jwksPath = filepath.Join(dir, "jwks.json")
	require.NoError(t, os.WriteFile(jwksPath, jb, 0o600))
	return logPath, jwksPath
}

func TestAuditEvidence_DecisionPathCSVColumnOrdering(t *testing.T) {
	logPath, jwksPath := writeSignedDecisionPathLog(t, []audit.Event{
		{
			TenantID:              "t1",
			Actor:                 "billing_bot",
			Action:                "refund_payment",
			Decision:              "human_review",
			Reason:                "refunds need review",
			ConfidenceScore:       0,
			ProviderSignalPresent: false,
			DecisionPath: &audit.DecisionPath{
				MatchedRule:       "refund-review",
				ConfidenceSource:  audit.ConfidenceSourceMissing,
				MissingSignalMode: "review",
				Checks:            []string{"missing_signal:review", "policy:review"},
			},
		},
		{
			TenantID: "t1",
			Actor:    "billing_bot",
			Action:   "legacy_action",
			Decision: "denied",
			Reason:   "legacy record without decision_path",
			Guidance: "Open a pull request instead.",
		},
	})

	outDir := t.TempDir()
	code, stdout, stderr := runEvidence(t, "--audit", logPath, "--jwks", jwksPath, "--high-water", "2", "--out", outDir)
	require.Equal(t, exitVerified, code, "stdout=%s stderr=%s", stdout, stderr)

	f, err := os.Open(filepath.Join(outDir, "events.csv"))
	require.NoError(t, err)
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 3)

	// CRITICAL: origin stays at its existing index (14) and the 4 new
	// decision_path columns are appended right after origin.
	wantHeader := []string{
		"seq", "timestamp", "kind", "tenant_id", "actor", "actor_verified", "action",
		"decision", "reason", "confidence", "provider_signal_present", "policy_digest",
		"input_hash", "trace_id", "origin",
		"matched_rule", "confidence_source", "missing_signal_mode", "decision_checks", "guidance", "shadow_mode", "review_id",
	}
	assert.Equal(t, wantHeader, rows[0])
	assert.Equal(t, "origin", rows[0][14])

	// Row 1: has DecisionPath
	assert.Equal(t, "caller", rows[1][14])
	assert.Equal(t, "refund-review", rows[1][15])
	assert.Equal(t, "missing", rows[1][16])
	assert.Equal(t, "review", rows[1][17])
	assert.Equal(t, "missing_signal:review;policy:review", rows[1][18])

	// Row 2: legacy event without DecisionPath -> 4 empty trailing columns
	assert.Equal(t, "caller", rows[2][14])
	assert.Equal(t, "", rows[2][15])
	assert.Equal(t, "", rows[2][16])
	assert.Equal(t, "", rows[2][17])
	assert.Equal(t, "", rows[2][18])

	// guidance comes last, and is empty when the rule gave none.
	assert.Equal(t, "", rows[1][19])
	assert.Equal(t, "Open a pull request instead.", rows[2][19])

	// summary.md includes decision path breakdown
	summary, err := os.ReadFile(filepath.Join(outDir, "summary.md"))
	require.NoError(t, err)
	assert.Contains(t, string(summary), "### Decision paths")
	assert.Contains(t, string(summary), "| refund-review | 1 |")
	assert.Contains(t, string(summary), "| missing_signal:review | 1 |")
}

func TestAuditVerify_DecisionPathSummaryAndTamperDetection(t *testing.T) {
	logPath, jwksPath := writeSignedDecisionPathLog(t, []audit.Event{
		{
			Actor:    "billing_bot",
			Action:   "read_invoice",
			Decision: "allowed",
			DecisionPath: &audit.DecisionPath{
				MatchedRule:      "allow-read",
				ConfidenceSource: audit.ConfidenceSourceProviderSignal,
			},
		},
		{
			Actor:    "billing_bot",
			Action:   "send_email",
			Decision: "denied",
			DecisionPath: &audit.DecisionPath{
				Checks: []string{"injection:deny"},
			},
		},
	})

	code, out, errOut := runVerify(t, logPath, "--jwks", jwksPath, "--high-water", "2")
	require.Equal(t, exitVerified, code, "stdout=%s stderr=%s", out, errOut)
	assert.Contains(t, out, "Decision paths: 2 event(s)")
	assert.Contains(t, out, "provider_signal=1")
	assert.Contains(t, out, "allow-read=1")
	assert.Contains(t, out, "injection:deny=1")

	code, jsonOut, _ := runVerify(t, logPath, "--jwks", jwksPath, "--json")
	require.Equal(t, exitVerified, code)
	var rep struct {
		Verified      bool                 `json:"verified"`
		DecisionPaths *decisionPathSummary `json:"decision_paths"`
	}
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &rep))
	assert.True(t, rep.Verified)
	require.NotNil(t, rep.DecisionPaths)
	assert.Equal(t, 2, rep.DecisionPaths.Events)
	assert.Equal(t, 1, rep.DecisionPaths.ByConfidenceSource["provider_signal"])
	assert.Equal(t, 1, rep.DecisionPaths.ByCheck["injection:deny"])

	// Tamper with decision_path.matched_rule and verify detection.
	raw, err := os.ReadFile(logPath)
	require.NoError(t, err)
	tampered := bytes.Replace(raw, []byte(`"matched_rule":"allow-read"`), []byte(`"matched_rule":"default"`), 1)
	require.NotEqual(t, string(raw), string(tampered))
	tamperedPath := filepath.Join(t.TempDir(), "tampered.jsonl")
	require.NoError(t, os.WriteFile(tamperedPath, tampered, 0o600))

	code, out, _ = runVerify(t, tamperedPath, "--jwks", jwksPath)
	assert.Equal(t, exitFailed, code)
	assert.True(t, strings.Contains(out, "signature does not match"))
}

// #418: a denial the engine only recorded must not read as an enforced one.
func TestAuditEvidence_ShadowModeDecisions(t *testing.T) {
	logPath, jwksPath := writeSignedDecisionPathLog(t, []audit.Event{
		{Actor: "bot", Action: "purge", Decision: "denied", ShadowMode: true},
		{Actor: "bot", Action: "send", Decision: "human_review", ReviewID: "rev-1"},
	})
	outDir := t.TempDir()
	code, stdout, stderr := runEvidence(t, "--audit", logPath, "--jwks", jwksPath, "--high-water", "2", "--out", outDir)
	require.Equal(t, exitVerified, code, "stdout=%s stderr=%s", stdout, stderr)

	f, err := os.Open(filepath.Join(outDir, "events.csv"))
	require.NoError(t, err)
	defer f.Close()
	rows, err := csv.NewReader(f).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 3)
	n := len(rows[0])
	assert.Equal(t, []string{"shadow_mode", "review_id"}, rows[0][n-2:])
	assert.Equal(t, []string{"true", ""}, rows[1][n-2:])
	assert.Equal(t, []string{"false", "rev-1"}, rows[2][n-2:])

	summary, err := os.ReadFile(filepath.Join(outDir, "summary.md"))
	require.NoError(t, err)
	assert.Contains(t, string(summary), "1 of the authorize decisions were made in shadow mode")
}
