package audit

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math"
	"testing"
	"time"
)

// Events whose in-memory form and stored line canonicalize differently
// (GHSA-856p-mc6h-gq2c).
func asymmetricEvents() map[string]Event {
	negZero := math.Copysign(0, -1)
	return map[string]Event{
		"empty resource":           {Actor: "a", Action: "read_thing", Decision: "allowed", Resource: map[string]string{}},
		"negative zero confidence": {Actor: "a", Action: "read_thing", Decision: "allowed", ConfidenceScore: negZero},
		"both":                     {Actor: "a", Action: "read_thing", Decision: "allowed", Resource: map[string]string{}, ConfidenceScore: negZero},
	}
}

func otherEdgeEvents() map[string]Event {
	negZero := math.Copysign(0, -1)
	return map[string]Event{
		"negative zero floats":   {Action: "a", RawConfidence: negZero, CalibratedConfidence: negZero, LatencyMS: negZero},
		"empty payload keys":     {Action: "a", PayloadKeys: []string{}},
		"invalid UTF-8":          {Action: "a\xff", Reason: "cut \xe2\x82"},
		"invalid UTF-8 resource": {Action: "a", Resource: map[string]string{"k\xff": "v\xfe"}},
		"escaped characters":     {Action: "<a>& ", Reason: "\x00�"},
	}
}

func requireVerifies(t *testing.T, events []Event) {
	t.Helper()
	key := testKey(t)
	if i := VerifyChain(events, &key.PublicKey, ""); i != -1 {
		t.Errorf("VerifyChain failed at %d", i)
	}
	rep := VerifyLog(events, KeySet{"kid-1": &key.PublicKey}, VerifyOptions{HighWater: uint64(len(events)), HighWaterKnown: true})
	if !rep.Complete() {
		t.Errorf("VerifyLog: not complete: %+v", rep)
	}
}

func TestWriter_SignsTheStoredForm(t *testing.T) {
	cases := asymmetricEvents()
	for name, e := range otherEdgeEvents() {
		cases[name] = e
	}
	for name, e := range cases {
		t.Run(name, func(t *testing.T) {
			next := Event{Actor: "a", Action: "next", Decision: "allowed", Resource: map[string]string{"k": "v"}}
			events := writeAndClose(t, testKey(t), "kid-1", []Event{next, e, next})
			requireVerifies(t, events)
			// The signature must cover the stored line itself, without the
			// fallback for logs from older engines.
			for i, ev := range events {
				d, err := EventDigest(ev)
				if err != nil {
					t.Fatal(err)
				}
				if !signedBy(&testKey(t).PublicKey, ev.Signature)(d) {
					t.Errorf("event %d: signature does not cover the stored line", i)
				}
			}
		})
	}
}

// legacyLog writes events as engines before the fix did: signed as they are
// in memory, then stored. The result is what a verifier decodes.
func legacyLog(t *testing.T, in []Event) []Event {
	t.Helper()
	key := testKey(t)
	var buf bytes.Buffer
	prev := ""
	for i, e := range in {
		e.Seq = uint64(i + 1)
		e.Timestamp = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		core, err := canonicalizeReceipt(e, prev)
		if err != nil {
			t.Fatal(err)
		}
		d := sha256.Sum256(core)
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, d[:])
		if err != nil {
			t.Fatal(err)
		}
		e.PrevHash, e.KeyID, e.Signature = prev, "kid-1", base64.RawURLEncoding.EncodeToString(sig)
		prev = encodeHash(d)
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(append(b, '\n'))
	}
	out, err := decodeChain(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestVerify_AcceptsLogsFromBeforeTheFix(t *testing.T) {
	key := testKey(t)
	keys := KeySet{"kid-1": &key.PublicKey}
	for name, e := range asymmetricEvents() {
		t.Run(name, func(t *testing.T) {
			next := Event{Actor: "a", Action: "next", Decision: "allowed", Resource: map[string]string{"k": "v"}}
			// Affected events in the middle and at the end, where no later
			// prev_hash records the digest.
			events := legacyLog(t, []Event{next, e, next, e})
			requireVerifies(t, events)

			// The digests the engine put in its tree.
			var f merkleFrontier
			var head [32]byte
			for _, ev := range events {
				d, ok, err := receiptDigest(ev, signedBy(&key.PublicKey, ev.Signature))
				if err != nil || !ok {
					t.Fatalf("no signed form found: %v", err)
				}
				f.append(MerkleLeafHash(d[:]))
				head = d
			}
			cp, err := SignCheckpoint(Checkpoint{FirstSeq: 1, Seq: 4, TreeSize: 4, HeadHash: encodeHash(head), MerkleRoot: encodeHash(f.root())}, key, "kid-1")
			if err != nil {
				t.Fatal(err)
			}
			if rep := VerifyCheckpoints(events, []Checkpoint{cp}, keys); rep.Failed != 0 {
				t.Errorf("VerifyCheckpoints: %+v", rep.Results)
			}
			for seq := uint64(1); seq <= 4; seq++ {
				p, err := ProveInclusion(events, cp, seq)
				if err != nil {
					t.Fatalf("ProveInclusion(%d): %v", seq, err)
				}
				if err := VerifyInclusionProof(p, keys); err != nil {
					t.Errorf("VerifyInclusionProof(%d): %v", seq, err)
				}
			}
		})
	}
}

// The fallback for older logs must not hide an edit.
func TestVerify_FallbackStillDetectsEdits(t *testing.T) {
	key := testKey(t)
	keys := KeySet{"kid-1": &key.PublicKey}
	next := Event{Actor: "a", Action: "next", Decision: "denied", ConfidenceScore: 0.5, Resource: map[string]string{"k": "v"}}
	edits := map[string]func(*Event){
		"decision":            func(e *Event) { e.Decision = "denied" },
		"resource added":      func(e *Event) { e.Resource = map[string]string{"k": "v"} },
		"confidence added":    func(e *Event) { e.ConfidenceScore = 0.9 },
		"signature removed":   func(e *Event) { e.Signature = "" },
		"signature malformed": func(e *Event) { e.Signature = "!" },
	}
	for name, edit := range edits {
		t.Run(name, func(t *testing.T) {
			events := legacyLog(t, []Event{next, asymmetricEvents()["both"], next})
			edit(&events[1])
			if i := VerifyChain(events, &key.PublicKey, ""); i != 1 {
				t.Errorf("VerifyChain = %d, want 1", i)
			}
			if rep := VerifyLog(events, keys, VerifyOptions{}); rep.FirstInvalidIndex != 1 {
				t.Errorf("VerifyLog first invalid = %d, want 1", rep.FirstInvalidIndex)
			}
		})
	}
	t.Run("resource and confidence stripped", func(t *testing.T) {
		events := legacyLog(t, []Event{next, next})
		events[0].Resource, events[0].ConfidenceScore = nil, 0
		if rep := VerifyLog(events, keys, VerifyOptions{}); rep.FirstInvalidIndex != 0 {
			t.Errorf("stripped fields verified: %+v", rep)
		}
	})
}
