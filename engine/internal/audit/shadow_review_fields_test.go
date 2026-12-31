package audit

import (
	"strings"
	"testing"
	"time"
)

// #418: shadow_mode and review_id are signed, and an event without them
// canonicalizes as it did before they existed, so old logs keep verifying.
func TestCanonicalReceipt_OmitsShadowModeAndReviewIDWhenUnset(t *testing.T) {
	b, err := canonicalizeReceipt(Event{Seq: 1, TraceID: "t", Timestamp: time.Unix(1, 0).UTC(), Decision: "denied"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "shadow_mode") || strings.Contains(string(b), "review_id") {
		t.Fatalf("receipt without the fields must not name them: %s", b)
	}
}

func TestVerifyChain_DetectsEditedShadowModeAndReviewID(t *testing.T) {
	key := testKey(t)
	kid, err := DeriveKeyID(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	events := []Event{
		{Actor: "bot", Action: "purge", Decision: "denied"},
		{Actor: "bot", Action: "purge", Decision: "denied", ShadowMode: true},
		{Actor: "bot", Action: "send", Decision: "human_review", ReviewID: "rev-1"},
	}
	for name, tc := range map[string]struct {
		at   int
		edit func(*Event)
	}{
		"mark an enforced denial as shadow": {0, func(e *Event) { e.ShadowMode = true }},
		"hide that a denial was shadow":     {1, func(e *Event) { e.ShadowMode = false }},
		"point at another review":           {2, func(e *Event) { e.ReviewID = "rev-2" }},
		"drop the review":                   {2, func(e *Event) { e.ReviewID = "" }},
	} {
		t.Run(name, func(t *testing.T) {
			written := writeAndClose(t, key, kid, events)
			if bad := VerifyChain(written, &key.PublicKey, ""); bad != -1 {
				t.Fatalf("untouched log failed at index %d", bad)
			}
			tc.edit(&written[tc.at])
			if bad := VerifyChain(written, &key.PublicKey, ""); bad != tc.at {
				t.Fatalf("VerifyChain = %d, want a failure at %d", bad, tc.at)
			}
		})
	}
}
