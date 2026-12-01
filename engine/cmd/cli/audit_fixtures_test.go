package main

import (
	"bufio"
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

// TestRegenerateAuditFixtures rewrites testdata/audit from a fresh key. It is
// skipped unless LELU_UPDATE_AUDIT_FIXTURES=1, so the committed fixtures stay
// fixed and the verify tests run against the same bytes every time.
//
//	LELU_UPDATE_AUDIT_FIXTURES=1 go test ./cmd/cli -run TestRegenerateAuditFixtures
func TestRegenerateAuditFixtures(t *testing.T) {
	if os.Getenv("LELU_UPDATE_AUDIT_FIXTURES") != "1" {
		t.Skip("set LELU_UPDATE_AUDIT_FIXTURES=1 to regenerate")
	}
	dir := filepath.Join("testdata", "audit")
	if err := os.MkdirAll(dir, 0o755); err != nil {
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

	statePath := filepath.Join(dir, "chain-state.json")
	_ = os.Remove(statePath) // start a fresh chain, not continue the old fixture's
	buf := &bytes.Buffer{}
	w := audit.New(audit.Config{BatchSize: 1, FlushEvery: time.Hour, Sink: buf, StatePath: statePath})
	w.SetSigner(key, kid)
	actions := []string{"read_invoice", "send_email", "refund_payment", "delete_record", "read_invoice"}
	decisions := []string{"allowed", "human_review", "human_review", "denied", "allowed"}
	for i := range actions {
		w.Log(audit.Event{TenantID: "fixture", Actor: "billing-agent", Action: actions[i], Decision: decisions[i], Reason: "fixture"})
	}
	w.Close()

	var lines []string
	sc := bufio.NewScanner(buf)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if len(lines) != 5 {
		t.Fatalf("expected 5 events, got %d", len(lines))
	}

	jwks, _ := json.MarshalIndent(map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "use": "sig", "alg": "RS256", "kid": kid,
		"n": base64.RawURLEncoding.EncodeToString(key.PublicKey.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.PublicKey.E)).Bytes()),
	}}}, "", "  ")

	// Turn the denied delete into an allowed one: the edit an attacker would
	// most want to make.
	edited := append([]string{}, lines...)
	edited[3] = strings.Replace(edited[3], `"decision":"denied"`, `"decision":"allowed"`, 1)
	if edited[3] == lines[3] {
		t.Fatal("edit did not apply")
	}
	gap := append(append([]string{}, lines[:2]...), lines[3:]...)
	reordered := []string{lines[0], lines[2], lines[1], lines[3], lines[4]}

	write := func(name string, content []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	jsonl := func(ls []string) []byte { return []byte(strings.Join(ls, "\n") + "\n") }
	write("jwks.json", append(jwks, '\n'))
	write("valid.jsonl", jsonl(lines))
	write("edited.jsonl", jsonl(edited))
	write("gap.jsonl", jsonl(gap))
	write("reordered.jsonl", jsonl(reordered))
	write("truncated.jsonl", jsonl(lines[:3]))
}
