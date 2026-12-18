// Package oidctest provides a fake OpenID Connect issuer for tests.
package oidctest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// TestIssuer is a fake OpenID Connect issuer for tests: it serves a
// discovery document and a JWKS from locally generated keys and signs
// tokens with them. It is a package of its own so the
// oidcverify and server tests can share it; nothing in the engine imports it.
type TestIssuer struct {
	Server *httptest.Server
	// JWKSFetches counts JWKS requests.
	JWKSFetches atomic.Int64

	mu   sync.Mutex
	keys []TestKey // served in the JWKS
}

// TestKey is a signing key of a TestIssuer.
type TestKey struct {
	Kid    string
	Alg    string
	Signer crypto.Signer
}

// NewTestIssuer starts a fake issuer with one RS256 key, kid "k1".
func NewTestIssuer() *TestIssuer {
	ti := &TestIssuer{}
	ti.keys = []TestKey{NewTestKey("k1", "RS256")}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":   ti.URL(),
			"jwks_uri": ti.URL() + "/jwks",
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		ti.JWKSFetches.Add(1)
		ti.mu.Lock()
		keys := append([]TestKey(nil), ti.keys...)
		ti.mu.Unlock()
		_ = json.NewEncoder(w).Encode(JWKSOf(keys...))
	})
	ti.Server = httptest.NewServer(mux)
	return ti
}

// URL is the issuer (its iss).
func (ti *TestIssuer) URL() string { return ti.Server.URL }

// Close stops the server.
func (ti *TestIssuer) Close() { ti.Server.Close() }

// SetKeys replaces the served keys (a rotation).
func (ti *TestIssuer) SetKeys(keys ...TestKey) {
	ti.mu.Lock()
	ti.keys = keys
	ti.mu.Unlock()
}

// Key returns the first served key.
func (ti *TestIssuer) Key() TestKey {
	ti.mu.Lock()
	defer ti.mu.Unlock()
	return ti.keys[0]
}

// NewTestKey generates a key for alg: RS256/PS256 (RSA 2048), ES256
// (P-256) or EdDSA (Ed25519).
func NewTestKey(kid, alg string) TestKey {
	var s crypto.Signer
	var err error
	switch alg {
	case "ES256":
		s, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case "EdDSA":
		_, s, err = ed25519.GenerateKey(rand.Reader)
	default:
		s, err = rsa.GenerateKey(rand.Reader, 2048)
	}
	if err != nil {
		panic(err)
	}
	return TestKey{Kid: kid, Alg: alg, Signer: s}
}

// JWKSOf renders public keys as a JWK Set.
func JWKSOf(keys ...TestKey) map[string]any {
	enc := base64.RawURLEncoding.EncodeToString
	var out []map[string]any
	for _, k := range keys {
		m := map[string]any{"kid": k.Kid, "use": "sig"}
		switch pub := k.Signer.Public().(type) {
		case *rsa.PublicKey:
			m["kty"] = "RSA"
			m["n"] = enc(pub.N.Bytes())
			m["e"] = enc(big.NewInt(int64(pub.E)).Bytes())
		case *ecdsa.PublicKey:
			b, _ := pub.Bytes()
			m["kty"], m["crv"] = "EC", "P-256"
			m["x"], m["y"] = enc(b[1:33]), enc(b[33:])
		case ed25519.PublicKey:
			m["kty"], m["crv"], m["x"] = "OKP", "Ed25519", enc(pub)
		}
		out = append(out, m)
	}
	return map[string]any{"keys": out}
}

// Sign signs claims with k. iss, iat and exp are filled in when absent
// (exp: 10 minutes after now). A claim set to nil is removed.
func (ti *TestIssuer) Sign(k TestKey, claims map[string]any) string {
	now := time.Now()
	c := jwt.MapClaims{"iss": ti.URL(), "iat": now.Unix(), "exp": now.Add(10 * time.Minute).Unix()}
	for key, v := range claims {
		if v == nil {
			delete(c, key)
			continue
		}
		c[key] = v
	}
	return SignWith(k, c)
}

// SignWith signs claims with k as they are.
func SignWith(k TestKey, claims jwt.MapClaims) string {
	var m jwt.SigningMethod
	switch k.Alg {
	case "ES256":
		m = jwt.SigningMethodES256
	case "EdDSA":
		m = jwt.SigningMethodEdDSA
	case "PS256":
		m = jwt.SigningMethodPS256
	default:
		m = jwt.SigningMethodRS256
	}
	t := jwt.NewWithClaims(m, claims)
	if k.Kid != "" {
		t.Header["kid"] = k.Kid
	}
	s, err := t.SignedString(k.Signer)
	if err != nil {
		panic(err)
	}
	return s
}
