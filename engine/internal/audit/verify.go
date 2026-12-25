package audit

import (
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
)

// maxReportedFailures caps how many per-event failures a report carries. A
// log that is broken from the first event onward would otherwise produce a
// report as large as the log itself.
const maxReportedFailures = 1000

// Reasons an individual event fails verification.
const (
	// ReasonBrokenLink: the event's prev_hash is not the chain hash of the
	// event before it. Something was removed, inserted or reordered
	// immediately before this event.
	ReasonBrokenLink = "broken_link"
	// ReasonBadGenesis: the first event does not continue from the expected
	// starting point (genesis, or the hash passed as the previous segment's
	// end). The head of the log is missing or replaced.
	ReasonBadGenesis = "bad_genesis"
	// ReasonBadSignature: the signature does not match the event's content.
	// The event was edited after it was signed.
	ReasonBadSignature = "bad_signature"
	// ReasonUnsigned: the event carries no signature in a log being
	// verified as signed.
	ReasonUnsigned = "unsigned"
	// ReasonUnknownKey: no key in the supplied key set matches the event's
	// kid, so its signature cannot be checked.
	ReasonUnknownKey = "unknown_key"
	// ReasonUnencodable: the event could not be canonicalized at all.
	ReasonUnencodable = "unencodable"
)

// LinkFailure is one event that failed verification. An event can fail more
// than one check (an edited event that was also moved), so Reasons is a list.
type LinkFailure struct {
	Index   int      `json:"index"`
	Seq     uint64   `json:"seq"`
	TraceID string   `json:"trace_id,omitempty"`
	Reasons []string `json:"reasons"`
}

// SeqDisorder is an event whose sequence number does not increase on the one
// before it.
type SeqDisorder struct {
	Index   int    `json:"index"`
	Seq     uint64 `json:"seq"`
	PrevSeq uint64 `json:"prev_seq"`
}

// KeySet maps a key ID (the receipt's kid) to its public key.
type KeySet map[string]*rsa.PublicKey

// lookup returns the key for kid. An event with no kid can only be matched
// when the set holds exactly one key; guessing among several would make a
// signature check depend on map order.
func (k KeySet) lookup(kid string) *rsa.PublicKey {
	if pub, ok := k[kid]; ok {
		return pub
	}
	if kid == "" && len(k) == 1 {
		for _, pub := range k {
			return pub
		}
	}
	return nil
}

// ParseJWKS reads the RSA keys from a JWKS document, in the shape the engine
// serves at /.well-known/jwks.json. Non-RSA keys are skipped; a document with
// no usable RSA key is an error, since nothing could then be verified.
func ParseJWKS(data []byte) (KeySet, error) {
	var doc struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse JWKS: %w", err)
	}
	keys := KeySet{}
	for i, k := range doc.Keys {
		if k.Kty != "RSA" {
			continue
		}
		nb, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil || len(nb) == 0 {
			return nil, fmt.Errorf("parse JWKS: key %d (%q): bad modulus", i, k.Kid)
		}
		eb, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil || len(eb) == 0 {
			return nil, fmt.Errorf("parse JWKS: key %d (%q): bad exponent", i, k.Kid)
		}
		e := new(big.Int).SetBytes(eb)
		if !e.IsInt64() || e.Int64() < 3 || e.Int64() > 1<<31-1 {
			return nil, fmt.Errorf("parse JWKS: key %d (%q): exponent out of range", i, k.Kid)
		}
		if _, dup := keys[k.Kid]; dup {
			return nil, fmt.Errorf("parse JWKS: duplicate kid %q", k.Kid)
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: int(e.Int64())}
	}
	if len(keys) == 0 {
		return nil, errors.New("parse JWKS: no RSA keys found")
	}
	return keys, nil
}

// VerifyOptions configures VerifyLog.
type VerifyOptions struct {
	// GenesisPrevHash is the prev_hash the first event must carry: "" for a
	// log that starts at the beginning, or the chain hash of the last event
	// of the previous segment when verifying a later segment on its own.
	GenesisPrevHash string
	// HighWater is the writer's sequence high-water mark (next_seq in the
	// chain state file). Only used when HighWaterKnown is true.
	HighWater      uint64
	HighWaterKnown bool
	// StateChainHash is the chain_hash from the same state file as HighWater:
	// the hash of the last event written. When set, some event in the log
	// must have it, which ties the high-water mark to this log.
	StateChainHash string
	// SkipSignatures verifies sequence completeness only, for a deployment
	// that never signed its log. Links and signatures are not checked, so
	// the result says nothing about edits.
	SkipSignatures bool
	// UnsignedBefore, when above 0, accepts events with a sequence number
	// below it that carry no signature: a log whose signing was turned on
	// later. Their links are still checked, and the first signed event's
	// prev_hash covers them all, so an edit made since then shows. The value
	// must come from whoever runs the check: taken from the log, it would let
	// anyone who strips the signatures pass.
	UnsignedBefore uint64
}

// VerifyLog is the complete check an auditor runs over a log file: every
// event's signature (against keys, chosen by kid, so a log that spans a key
// rotation verifies), every link, the order of sequence numbers, gaps between
// them, and — with a high-water mark — truncation of the tail.
//
// Unlike VerifyChain it does not stop at the first failure. After a broken
// link it resynchronizes on the event actually present, so one deleted event
// produces one failure rather than condemning everything after it, and the
// report shows every place the log was touched.
func VerifyLog(events []Event, keys KeySet, opts VerifyOptions) ChainReport {
	gaps, missing, unnumbered := SeqGaps(events)
	rep := ChainReport{
		Events:            len(events),
		FirstInvalidIndex: -1,
		Gaps:              gaps,
		Missing:           missing,
		Unnumbered:        unnumbered,
	}

	var prevSeq, firstSeq, lastSeq uint64
	havePrev := false
	for i, e := range events {
		if e.Seq == 0 {
			continue
		}
		if !havePrev {
			firstSeq = e.Seq
		} else if e.Seq <= prevSeq {
			rep.OutOfOrder = append(rep.OutOfOrder, SeqDisorder{Index: i, Seq: e.Seq, PrevSeq: prevSeq})
		}
		if e.Seq > lastSeq {
			lastSeq = e.Seq
		}
		prevSeq = e.Seq
		havePrev = true
	}
	// A log verified from genesis must start at sequence 1. Anything before
	// the first event present was cut from the head.
	if havePrev && opts.GenesisPrevHash == "" && firstSeq > 1 {
		rep.HeadMissing = firstSeq - 1
	}
	if opts.HighWaterKnown {
		rep.HighWaterKnown = true
		if opts.HighWater > lastSeq {
			rep.Truncated = opts.HighWater - lastSeq
		}
	}
	if opts.SkipSignatures {
		return rep
	}

	expectedPrev := opts.GenesisPrevHash
	stateSeen := opts.StateChainHash == "" || opts.StateChainHash == expectedPrev
	for i, e := range events {
		var reasons []string
		if e.PrevHash != expectedPrev {
			if i == 0 {
				reasons = append(reasons, ReasonBadGenesis)
			} else {
				reasons = append(reasons, ReasonBrokenLink)
			}
		}
		pub := keys.lookup(e.KeyID)
		digest, signed, err := receiptDigest(e, signedBy(pub, e.Signature))
		if err != nil {
			reasons = append(reasons, ReasonUnencodable)
			rep.addFailure(i, e, reasons)
			// Without a digest there is nothing to chain the next event to;
			// it will report a broken link of its own.
			expectedPrev = ""
			continue
		}
		switch {
		case e.Signature == "" && e.Seq > 0 && e.Seq < opts.UnsignedBefore:
			rep.PreSigning++
		case e.Signature == "":
			reasons = append(reasons, ReasonUnsigned)
		case pub == nil:
			reasons = append(reasons, ReasonUnknownKey)
		case !signed:
			reasons = append(reasons, ReasonBadSignature)
		}
		if len(reasons) > 0 {
			rep.addFailure(i, e, reasons)
		}
		// Resynchronize on the event that is actually here, so the next
		// event is judged on its own link rather than on this one's damage.
		expectedPrev = base64.RawURLEncoding.EncodeToString(digest[:])
		stateSeen = stateSeen || expectedPrev == opts.StateChainHash
	}
	// A cut or edited log can also lose the event the state names; those are
	// already reported as what they are.
	rep.StateMismatch = !stateSeen && rep.Truncated == 0 && rep.FailureCount == 0
	return rep
}

// SigningStart returns the sequence number of the first signed event when every
// event before it is unsigned, as in a log whose signing was turned on later,
// and 0 otherwise.
func SigningStart(events []Event) uint64 {
	for i, e := range events {
		if e.Signature != "" {
			if i == 0 {
				return 0
			}
			return e.Seq
		}
	}
	return 0
}

func (r *ChainReport) addFailure(i int, e Event, reasons []string) {
	if r.FailureCount == 0 {
		r.FirstInvalidIndex = i
	}
	r.FailureCount++
	if len(r.Failures) < maxReportedFailures {
		r.Failures = append(r.Failures, LinkFailure{Index: i, Seq: e.Seq, TraceID: e.TraceID, Reasons: reasons})
	}
}
