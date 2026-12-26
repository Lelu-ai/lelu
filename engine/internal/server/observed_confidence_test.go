package server

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/llmproxy"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
)

// #377: Observed confidence end-to-end & forgery resistance tests.

var requireObservedPolicy = []byte(`
version: "1.0"
rules:
  - id: export-report-requires-observed
    match: "export_report"
    when: 'context.confidence_source != "observed"'
    decision: human_review
    reason: observed-confidence-required
roles:
  finance_agent:
    allow: [export_report]
agent_scopes:
  finance_bot:
    inherits: finance_agent
`)

func newObservedHandler(t *testing.T, verifier *llmproxy.ReceiptVerifier) (*Handler, *bytes.Buffer) {
	t.Helper()
	eval := evaluator.New()
	require.NoError(t, eval.LoadPolicyBytes(requireObservedPolicy))
	var auditBuf bytes.Buffer
	h, err := New(
		eval,
		tokens.New(tokens.Config{SigningKey: "test-key"}),
		confidence.New(),
		audit.New(audit.Config{Sink: &auditBuf}),
		nil,
		"",
		ConfidenceConfig{
			AllowUnverifiedConfidence: true,
			MissingSignalMode:         MissingConfidenceReview,
		},
		EnforcementModeEnforce,
		nil, nil, nil, nil, nil,
	)
	require.NoError(t, err)
	h.SetObservedConfidenceVerifier(verifier)
	return h, &auditBuf
}

func postAgentAuthorize(t *testing.T, h *Handler, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/agent/authorize", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	h.handleAgentAuthorize(rec, req)
	return rec
}

func TestObservedConfidence_EndToEnd_OpenAIProxyToAuthorize(t *testing.T) {
	secret := []byte("engine-and-proxy-shared-secret")
	now := time.Unix(1_700_000_000, 0)

	// 1. Mock OpenAI upstream returning real logprobs (exp(-0.02) ~= 0.9802).
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "chatcmpl-e2e-1",
			"model": "gpt-4o",
			"choices": [{
				"message": {"role": "assistant", "content": "transfer 500"},
				"logprobs": {
					"content": [
						{"token": "transfer", "logprob": -0.02},
						{"token": " 500", "logprob": -0.02}
					]
				}
			}]
		}`))
	}))
	defer upstream.Close()

	// 2. Lelu LLM proxy sits between the agent and OpenAI.
	proxyHandler, err := llmproxy.NewHandler(llmproxy.Config{
		UpstreamURL: upstream.URL,
		Provider:    "openai",
		Secret:      secret,
		ReceiptTTL:  5 * time.Minute,
		Now:         func() time.Time { return now },
	})
	require.NoError(t, err)
	proxySrv := httptest.NewServer(proxyHandler)
	defer proxySrv.Close()

	// 3. Agent calls OpenAI through the proxy and receives X-Lelu-Observed-Confidence.
	llmResp, err := http.Post(proxySrv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"model":"gpt-4o","logprobs":true}`))
	require.NoError(t, err)
	defer llmResp.Body.Close()
	receipt := llmResp.Header.Get(llmproxy.HeaderObservedConfidence)
	require.NotEmpty(t, receipt)

	// 4. Agent forwards the signed receipt to POST /v1/agent/authorize.
	h, auditBuf := newObservedHandler(t, &llmproxy.ReceiptVerifier{
		ProxySecret: secret,
		Now:         func() time.Time { return now.Add(30 * time.Second) },
	})
	rec := postAgentAuthorize(t, h, map[string]any{
		"actor":                       "finance_bot",
		"action":                      "export_report",
		"observed_confidence_receipt": receipt,
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var out agentAuthorizeResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.True(t, out.Allowed, "reason: %s", out.Reason)
	assert.False(t, out.RequiresHumanReview)
	assert.Equal(t, "observed", out.ConfidenceSource)
	assert.True(t, out.ProviderSignalPresent)
	assert.Greater(t, out.ConfidenceUsed, 0.95)

	// Audit event records confidence_source="observed".
	h.audit.Close()
	ev := lastAuditEvent(t, auditBuf)
	assert.Equal(t, "observed", ev.ConfidenceSource)
	assert.True(t, ev.ProviderSignalPresent)
}

func TestObservedConfidence_EndToEnd_BedrockProxyToAuthorize(t *testing.T) {
	secret := []byte("bedrock-proxy-secret")
	now := time.Unix(1_700_000_000, 0)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Amzn-Requestid", "aws-req-77")
		_, _ = w.Write([]byte(`{
			"output": {
				"message": {
					"role": "assistant",
					"content": [{"text": "wire"}],
					"logprobs": [
						{"token": "wire", "logprob": -0.01}
					]
				}
			}
		}`))
	}))
	defer upstream.Close()

	proxyHandler, err := llmproxy.NewHandler(llmproxy.Config{
		UpstreamURL: upstream.URL,
		Provider:    "bedrock",
		Secret:      secret,
		Now:         func() time.Time { return now },
	})
	require.NoError(t, err)
	proxySrv := httptest.NewServer(proxyHandler)
	defer proxySrv.Close()

	llmResp, err := http.Post(proxySrv.URL+"/model/meta.llama3-70b-instruct-v1:0/converse", "application/json", strings.NewReader(`{}`))
	require.NoError(t, err)
	defer llmResp.Body.Close()
	receipt := llmResp.Header.Get(llmproxy.HeaderObservedConfidence)
	require.NotEmpty(t, receipt)

	h, _ := newObservedHandler(t, &llmproxy.ReceiptVerifier{
		ProxySecret: secret,
		Now:         func() time.Time { return now.Add(10 * time.Second) },
	})
	// Test the confidence_receipt alias too.
	rec := postAgentAuthorize(t, h, map[string]any{
		"actor":              "finance_bot",
		"action":             "export_report",
		"confidence_receipt": receipt,
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var out agentAuthorizeResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.True(t, out.Allowed, "reason: %s", out.Reason)
	assert.Equal(t, "observed", out.ConfidenceSource)
	assert.True(t, out.ProviderSignalPresent)
}

func TestObservedConfidence_ForgeryAndTamperingRejected(t *testing.T) {
	secret := []byte("real-proxy-secret")
	now := time.Unix(1_700_000_000, 0)

	validReceipt, err := llmproxy.SignReceipt(llmproxy.ObservedReceipt{
		Confidence: 0.60,
		Provider:   "openai",
		Model:      "gpt-4o",
		ResponseID: "chatcmpl-low",
		TokenCount: 2,
		IssuedAt:   now.Unix(),
		ExpiresAt:  now.Add(2 * time.Minute).Unix(),
	}, secret)
	require.NoError(t, err)

	h, _ := newObservedHandler(t, &llmproxy.ReceiptVerifier{
		ProxySecret: secret,
		Now:         func() time.Time { return now.Add(30 * time.Second) },
	})

	t.Run("tampered confidence score is rejected", func(t *testing.T) {
		tampered := validReceipt
		tampered.Confidence = 0.99
		tok, err := llmproxy.EncodeReceipt(tampered)
		require.NoError(t, err)

		rec := postAgentAuthorize(t, h, map[string]any{
			"actor":                       "finance_bot",
			"action":                      "export_report",
			"observed_confidence_receipt": tok,
		})
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "signature")
	})

	t.Run("wrong secret is rejected", func(t *testing.T) {
		forged, err := llmproxy.SignReceipt(llmproxy.ObservedReceipt{
			Confidence: 0.99,
			Provider:   "openai",
			IssuedAt:   now.Unix(),
			ExpiresAt:  now.Add(5 * time.Minute).Unix(),
		}, []byte("attacker-guessed-secret"))
		require.NoError(t, err)
		tok, err := llmproxy.EncodeReceipt(forged)
		require.NoError(t, err)

		rec := postAgentAuthorize(t, h, map[string]any{
			"actor":                       "finance_bot",
			"action":                      "export_report",
			"observed_confidence_receipt": tok,
		})
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "signature")
	})

	t.Run("expired receipt is rejected", func(t *testing.T) {
		tok, err := llmproxy.EncodeReceipt(validReceipt)
		require.NoError(t, err)

		hLater, _ := newObservedHandler(t, &llmproxy.ReceiptVerifier{
			ProxySecret: secret,
			Now:         func() time.Time { return now.Add(10 * time.Minute) },
		})
		rec := postAgentAuthorize(t, hLater, map[string]any{
			"actor":                       "finance_bot",
			"action":                      "export_report",
			"observed_confidence_receipt": tok,
		})
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "expired")
	})

	t.Run("receipt rejected when engine has no verifier configured", func(t *testing.T) {
		tok, err := llmproxy.EncodeReceipt(validReceipt)
		require.NoError(t, err)

		hUnconfigured, _ := newObservedHandler(t, nil)
		rec := postAgentAuthorize(t, hUnconfigured, map[string]any{
			"actor":                       "finance_bot",
			"action":                      "export_report",
			"observed_confidence_receipt": tok,
		})
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "LELU_LLM_PROXY_SECRET")
	})

	t.Run("self-claimed confidence_source=observed is ignored and held for review", func(t *testing.T) {
		// Agent tries to claim confidence_source: "observed" without a valid receipt.
		rec := postAgentAuthorize(t, h, map[string]any{
			"actor":             "finance_bot",
			"action":            "export_report",
			"confidence":        0.99,
			"confidence_source": "observed",
		})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out agentAuthorizeResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		assert.Equal(t, "self_reported", out.ConfidenceSource)
		assert.False(t, out.Allowed)
		assert.True(t, out.RequiresHumanReview)
		assert.Contains(t, out.Reason, "observed-confidence-required")

		// Even with caller-submitted logprobs + fake confidence_source="observed",
		// server reports "logprobs" (NOT "observed") and policy holds for review.
		rec2 := postAgentAuthorize(t, h, map[string]any{
			"actor":             "finance_bot",
			"action":            "export_report",
			"confidence_source": "observed",
			"confidence_signal": map[string]any{
				"provider":       "openai",
				"token_logprobs": []float64{-0.01, -0.01},
			},
		})
		require.Equal(t, http.StatusOK, rec2.Code, rec2.Body.String())
		var out2 agentAuthorizeResponse
		require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &out2))
		assert.Equal(t, "logprobs", out2.ConfidenceSource)
		assert.False(t, out2.Allowed)
		assert.True(t, out2.RequiresHumanReview)
		assert.Contains(t, out2.Reason, "observed-confidence-required")
	})

	t.Run("strict fields accepts observed_confidence_receipt and rejects confidence_source", func(t *testing.T) {
		t.Setenv("LELU_STRICT_REQUEST_FIELDS", "true")
		tok, err := llmproxy.EncodeReceipt(validReceipt)
		require.NoError(t, err)

		// Valid receipt field passes strict validation (confidence 0.60 -> read_only/blocked, not 400).
		rec := postAgentAuthorize(t, h, map[string]any{
			"actor":                       "finance_bot",
			"action":                      "export_report",
			"observed_confidence_receipt": tok,
		})
		assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		// Client-supplied confidence_source is rejected under strict fields.
		recBad := postAgentAuthorize(t, h, map[string]any{
			"actor":             "finance_bot",
			"action":            "export_report",
			"confidence":        0.99,
			"confidence_source": "observed",
		})
		assert.Equal(t, http.StatusBadRequest, recBad.Code)
		assert.Contains(t, recBad.Body.String(), "unknown field")
	})
}

func TestObservedConfidence_ProviderSignedCompletionReceipt(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	now := time.Unix(1_700_000_000, 0)

	providerTok, err := llmproxy.SignProviderReceipt(llmproxy.ProviderCompletionReceipt{
		Provider:      "openai",
		KeyID:         "openai-k1",
		Model:         "gpt-4o",
		ResponseID:    "chatcmpl-signed-1",
		TokenLogProbs: []float64{-0.01, -0.02},
		IssuedAt:      now.Unix(),
		ExpiresAt:     now.Add(5 * time.Minute).Unix(),
	}, priv)
	require.NoError(t, err)

	h, _ := newObservedHandler(t, &llmproxy.ReceiptVerifier{
		ProviderVerifiers: []llmproxy.ProviderReceiptVerifier{
			&llmproxy.Ed25519ProviderVerifier{
				Provider:  "openai",
				KeyID:     "openai-k1",
				PublicKey: pub,
			},
		},
		Now: func() time.Time { return now.Add(10 * time.Second) },
	})

	rec := postAgentAuthorize(t, h, map[string]any{
		"actor":                       "finance_bot",
		"action":                      "export_report",
		"observed_confidence_receipt": providerTok,
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out agentAuthorizeResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.True(t, out.Allowed, "reason: %s", out.Reason)
	assert.Equal(t, "observed", out.ConfidenceSource)
	assert.True(t, out.ProviderSignalPresent)
}
