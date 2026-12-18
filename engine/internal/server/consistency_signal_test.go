package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/tokens"
)

// #378: a Claude-based agent can send a lower-assurance consistency signal.
// It is scored against its own thresholds, reported as confidence_source
// "consistency", and never counted as a provider signal.

func consistencySignal(samples, agreeing int) *confidence.Signal {
	return &confidence.Signal{
		Provider:    confidence.ProviderAnthropic,
		Consistency: &confidence.Consistency{Samples: samples, Agreeing: agreeing},
	}
}

func TestConsistencySignal_FullAgreementAllows(t *testing.T) {
	h, buf := newDecisionHandlerWithSink(t)
	res, handled, _ := evaluate(t, h, agentAuthorizeRequest{
		Actor: "invoice_bot", Action: "view_invoices", Signal: consistencySignal(5, 5),
	})
	require.False(t, handled)
	assert.True(t, res.allowed)
	assert.Equal(t, "consistency", res.resp.ConfidenceSource)
	assert.False(t, res.resp.ProviderSignalPresent, "a consistency signal is not a provider signal")
	assert.Equal(t, 1.0, res.resp.ConfidenceUsed)

	h.audit.Close()
	got := lastAuditEvent(t, buf)
	assert.Equal(t, "consistency", got.ConfidenceSource)
	assert.False(t, got.ProviderSignalPresent)
}

// The same score passes the log-prob gate but not the consistency gate.
func TestConsistencySignal_HasItsOwnThresholds(t *testing.T) {
	h := newDecisionHandler(t, ConfidenceConfig{})

	res, handled, _ := evaluate(t, h, agentAuthorizeRequest{
		Actor: "invoice_bot", Action: "view_invoices",
		Signal: &confidence.Signal{Provider: confidence.ProviderBedrock, TokenProbabilities: []float64{0.92}},
	})
	require.False(t, handled)
	assert.True(t, res.allowed, "0.92 from log-probs meets the 0.90 threshold")
	assert.Equal(t, "logprobs", res.resp.ConfidenceSource)
	assert.True(t, res.resp.ProviderSignalPresent)

	res, handled, _ = evaluate(t, h, agentAuthorizeRequest{
		Actor: "invoice_bot", Action: "view_invoices",
		Signal: &confidence.Signal{Consistency: &confidence.Consistency{Method: confidence.MethodVerifier, Score: f64(0.92)}},
	})
	require.False(t, handled)
	assert.False(t, res.allowed, "0.92 from consistency is below the 0.95 consistency threshold")
	assert.True(t, res.requiresReview)
	assert.Contains(t, res.resp.Reason, "lower-assurance consistency signal")
	assert.Equal(t, "consistency", res.resp.ConfidenceSource)

	// 3/5 agreement is read_only for consistency; 0.6 would be read_only as
	// log-probs too, so check 2/5 is a deny.
	res, handled, _ = evaluate(t, h, agentAuthorizeRequest{
		Actor: "invoice_bot", Action: "view_invoices", Signal: consistencySignal(5, 2),
	})
	require.False(t, handled)
	assert.False(t, res.allowed)
	assert.False(t, res.requiresReview)
}

func TestConsistencySignal_ConfiguredThresholds(t *testing.T) {
	h := newDecisionHandler(t, ConfidenceConfig{Consistency: confidence.ConsistencyConfig{FullPermissionAbove: 0.99, MinSamples: 10}})
	_, handled, rec := evaluate(t, h, agentAuthorizeRequest{
		Actor: "invoice_bot", Action: "view_invoices", Signal: consistencySignal(5, 5),
	})
	assert.True(t, handled, "fewer samples than the configured minimum is rejected")
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	res, handled, _ := evaluate(t, h, agentAuthorizeRequest{
		Actor: "invoice_bot", Action: "view_invoices", Signal: consistencySignal(20, 19),
	})
	require.False(t, handled)
	assert.True(t, res.requiresReview, "0.95 is below the configured 0.99")
}

func TestConsistencySignal_InvalidConfigRejected(t *testing.T) {
	_, err := New(evaluator.New(), tokens.New(tokens.Config{SigningKey: "test-key"}), confidence.New(),
		audit.New(audit.Config{Sink: &discard{}}), nil, "",
		ConfidenceConfig{Consistency: confidence.ConsistencyConfig{FullPermissionAbove: 2}},
		EnforcementModeEnforce, nil, nil, nil, nil, nil)
	assert.Error(t, err)
}

func TestConsistencySignal_MalformedIsBadRequest(t *testing.T) {
	h := newDecisionHandler(t, ConfidenceConfig{})
	_, handled, rec := evaluate(t, h, agentAuthorizeRequest{
		Actor: "invoice_bot", Action: "view_invoices", Signal: consistencySignal(5, 6),
	})
	assert.True(t, handled)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

// Requests without the new field report a source and otherwise behave as
// before.
func TestConfidenceSource_ExistingRequests(t *testing.T) {
	h := newDecisionHandler(t, ConfidenceConfig{AllowUnverifiedConfidence: true, MissingSignalMode: MissingConfidenceReview})
	res, _, _ := evaluate(t, h, agentAuthorizeRequest{Actor: "invoice_bot", Action: "view_invoices", Confidence: f64(0.95)})
	assert.Equal(t, "self_reported", res.resp.ConfidenceSource)
	assert.True(t, res.allowed)

	_, handled, rec := evaluate(t, h, agentAuthorizeRequest{Actor: "invoice_bot", Action: "view_invoices"})
	require.True(t, handled)
	assert.Equal(t, "none", decodeResp(t, rec).ConfidenceSource)
}

func TestConsistencySignal_HTTPWireFormat(t *testing.T) {
	h, _ := newDecisionHandlerWithSink(t)
	body := `{"actor":"invoice_bot","action":"view_invoices","confidence_signal":{"provider":"anthropic","consistency":{"method":"self_consistency","samples":5,"agreeing":5}}}`
	rec := httptest.NewRecorder()
	h.handleAgentAuthorize(rec, httptest.NewRequest(http.MethodPost, "/v1/agent/authorize", strings.NewReader(body)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"confidence_source":"consistency"`)
	assert.Contains(t, rec.Body.String(), `"provider_signal_present":false`)
}
