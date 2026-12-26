// Package llmproxy implements an optional Lelu-run reverse proxy for LLM APIs
// (OpenAI Chat Completions and AWS Bedrock Converse/Invoke). It observes real
// token log-probabilities / probabilities from the upstream provider response,
// computes the confidence score using internal/confidence, and mints an
// HMAC-SHA256 signed, expiring ObservedReceipt attached via the
// X-Lelu-Observed-Confidence response header (#377).
//
// Because the shared signing secret (LELU_LLM_PROXY_SECRET) is held only by
// the proxy and the Lelu engine — never by the agent — an agent can forward
// the receipt to POST /v1/agent/authorize to earn confidence_source="observed",
// but cannot forge, inflate, or extend a receipt on its own.
package llmproxy

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"github.com/lelu-ai/lelu/engine/internal/confidence"
)

const (
	// HeaderObservedConfidence is the HTTP response header carrying the
	// base64url-encoded signed ObservedReceipt from the LLM proxy.
	HeaderObservedConfidence = "X-Lelu-Observed-Confidence"

	// EnvSecret is the environment variable holding the shared HMAC-SHA256
	// secret between the Lelu LLM proxy and the Lelu authorization engine.
	EnvSecret = "LELU_LLM_PROXY_SECRET"

	// DefaultReceiptTTL is the default validity window for a minted receipt.
	DefaultReceiptTTL = 5 * time.Minute

	// ReceiptVersion is the current wire format version for ObservedReceipt.
	ReceiptVersion = "1"

	// maxClockSkewSeconds bounds how far in the future IssuedAt may be.
	maxClockSkewSeconds int64 = 60
)

// ObservedReceipt is a cryptographically signed attestation that a confidence
// score was computed from a real upstream provider response.
type ObservedReceipt struct {
	Version    string  `json:"v"`
	Confidence float64 `json:"confidence"`
	Provider   string  `json:"provider"`
	Model      string  `json:"model,omitempty"`
	ResponseID string  `json:"response_id,omitempty"`
	TokenCount int     `json:"token_count,omitempty"`
	IssuedAt   int64   `json:"issued_at"`
	ExpiresAt  int64   `json:"expires_at"`
	Sig        string  `json:"sig"`
}

// receiptSigningPayload is the fixed-order canonical payload covered by the
// HMAC-SHA256 signature. Field order and JSON names are part of the wire
// format and must remain deterministic.
type receiptSigningPayload struct {
	Version    string  `json:"v"`
	Confidence float64 `json:"confidence"`
	Provider   string  `json:"provider"`
	Model      string  `json:"model,omitempty"`
	ResponseID string  `json:"response_id,omitempty"`
	TokenCount int     `json:"token_count,omitempty"`
	IssuedAt   int64   `json:"issued_at"`
	ExpiresAt  int64   `json:"expires_at"`
}

func (r ObservedReceipt) signingPayload() ([]byte, error) {
	return json.Marshal(receiptSigningPayload{
		Version:    r.Version,
		Confidence: r.Confidence,
		Provider:   r.Provider,
		Model:      r.Model,
		ResponseID: r.ResponseID,
		TokenCount: r.TokenCount,
		IssuedAt:   r.IssuedAt,
		ExpiresAt:  r.ExpiresAt,
	})
}

// SignReceipt populates Version and Sig on r using HMAC-SHA256 with secret.
func SignReceipt(r ObservedReceipt, secret []byte) (ObservedReceipt, error) {
	if len(secret) == 0 {
		return ObservedReceipt{}, errors.New("llmproxy: signing secret is required")
	}
	if err := validateReceiptFields(r); err != nil {
		return ObservedReceipt{}, err
	}
	r.Version = ReceiptVersion
	payload, err := r.signingPayload()
	if err != nil {
		return ObservedReceipt{}, fmt.Errorf("llmproxy: marshal receipt payload: %w", err)
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(payload)
	r.Sig = hex.EncodeToString(mac.Sum(nil))
	return r, nil
}

// EncodeReceipt serializes a signed ObservedReceipt to a header-safe
// base64url string (without padding).
func EncodeReceipt(r ObservedReceipt) (string, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return "", fmt.Errorf("llmproxy: encode receipt: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// DecodeReceipt decodes a receipt from either a base64url-encoded string (the
// X-Lelu-Observed-Confidence header format) or a raw JSON object string.
func DecodeReceipt(encoded string) (ObservedReceipt, error) {
	trimmed := strings.TrimSpace(encoded)
	if trimmed == "" {
		return ObservedReceipt{}, errors.New("observed confidence receipt is empty")
	}
	var raw []byte
	if strings.HasPrefix(trimmed, "{") {
		raw = []byte(trimmed)
	} else {
		var err error
		raw, err = base64.RawURLEncoding.DecodeString(trimmed)
		if err != nil {
			// Also accept standard base64url with padding if a caller re-encoded it.
			raw, err = base64.URLEncoding.DecodeString(trimmed)
			if err != nil {
				return ObservedReceipt{}, fmt.Errorf("malformed observed confidence receipt encoding: %w", err)
			}
		}
	}
	var r ObservedReceipt
	if err := json.Unmarshal(raw, &r); err != nil {
		return ObservedReceipt{}, fmt.Errorf("malformed observed confidence receipt JSON: %w", err)
	}
	return r, nil
}

func validateReceiptFields(r ObservedReceipt) error {
	if math.IsNaN(r.Confidence) || math.IsInf(r.Confidence, 0) || r.Confidence < 0 || r.Confidence > 1 {
		return fmt.Errorf("observed confidence %.4f is out of range [0, 1]", r.Confidence)
	}
	if strings.TrimSpace(r.Provider) == "" {
		return errors.New("observed receipt provider is required")
	}
	if r.IssuedAt <= 0 {
		return errors.New("observed receipt issued_at must be positive")
	}
	if r.ExpiresAt <= r.IssuedAt {
		return errors.New("observed receipt expires_at must be after issued_at")
	}
	return nil
}

// VerifyReceipt decodes and cryptographically verifies an HMAC-SHA256 signed
// ObservedReceipt against secret at time now. It fails closed on any missing
// secret, malformed encoding, version mismatch, bad signature, out-of-range
// confidence, future issue timestamp, or expired receipt.
func VerifyReceipt(encoded string, secret []byte, now time.Time) (ObservedReceipt, error) {
	if len(secret) == 0 {
		return ObservedReceipt{}, errors.New("observed confidence verification is not configured")
	}
	r, err := DecodeReceipt(encoded)
	if err != nil {
		return ObservedReceipt{}, err
	}
	if r.Version != ReceiptVersion {
		return ObservedReceipt{}, fmt.Errorf("unsupported observed receipt version %q", r.Version)
	}
	if strings.TrimSpace(r.Sig) == "" {
		return ObservedReceipt{}, errors.New("observed receipt is missing signature")
	}
	gotSig, err := hex.DecodeString(r.Sig)
	if err != nil || len(gotSig) != sha256.Size {
		return ObservedReceipt{}, errors.New("observed receipt signature is malformed")
	}
	payload, err := r.signingPayload()
	if err != nil {
		return ObservedReceipt{}, fmt.Errorf("observed receipt payload: %w", err)
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(payload)
	expectedSig := mac.Sum(nil)
	if subtle.ConstantTimeCompare(gotSig, expectedSig) != 1 {
		return ObservedReceipt{}, errors.New("invalid observed confidence receipt signature")
	}
	if err := validateReceiptFields(r); err != nil {
		return ObservedReceipt{}, err
	}
	nowUnix := now.Unix()
	if r.IssuedAt > nowUnix+maxClockSkewSeconds {
		return ObservedReceipt{}, errors.New("observed confidence receipt issued_at is in the future")
	}
	if nowUnix > r.ExpiresAt {
		return ObservedReceipt{}, errors.New("observed confidence receipt has expired")
	}
	return r, nil
}

// ─── Provider-signed completion receipts ──────────────────────────────────────

// ProviderReceiptVerifier verifies a completion receipt natively signed by an
// upstream LLM provider (if and when providers offer them).
type ProviderReceiptVerifier interface {
	VerifyProviderReceipt(ctx context.Context, raw string, now time.Time) (ObservedReceipt, error)
}

// ProviderCompletionReceipt is the wire format for a provider-signed
// completion receipt verified with Ed25519. Either Confidence or a token-level
// signal (TokenLogProbs / TokenProbabilities) must be present and covered by
// the provider's Ed25519 signature.
type ProviderCompletionReceipt struct {
	Version            string    `json:"v"`
	Kind               string    `json:"kind"` // "provider_receipt"
	Provider           string    `json:"provider"`
	KeyID              string    `json:"key_id,omitempty"`
	Model              string    `json:"model,omitempty"`
	ResponseID         string    `json:"response_id,omitempty"`
	Confidence         *float64  `json:"confidence,omitempty"`
	TokenLogProbs      []float64 `json:"token_logprobs,omitempty"`
	TokenProbabilities []float64 `json:"token_probabilities,omitempty"`
	IssuedAt           int64     `json:"issued_at"`
	ExpiresAt          int64     `json:"expires_at"`
	Sig                string    `json:"sig"` // hex-encoded Ed25519 signature
}

type providerReceiptSigningPayload struct {
	Version            string    `json:"v"`
	Kind               string    `json:"kind"`
	Provider           string    `json:"provider"`
	KeyID              string    `json:"key_id,omitempty"`
	Model              string    `json:"model,omitempty"`
	ResponseID         string    `json:"response_id,omitempty"`
	Confidence         *float64  `json:"confidence,omitempty"`
	TokenLogProbs      []float64 `json:"token_logprobs,omitempty"`
	TokenProbabilities []float64 `json:"token_probabilities,omitempty"`
	IssuedAt           int64     `json:"issued_at"`
	ExpiresAt          int64     `json:"expires_at"`
}

func (p ProviderCompletionReceipt) signingPayload() ([]byte, error) {
	return json.Marshal(providerReceiptSigningPayload{
		Version:            p.Version,
		Kind:               p.Kind,
		Provider:           p.Provider,
		KeyID:              p.KeyID,
		Model:              p.Model,
		ResponseID:         p.ResponseID,
		Confidence:         p.Confidence,
		TokenLogProbs:      p.TokenLogProbs,
		TokenProbabilities: p.TokenProbabilities,
		IssuedAt:           p.IssuedAt,
		ExpiresAt:          p.ExpiresAt,
	})
}

// SignProviderReceipt signs a ProviderCompletionReceipt with an Ed25519
// private key and returns its base64url-encoded wire form.
func SignProviderReceipt(r ProviderCompletionReceipt, priv ed25519.PrivateKey) (string, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return "", errors.New("llmproxy: invalid Ed25519 private key")
	}
	r.Version = ReceiptVersion
	r.Kind = "provider_receipt"
	payload, err := r.signingPayload()
	if err != nil {
		return "", err
	}
	r.Sig = hex.EncodeToString(ed25519.Sign(priv, payload))
	raw, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// Ed25519ProviderVerifier verifies ProviderCompletionReceipts signed by a
// configured provider's Ed25519 public key.
type Ed25519ProviderVerifier struct {
	Provider  string
	KeyID     string
	PublicKey ed25519.PublicKey
}

// VerifyProviderReceipt verifies a provider-signed completion receipt and
// converts it into an ObservedReceipt.
func (v *Ed25519ProviderVerifier) VerifyProviderReceipt(_ context.Context, encoded string, now time.Time) (ObservedReceipt, error) {
	if v == nil || len(v.PublicKey) != ed25519.PublicKeySize {
		return ObservedReceipt{}, errors.New("provider receipt verifier is not configured")
	}
	trimmed := strings.TrimSpace(encoded)
	if trimmed == "" {
		return ObservedReceipt{}, errors.New("provider receipt is empty")
	}
	var raw []byte
	if strings.HasPrefix(trimmed, "{") {
		raw = []byte(trimmed)
	} else {
		var err error
		raw, err = base64.RawURLEncoding.DecodeString(trimmed)
		if err != nil {
			raw, err = base64.URLEncoding.DecodeString(trimmed)
			if err != nil {
				return ObservedReceipt{}, fmt.Errorf("malformed provider receipt encoding: %w", err)
			}
		}
	}
	var pr ProviderCompletionReceipt
	if err := json.Unmarshal(raw, &pr); err != nil {
		return ObservedReceipt{}, fmt.Errorf("malformed provider receipt JSON: %w", err)
	}
	if pr.Kind != "provider_receipt" || pr.Version != ReceiptVersion {
		return ObservedReceipt{}, errors.New("not a supported provider completion receipt")
	}
	if v.Provider != "" && !strings.EqualFold(pr.Provider, v.Provider) {
		return ObservedReceipt{}, fmt.Errorf("provider receipt issuer %q does not match expected %q", pr.Provider, v.Provider)
	}
	if v.KeyID != "" && pr.KeyID != v.KeyID {
		return ObservedReceipt{}, fmt.Errorf("provider receipt key_id %q does not match expected %q", pr.KeyID, v.KeyID)
	}
	sig, err := hex.DecodeString(pr.Sig)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return ObservedReceipt{}, errors.New("provider receipt signature is malformed")
	}
	payload, err := pr.signingPayload()
	if err != nil {
		return ObservedReceipt{}, err
	}
	if !ed25519.Verify(v.PublicKey, payload, sig) {
		return ObservedReceipt{}, errors.New("invalid provider completion receipt signature")
	}
	nowUnix := now.Unix()
	if pr.IssuedAt <= 0 || pr.ExpiresAt <= pr.IssuedAt {
		return ObservedReceipt{}, errors.New("provider receipt timestamps are invalid")
	}
	if pr.IssuedAt > nowUnix+maxClockSkewSeconds {
		return ObservedReceipt{}, errors.New("provider receipt issued_at is in the future")
	}
	if nowUnix > pr.ExpiresAt {
		return ObservedReceipt{}, errors.New("provider receipt has expired")
	}

	var score float64
	var tokenCount int
	switch {
	case len(pr.TokenLogProbs) > 0:
		score, err = confidence.ExtractScore(&confidence.Signal{
			Provider:      confidence.ProviderOpenAI,
			TokenLogProbs: pr.TokenLogProbs,
		})
		if err != nil {
			return ObservedReceipt{}, fmt.Errorf("provider receipt logprobs: %w", err)
		}
		tokenCount = len(pr.TokenLogProbs)
	case len(pr.TokenProbabilities) > 0:
		score, err = confidence.ExtractScore(&confidence.Signal{
			Provider:           confidence.ProviderBedrock,
			TokenProbabilities: pr.TokenProbabilities,
		})
		if err != nil {
			return ObservedReceipt{}, fmt.Errorf("provider receipt probabilities: %w", err)
		}
		tokenCount = len(pr.TokenProbabilities)
	case pr.Confidence != nil:
		score = *pr.Confidence
	default:
		return ObservedReceipt{}, errors.New("provider receipt carries no confidence or token signal")
	}

	out := ObservedReceipt{
		Version:    ReceiptVersion,
		Confidence: score,
		Provider:   pr.Provider,
		Model:      pr.Model,
		ResponseID: pr.ResponseID,
		TokenCount: tokenCount,
		IssuedAt:   pr.IssuedAt,
		ExpiresAt:  pr.ExpiresAt,
	}
	if err := validateReceiptFields(out); err != nil {
		return ObservedReceipt{}, err
	}
	return out, nil
}

// ─── Unified ReceiptVerifier ──────────────────────────────────────────────────

// ReceiptVerifier verifies observed confidence receipts from either the Lelu
// LLM proxy (HMAC-SHA256) or optional configured provider receipt verifiers.
type ReceiptVerifier struct {
	ProxySecret       []byte
	ProviderVerifiers []ProviderReceiptVerifier
	Now               func() time.Time
}

// NewVerifierFromEnv returns a ReceiptVerifier configured from
// LELU_LLM_PROXY_SECRET, or nil when the env var is unset or empty.
func NewVerifierFromEnv() *ReceiptVerifier {
	secret := strings.TrimSpace(os.Getenv(EnvSecret))
	if secret == "" {
		return nil
	}
	return &ReceiptVerifier{
		ProxySecret: []byte(secret),
	}
}

// Verify verifies raw against the configured proxy HMAC secret and any
// configured provider receipt verifiers. It always fails closed if nothing
// verifies the receipt.
func (v *ReceiptVerifier) Verify(ctx context.Context, raw string) (ObservedReceipt, error) {
	if v == nil || (len(v.ProxySecret) == 0 && len(v.ProviderVerifiers) == 0) {
		return ObservedReceipt{}, errors.New("observed confidence verification is not configured (set LELU_LLM_PROXY_SECRET)")
	}
	nowFn := v.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()

	var proxyErr error
	if len(v.ProxySecret) > 0 {
		r, err := VerifyReceipt(raw, v.ProxySecret, now)
		if err == nil {
			return r, nil
		}
		proxyErr = err
	}

	var providerErr error
	for _, pv := range v.ProviderVerifiers {
		if pv == nil {
			continue
		}
		r, err := pv.VerifyProviderReceipt(ctx, raw, now)
		if err == nil {
			return r, nil
		}
		providerErr = err
	}

	if proxyErr != nil {
		return ObservedReceipt{}, proxyErr
	}
	if providerErr != nil {
		return ObservedReceipt{}, providerErr
	}
	return ObservedReceipt{}, errors.New("observed confidence receipt could not be verified")
}
