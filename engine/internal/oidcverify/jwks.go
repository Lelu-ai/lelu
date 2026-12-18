package oidcverify

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// maxDocBytes caps a discovery or JWKS document.
const maxDocBytes = 1 << 20

// minRSABits is the smallest RSA modulus accepted from a JWKS.
const minRSABits = 2048

// jwk is a parsed public key.
type jwk struct {
	kid string
	kty string // RSA | EC | OKP
	crv string // EC and OKP only
	alg string // the JWK's own alg, if it names one
	pub any    // *rsa.PublicKey | *ecdsa.PublicKey | ed25519.PublicKey
}

// fitsAlg reports whether this key can verify a token signed with alg.
func (k jwk) fitsAlg(alg string) bool {
	if k.alg != "" && k.alg != alg {
		return false
	}
	switch alg {
	case "RS256", "RS384", "RS512", "PS256", "PS384", "PS512":
		return k.kty == "RSA"
	case "ES256":
		return k.kty == "EC" && k.crv == "P-256"
	case "ES384":
		return k.kty == "EC" && k.crv == "P-384"
	case "ES512":
		return k.kty == "EC" && k.crv == "P-521"
	case "EdDSA":
		return k.kty == "OKP" && k.crv == "Ed25519"
	}
	return false
}

type rawJWK struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
	D   string `json:"d"`
}

// parseJWKS decodes a JWK Set. Keys that are not signature keys (use enc,
// or x509-svid in a SPIFFE bundle), private keys, and key types this package
// does not verify with are skipped; a malformed signature key fails the
// whole set, so a half-parsed set is never used.
func parseJWKS(data []byte) ([]jwk, error) {
	var doc struct {
		Keys []rawJWK `json:"keys"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("jwks: %w", err)
	}
	var out []jwk
	for i, rk := range doc.Keys {
		switch rk.Use {
		case "", "sig", "jwt-svid":
		default:
			continue
		}
		if rk.D != "" {
			return nil, fmt.Errorf("jwks: key %d (%q) contains private key material", i, rk.Kid)
		}
		k, err := parseJWK(rk)
		if err != nil {
			return nil, fmt.Errorf("jwks: key %d (%q): %w", i, rk.Kid, err)
		}
		if k != nil {
			out = append(out, *k)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("jwks: no usable signature keys")
	}
	return out, nil
}

func b64(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}

func parseJWK(rk rawJWK) (*jwk, error) {
	k := &jwk{kid: rk.Kid, kty: rk.Kty, crv: rk.Crv, alg: rk.Alg}
	switch rk.Kty {
	case "RSA":
		nb, err := b64(rk.N)
		if err != nil || len(nb) == 0 {
			return nil, errors.New("bad n")
		}
		eb, err := b64(rk.E)
		if err != nil || len(eb) == 0 || len(eb) > 4 {
			return nil, errors.New("bad e")
		}
		n := new(big.Int).SetBytes(nb)
		e := int(new(big.Int).SetBytes(eb).Int64())
		if n.BitLen() < minRSABits {
			return nil, fmt.Errorf("RSA key is %d bits; at least %d are required", n.BitLen(), minRSABits)
		}
		if e < 3 || e%2 == 0 {
			return nil, errors.New("bad RSA exponent")
		}
		k.pub = &rsa.PublicKey{N: n, E: e}
	case "EC":
		var curve elliptic.Curve
		switch rk.Crv {
		case "P-256":
			curve = elliptic.P256()
		case "P-384":
			curve = elliptic.P384()
		case "P-521":
			curve = elliptic.P521()
		default:
			return nil, nil // a curve this package does not verify with
		}
		x, err := b64(rk.X)
		if err != nil {
			return nil, errors.New("bad x")
		}
		y, err := b64(rk.Y)
		if err != nil {
			return nil, errors.New("bad y")
		}
		size := (curve.Params().BitSize + 7) / 8
		if len(x) != size || len(y) != size {
			return nil, errors.New("EC coordinates have the wrong length")
		}
		enc := append([]byte{4}, append(x, y...)...)
		pub, err := ecdsa.ParseUncompressedPublicKey(curve, enc)
		if err != nil {
			return nil, fmt.Errorf("EC point: %w", err)
		}
		k.pub = pub
	case "OKP":
		if rk.Crv != "Ed25519" {
			return nil, nil
		}
		x, err := b64(rk.X)
		if err != nil || len(x) != ed25519.PublicKeySize {
			return nil, errors.New("bad Ed25519 x")
		}
		k.pub = ed25519.PublicKey(x)
	default:
		return nil, nil
	}
	return k, nil
}

// keySource fetches an issuer's keys.
type keySource struct {
	cfg        *IssuerConfig
	client     *http.Client
	now        func() time.Time
	minRefetch time.Duration

	mu          sync.Mutex
	keys        []jwk
	fetchedAt   time.Time // last successful fetch
	lastAttempt time.Time // last fetch, successful or not
}

// lookup returns the keys that may verify a token with this kid and alg.
// It fetches when there are no keys yet or they are older than the refresh
// interval, and once more (no sooner than minRefetch after the last fetch)
// when nothing matches, which is how a rotated-in key is picked up.
func (s *keySource) lookup(ctx context.Context, kid, alg string) ([]jwk, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	var fetchErr error
	if s.keys == nil || now.Sub(s.fetchedAt) >= s.cfg.RefreshInterval {
		if s.keys == nil || now.Sub(s.lastAttempt) >= s.minRefetch {
			fetchErr = s.refreshLocked(ctx)
		}
		if s.keys == nil {
			if fetchErr == nil {
				fetchErr = errors.New("keys are not available yet")
			}
			return nil, fmt.Errorf("issuer %s: %w", s.cfg.Name, fetchErr)
		}
		// Stale keys are still used when a refresh fails: the issuer being
		// briefly unreachable should not reject every token.
	}
	if m := matchKeys(s.keys, kid, alg); len(m) > 0 {
		return m, nil
	}
	if now.Sub(s.lastAttempt) >= s.minRefetch {
		if err := s.refreshLocked(ctx); err != nil {
			return nil, fmt.Errorf("issuer %s: no key matches kid %q, and fetching the keys again failed: %w", s.cfg.Name, kid, err)
		}
		if m := matchKeys(s.keys, kid, alg); len(m) > 0 {
			return m, nil
		}
	}
	if kid == "" {
		return nil, fmt.Errorf("issuer %s: no %s key in its JWKS", s.cfg.Name, alg)
	}
	return nil, fmt.Errorf("issuer %s: no %s key with kid %q in its JWKS", s.cfg.Name, alg, kid)
}

// matchKeys picks the candidate keys. With a kid, only keys with that kid.
// Without one, every key that fits the algorithm; the caller refuses the
// token when that is more than one, rather than trying each.
func matchKeys(keys []jwk, kid, alg string) []jwk {
	var out []jwk
	for _, k := range keys {
		if kid != "" && k.kid != kid {
			continue
		}
		if k.fitsAlg(alg) {
			out = append(out, k)
		}
	}
	return out
}

// warm fetches the keys if none are loaded yet.
func (s *keySource) warm(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.keys != nil {
		return nil
	}
	return s.refreshLocked(ctx)
}

func (s *keySource) refreshLocked(ctx context.Context) error {
	s.lastAttempt = s.now()
	keys, err := s.fetch(ctx)
	if err != nil {
		return err
	}
	s.keys = keys
	s.fetchedAt = s.now()
	return nil
}

func (s *keySource) fetch(ctx context.Context) ([]jwk, error) {
	if s.cfg.JWKSFile != "" {
		data, err := os.ReadFile(s.cfg.JWKSFile)
		if err != nil {
			return nil, err
		}
		return parseJWKS(data)
	}
	uri := s.cfg.JWKSURI
	if uri == "" {
		var err error
		uri, err = s.discover(ctx)
		if err != nil {
			return nil, err
		}
	}
	data, err := s.get(ctx, uri)
	if err != nil {
		return nil, err
	}
	return parseJWKS(data)
}

// discover reads jwks_uri from the issuer's discovery document, and checks
// the document names the same issuer (OpenID Connect Discovery §4.3).
func (s *keySource) discover(ctx context.Context) (string, error) {
	u := strings.TrimRight(s.cfg.Issuer, "/") + "/.well-known/openid-configuration"
	data, err := s.get(ctx, u)
	if err != nil {
		return "", err
	}
	var doc struct {
		Issuer  string `json:"issuer"`
		JWKSURI string `json:"jwks_uri"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return "", fmt.Errorf("discovery: %w", err)
	}
	if doc.Issuer != s.cfg.Issuer {
		return "", fmt.Errorf("discovery: document names issuer %q, not %q", doc.Issuer, s.cfg.Issuer)
	}
	if doc.JWKSURI == "" {
		return "", errors.New("discovery: no jwks_uri")
	}
	if err := checkFetchURL(doc.JWKSURI); err != nil {
		return "", fmt.Errorf("discovery: jwks_uri: %w", err)
	}
	return doc.JWKSURI, nil
}

func (s *keySource) get(ctx context.Context, u string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json, application/jwk-set+json")
	if s.cfg.BearerTokenFile != "" {
		tok, err := os.ReadFile(s.cfg.BearerTokenFile)
		if err != nil {
			return nil, fmt.Errorf("bearer_token_file: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(tok)))
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", u, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch %s: HTTP %d", u, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDocBytes+1))
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", u, err)
	}
	if len(data) > maxDocBytes {
		return nil, fmt.Errorf("fetch %s: document is larger than %d bytes", u, maxDocBytes)
	}
	return data, nil
}
