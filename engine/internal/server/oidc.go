package server

import (
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
)

// ─── OIDC / MCP OAuth Metadata ────────────────────────────────────────────────

func (h *Handler) handleOIDCDiscovery(w http.ResponseWriter, r *http.Request) {
	if h.identityReg == nil {
		writeError(w, http.StatusServiceUnavailable, "identity registry not configured")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	json.NewEncoder(w).Encode(h.identityReg.OIDCDiscovery())
}

// handleJWKS publishes the public half of the receipt signing key.
//
// Deliberately not gated on the identity registry. The registry needs a
// database; receipt signing does not — so tying JWKS to the registry meant a
// deployment whose database failed to open would happily sign every audit
// receipt with a key whose public half it then served as HTTP 503. Receipts
// nobody can ever verify are not receipts, and the failure announced itself
// only as a warning line at boot.
//
// The registry's key and the receipt key are the same key, so when the
// registry is up its response is used verbatim; when it is not, the key is
// published directly. Either way, if the engine is signing, the verifier is
// reachable.
func (h *Handler) handleJWKS(w http.ResponseWriter, r *http.Request) {
	var body any
	switch {
	case h.identityReg != nil:
		body = h.identityReg.JWKSResponse()
	case h.receiptKey != nil:
		body = jwksFromPublicKey(h.receiptKey, h.receiptKeyID)
	default:
		writeError(w, http.StatusServiceUnavailable, "no signing key is configured; this engine signs nothing")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	json.NewEncoder(w).Encode(body)
}

// jwksFromPublicKey renders a single RSA public key as a JWKS document, in
// the same shape identity.Registry produces.
func jwksFromPublicKey(pub *rsa.PublicKey, keyID string) map[string]any {
	eBytes := big.NewInt(int64(pub.E)).Bytes()
	return map[string]any{
		"keys": []map[string]any{{
			"kty": "RSA",
			"use": "sig",
			"alg": "RS256",
			"kid": keyID,
			"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(eBytes),
		}},
	}
}

// SetReceiptKey records the public half of the audit receipt signing key so
// JWKS can be served without a database. Call it alongside
// audit.Writer.SetSigner.
func (h *Handler) SetReceiptKey(pub *rsa.PublicKey, keyID string) {
	h.receiptKey = pub
	h.receiptKeyID = keyID
}

func (h *Handler) handleMCPAuthServerMeta(w http.ResponseWriter, r *http.Request) {
	if h.identityReg == nil {
		writeError(w, http.StatusServiceUnavailable, "identity registry not configured")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	json.NewEncoder(w).Encode(h.identityReg.MCPAuthServerMetadata())
}

func (h *Handler) handleMCPProtectedResourceMeta(w http.ResponseWriter, r *http.Request) {
	if h.identityReg == nil {
		writeError(w, http.StatusServiceUnavailable, "identity registry not configured")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	json.NewEncoder(w).Encode(h.identityReg.MCPProtectedResourceMetadata())
}
