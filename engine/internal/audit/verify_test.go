package audit

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"strings"
	"testing"
)

func signedEvents(t *testing.T, n int) ([]Event, KeySet) {
	t.Helper()
	key := testKey(t)
	in := make([]Event, n)
	for i := range in {
		in[i] = Event{Actor: "bot", Action: "act", Decision: "allowed"}
	}
	return writeAndClose(t, key, "kid-1", in), KeySet{"kid-1": &key.PublicKey}
}

func reasonsAt(rep ChainReport, index int) []string {
	for _, f := range rep.Failures {
		if f.Index == index {
			return f.Reasons
		}
	}
	return nil
}

func hasReason(reasons []string, want string) bool {
	for _, r := range reasons {
		if r == want {
			return true
		}
	}
	return false
}

func TestVerifyLog_ValidChainIsComplete(t *testing.T) {
	events, keys := signedEvents(t, 5)
	rep := VerifyLog(events, keys, VerifyOptions{HighWater: 5, HighWaterKnown: true})
	if rep.FailureCount != 0 || rep.FirstInvalidIndex != -1 {
		t.Fatalf("valid chain reported failures: %+v", rep.Failures)
	}
	if !rep.Complete() {
		t.Fatalf("valid, whole chain must be Complete(): %+v", rep)
	}
}

func TestVerifyLog_EditedEvent(t *testing.T) {
	events, keys := signedEvents(t, 5)
	events[2].Reason = "rewritten after the fact"
	rep := VerifyLog(events, keys, VerifyOptions{})
	if rep.FirstInvalidIndex != 2 {
		t.Fatalf("first invalid index = %d, want 2", rep.FirstInvalidIndex)
	}
	if !hasReason(reasonsAt(rep, 2), ReasonBadSignature) {
		t.Fatalf("edited event not reported as bad_signature: %+v", rep.Failures)
	}
	// The edit changes the event's chain hash, so the next link breaks too.
	if !hasReason(reasonsAt(rep, 3), ReasonBrokenLink) {
		t.Fatalf("event after the edit should report a broken link: %+v", rep.Failures)
	}
	// Resynchronization: nothing after that is blamed.
	if rep.FailureCount != 2 {
		t.Fatalf("failure count = %d, want 2 (edit + following link)", rep.FailureCount)
	}
}

func TestVerifyLog_RemovedEvent(t *testing.T) {
	events, keys := signedEvents(t, 5)
	tampered := append(append([]Event{}, events[:2]...), events[3:]...)
	rep := VerifyLog(tampered, keys, VerifyOptions{})
	if !hasReason(reasonsAt(rep, 2), ReasonBrokenLink) || rep.FailureCount != 1 {
		t.Fatalf("removal must produce exactly one broken link at index 2: %+v", rep.Failures)
	}
	if rep.Missing != 1 || len(rep.Gaps) != 1 || rep.Gaps[0].After != 2 || rep.Gaps[0].Before != 4 {
		t.Fatalf("expected one gap between seq 2 and 4, got %+v (missing %d)", rep.Gaps, rep.Missing)
	}
}

func TestVerifyLog_SwappedEvents(t *testing.T) {
	events, keys := signedEvents(t, 5)
	events[1], events[2] = events[2], events[1]
	rep := VerifyLog(events, keys, VerifyOptions{})
	if len(rep.OutOfOrder) != 1 || rep.OutOfOrder[0].Index != 2 {
		t.Fatalf("expected one out-of-order event at index 2, got %+v", rep.OutOfOrder)
	}
	// Reordering is not loss: no sequence number is actually absent.
	if rep.Missing != 0 {
		t.Fatalf("a swap must not be reported as missing events (missing=%d)", rep.Missing)
	}
	if rep.FailureCount == 0 {
		t.Fatal("a swap must break the chain")
	}
	if rep.Complete() {
		t.Fatal("a reordered log must not be Complete()")
	}
}

func TestVerifyLog_Truncation(t *testing.T) {
	events, keys := signedEvents(t, 5)
	rep := VerifyLog(events[:3], keys, VerifyOptions{HighWater: 5, HighWaterKnown: true})
	if rep.FailureCount != 0 {
		t.Fatalf("truncating the tail leaves every remaining link valid; got %+v", rep.Failures)
	}
	if rep.Truncated != 2 {
		t.Fatalf("truncated = %d, want 2", rep.Truncated)
	}
	if rep.Complete() {
		t.Fatal("a truncated log must not be Complete()")
	}
}

func TestVerifyLog_HeadRemoved(t *testing.T) {
	events, keys := signedEvents(t, 5)
	rep := VerifyLog(events[2:], keys, VerifyOptions{})
	if rep.HeadMissing != 2 {
		t.Fatalf("head missing = %d, want 2", rep.HeadMissing)
	}
	if !hasReason(reasonsAt(rep, 0), ReasonBadGenesis) {
		t.Fatalf("first event should fail genesis: %+v", rep.Failures)
	}

	// The same segment verifies when the caller supplies where it continues from.
	prev := events[2].PrevHash
	seg := VerifyLog(events[2:], keys, VerifyOptions{GenesisPrevHash: prev})
	if seg.FailureCount != 0 || seg.HeadMissing != 0 {
		t.Fatalf("segment with the right genesis should verify: %+v", seg)
	}
}

func TestVerifyLog_UnknownKeyAndExtraKeys(t *testing.T) {
	events, _ := signedEvents(t, 3)
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rep := VerifyLog(events, KeySet{"kid-2": &other.PublicKey, "kid-3": &other.PublicKey}, VerifyOptions{})
	if !hasReason(reasonsAt(rep, 0), ReasonUnknownKey) {
		t.Fatalf("expected unknown_key, got %+v", rep.Failures)
	}

	// Extra keys in the set (e.g. a JWKS that also holds a rotated-in key)
	// must not affect events whose kid is present.
	key := testKey(t)
	both := KeySet{"kid-1": &key.PublicKey, "kid-2": &other.PublicKey}
	if rep := VerifyLog(events, both, VerifyOptions{}); rep.FailureCount != 0 {
		t.Fatalf("extra keys in the set must not cause failures: %+v", rep.Failures)
	}
}

func TestVerifyLog_SkipSignatures(t *testing.T) {
	events := writeAndClose(t, nil, "", []Event{
		{Actor: "a", Action: "x", Decision: "allowed"},
		{Actor: "a", Action: "x", Decision: "allowed"},
		{Actor: "a", Action: "x", Decision: "allowed"},
	})
	rep := VerifyLog([]Event{events[0], events[2]}, nil, VerifyOptions{SkipSignatures: true})
	if rep.FailureCount != 0 || rep.Missing != 1 {
		t.Fatalf("unsigned mode must count gaps only: %+v", rep)
	}
}

func TestSeqGaps_IgnoresOrder(t *testing.T) {
	gaps, missing, _ := SeqGaps([]Event{{Seq: 1}, {Seq: 3}, {Seq: 2}, {Seq: 6}})
	if missing != 2 || len(gaps) != 1 || gaps[0].After != 3 || gaps[0].Before != 6 {
		t.Fatalf("got gaps %+v missing %d; want one gap of 2 between 3 and 6", gaps, missing)
	}
}

func TestParseJWKS(t *testing.T) {
	key := testKey(t)
	doc, _ := json.Marshal(map[string]any{"keys": []map[string]string{
		{"kty": "EC", "kid": "ignored"},
		{"kty": "RSA", "kid": "k1",
			"n": base64.RawURLEncoding.EncodeToString(key.PublicKey.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.PublicKey.E)).Bytes())},
	}})
	keys, err := ParseJWKS(doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || keys["k1"].N.Cmp(key.PublicKey.N) != 0 || keys["k1"].E != key.PublicKey.E {
		t.Fatalf("parsed key does not match: %+v", keys)
	}

	for name, bad := range map[string]string{
		"not json": `nope`,
		"no rsa":   `{"keys":[{"kty":"EC"}]}`,
		"bad n":    `{"keys":[{"kty":"RSA","kid":"a","n":"!!","e":"AQAB"}]}`,
		"dup kid":  `{"keys":[{"kty":"RSA","kid":"a","n":"AQAB","e":"AQAB"},{"kty":"RSA","kid":"a","n":"AQAB","e":"AQAB"}]}`,
	} {
		if _, err := ParseJWKS([]byte(bad)); err == nil {
			t.Errorf("%s: expected an error", name)
		} else if !strings.Contains(err.Error(), "JWKS") {
			t.Errorf("%s: error should mention JWKS: %v", name, err)
		}
	}
}

// A log whose signing was turned on after its first events.
func lateSignedEvents(t *testing.T) ([]Event, KeySet) {
	t.Helper()
	key := testKey(t)
	var events []Event
	prev := ""
	for i := uint64(1); i <= 6; i++ {
		e := Event{Actor: "bot", Action: "act", Decision: "allowed", Seq: i, PrevHash: prev}
		if i > 3 {
			var err error
			if e, prev, err = signEvent(key, "kid-1", e, prev); err != nil {
				t.Fatal(err)
			}
		} else {
			digest, _, err := receiptDigest(e, signedBy(nil, ""))
			if err != nil {
				t.Fatal(err)
			}
			prev = base64.RawURLEncoding.EncodeToString(digest[:])
		}
		events = append(events, e)
	}
	return events, KeySet{"kid-1": &key.PublicKey}
}

func TestVerifyLog_UnsignedBefore(t *testing.T) {
	events, keys := lateSignedEvents(t)
	if s := SigningStart(events); s != 4 {
		t.Fatalf("SigningStart = %d, want 4", s)
	}
	if rep := VerifyLog(events, keys, VerifyOptions{}); rep.FailureCount != 3 {
		t.Fatalf("without the option every unsigned event fails: %+v", rep)
	}
	whole := VerifyOptions{UnsignedBefore: 4, HighWater: 6, HighWaterKnown: true}
	rep := VerifyLog(events, keys, whole)
	if rep.FailureCount != 0 || rep.PreSigning != 3 {
		t.Fatalf("want 3 accepted, 0 failures: %+v", rep)
	}
	if rep.Complete() {
		t.Fatal("a log with unsigned events must not be certified complete")
	}

	// An edit to an unsigned event breaks the next link.
	edited := append([]Event{}, events...)
	edited[2].Reason = "rewritten"
	if rep := VerifyLog(edited, keys, whole); !hasReason(reasonsAt(rep, 3), ReasonBrokenLink) {
		t.Fatalf("edit before signing began not found: %+v", rep.Failures)
	}
	// A signature stripped from a later event still fails.
	stripped := append([]Event{}, events...)
	stripped[4].Signature = ""
	if rep := VerifyLog(stripped, keys, whole); !hasReason(reasonsAt(rep, 4), ReasonUnsigned) {
		t.Fatalf("stripped signature accepted: %+v", rep.Failures)
	}
}
