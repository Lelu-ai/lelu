package audit

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// #378: confidence_source is covered by the receipt signature, and events
// without it canonicalize exactly as before.
func TestCanonicalReceiptConfidenceSource(t *testing.T) {
	event := Event{Seq: 1, TraceID: "trace-1", Timestamp: time.Unix(1, 0).UTC(), Actor: "agent", Action: "send", Decision: "allowed"}
	without, err := canonicalizeReceipt(event, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(without), "confidence_source") {
		t.Fatalf("an event without a source must canonicalize as before: %s", without)
	}

	event.ConfidenceSource = "consistency"
	with, err := canonicalizeReceipt(event, "")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(without, with) || !strings.Contains(string(with), `"confidence_source":"consistency"`) {
		t.Fatalf("confidence_source must be covered by the receipt: %s", with)
	}
}
