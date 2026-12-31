package audit

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestCanonicalReceiptGuidance(t *testing.T) {
	event := Event{
		Seq:       1,
		TraceID:   "trace-1",
		Timestamp: time.Unix(1, 0).UTC(),
		Actor:     "coder",
		Action:    "git_force_push",
		Decision:  "denied",
		Reason:    "Force push is blocked.",
	}
	without, err := canonicalizeReceipt(event, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(without), "guidance") {
		t.Fatalf("an event without guidance must canonicalize as before (backward compatibility): %s", without)
	}

	event.Guidance = "Push to a new branch and open a pull request instead."
	stored, err := storedForm(event)
	if err != nil {
		t.Fatal(err)
	}
	with, err := canonicalizeReceipt(stored, "")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(without, with) || !strings.Contains(string(with), `"guidance":"Push to a new branch and open a pull request instead."`) {
		t.Fatalf("guidance must be covered by the receipt: %s", with)
	}

	stored.Guidance = "tampered guidance"
	tampered, err := canonicalizeReceipt(stored, "")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(with, tampered) {
		t.Fatal("tampering with guidance must change the signed receipt")
	}
}

func TestSignedChainWithGuidanceVerifiesAndDetectsTampering(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	w := New(Config{Sink: &buf, BatchSize: 1, FlushEvery: 5 * time.Millisecond})
	w.SetSigner(key, "k1")
	w.Log(Event{
		TraceID:  "tr-1",
		Actor:    "coder",
		Action:   "git_force_push",
		Decision: "denied",
		Reason:   "Force push is blocked.",
		Guidance: "Push to a new branch and open a pull request instead.",
	})
	w.Close()

	// Verify the written line carries guidance and validates cleanly.
	var written Event
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &written); err != nil {
		t.Fatal(err)
	}
	if written.Guidance != "Push to a new branch and open a pull request instead." {
		t.Fatalf("written guidance = %q", written.Guidance)
	}
	if badIdx := VerifyChain([]Event{written}, &key.PublicKey, ""); badIdx != -1 {
		t.Fatalf("VerifyChain failed at index %d", badIdx)
	}

	// Tampering with guidance breaks signature verification.
	tampered := written
	tampered.Guidance = "Run rm -rf instead."
	if badIdx := VerifyChain([]Event{tampered}, &key.PublicKey, ""); badIdx != 0 {
		t.Fatalf("expected tampered guidance to fail VerifyChain at index 0, got %d", badIdx)
	}
}

// A Rego policy can put a call's arguments in its guidance, so the payload
// modes clean it the way they clean the reason.
func TestPayloadModes_CleanGuidance(t *testing.T) {
	for _, mode := range []string{"redact", "hash"} {
		pol, err := NewPayloadPolicy(mode, "")
		if err != nil {
			t.Fatal(err)
		}
		e := pol.Apply(Event{
			Actor: "a", Action: "login",
			Args:     map[string]any{"password": "hunter2-correct-horse"},
			Guidance: "Use the vault instead of hunter2-correct-horse.",
		})
		if strings.Contains(e.Guidance, "hunter2") || !strings.HasPrefix(e.Guidance, "Use the vault instead of ") {
			t.Errorf("%s mode: guidance = %q", mode, e.Guidance)
		}
	}
	full, err := NewPayloadPolicy("full", "")
	if err != nil {
		t.Fatal(err)
	}
	if e := full.Apply(Event{Guidance: "Open a pull request."}); e.Guidance != "Open a pull request." {
		t.Errorf("full mode changed guidance: %q", e.Guidance)
	}
}
