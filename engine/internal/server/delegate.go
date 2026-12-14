package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/observability"
)

// ─── Agent Delegate ────────────────────────────────────────────────────────────

type agentDelegateRequest struct {
	TenantID   string   `json:"tenant_id"`
	Delegator  string   `json:"delegator"`
	Delegatee  string   `json:"delegatee"`
	ScopedTo   []string `json:"scoped_to"`
	TTLSeconds int64    `json:"ttl_seconds"`
	Confidence float64  `json:"confidence"`
	ActingFor  string   `json:"acting_for"`
}

type agentDelegateResponse struct {
	Token         string   `json:"token"`
	TokenID       string   `json:"token_id"`
	ExpiresAt     int64    `json:"expires_at"`
	Delegator     string   `json:"delegator"`
	Delegatee     string   `json:"delegatee"`
	GrantedScopes []string `json:"granted_scopes"`
	TraceID       string   `json:"trace_id"`
}

func (h *Handler) handleAgentDelegate(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	var req agentDelegateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if req.Delegator == "" || req.Delegatee == "" {
		writeError(w, http.StatusBadRequest, "delegator and delegatee are required")
		return
	}

	// See the identical override in handleAgentAuthorize. See Nate Howard's
	// review, finding #2.
	if principal, ok := principalFromContext(r.Context()); ok && !principal.IsStaticAdminKey && principal.UserID != "" {
		req.TenantID = principal.UserID
	}

	// Start enhanced delegation span with correlation tracking
	var span trace.Span
	ctx := r.Context()
	if h.agentTracer != nil {
		ctx, span = h.agentTracer.StartDelegationSpan(ctx, req.Delegator, req.Delegatee)
		defer span.End()

		// Start delegation chain tracking
		chainID := h.correlationMgr.StartDelegationChain(ctx, req.Delegator, req.Delegatee)
		if span != nil {
			span.SetAttributes(
				attribute.String("ai.correlation.chain_id", chainID),
				attribute.String("tenant_id", req.TenantID),
				attribute.Float64("confidence", req.Confidence),
				attribute.String(observability.AttrRequestActingFor, req.ActingFor),
			)
		}
	} else if h.tracer != nil {
		// Fallback to basic tracing
		var span trace.Span
		ctx, span = h.tracer.Start(ctx, "agent.delegate")
		defer span.End()
	}

	// Validate delegation rules via evaluator.
	dec, err := h.eval.CheckDelegation(ctx, req.Delegator, req.Delegatee, req.ScopedTo, req.Confidence)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !dec.Allowed {
		traceID := audit.NewTraceID()
		h.audit.LogEngineDecision(r.Context(), req.TenantID, req.Delegator,
			"agent:delegate", map[string]string{"delegatee": req.Delegatee},
			false, dec.Reason, req.Confidence, ms(start))

		// Record delegation metrics
		observability.RecordDelegation(req.Delegator, req.Delegatee, "denied")

		if h.agentTracer != nil && span != nil {
			h.agentTracer.RecordDecision(span, false, false, req.Confidence, 0, "delegation_denied")
		}

		writeJSON(w, http.StatusForbidden, map[string]any{
			"allowed":  false,
			"reason":   dec.Reason,
			"trace_id": traceID,
		})
		return
	}

	// Cap TTL to policy maximum.
	ttl := time.Duration(req.TTLSeconds) * time.Second
	if dec.MaxTTL > 0 {
		policyMax := time.Duration(dec.MaxTTL) * time.Second
		if ttl <= 0 || ttl > policyMax {
			ttl = policyMax
		}
	}
	if ttl <= 0 {
		ttl = 60 * time.Second // fallback
	}

	// Mint a child JIT token scoped to granted actions.
	scope := req.Delegatee
	if len(dec.GrantedScopes) > 0 {
		scope = strings.Join(dec.GrantedScopes, ",")
	}
	minted, err := h.tokenSvc.MintAgentToken(r.Context(), scope, req.ActingFor, ttl)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	traceID := audit.NewTraceID()
	h.audit.LogEngineDecision(r.Context(), req.TenantID, req.Delegator,
		"agent:delegate", map[string]string{"delegatee": req.Delegatee, "scope": scope},
		true, dec.Reason, req.Confidence, ms(start))

	// Record successful delegation metrics
	observability.RecordDelegation(req.Delegator, req.Delegatee, "allowed")

	if h.agentTracer != nil && span != nil {
		h.agentTracer.RecordDecision(span, true, false, req.Confidence, 0, "delegation_allowed")
		span.SetAttributes(
			attribute.StringSlice("granted_scopes", dec.GrantedScopes),
			attribute.String("token_id", minted.TokenID),
			attribute.Int64("ttl_seconds", int64(ttl.Seconds())),
		)
	}

	writeJSON(w, http.StatusOK, agentDelegateResponse{
		Token:         minted.Token,
		TokenID:       minted.TokenID,
		ExpiresAt:     minted.ExpiresAt.Unix(),
		Delegator:     req.Delegator,
		Delegatee:     req.Delegatee,
		GrantedScopes: dec.GrantedScopes,
		TraceID:       traceID,
	})
}
