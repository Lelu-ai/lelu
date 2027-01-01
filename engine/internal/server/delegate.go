package server

import (
	"context"
	"encoding/json"
	"fmt"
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
	// DelegatorVerified is true when an agent token or a named agent key
	// proved the delegator, as actor_verified is for authorize.
	DelegatorVerified bool `json:"delegator_verified"`
}

// resolveDelegator verifies who is delegating, with the same proof and the
// same LELU_REQUIRE_VERIFIED_ACTOR setting as authorize: can_delegate rules
// are keyed on the delegator, so an unproven name would let one agent use
// another's delegation rights. It also verifies X-Lelu-User-Token, so the
// acting_for put in the minted token is the user's when a token is sent.
//
// The returned request carries the verified identity: Actor is the agent,
// policyScope the agent_scopes name its rules are under, if mapped. On a
// failure it returns the HTTP status and message to send.
func (h *Handler) resolveDelegator(ctx context.Context, r *http.Request, req *agentDelegateRequest) (agentAuthorizeRequest, int, string) {
	ident := agentAuthorizeRequest{TenantID: req.TenantID, Actor: req.Delegator, ActingFor: req.ActingFor}
	if status, msg := h.resolveAgentActor(ctx, r, &ident); status != 0 {
		return ident, status, msg
	}
	// Authorize lets the token replace the claimed actor. Here the claimed
	// delegator is refused if it names someone else: a caller asking for
	// another agent's rights should not get a token for its own instead.
	if ident.actorVerified && req.Delegator != ident.Actor && (ident.policyScope == "" || req.Delegator != ident.policyScope) {
		return ident, http.StatusForbidden, fmt.Sprintf("delegator %q does not match the agent token's agent %q", req.Delegator, ident.Actor)
	}
	// Authorize can hold an unverified call for a reviewer; delegation has no
	// review step, so it is refused instead of minting a token.
	if ident.unverifiedReview {
		return ident, http.StatusForbidden, "delegator is not verified (LELU_REQUIRE_VERIFIED_ACTOR=review), and a delegation can't be held for review: send an X-Lelu-Agent-Token from a trusted issuer, or use an agent key named after the delegator"
	}
	return ident, 0, ""
}

// auditDelegation records a delegation decision with how the delegator was
// proven.
func (h *Handler) auditDelegation(req agentDelegateRequest, ident agentAuthorizeRequest, resource map[string]string, traceID string, allowed bool, reason string, latencyMS float64) {
	decision := "denied"
	if allowed {
		decision = "allowed"
	}
	if ident.policyScope != "" {
		resource["policy_scope"] = ident.policyScope
	}
	h.audit.Log(audit.Event{
		TraceID:         traceID,
		TenantID:        req.TenantID,
		Actor:           ident.Actor,
		ActorVerified:   ident.actorVerified,
		ActorMethod:     ident.agentIdentity.Method,
		ActorIssuer:     ident.agentIdentity.Issuer,
		DelegationChain: delegationChain(ident),
		Action:          "agent:delegate",
		Resource:        resource,
		EngineResource:  true,
		ConfidenceScore: req.Confidence,
		Decision:        decision,
		Reason:          reason,
		LatencyMS:       latencyMS,
	})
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

	ident, status, msg := h.resolveDelegator(r.Context(), r, &req)
	if status != 0 {
		// Recorded under the calling credential, not the name it claimed.
		h.auditSecurityEvent(r, "agent:delegate", "denied", msg, map[string]string{
			"delegator": req.Delegator,
			"delegatee": req.Delegatee,
		})
		observability.RecordDelegation("unverified", req.Delegatee, "denied")
		writeError(w, status, msg)
		return
	}
	req.ActingFor = ident.ActingFor
	policyDelegator := ident.Actor
	if ident.policyScope != "" {
		policyDelegator = ident.policyScope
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
	dec, err := h.eval.CheckDelegation(ctx, policyDelegator, req.Delegatee, req.ScopedTo, req.Confidence)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !dec.Allowed {
		traceID := audit.NewTraceID()
		h.auditDelegation(req, ident, map[string]string{"delegatee": req.Delegatee},
			traceID, false, dec.Reason, ms(start))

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

	delegation, refusal := nextDelegation(ident, req.Delegatee, dec.GrantedScopes)
	if refusal != "" {
		traceID := audit.NewTraceID()
		h.auditDelegation(req, ident, map[string]string{"delegatee": req.Delegatee},
			traceID, false, refusal, ms(start))
		observability.RecordDelegation(req.Delegator, req.Delegatee, "denied")
		if h.agentTracer != nil && span != nil {
			h.agentTracer.RecordDecision(span, false, false, req.Confidence, 0, "delegation_denied")
		}
		writeJSON(w, http.StatusForbidden, map[string]any{
			"allowed":  false,
			"reason":   refusal,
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
	// A delegation ends no later than the one it was made from.
	if ident.delegation != nil {
		if left := time.Until(ident.delegation.ExpiresAt.Time); ttl > left {
			ttl = left
		}
	}

	// Mint the token the sub-agent sends in X-Lelu-Delegation-Token.
	minted, err := h.tokenSvc.MintDelegationToken(r.Context(), delegation, req.ActingFor, ttl)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// So the agent that delegated can revoke it (DELETE /v1/tokens/{id}).
	if p, ok := principalFromContext(r.Context()); ok && p.EffectiveClass() == ClassAgent && p.CredentialID != "" {
		h.recordTokenOwner(minted.TokenID, p.CredentialID)
	}

	traceID := audit.NewTraceID()
	h.auditDelegation(req, ident, map[string]string{
		"delegatee": req.Delegatee,
		"scope":     strings.Join(dec.GrantedScopes, ","),
		"token_id":  minted.TokenID,
	}, traceID, true, dec.Reason, ms(start))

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

		DelegatorVerified: ident.actorVerified,
	})
}
