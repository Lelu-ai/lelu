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

func TestDecisionPath_SignedAndTamperEvident(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	var buf bytes.Buffer
	w := New(Config{
		Sink:        &buf,
		SigningKey:  priv,
		KeyID:       "test-kid",
		FlushEvery:  time.Millisecond,
		BatchSize:   1,
	})
	w.Log(Event{
		TraceID:  "tr-dp-1",
		Actor:    "triage",
		Action:   "delete_user",
		Decision: "denied",
		Reason:   "blocked by rule",
		DecisionPath: &DecisionPath{
			MatchedRule:      "cloud-deny-delete",
			ConfidenceSource: "provider_signal",
			Checks:           []string{"rule:cloud-deny-delete"},
		},
	})
	w.Log(Event{
		TraceID:  "tr-dp-2",
		Actor:    "triage",
		Action:   "get_user",
		Decision: "allowed",
		Reason:   "missing signal fallback",
		DecisionPath: &DecisionPath{
			MatchedRule:       "default",
			ConfidenceSource:  "missing",
			MissingSignalMode: "review",
			Checks:            []string{"missing_signal:review", "grant:allow"},
		},
	})
	w.Close()

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 events, got %d", len(lines))
	}
	var events []Event
	for _, ln := range lines {
		var ev Event
		if err := json.Unmarshal([]byte(ln), &ev); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		events = append(events, ev)
	}

	keys := KeySet{"test-kid": &priv.PublicKey}
	rep := VerifyLog(events, keys, VerifyOptions{})
	if rep.FailureCount != 0 {
		t.Fatalf("expected 0 verification failures, got %d (%+v)", rep.FailureCount, rep.Failures)
	}

	// Tampering with DecisionPath must break signature verification.
	events[0].DecisionPath.ConfidenceSource = "missing"
	tampered := VerifyLog(events, keys, VerifyOptions{})
	if tampered.FailureCount == 0 {
		t.Fatalf("expected verification failure when DecisionPath is tampered")
	}
}
