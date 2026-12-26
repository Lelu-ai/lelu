package audit

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// #250: decision_path is covered by the receipt signature and hash chain, while
// events without it canonicalize identically to legacy records.
func TestCanonicalReceiptDecisionPath_BackwardCompat(t *testing.T) {
	base := Event{
		Seq:       1,
		TraceID:   "trace-dp-1",
		Timestamp: time.Unix(1700000000, 0).UTC(),
		Actor:     "billing_bot",
		Action:    "refund_payment",
		Decision:  "human_review",
	}
	without, err := canonicalizeReceipt(base, "")
	if err != nil {
		t.Fatalf("canonicalize without decision_path: %v", err)
	}
	if strings.Contains(string(without), "decision_path") {
		t.Fatalf("event without decision_path must omit it for backward compatibility: %s", without)
	}

	withDP := base
	withDP.DecisionPath = &DecisionPath{
		MatchedRule:       "refund-high-value",
		ConfidenceSource:  ConfidenceSourceProviderSignal,
		MissingSignalMode: "review",
		Checks:            []string{"policy:review", "risk:review"},
	}
	with, err := canonicalizeReceipt(withDP, "")
	if err != nil {
		t.Fatalf("canonicalize with decision_path: %v", err)
	}
	if bytes.Equal(without, with) {
		t.Fatal("decision_path must change the canonical receipt bytes")
	}
	for _, want := range []string{
		`"decision_path":{`,
		`"matched_rule":"refund-high-value"`,
		`"confidence_source":"provider_signal"`,
		`"missing_signal_mode":"review"`,
		`"checks":["policy:review","risk:review"]`,
	} {
		if !strings.Contains(string(with), want) {
			t.Fatalf("canonical receipt missing %s: %s", want, with)
		}
	}
}

func TestVerifyChain_DecisionPathTamperEvident(t *testing.T) {
	key := testKey(t)
	kid, err := DeriveKeyID(&key.PublicKey)
	if err != nil {
		t.Fatalf("DeriveKeyID: %v", err)
	}

	events := []Event{
		{
			Actor:    "billing_bot",
			Action:   "read_invoice",
			Decision: "allowed",
			DecisionPath: &DecisionPath{
				MatchedRule:      "allow-reads",
				ConfidenceSource: ConfidenceSourceProviderSignal,
			},
		},
		{
			Actor:    "billing_bot",
			Action:   "refund_payment",
			Decision: "human_review",
			DecisionPath: &DecisionPath{
				MatchedRule:       "refund-review",
				ConfidenceSource:  ConfidenceSourceMissing,
				MissingSignalMode: "review",
				Checks:            []string{"missing_signal:review", "policy:review"},
			},
		},
		{
			Actor:    "billing_bot",
			Action:   "delete_account",
			Decision: "denied",
			// Legacy-shaped event without DecisionPath in the same chain.
		},
	}

	written := writeAndClose(t, key, kid, events)
	if bad := VerifyChain(written, &key.PublicKey, ""); bad != -1 {
		t.Fatalf("VerifyChain on untampered chain failed at index %d", bad)
	}

	clone := func(src []Event) []Event {
		raw, err := json.Marshal(src)
		if err != nil {
			t.Fatal(err)
		}
		var out []Event
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	cases := []struct {
		name   string
		mutate func([]Event)
		want   int
	}{
		{
			name:   "tamper matched_rule",
			mutate: func(es []Event) { es[1].DecisionPath.MatchedRule = "default" },
			want:   1,
		},
		{
			name:   "tamper confidence_source",
			mutate: func(es []Event) { es[1].DecisionPath.ConfidenceSource = ConfidenceSourceSelfReported },
			want:   1,
		},
		{
			name:   "tamper missing_signal_mode",
			mutate: func(es []Event) { es[1].DecisionPath.MissingSignalMode = "deny" },
			want:   1,
		},
		{
			name:   "tamper checks",
			mutate: func(es []Event) { es[1].DecisionPath.Checks = []string{"missing_signal:review"} },
			want:   1,
		},
		{
			name:   "strip decision_path",
			mutate: func(es []Event) { es[1].DecisionPath = nil },
			want:   1,
		},
		{
			name:   "inject decision_path on legacy event",
			mutate: func(es []Event) { es[2].DecisionPath = &DecisionPath{MatchedRule: "forged"} },
			want:   2,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tampered := clone(written)
			tc.mutate(tampered)
			if got := VerifyChain(tampered, &key.PublicKey, ""); got != tc.want {
				t.Fatalf("VerifyChain = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestDecisionPath_BackwardCompatibleUnmarshal(t *testing.T) {
	legacyJSON := `{"seq":1,"trace_id":"t-1","timestamp":"2026-01-01T00:00:00Z","actor":"bot","action":"read","decision":"allowed","latency_ms":1.2}`
	var e Event
	if err := json.Unmarshal([]byte(legacyJSON), &e); err != nil {
		t.Fatalf("unmarshal legacy event: %v", err)
	}
	if e.DecisionPath != nil {
		t.Fatalf("expected nil DecisionPath for legacy record, got %+v", e.DecisionPath)
	}
}
