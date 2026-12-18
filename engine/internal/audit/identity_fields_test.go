package audit

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// #230: how the actor was proven is covered by the receipt signature, and
// events without a verified identity canonicalize exactly as before.
func TestCanonicalReceiptActorIdentity(t *testing.T) {
	event := Event{Seq: 1, TraceID: "trace-1", Timestamp: time.Unix(1, 0).UTC(), Actor: "agent", Action: "send", Decision: "allowed"}
	without, err := canonicalizeReceipt(event, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(without), "actor_method") || strings.Contains(string(without), "actor_issuer") {
		t.Fatalf("an event without a verified identity must canonicalize as before: %s", without)
	}

	event.ActorMethod = "oidc"
	event.ActorIssuer = "https://token.actions.githubusercontent.com"
	with, err := canonicalizeReceipt(event, "")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(without, with) || !strings.Contains(string(with), `"actor_method":"oidc"`) || !strings.Contains(string(with), `"actor_issuer":"https://token.actions.githubusercontent.com"`) {
		t.Fatalf("actor_method and actor_issuer must be covered by the receipt: %s", with)
	}
}

// #231: the delegation chain is signed, and survives the stored form.
func TestCanonicalReceiptDelegationChain(t *testing.T) {
	event := Event{Seq: 1, TraceID: "trace-1", Timestamp: time.Unix(1, 0).UTC(), Actor: "agent", Action: "send", Decision: "allowed"}
	without, err := canonicalizeReceipt(event, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(without), "delegation_chain") {
		t.Fatalf("an event without a chain must canonicalize as before: %s", without)
	}
	event.DelegationChain = []DelegationLink{
		{Role: "user", ID: "ann", Issuer: "https://idp", Verified: true, Source: "token"},
		{Role: "agent", ID: "agent", Verified: true, Source: "agent_key"},
	}
	stored, err := storedForm(event)
	if err != nil {
		t.Fatal(err)
	}
	with, err := canonicalizeReceipt(stored, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(with), `"delegation_chain":[{"role":"user","id":"ann","issuer":"https://idp","verified":true,"source":"token"}`) {
		t.Fatalf("delegation_chain must be covered by the receipt: %s", with)
	}
	stored.DelegationChain[0].ID = "mallory"
	tampered, _ := canonicalizeReceipt(stored, "")
	if bytes.Equal(with, tampered) {
		t.Fatal("changing the chain must change the receipt")
	}
}
