package llmproxy

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSignAndVerifyReceipt_RoundTrip(t *testing.T) {
	secret := []byte("super-secret-proxy-key")
	now := time.Unix(1_700_000_000, 0)

	signed, err := SignReceipt(ObservedReceipt{
		Confidence: 0.94,
		Provider:   "openai",
		Model:      "gpt-4o",
		ResponseID: "chatcmpl-123",
		TokenCount: 5,
		IssuedAt:   now.Unix(),
		ExpiresAt:  now.Add(5 * time.Minute).Unix(),
	}, secret)
	require.NoError(t, err)
	assert.Equal(t, ReceiptVersion, signed.Version)
	assert.NotEmpty(t, signed.Sig)

	encoded, err := EncodeReceipt(signed)
	require.NoError(t, err)

	got, err := VerifyReceipt(encoded, secret, now.Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, signed, got)

	// Raw JSON form is also accepted.
	rawJSON, err := json.Marshal(signed)
	require.NoError(t, err)
	gotJSON, err := VerifyReceipt(string(rawJSON), secret, now.Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, signed, gotJSON)
}

func TestVerifyReceipt_RejectsTamperingWrongSecretExpiredAndBounds(t *testing.T) {
	secret := []byte("proxy-secret-1")
	now := time.Unix(1_700_000_000, 0)

	signed, err := SignReceipt(ObservedReceipt{
		Confidence: 0.62,
		Provider:   "openai",
		Model:      "gpt-4o",
		ResponseID: "chatcmpl-abc",
		TokenCount: 3,
		IssuedAt:   now.Unix(),
		ExpiresAt:  now.Add(2 * time.Minute).Unix(),
	}, secret)
	require.NoError(t, err)
	encoded, err := EncodeReceipt(signed)
	require.NoError(t, err)

	t.Run("tampered confidence", func(t *testing.T) {
		tampered := signed
		tampered.Confidence = 0.99
		tok, err := EncodeReceipt(tampered)
		require.NoError(t, err)
		_, err = VerifyReceipt(tok, secret, now)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "signature")
	})

	t.Run("tampered expiry", func(t *testing.T) {
		tampered := signed
		tampered.ExpiresAt = now.Add(24 * time.Hour).Unix()
		tok, err := EncodeReceipt(tampered)
		require.NoError(t, err)
		_, err = VerifyReceipt(tok, secret, now)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "signature")
	})

	t.Run("wrong secret", func(t *testing.T) {
		_, err := VerifyReceipt(encoded, []byte("wrong-secret"), now)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "signature")
	})

	t.Run("empty secret fails closed", func(t *testing.T) {
		_, err := VerifyReceipt(encoded, nil, now)
		require.Error(t, err)
	})

	t.Run("expired receipt", func(t *testing.T) {
		_, err := VerifyReceipt(encoded, secret, now.Add(3*time.Minute))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "expired")
	})

	t.Run("future issued_at beyond skew", func(t *testing.T) {
		_, err := VerifyReceipt(encoded, secret, now.Add(-5*time.Minute))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "future")
	})

	t.Run("unsupported version", func(t *testing.T) {
		bad := signed
		bad.Version = "99"
		raw, _ := json.Marshal(bad)
		_, err := VerifyReceipt(base64.RawURLEncoding.EncodeToString(raw), secret, now)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "version")
	})
}

func TestExtractFromResponse_OpenAI(t *testing.T) {
	body := []byte(`{
		"id": "chatcmpl-99",
		"model": "gpt-4o",
		"choices": [{
			"index": 0,
			"message": {"role": "assistant", "content": "ok"},
			"logprobs": {
				"content": [
					{"token": "o", "logprob": -0.02},
					{"token": "k", "logprob": -0.04}
				]
			}
		}]
	}`)
	sig, ok, err := ExtractFromResponse("auto", "/v1/chat/completions", nil, body)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "openai", sig.Provider)
	assert.Equal(t, "gpt-4o", sig.Model)
	assert.Equal(t, "chatcmpl-99", sig.ResponseID)
	assert.Equal(t, 2, sig.TokenCount)
	expected := (math.Exp(-0.02) + math.Exp(-0.04)) / 2
	assert.InDelta(t, expected, sig.Confidence, 1e-9)

	// Missing logprobs returns ok=false with no error.
	noLogProbs := []byte(`{"id":"chatcmpl-1","choices":[{"message":{"content":"hi"}}]}`)
	_, ok, err = ExtractFromResponse("openai", "/v1/chat/completions", nil, noLogProbs)
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestExtractFromResponse_Bedrock(t *testing.T) {
	t.Run("converse output.message.logprobs", func(t *testing.T) {
		headers := http.Header{"X-Amzn-Requestid": []string{"req-bedrock-1"}}
		body := []byte(`{
			"output": {
				"message": {
					"role": "assistant",
					"content": [{"text": "approved"}],
					"logprobs": [
						{"token": "app", "logprob": -0.01},
						{"token": "roved", "logprob": -0.03}
					]
				}
			}
		}`)
		sig, ok, err := ExtractFromResponse("auto", "/model/meta.llama3-70b-instruct-v1:0/converse", headers, body)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, "bedrock", sig.Provider)
		assert.Equal(t, "meta.llama3-70b-instruct-v1:0", sig.Model)
		assert.Equal(t, "req-bedrock-1", sig.ResponseID)
		assert.Equal(t, 2, sig.TokenCount)
		expected := (math.Exp(-0.01) + math.Exp(-0.03)) / 2
		assert.InDelta(t, expected, sig.Confidence, 1e-9)
	})

	t.Run("cohere token_likelihoods on invoke", func(t *testing.T) {
		body := []byte(`{
			"generations": [{
				"id": "gen-42",
				"text": "yes",
				"token_likelihoods": [
					{"token": "yes", "likelihood": -0.05}
				]
			}]
		}`)
		sig, ok, err := ExtractFromResponse("bedrock", "/model/cohere.command-text-v14/invoke", nil, body)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, "bedrock", sig.Provider)
		assert.Equal(t, "cohere.command-text-v14", sig.Model)
		assert.Equal(t, "gen-42", sig.ResponseID)
		assert.InDelta(t, math.Exp(-0.05), sig.Confidence, 1e-9)
	})

	t.Run("token_probabilities", func(t *testing.T) {
		body := []byte(`{"token_probabilities": [0.95, 0.91]}`)
		sig, ok, err := ExtractFromResponse("bedrock", "/model/amazon.titan-text-express-v1/invoke", nil, body)
		require.NoError(t, err)
		require.True(t, ok)
		assert.InDelta(t, 0.93, sig.Confidence, 1e-9)
	})
}

func TestHandler_OpenAIProxyAttachesSignedReceipt(t *testing.T) {
	secret := []byte("shared-hmac-secret")
	now := time.Unix(1_700_000_000, 0)
	upstreamBody := `{"id":"chatcmpl-xyz","model":"gpt-4o","choices":[{"message":{"role":"assistant","content":"hi"},"logprobs":{"content":[{"token":"hi","logprob":-0.05}]}}]}`

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/chat/completions", r.URL.Path)
		assert.Equal(t, "Bearer sk-test", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(upstreamBody))
	}))
	defer upstream.Close()

	h, err := NewHandler(Config{
		UpstreamURL: upstream.URL,
		Provider:    "openai",
		Secret:      secret,
		ReceiptTTL:  5 * time.Minute,
		Now:         func() time.Time { return now },
	})
	require.NoError(t, err)
	proxySrv := httptest.NewServer(h)
	defer proxySrv.Close()

	req, err := http.NewRequest(http.MethodPost, proxySrv.URL+"/v1/chat/completions", strings.NewReader(`{"model":"gpt-4o","logprobs":true}`))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer sk-test")
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	gotBody, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, upstreamBody, string(gotBody))

	receiptHeader := resp.Header.Get(HeaderObservedConfidence)
	require.NotEmpty(t, receiptHeader)

	verified, err := VerifyReceipt(receiptHeader, secret, now.Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, "openai", verified.Provider)
	assert.Equal(t, "gpt-4o", verified.Model)
	assert.Equal(t, "chatcmpl-xyz", verified.ResponseID)
	assert.Equal(t, 1, verified.TokenCount)
	assert.InDelta(t, math.Exp(-0.05), verified.Confidence, 1e-9)
}

func TestHandler_StripsSpoofedUpstreamHeader(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// Upstream tries to spoof the receipt header on a response with no logprobs.
		w.Header().Set(HeaderObservedConfidence, "spoofed-receipt")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-no-lp","choices":[{"message":{"content":"hi"}}]}`))
	}))
	defer upstream.Close()

	h, err := NewHandler(Config{
		UpstreamURL: upstream.URL,
		Secret:      []byte("proxy-secret"),
	})
	require.NoError(t, err)
	proxySrv := httptest.NewServer(h)
	defer proxySrv.Close()

	resp, err := http.Post(proxySrv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{}`))
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Empty(t, resp.Header.Get(HeaderObservedConfidence))
}

func TestHandler_GzippedUpstreamResponse(t *testing.T) {
	secret := []byte("gzip-secret")
	now := time.Unix(1_700_000_000, 0)
	plain := `{"id":"chatcmpl-gz","model":"gpt-4o","choices":[{"logprobs":{"content":[{"token":"ok","logprob":-0.01}]}}]}`

	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	_, err := gz.Write([]byte(plain))
	require.NoError(t, err)
	require.NoError(t, gz.Close())

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(gzBuf.Bytes())
	}))
	defer upstream.Close()

	h, err := NewHandler(Config{
		UpstreamURL: upstream.URL,
		Secret:      secret,
		Now:         func() time.Time { return now },
	})
	require.NoError(t, err)
	proxySrv := httptest.NewServer(h)
	defer proxySrv.Close()

	req, err := http.NewRequest(http.MethodPost, proxySrv.URL+"/v1/chat/completions", strings.NewReader(`{}`))
	require.NoError(t, err)
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	receiptHeader := resp.Header.Get(HeaderObservedConfidence)
	require.NotEmpty(t, receiptHeader)
	verified, err := VerifyReceipt(receiptHeader, secret, now)
	require.NoError(t, err)
	assert.InDelta(t, math.Exp(-0.01), verified.Confidence, 1e-9)
}

func TestHandler_OversizedBodyNotTruncated(t *testing.T) {
	largeBody := `{"id":"big","padding":"` + strings.Repeat("a", 2048) + `"}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(largeBody))
	}))
	defer upstream.Close()

	h, err := NewHandler(Config{
		UpstreamURL:  upstream.URL,
		Secret:       []byte("secret"),
		MaxBodyBytes: 128,
	})
	require.NoError(t, err)
	proxySrv := httptest.NewServer(h)
	defer proxySrv.Close()

	resp, err := http.Post(proxySrv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{}`))
	require.NoError(t, err)
	defer resp.Body.Close()

	got, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, largeBody, string(got))
	assert.Empty(t, resp.Header.Get(HeaderObservedConfidence))
}

func TestEd25519ProviderVerifier(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	_, otherPriv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)

	now := time.Unix(1_700_000_000, 0)
	tok, err := SignProviderReceipt(ProviderCompletionReceipt{
		Provider:      "openai",
		KeyID:         "openai-2026-01",
		Model:         "gpt-4o",
		ResponseID:    "chatcmpl-prov-1",
		TokenLogProbs: []float64{-0.02, -0.04},
		IssuedAt:      now.Unix(),
		ExpiresAt:     now.Add(5 * time.Minute).Unix(),
	}, priv)
	require.NoError(t, err)

	verifier := &ReceiptVerifier{
		ProxySecret: []byte("proxy-secret"),
		ProviderVerifiers: []ProviderReceiptVerifier{
			&Ed25519ProviderVerifier{
				Provider:  "openai",
				KeyID:     "openai-2026-01",
				PublicKey: pub,
			},
		},
		Now: func() time.Time { return now.Add(time.Minute) },
	}

	got, err := verifier.Verify(context.Background(), tok)
	require.NoError(t, err)
	assert.Equal(t, "openai", got.Provider)
	assert.Equal(t, "chatcmpl-prov-1", got.ResponseID)
	assert.Equal(t, 2, got.TokenCount)
	assert.InDelta(t, (math.Exp(-0.02)+math.Exp(-0.04))/2, got.Confidence, 1e-9)

	// Wrong signing key is rejected.
	badTok, err := SignProviderReceipt(ProviderCompletionReceipt{
		Provider:      "openai",
		KeyID:         "openai-2026-01",
		TokenLogProbs: []float64{-0.01},
		IssuedAt:      now.Unix(),
		ExpiresAt:     now.Add(5 * time.Minute).Unix(),
	}, otherPriv)
	require.NoError(t, err)
	_, err = verifier.Verify(context.Background(), badTok)
	require.Error(t, err)
}
