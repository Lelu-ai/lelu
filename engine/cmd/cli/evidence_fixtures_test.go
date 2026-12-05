package main

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/queue"
	"github.com/lelu-ai/lelu/engine/internal/server"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
)

const evidencePolicy = `version: "1.0"
rules:
  - id: no-deletes
    match: "delete_*"
    decision: deny
    reason: deletes are never allowed
  - id: email-reviewed
    match: send_email
    decision: human_review
    reason: outbound email needs a person
  - id: refunds-two-people
    match: refund_payment
    decision: human_review
    approvals_required: 2
    reason: refunds need two reviewers
  - id: record-changes-reviewed
    match: update_record
    decision: human_review
    reason: record changes need a person
  - id: reads
    match: "read_*"
    decision: allow
    reason: reads are fine
roles: {}
agent_scopes: {}
`

// TestRegenerateEvidenceFixtures writes testdata/evidence/ by running the real
// engine handler with two reviewer keys and sending it a full review
// workflow: allows, a deny, a review approved with a standing grant that is
// then used and revoked, a two-reviewer quorum, a denied review, redemptions,
// execution receipts and a policy update. Skipped unless
// LELU_UPDATE_EVIDENCE_FIXTURES=1.
//
//	LELU_UPDATE_EVIDENCE_FIXTURES=1 go test ./cmd/cli -run TestRegenerateEvidenceFixtures
func TestRegenerateEvidenceFixtures(t *testing.T) {
	if os.Getenv("LELU_UPDATE_EVIDENCE_FIXTURES") != "1" {
		t.Skip("set LELU_UPDATE_EVIDENCE_FIXTURES=1 to regenerate")
	}
	t.Setenv("LELU_DEV_INSECURE", "")
	t.Setenv("LELU_REVIEWER_KEYS", "alice:alice-secret-0123456789,bob:bob-secret-0123456789ab")
	for _, k := range []string{
		"RISK_ALLOW_THRESHOLD_LOW", "RISK_READONLY_THRESHOLD_LOW", "RISK_REVIEW_THRESHOLD_LOW",
		"RISK_ALLOW_THRESHOLD_MID", "RISK_READONLY_THRESHOLD_MID", "RISK_REVIEW_THRESHOLD_MID",
		"RISK_ALLOW_THRESHOLD_HIGH", "RISK_READONLY_THRESHOLD_HIGH", "RISK_REVIEW_THRESHOLD_HIGH",
		"RISK_CRITICALITY_HIGH_MIN", "RISK_CRITICALITY_MID_MIN", "RISK_HIGH_CRITICALITY_FLOOR",
		"RISK_UNVERIFIED_ACTOR_RELIABILITY", "LELU_MAX_GRANT_TTL", "LELU_REVIEW_ESCALATE_AFTER",
	} {
		t.Setenv(k, "")
	}
	dir := filepath.Join("testdata", "evidence")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	eval := evaluator.New()
	if err := eval.LoadPolicyBytes([]byte(evidencePolicy)); err != nil {
		t.Fatal(err)
	}

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	kid, err := audit.DeriveKeyID(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	buf := &bytes.Buffer{}
	w := audit.New(audit.Config{BatchSize: 1, FlushEvery: time.Hour, Sink: buf})
	w.SetSigner(key, kid)

	h, err := server.New(eval, tokens.New(tokens.Config{SigningKey: "fixture-key"}), confidence.New(), w,
		queue.NewInMemory(), "fixture-api-key-0123456789", server.ConfidenceConfig{AllowUnverifiedConfidence: true},
		server.EnforcementModeEnforce, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	policyFile := filepath.Join(t.TempDir(), "policy.yaml")
	if err := os.WriteFile(policyFile, []byte(evidencePolicy), 0o644); err != nil {
		t.Fatal(err)
	}
	h.SetPolicyPath(policyFile)
	// The full handler chain, with the API-key middleware, so review calls
	// carry the principal the queue checks.
	srv := httptest.NewServer(server.NewHTTPServer("", h).Handler)
	defer srv.Close()

	call := func(method, path, reviewer string, body any) map[string]any {
		t.Helper()
		var rd io.Reader
		switch b := body.(type) {
		case nil:
		case string:
			rd = bytes.NewReader([]byte(b))
		default:
			j, _ := json.Marshal(b)
			rd = bytes.NewReader(j)
		}
		req, _ := http.NewRequest(method, srv.URL+path, rd)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer fixture-api-key-0123456789")
		if reviewer != "" {
			req.Header.Set("X-Lelu-Reviewer-Key", reviewer)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		out := map[string]any{}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		if resp.StatusCode >= 300 {
			t.Fatalf("%s %s: status %d: %v", method, path, resp.StatusCode, out)
		}
		return out
	}
	const alice, bob = "alice-secret-0123456789", "bob-secret-0123456789ab"
	authorize := func(r map[string]any) map[string]any { return call("POST", "/v1/agent/authorize", "", r) }
	reviewID := func(d map[string]any) string {
		id, _ := d["review_id"].(string)
		if id == "" {
			t.Fatalf("expected a review, got %v", d)
		}
		return id
	}

	authorize(map[string]any{"actor": "support_bot", "action": "read_ticket", "confidence": 0.95})
	authorize(map[string]any{"actor": "cleanup_bot", "action": "delete_ticket", "confidence": 0.99})

	// A review approved with a standing grant, redeemed, executed; the grant
	// is then used once and revoked.
	email := map[string]any{"actor": "support_bot", "action": "send_email", "confidence": 0.95,
		"args": map[string]any{"to": "customer@example.com"}}
	emailReview := reviewID(authorize(email))
	approved := call("POST", "/v1/queue/"+emailReview+"/approve", alice,
		map[string]any{"note": "template reply", "scope": "action", "ttl_seconds": 3600})
	grant, _ := approved["grant"].(map[string]any)
	grantID, _ := grant["id"].(string)
	if grantID == "" {
		t.Fatalf("expected a grant, got %v", approved)
	}
	call("POST", "/v1/queue/"+emailReview+"/redeem", "", email)
	call("POST", "/v1/queue/"+emailReview+"/executed", "", map[string]any{"status": "succeeded", "output_hash": "sha256:mail-1"})
	byGrant := authorize(map[string]any{"actor": "support_bot", "action": "send_email", "confidence": 0.95,
		"args": map[string]any{"to": "other@example.com"}})
	if byGrant["allowed"] != true {
		t.Fatalf("expected the grant to allow the second email, got %v", byGrant)
	}
	call("DELETE", "/v1/grants/"+grantID, alice, nil)

	// A two-reviewer quorum, redeemed, with a failed execution.
	refund := map[string]any{"actor": "billing_bot", "action": "refund_payment", "confidence": 0.95,
		"args": map[string]any{"amount": 120}}
	refundReview := reviewID(authorize(refund))
	call("POST", "/v1/queue/"+refundReview+"/approve", alice, map[string]any{"note": "amount checked"})
	call("POST", "/v1/queue/"+refundReview+"/approve", bob, map[string]any{"note": "second look ok"})
	call("POST", "/v1/queue/"+refundReview+"/redeem", "", refund)
	call("POST", "/v1/queue/"+refundReview+"/executed", "", map[string]any{"status": "failed", "error": "card declined"})

	// A denied review.
	update := map[string]any{"actor": "support_bot", "action": "update_record", "confidence": 0.95}
	updateReview := reviewID(authorize(update))
	call("POST", "/v1/queue/"+updateReview+"/deny", bob, map[string]any{"note": "wrong customer"})

	// A policy update, then a decision under the new policy.
	call("PUT", "/v1/policy", "", evidencePolicy+"# tightened\n")
	authorize(map[string]any{"actor": "support_bot", "action": "read_ticket", "confidence": 0.96})
	w.Close()

	if err := os.WriteFile(filepath.Join(dir, "audit.jsonl"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	jwks, _ := json.MarshalIndent(map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "use": "sig", "alg": "RS256", "kid": kid,
		"n": base64.RawURLEncoding.EncodeToString(key.PublicKey.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.PublicKey.E)).Bytes()),
	}}}, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "jwks.json"), append(jwks, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}
