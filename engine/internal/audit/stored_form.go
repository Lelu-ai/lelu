package audit

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math"
)

// storedForm returns e as a verifier will read it back from the log: encoded
// the way emit writes it, then decoded. The writer signs this form, never the
// in-memory event.
//
// The two can differ. Event leaves empty fields out of the line and
// receiptCore does not, so an empty but non-nil resource was signed as {} and
// read back as null, and a confidence of -0 was signed as -0 and read back as
// 0. Either one made an untouched event fail verification, and broke the link
// to the event after it (GHSA-856p-mc6h-gq2c). Signing the decoded line makes
// the signed and verified bytes agree whatever a caller sends.
func storedForm(e Event) (Event, error) {
	b, err := json.Marshal(e)
	if err != nil {
		return e, err
	}
	var out Event
	if err := json.Unmarshal(b, &out); err != nil {
		return e, err
	}
	return out, nil
}

// receiptDigest returns the chain digest of a stored event: the SHA-256 of
// its canonical receipt. match reports whether a digest is the one the event
// was signed with; receiptDigest reports whether any form of the event
// matched.
//
// The event as stored is tried first. Engines before the storedForm fix could
// sign an empty resource as {} and a zero confidence as -0 and then store
// neither, so for an event missing those fields the forms such an engine may
// have signed are tried too. This accepts no edit: every form means the same
// as the stored line, and match still has to confirm the digest. When nothing
// matches, the digest is that of the event as stored.
func receiptDigest(e Event, match func([32]byte) bool) (digest [32]byte, matched bool, err error) {
	core, err := canonicalizeReceipt(e, e.PrevHash)
	if err != nil {
		return digest, false, err
	}
	digest = sha256.Sum256(core)
	if match(digest) {
		return digest, true, nil
	}
	for _, old := range legacySignedForms(e) {
		core, err := canonicalizeReceipt(old, old.PrevHash)
		if err != nil {
			continue
		}
		if d := sha256.Sum256(core); match(d) {
			return d, true, nil
		}
	}
	return digest, false, nil
}

// legacySignedForms lists the other in-memory events that an engine before
// the storedForm fix would have written as the same line as e.
func legacySignedForms(e Event) []Event {
	var forms []Event
	emptyResource := e
	emptyResource.Resource = map[string]string{}
	if len(e.Resource) == 0 {
		forms = append(forms, emptyResource)
	}
	if e.ConfidenceScore == 0 {
		negZero := math.Copysign(0, -1)
		n := e
		n.ConfidenceScore = negZero
		forms = append(forms, n)
		if len(e.Resource) == 0 {
			emptyResource.ConfidenceScore = negZero
			forms = append(forms, emptyResource)
		}
	}
	return forms
}

// signedBy returns a match function for receiptDigest that checks signature
// against pub. It never matches without a key or a decodable signature.
func signedBy(pub *rsa.PublicKey, signature string) func([32]byte) bool {
	sig, err := base64.RawURLEncoding.DecodeString(signature)
	if pub == nil || err != nil || len(sig) == 0 {
		return func([32]byte) bool { return false }
	}
	return func(d [32]byte) bool {
		return rsa.VerifyPKCS1v15(pub, crypto.SHA256, d[:], sig) == nil
	}
}
