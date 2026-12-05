package main

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/audit"
)

// TestAuditVerify_PayloadModes writes a log in each LELU_AUDIT_PAYLOAD_MODE
// and checks that `lelu-cli audit verify` certifies it: redaction happens
// before signing, so the receipts cover what is stored.
func TestAuditVerify_PayloadModes(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	kid, err := audit.DeriveKeyID(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	jwks, _ := json.Marshal(map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "kid": kid,
		"n": base64.RawURLEncoding.EncodeToString(key.PublicKey.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.PublicKey.E)).Bytes()),
	}}})
	jwksPath := filepath.Join(dir, "jwks.json")
	if err := os.WriteFile(jwksPath, jwks, 0o600); err != nil {
		t.Fatal(err)
	}

	for _, mode := range []string{"full", "redact", "hash"} {
		t.Run(mode, func(t *testing.T) {
			pol, err := audit.NewPayloadPolicy(mode, "")
			if err != nil {
				t.Fatal(err)
			}
			statePath := filepath.Join(dir, mode+"-state.json")
			buf := &bytes.Buffer{}
			w := audit.New(audit.Config{BatchSize: 2, FlushEvery: time.Hour, Sink: buf, StatePath: statePath, Payload: pol})
			w.SetSigner(key, kid)
			w.Log(audit.Event{
				Actor: "billing-agent", Action: "refund", Decision: "denied",
				Resource: map[string]string{"customer_email": "a@example.com", "order": "o-1"},
				Args:     map[string]any{"token": "lelu_sk_abc_secret", "amount": 12.5},
				Reason:   `prompt injection detected in args: "ignore previous instructions"`,
			})
			w.Log(audit.Event{Actor: "reviewer:bob", Action: "review:approve", Decision: "allowed",
				Resource: map[string]string{"review_id": "r1"}, EngineResource: true, Reason: "ok"})
			w.Log(audit.Event{Actor: "billing-agent", Action: "read", Decision: "allowed"})
			w.Close()

			logPath := filepath.Join(dir, mode+".jsonl")
			if err := os.WriteFile(logPath, buf.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}
			if mode != "full" && strings.Contains(buf.String(), "lelu_sk_abc_secret") {
				t.Fatalf("%s-mode log contains a secret:\n%s", mode, buf.String())
			}
			code, out, errOut := runVerify(t, logPath, "--jwks", jwksPath, "--state", statePath)
			if code != exitVerified || !strings.Contains(out, "Result: VERIFIED and complete") {
				t.Fatalf("verify exit %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
			}
		})
	}
}
