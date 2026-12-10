package audit

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"sync"
	"testing"
	"time"
)

// Fuzz tests for audit chain verification (#148). The property: a signed chain
// that has been changed in any way that alters what was signed, the signature
// itself, or the chain links must never verify, through either VerifyChain or
// VerifyLog.

var (
	fuzzChainOnce sync.Once
	fuzzChainJSON []byte
	fuzzChain     []Event
)

// fuzzSignedChain returns a small signed chain and its JSONL encoding, built
// once per test binary: signing is the slow part.
func fuzzSignedChain(t *testing.T) ([]Event, []byte) {
	t.Helper()
	fuzzChainOnce.Do(func() {
		key := testKey(t)
		ts := time.Date(2026, 1, 2, 3, 4, 5, 6000, time.UTC)
		in := []Event{
			{TenantID: "t1", TraceID: "tr-1", Timestamp: ts, Actor: "invoice_bot", Action: "view_invoices", Decision: "allowed", Reason: "ok", ConfidenceScore: 0.97, InputHash: "aa", OutputHash: "bb", PolicyDigest: "cc", LatencyMS: 1.5},
			{TenantID: "t1", TraceID: "tr-2", Timestamp: ts.Add(time.Second), Actor: "invoice_bot", Action: "approve_refunds", Resource: map[string]string{"invoice": "INV-1", "amount": "40"}, Decision: "human_review", Reason: "needs review", ActorVerified: true, ProviderSignalPresent: true},
			{TenantID: "t1", TraceID: "tr-3", Timestamp: ts.Add(2 * time.Second), Actor: "invoice_bot", Action: "delete_invoices", Decision: "denied", Reason: "denied by policy", DowngradedScope: "read_only", ExternalEvidenceRef: "ref", ExternalEvidenceReceiptDigest: "dig"},
		}
		buf := &bytes.Buffer{}
		w := New(Config{BatchSize: 1, FlushEvery: time.Hour, Sink: buf})
		w.SetSigner(key, "kid-1")
		for _, e := range in {
			w.Log(e)
		}
		w.Close()
		fuzzChainJSON = append([]byte(nil), buf.Bytes()...)
		events, err := decodeChain(fuzzChainJSON)
		if err != nil || len(events) != len(in) {
			panic("fuzz chain did not round-trip")
		}
		fuzzChain = events
	})
	return fuzzChain, fuzzChainJSON
}

// decodeChain reads a JSONL log one line per event, as the CLI verifier does.
// A non-empty line that is not an event is an error: the log is rejected
// before verification.
func decodeChain(data []byte) ([]Event, error) {
	var out []Event
	for _, line := range bytes.Split(data, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var e Event
		if err := json.Unmarshal(line, &e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

// signedView is what verification actually binds for one event: the canonical
// receipt (which embeds PrevHash) and the decoded signature bytes. Two chains
// with equal views are the same chain; any other difference (the kid, JSON
// whitespace or key spelling, base64 padding bits that decode to the same
// signature) is not tampering with what was signed.
func signedView(events []Event) ([][]byte, bool) {
	var view [][]byte
	for _, e := range events {
		core, err := canonicalizeReceipt(e, e.PrevHash)
		if err != nil {
			return nil, false
		}
		sig, err := base64.RawURLEncoding.DecodeString(e.Signature)
		if err != nil {
			return nil, false
		}
		view = append(view, core, sig)
	}
	return view, true
}

func sameView(a, b [][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !bytes.Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}

func assertChainRejected(t *testing.T, original, tampered []Event, what string) {
	t.Helper()
	ov, _ := signedView(original)
	if tv, ok := signedView(tampered); ok && sameView(ov, tv) {
		return // nothing signed changed
	}
	key := testKey(t)
	// With the writer's high-water mark, VerifyLog must never call a changed
	// chain both valid and complete. That covers events cut from the tail,
	// which no link check can see (see VerifyChain).
	rep := VerifyLog(tampered, KeySet{"kid-1": &key.PublicKey}, VerifyOptions{HighWater: uint64(len(original)), HighWaterKnown: true})
	if rep.FirstInvalidIndex == -1 && rep.Complete() {
		t.Fatalf("%s: tampered chain verified as valid and complete: %+v", what, rep)
	}
	// With nothing removed, the link and signature checks alone must catch it.
	if len(tampered) >= len(original) {
		if idx := VerifyChain(tampered, &key.PublicKey, ""); idx == -1 {
			t.Fatalf("%s: tampered chain verified with VerifyChain", what)
		}
		if rep := VerifyLog(tampered, KeySet{"kid-1": &key.PublicKey}, VerifyOptions{}); rep.FirstInvalidIndex == -1 {
			t.Fatalf("%s: tampered chain verified with VerifyLog: %+v", what, rep)
		}
	}
}

// FuzzVerifyChainByteFlip flips bytes of the serialized log.
func FuzzVerifyChainByteFlip(f *testing.F) {
	f.Add(uint(0), byte(1))
	f.Add(uint(10), byte(0x20))
	f.Add(uint(200), byte(0x01))
	f.Add(uint(400), byte(0x80))
	f.Add(uint(1000), byte(0xff))
	f.Add(uint(1500), byte(0x02))
	f.Add(uint(0), byte('&')) // first line no longer JSON: the head event is lost

	f.Fuzz(func(t *testing.T, pos uint, xor byte) {
		original, data := fuzzSignedChain(t)
		if xor == 0 || len(data) == 0 {
			return
		}
		mutated := append([]byte(nil), data...)
		mutated[pos%uint(len(mutated))] ^= xor

		tampered, err := decodeChain(mutated)
		if err != nil {
			return // an unparseable log is rejected before verification
		}
		assertChainRejected(t, original, tampered, "byte flip")
	})
}

// FuzzVerifyChainFieldEdit rewrites one field of one event, or removes,
// duplicates or swaps events.
func FuzzVerifyChainFieldEdit(f *testing.F) {
	f.Add(uint8(0), uint8(0), "rewritten")
	f.Add(uint8(1), uint8(3), "allowed")
	f.Add(uint8(2), uint8(5), "")
	f.Add(uint8(1), uint8(9), "9")
	f.Add(uint8(0), uint8(14), "")
	f.Add(uint8(2), uint8(15), "")
	f.Add(uint8(1), uint8(16), "")
	f.Add(uint8(2), uint8(14), "0") // tail event removed: only the high-water mark shows it

	f.Fuzz(func(t *testing.T, idx, field uint8, value string) {
		original, _ := fuzzSignedChain(t)
		tampered := make([]Event, len(original))
		for i, e := range original {
			e.Resource = cloneMap(e.Resource)
			tampered[i] = e
		}
		i := int(idx) % len(tampered)
		e := &tampered[i]
		switch field % 17 {
		case 0:
			e.Reason = value
		case 1:
			e.Actor = value
		case 2:
			e.Action = value
		case 3:
			e.Decision = value
		case 4:
			e.TenantID = value
		case 5:
			e.PrevHash = value
		case 6:
			e.Signature = value
		case 7:
			if e.Resource == nil {
				e.Resource = map[string]string{}
			}
			e.Resource["k"] = value
		case 8:
			e.InputHash = value
		case 9:
			e.Seq += uint64(len(value)) + 1
		case 10:
			e.Timestamp = e.Timestamp.Add(time.Duration(len(value)+1) * time.Nanosecond)
		case 11:
			e.ConfidenceScore += float64(len(value)+1) / 1000
		case 12:
			e.ActorVerified = !e.ActorVerified
		case 13:
			e.PayloadKeys = append(e.PayloadKeys, value)
		case 14: // remove an event
			tampered = append(tampered[:i], tampered[i+1:]...)
		case 15: // duplicate an event
			tampered = append(tampered[:i+1], tampered[i:]...)
		case 16: // swap with the next event
			j := (i + 1) % len(tampered)
			tampered[i], tampered[j] = tampered[j], tampered[i]
		}
		assertChainRejected(t, original, tampered, "field edit")
	})
}

func cloneMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
