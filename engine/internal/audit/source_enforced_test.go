package audit

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// #478: imported compliance events carry source and enforced:false in the
// signed receipt, while existing enforced events (empty source, nil enforced)
// canonicalize and serialize identically to before.
func TestCanonicalReceiptSourceAndEnforced(t *testing.T) {
	base := Event{
		Seq:       1,
		TraceID:   "trace-1",
		Timestamp: time.Unix(1700000000, 0).UTC(),
		Actor:     "billing_bot",
		Action:    "refund_payment",
		Decision:  "allowed",
	}

	if !base.IsEnforced() {
		t.Fatal("event with nil Enforced must be treated as enforced for backward compatibility")
	}

	rawJSON, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawJSON), `"source"`) || strings.Contains(string(rawJSON), `"enforced"`) {
		t.Fatalf("enforced event must omit source and enforced fields: %s", rawJSON)
	}

	without, err := canonicalizeReceipt(base, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(without), `"source"`) || strings.Contains(string(without), `"enforced"`) {
		t.Fatalf("enforced event receipt must omit source and enforced for backward compatibility: %s", without)
	}

	imported := base
	imported.Decision = "observed"
	imported.Source = SourceClaudeCompliance
	imported.Enforced = BoolPtr(false)

	if imported.IsEnforced() {
		t.Fatal("event with Enforced=false must report IsEnforced() == false")
	}

	stored, err := storedForm(imported)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Source != SourceClaudeCompliance || stored.Enforced == nil || *stored.Enforced {
		t.Fatalf("storedForm lost source/enforced: %+v", stored)
	}

	with, err := canonicalizeReceipt(stored, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(with), `"source":"claude_compliance"`) || !strings.Contains(string(with), `"enforced":false`) {
		t.Fatalf("source and enforced:false must be covered by the receipt: %s", with)
	}

	// Flipping enforced from false to nil (attempting to forge an enforced decision)
	// must change the canonical receipt and fail chain verification.
	forged := stored
	forged.Enforced = nil
	forgedBytes, err := canonicalizeReceipt(forged, "")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(with, forgedBytes) {
		t.Fatal("clearing enforced must change the canonical receipt")
	}
}

func TestVerifyChain_ImportedComplianceEventDetectsForgery(t *testing.T) {
	key := testKey(t)
	kid, err := DeriveKeyID(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}

	events := []Event{
		{
			Actor:    "billing_bot",
			Action:   "refund_payment",
			Decision: "allowed",
		},
		{
			Actor:    "alice@acme.com",
			Action:   "stripe_refund",
			Decision: "observed",
			Source:   SourceChatGPTEnterprise,
			Enforced: BoolPtr(false),
		},
	}

	written := writeAndClose(t, key, kid, events)
	if bad := VerifyChain(written, &key.PublicKey, ""); bad != -1 {
		t.Fatalf("untampered mixed chain failed at index %d", bad)
	}
	if !written[0].IsEnforced() {
		t.Fatal("first event should remain enforced")
	}
	if written[1].IsEnforced() || written[1].Source != SourceChatGPTEnterprise {
		t.Fatalf("second event should be non-enforced chatgpt_enterprise, got %+v", written[1])
	}

	// Attempting to pass off an imported event as enforced must break the signature.
	written[1].Enforced = BoolPtr(true)
	if bad := VerifyChain(written, &key.PublicKey, ""); bad != 1 {
		t.Fatalf("expected signature failure at index 1 after tampering enforced, got %d", bad)
	}
}
