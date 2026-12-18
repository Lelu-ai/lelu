package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/lelu-ai/lelu/engine/internal/alignment"
	"github.com/lelu-ai/lelu/engine/internal/audit"
	"github.com/lelu-ai/lelu/engine/internal/confidence"
	"github.com/lelu-ai/lelu/engine/internal/evaluator"
	"github.com/lelu-ai/lelu/engine/internal/exactjson"
	"github.com/lelu-ai/lelu/engine/internal/incident"
	"github.com/lelu-ai/lelu/engine/internal/injection"
	"github.com/lelu-ai/lelu/engine/internal/mcptools"
	"github.com/lelu-ai/lelu/engine/internal/observability"
	"github.com/lelu-ai/lelu/engine/internal/oidcverify"
	"github.com/lelu-ai/lelu/engine/internal/queue"
)

// ─── Authorize ────────────────────────────────────────────────────────────────

type authorizeRequest struct {
	TenantID string         `json:"tenant_id"`
	UserID   string         `json:"user_id"`
	Action   string         `json:"action"`
	Resource resourceFields `json:"resource"`
}

type authorizeResponse struct {
	Allowed          bool   `json:"allowed"`
	Reason           string `json:"reason"`
	TraceID          string `json:"trace_id"`
	ShadowMode       bool   `json:"shadow_mode,omitempty"`
	WouldHaveAllowed *bool  `json:"would_have_allowed,omitempty"`
	WouldHaveReason  string `json:"would_have_reason,omitempty"`
}

func (h *Handler) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	var req authorizeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if audit.IsReservedAction(req.Action) {
		writeError(w, http.StatusBadRequest, reservedActionError(req.Action))
		return
	}

	// See the identical override in handleAgentAuthorize — a platform-
	// verified key's UserID is the trust boundary, not the self-reported
	// TenantID in the body. See Nate Howard's review, finding #2.
	if principal, ok := principalFromContext(r.Context()); ok && !principal.IsStaticAdminKey && principal.UserID != "" {
		req.TenantID = principal.UserID
	}

	if key := rateLimitKey(r.Context(), req.TenantID); h.rateLimit != nil && !h.rateLimit.AllowAuth(key) {
		h.writeRateLimitedAudited(w, r, key, "authorize", h.rateLimit.AuthRetryAfter(key))
		return
	}

	dec, err := h.eval.Evaluate(r.Context(), evaluator.AuthRequest{
		TenantID: req.TenantID,
		UserID:   req.UserID,
		Action:   req.Action,
		Resource: req.Resource,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	traceID := audit.NewTraceID()
	h.audit.LogDecision(r.Context(), req.TenantID, req.UserID, req.Action, req.Resource, dec.Allowed, dec.Reason, 0, ms(start))

	authDecisionsTotal.WithLabelValues("human", fmt.Sprintf("%t", dec.Allowed)).Inc()

	allowed := dec.Allowed
	reason := dec.Reason
	var wouldHaveAllowed *bool
	var wouldHaveReason string
	shadowMode := false
	if h.mode == EnforcementModeShadow {
		shadowMode = true
		wouldHaveAllowed = boolPtr(dec.Allowed)
		wouldHaveReason = dec.Reason
		h.shadow.record(outcomeFrom(dec.Allowed, false))
		allowed = true
		reason = "shadow mode: action allowed (observation only)"
	}
	h.notifyIncident(r.Context(), incident.Event{
		Type:                "authorization.denied",
		Severity:            "high",
		TenantID:            req.TenantID,
		Actor:               req.UserID,
		Action:              req.Action,
		TraceID:             traceID,
		Reason:              dec.Reason,
		Decision:            decisionString(allowed, false),
		RequiresHumanReview: false,
		Resource:            req.Resource,
	}, allowed, false)

	writeJSON(w, http.StatusOK, authorizeResponse{
		Allowed:          allowed,
		Reason:           reason,
		TraceID:          traceID,
		ShadowMode:       shadowMode,
		WouldHaveAllowed: wouldHaveAllowed,
		WouldHaveReason:  wouldHaveReason,
	})
}

// ─── Agent Authorize ─────────────────────────────────────────────────────────

const (
	minJustificationLen = 10
	maxJustificationLen = 4096
	justifyChallengeTTL = 10 * time.Minute
	justifyMaxPending   = 10_000
)

type justifyChallenge struct {
	fingerprint string
	tenantID    string
	actor       string
	createdAt   time.Time
	expiresAt   time.Time
}

func (h *Handler) issueJustifyChallenge(tenantID, actor, fingerprint string) string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	token := hex.EncodeToString(raw[:])
	now := time.Now()

	h.justifyMu.Lock()
	defer h.justifyMu.Unlock()
	if h.justifyPending == nil {
		h.justifyPending = make(map[string]justifyChallenge)
	}
	if len(h.justifyPending) >= justifyMaxPending {
		for k, v := range h.justifyPending {
			if now.After(v.expiresAt) {
				delete(h.justifyPending, k)
			}
		}
		// Evict the oldest entry rather than wiping every agent's challenges.
		for len(h.justifyPending) >= justifyMaxPending {
			var oldestKey string
			var oldestTime time.Time
			for k, v := range h.justifyPending {
				if oldestKey == "" || v.createdAt.Before(oldestTime) {
					oldestKey = k
					oldestTime = v.createdAt
				}
			}
			if oldestKey == "" {
				break
			}
			delete(h.justifyPending, oldestKey)
		}
	}
	h.justifyPending[token] = justifyChallenge{
		fingerprint: fingerprint,
		tenantID:    tenantID,
		actor:       actor,
		createdAt:   now,
		expiresAt:   now.Add(justifyChallengeTTL),
	}
	return token
}

func (h *Handler) consumeJustifyChallenge(token, tenantID, actor, fingerprint string) bool {
	h.justifyMu.Lock()
	defer h.justifyMu.Unlock()
	if h.justifyPending == nil {
		return false
	}
	ch, ok := h.justifyPending[token]
	if !ok {
		return false
	}
	delete(h.justifyPending, token)
	if time.Now().After(ch.expiresAt) {
		return false
	}
	if ch.tenantID != tenantID || ch.actor != actor {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(ch.fingerprint), []byte(fingerprint)) == 1
}

type agentAuthorizeRequest struct {
	TenantID   string             `json:"tenant_id"`
	Actor      string             `json:"actor"`
	Action     string             `json:"action"`
	Resource   resourceFields     `json:"resource"`
	Confidence *float64           `json:"confidence,omitempty"`
	Signal     *confidence.Signal `json:"confidence_signal,omitempty"`
	ActingFor  string             `json:"acting_for"`
	Scope      string             `json:"scope"`
	// SessionID groups calls from one agent session for session taint
	// (#151). Optional and chosen by the caller.
	SessionID string `json:"session_id,omitempty"`
	// Args are structured call arguments forwarded to Rego as input.args.
	// Their numbers keep every digit: the fingerprint covers them.
	Args exactjson.Args `json:"args,omitempty"`
	// MCPTool optionally carries the MCP tool definition (name, title,
	// description, inputSchema, outputSchema, annotations) for pinning, drift
	// detection, description injection scanning, and server typosquat checks.
	MCPTool *mcptools.ToolDefinition `json:"mcp_tool,omitempty"`
	// Justification is the agent's explanation when retrying a `decision: justify` rule.
	Justification string `json:"justification,omitempty"`
	// JustificationToken binds a justification retry to the original challenge's call fingerprint.
	JustificationToken string `json:"justification_token,omitempty"`
	// OriginalRequest is the user's request that started the agent's task,
	// as the agent's harness captured it (for example Claude Code's
	// UserPromptSubmit prompt). It is used only by a policy rule with
	// auto_approve: task_aligned (#380), and it is a claim by the caller:
	// see docs/TASK_ALIGNED_AUTO_APPROVE.md.
	OriginalRequest string `json:"original_request,omitempty"`

	// injectionReview is set by checkPromptInjection when the screen found a
	// low-confidence injection signal. The request still goes through the
	// policy pipeline, which then requires human review at least. Never
	// decoded from the request body.
	injectionReview *injection.Result
	// injectionScore is the screen's 0–1 score, set by checkPromptInjection
	// in every band, so a score below the review band still reaches the risk
	// model and the policy (#217). Never decoded from the request body.
	injectionScore float64

	// Set by resolveAgentActor (actor_binding.go); never decoded from the
	// request body. actorVerified: a signed agent token or a named agent key
	// proves the actor. policyScope: the agent_scopes name from the verified
	// agent's registry entry, if any.
	identityResolved bool
	actorVerified    bool
	policyScope      string
	// agentIdentity is the verified identity policy sees as agent.* (#230).
	agentIdentity evaluator.Identity
	// userIdentity is the verified user from X-Lelu-User-Token (#231),
	// policy's user.*; userAct is that token's RFC 8693 act chain.
	userIdentity evaluator.Identity
	userAct      []oidcverify.Actor
	// unverifiedReview: the actor is not verified and
	// LELU_REQUIRE_VERIFIED_ACTOR=review, so the call needs a human.
	unverifiedReview bool
}

type agentAuthorizeResponse struct {
	Allowed             bool   `json:"allowed"`
	Reason              string `json:"reason"`
	TraceID             string `json:"trace_id"`
	DowngradedScope     string `json:"downgraded_scope,omitempty"`
	EffectiveScope      string `json:"effective_scope,omitempty"`
	RequiresHumanReview   bool   `json:"requires_human_review"`
	RequiresJustification bool   `json:"requires_justification,omitempty"`
	JustificationPrompt   string `json:"justification_prompt,omitempty"`
	JustificationToken    string `json:"justification_token,omitempty"`
	// ActorVerified is true only when Actor came from a signed WorkloadToken
	// (X-Lelu-Agent-Token) validated against the identity registry, not from
	// the self-reported "actor" field in the request body. Unlike
	// ProviderSignalPresent below, this one is a real cryptographic check,
	// not just "a well-formed value was present" — named to reflect that
	// difference, not to match it.
	ActorVerified bool `json:"actor_verified"`
	// UserVerified is true when acting_for came from a verified user token
	// (X-Lelu-User-Token, #231) rather than the request body.
	UserVerified bool `json:"user_verified,omitempty"`
	// ReviewID is the queue item ID when RequiresHumanReview is true — the
	// caller needs this to poll GET /v1/queue/{id}, long-poll
	// /v1/queue/{id}/wait, or resolve it via approve/deny. Without it, a
	// human_review decision is unaddressable: nothing to poll or resolve.
	ReviewID             string   `json:"review_id,omitempty"`
	ConfidenceUsed       float64  `json:"confidence_used"`
	RawConfidence        *float64 `json:"raw_confidence,omitempty"`
	CalibratedConfidence *float64 `json:"calibrated_confidence,omitempty"`
	TrustTier            string   `json:"trust_tier,omitempty"`
	// ProviderSignalPresent is true only when ConfidenceUsed came from a
	// caller-submitted token-level confidence_signal (confidence.Extract) rather
	// than the AllowUnverifiedConfidence self-reported fallback or a missing
	// signal. Deliberately not called "verified": Lelu never calls the
	// provider itself to confirm token_logprobs/token_probabilities actually
	// came from a real API response — it only checks the shape is
	// well-formed for providers that can expose it (rejects it outright for
	// Anthropic, which never exposes it at all). A caller can still submit
	// fabricated numbers shaped like a real signal for OpenAI/Bedrock and
	// this will be true. Was named ConfidenceVerified until Nate Howard's
	// review pointed out that name claimed more than the check establishes.
	ProviderSignalPresent bool `json:"provider_signal_present"`
	// ConfidenceSource says where ConfidenceUsed came from: "logprobs" (a
	// token-level confidence_signal), "consistency" (a lower-assurance
	// consistency block for providers without log-probs, scored against
	// its own thresholds, #378), "self_reported" or "none". A consistency
	// signal never sets ProviderSignalPresent.
	ConfidenceSource string  `json:"confidence_source,omitempty"`
	RiskScore        float64 `json:"risk_score,omitempty"`
	RiskCriticality  float64 `json:"risk_criticality,omitempty"`
	// RiskCriticalitySource says where risk_criticality came from: policy,
	// annotation, keyword or default (#251).
	RiskCriticalitySource string  `json:"risk_criticality_source,omitempty"`
	RiskReliability       float64 `json:"risk_reliability,omitempty"`
	RiskAnomalyFactor     float64 `json:"risk_anomaly_factor,omitempty"`
	// InjectionScore is the prompt-injection screen's 0–1 score and
	// RiskInjectionFactor the multiplier it put on risk_score (#217).
	InjectionScore               float64 `json:"injection_score,omitempty"`
	RiskInjectionFactor          float64 `json:"risk_injection_factor,omitempty"`
	ShadowMode                   bool    `json:"shadow_mode,omitempty"`
	WouldHaveAllowed             *bool   `json:"would_have_allowed,omitempty"`
	WouldHaveReason              string  `json:"would_have_reason,omitempty"`
	WouldHaveRequiresHumanReview *bool   `json:"would_have_requires_human_review,omitempty"`
	// Redirect is set when the engine routes the call to a safe alternative.
	// Allowed is false alongside it: the original action must not run, the
	// redirect's tool runs instead (#115).
	Redirect *computeRedirect `json:"redirect,omitempty"`
	// Compute, SafeTool and SafeArgs are the older form of Redirect, kept so
	// existing SDKs keep recognising a compute decision. Deprecated: read
	// Redirect.
	Compute  bool                   `json:"compute,omitempty"`
	SafeTool string                 `json:"safe_tool,omitempty"`
	SafeArgs map[string]interface{} `json:"safe_args,omitempty"`
	// Forensic fields for tamper-proof audit trails.
	InputHash    string `json:"input_hash,omitempty"`
	OutputHash   string `json:"output_hash,omitempty"`
	PolicyDigest string `json:"policy_digest,omitempty"`
	// MCP tool pinning / drift fields — present when mcp_tool was supplied.
	MCPToolHash       string   `json:"mcp_tool_hash,omitempty"`
	MCPPinStatus      string   `json:"mcp_pin_status,omitempty"`
	MCPChangedFields  []string `json:"mcp_changed_fields,omitempty"`
	MCPDriftSeverity  string   `json:"mcp_drift_severity,omitempty"`
	MCPTyposquatMatch string   `json:"mcp_typosquat_match,omitempty"`

	// AutoApproved is true when the call was allowed without a reviewer by
	// a rule with auto_approve: task_aligned (#380).
	AutoApproved bool `json:"auto_approved,omitempty"`
	// TaskAlignment is set when the rule that held the call opted into
	// auto-approve: whether it applied, what ruled it out, and the judge's
	// verdict.
	TaskAlignment *alignment.Decision `json:"task_alignment,omitempty"`
}

// computeRedirect names the safe alternative a compute decision routes to.
type computeRedirect struct {
	Tool string                 `json:"tool"`
	Args map[string]interface{} `json:"args,omitempty"`
}

// payloadHash returns the SHA-256 hex of v serialised as JSON.
func payloadHash(v interface{}) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// externalEvidenceAuditRefs extracts only the compact correlation fields that
// belong in Lelu's audit record. The full provider response remains in the
// caller's evidence store and is never copied into the audit event.
func externalEvidenceAuditRefs(args map[string]interface{}) (string, string) {
	raw, ok := args["external_evidence"].(map[string]interface{})
	if !ok {
		return "", ""
	}
	ref, _ := raw["evidence_ref"].(string)
	digest, _ := raw["receipt_digest"].(string)
	return strings.TrimSpace(ref), strings.TrimSpace(digest)
}

// effectFingerprint hashes only the fields that determine what an action
// actually *does* — deliberately narrower than the inputHash covering the
// whole request.
//
// A human approving a review is approving an effect: this actor, in this
// tenant, taking this action, on this target, with these arguments, on behalf
// of this user, at this scope.
//
// Actor and TenantID are part of the effect, not context around it. A
// reviewer looking at "invoice_bot, in tenant t1, may refund $10 on
// refund-88" is not agreeing that anyone in any tenant may refund $10 on
// refund-88 — but that is exactly what the binding said while those two
// fields were excluded, since redemption recomputes the fingerprint from a
// caller-supplied payload and both fields could be swapped freely without
// changing the hash.
//
// It is not approving the confidence telemetry that happened to accompany the
// request. Including Confidence/Signal here would make redemption fail
// whenever an agent recomputed its confidence between the request and the
// execution — a false mismatch on a payload that is, in every way the
// reviewer cared about, identical.
//
// Fixed field set and fixed order via a struct (not a map, not string
// concatenation): the fingerprint is the thing an approval binds to, so its
// encoding has to be unambiguous. Two different payloads must never
// canonicalize to the same bytes.
func effectFingerprint(req agentAuthorizeRequest) string {
	return effectFingerprintOf(req.Actor, req.TenantID, req.Action, req.Resource, req.Args, req.ActingFor, req.Scope, mcpToolRef(req))
}

// mcpToolRef names the MCP tool definition a call's fingerprint binds, or
// nil for a call made without one.
func mcpToolRef(req agentAuthorizeRequest) *queue.MCPToolRef {
	if req.MCPTool == nil {
		return nil
	}
	toolHash, _ := mcptools.CanonicalHash(*req.MCPTool)
	return &queue.MCPToolRef{
		Server: strings.TrimSpace(req.MCPTool.Server),
		Name:   strings.TrimSpace(req.MCPTool.Name),
		Hash:   toolHash,
	}
}

// effectFingerprintOf is effectFingerprint over the individual fields. The
// two struct layouts are the fingerprint's wire format: changing a field,
// its order or its JSON name changes every fingerprint and strands every
// approval issued before the change.
func effectFingerprintOf(actor, tenantID, action string, resource map[string]string, args map[string]interface{}, actingFor, scope string, tool *queue.MCPToolRef) string {
	if tool == nil {
		return payloadHash(struct {
			Actor     string                 `json:"actor"`
			TenantID  string                 `json:"tenant_id"`
			Action    string                 `json:"action"`
			Resource  map[string]string      `json:"resource"`
			Args      map[string]interface{} `json:"args"`
			ActingFor string                 `json:"acting_for"`
			Scope     string                 `json:"scope"`
		}{
			Actor:     actor,
			TenantID:  tenantID,
			Action:    action,
			Resource:  resource,
			Args:      args,
			ActingFor: actingFor,
			Scope:     scope,
		})
	}
	return payloadHash(struct {
		Actor       string                 `json:"actor"`
		TenantID    string                 `json:"tenant_id"`
		Action      string                 `json:"action"`
		Resource    map[string]string      `json:"resource"`
		Args        map[string]interface{} `json:"args"`
		ActingFor   string                 `json:"acting_for"`
		Scope       string                 `json:"scope"`
		MCPServer   string                 `json:"mcp_server"`
		MCPToolName string                 `json:"mcp_tool_name"`
		MCPToolHash string                 `json:"mcp_tool_hash"`
	}{
		Actor:       actor,
		TenantID:    tenantID,
		Action:      action,
		Resource:    resource,
		Args:        args,
		ActingFor:   actingFor,
		Scope:       scope,
		MCPServer:   tool.Server,
		MCPToolName: tool.Name,
		MCPToolHash: tool.Hash,
	})
}

// pendingLimitReason is the denial reason for an enqueue refused with
// queue.ErrPendingLimit: it names the cap that was reached.
func (h *Handler) pendingLimitReason(err error) string {
	if errors.Is(err, queue.ErrCredentialPendingLimit) {
		return fmt.Sprintf("denied: the actors using this credential already have %d reviews awaiting a human decision, the most allowed together (%s); wait for them to be resolved before requesting more",
			h.queue.MaxPendingPerCredential(), queue.MaxPendingPerCredentialEnv)
	}
	return fmt.Sprintf("denied: this actor already has %d reviews awaiting a human decision, the most allowed (%s); wait for them to be resolved before requesting more",
		h.queue.MaxPendingPerActor(), queue.MaxPendingPerActorEnv)
}

// pendingPool names the pool a review counts toward for the per-credential
// cap. A named agent key is one pool whatever tenant_id and actor it sends, since
// both are the caller's to choose. Everything else is pooled by tenant: an
// account-bound key has its tenant fixed, and an operator key can be
// shared by every tenant of a hosted engine. A verified actor is in no pool.
func pendingPool(ctx context.Context, tenantID string, actorVerified bool) string {
	if actorVerified {
		return ""
	}
	if p, ok := principalFromContext(ctx); ok && p.Class == ClassAgent && p.CredentialName != "" && p.UserID == "" {
		return "agent:" + p.CredentialName
	}
	return "tenant:" + tenantID
}

// reviewItemFor builds the review item for an agent call: the effect fields,
// the fingerprint over them, and the same args and scope for the reviewer to
// see. Both enqueue paths go through here so the two can't drift apart.
func reviewItemFor(req agentAuthorizeRequest) queue.ReviewRequest {
	tool := mcpToolRef(req)
	return queue.ReviewRequest{
		TenantID:           req.TenantID,
		Actor:              req.Actor,
		Action:             req.Action,
		Resource:           req.Resource,
		ActingFor:          req.ActingFor,
		Args:               req.Args,
		Scope:              req.Scope,
		MCPTool:            tool,
		PayloadFingerprint: effectFingerprintOf(req.Actor, req.TenantID, req.Action, req.Resource, req.Args, req.ActingFor, req.Scope, tool),
	}
}

// checkShadowAgent runs shadow-agent detection for an agent authorize request.
// It returns true when a response has already been written and the caller must
// stop: on detector error it fails closed to human review. A detected-but-
// functioning shadow agent is logged and reported (incident) but allowed to
// continue down the pipeline, in which case it returns false.
func (h *Handler) checkShadowAgent(w http.ResponseWriter, r *http.Request, req agentAuthorizeRequest) bool {
	if h.shadowDetector == nil {
		return false
	}

	shadowReq := map[string]interface{}{
		"user_agent":     r.Header.Get("User-Agent"),
		"api_key_prefix": apiKeyPrefix(r),
		"actor":          req.Actor,
		"tenant_id":      req.TenantID,
		"endpoint":       r.URL.Path,
	}
	res, err := h.shadowDetector.Detect(shadowReq)
	if err != nil {
		// Fail-closed: when the shadow detector errors, escalate to human review
		// rather than silently allowing the request through.
		log.Printf("shadow detection error (failing closed): %v", err)
		traceID := audit.NewTraceID()
		h.notifyIncident(r.Context(), incident.Event{
			Type:                "shadow.detector.error",
			Severity:            "high",
			TenantID:            req.TenantID,
			Actor:               req.Actor,
			Action:              req.Action,
			TraceID:             traceID,
			Decision:            "human_review",
			RequiresHumanReview: true,
			Reason:              "shadow detector unavailable — request held for review",
		}, false, true)
		writeJSON(w, http.StatusOK, agentAuthorizeResponse{
			Allowed:               false,
			RequiresHumanReview:   true,
			Reason:                "shadow detection check failed — request escalated for safety",
			TraceID:               traceID,
			ConfidenceUsed:        0,
			ProviderSignalPresent: false,
		})
		return true
	}

	if res.IsShadow {
		shadowAgentsDetectedTotal.Inc()
		// Monitoring event, not an authorization decision — the policy pipeline
		// still runs and emits its own decision record for this request.
		h.audit.Log(audit.Event{
			TenantID: req.TenantID,
			Actor:    req.Actor,
			Action:   req.Action,
			Resource: req.Resource,
			Args:     req.Args,
			Decision: "shadow_detected",
			Reason:   "shadow agent detected: " + res.Reason,
		})
		// Fire incident so operators are notified of the unregistered agent.
		h.notifyIncident(r.Context(), incident.Event{
			Type:     "shadow.agent.detected",
			Severity: "medium",
			TenantID: req.TenantID,
			Actor:    req.Actor,
			Action:   req.Action,
			Decision: "shadow_detected",
			Reason:   "shadow agent detected: " + res.Reason,
		}, true, false)
	}
	return false
}

// checkPromptInjection runs the prompt-injection pre-filter.
//
// The screen (h.injectionScreen, see injection.NewScreenFromEnv) scores the
// request from 0 to 1 and its bands decide. A score in the deny band (default
// 0.9 and up: an exact override phrase, decoded smuggled text, a fake
// tool-result boundary; see injection.CalibratedScore) is denied here: the
// denial response is written and handled is true, so the caller must stop.
//
// A score in the review band (default 0.5 to 0.9: fuzzy, structural or
// entropy heuristics, softer phrases, quoted mentions, a phrase split across
// fields) is not reliable enough to deny: those layers flag benign text such
// as "set CSS override; bypass cache". It is audited and reported, and
// returned as review so the caller runs the normal pipeline with the outcome
// raised to at least human review. The policy can still deny, and a standing
// grant cannot stand in for the reviewer.
//
// score is the screen's 0–1 score in every band. Below the review band it
// does not change the decision here; the caller passes it to the risk model
// and the policy (#217).
func (h *Handler) checkPromptInjection(w http.ResponseWriter, r *http.Request, req agentAuthorizeRequest, span trace.Span, start time.Time) (handled bool, review *injection.Result, score float64) {
	screen := h.injectionScreen
	if screen == nil {
		screen = injection.DefaultScreen()
	}
	verdict, decision, err := screen.Check(r.Context(), injection.Input{
		Action: req.Action, Scope: req.Scope, Resource: req.Resource, Args: req.Args,
	})
	if err != nil || len(verdict.Errors) > 0 {
		// A failed backend loses only its own score; the others still count.
		log.Printf("injection screen (%s): %v %s", screen.Detector.Name(), err, strings.Join(verdict.Errors, "; "))
	}
	if span != nil && verdict.Score > 0 {
		span.SetAttributes(attribute.Float64("injection_score", verdict.Score))
	}
	score = verdict.Score
	if math.IsNaN(score) || score < 0 {
		score = 0
	}
	if decision == injection.DecisionAllow {
		return false, nil, score
	}
	top, _ := verdict.Top()
	hit := injection.Result{Detected: true, Pattern: top.Pattern, Source: top.Source, Method: top.Method, Score: verdict.Score}
	injectionAttemptsTotal.Inc()
	if req.actorVerified && h.reputationMgr != nil {
		_ = h.reputationMgr.DemoteTrustTier(r.Context(), req.Actor, "prompt_injection")
	}

	if decision != injection.DecisionDeny {
		reason := injectionReviewReason(hit)
		// Monitoring event, not an authorization decision: the pipeline
		// still runs and records its own decision for this request.
		h.audit.Log(audit.Event{
			TenantID: req.TenantID,
			Actor:    req.Actor,
			Action:   req.Action,
			Resource: req.Resource,
			Args:     req.Args,
			Decision: "injection_suspected",
			Reason:   reason,
		})
		h.notifyIncidentArgs(r.Context(), req.Args, incident.Event{
			Type:                "security.injection_attempt",
			Severity:            "high",
			TenantID:            req.TenantID,
			Actor:               req.Actor,
			Action:              req.Action,
			Reason:              reason,
			Decision:            "human_review",
			RequiresHumanReview: true,
			Resource:            req.Resource,
		}, false, true)
		return false, &hit, score
	}

	traceID := audit.NewTraceID()
	reason := fmt.Sprintf("prompt injection detected in %s: %q", hit.Source, hit.Pattern)
	h.audit.LogDecisionArgs(r.Context(), req.TenantID, req.Actor, req.Action, req.Resource, req.Args, false, reason, 0, ms(start))

	// Record enhanced metrics
	observability.RecordAgentRequest(req.Actor, observability.AgentTypeAutonomous, req.Action, "injection_denied")

	h.notifyIncidentArgs(r.Context(), req.Args, incident.Event{
		Type:     "security.injection_attempt",
		Severity: "critical",
		TenantID: req.TenantID,
		Actor:    req.Actor,
		Action:   req.Action,
		TraceID:  traceID,
		Reason:   reason,
		Decision: "denied",
		Resource: req.Resource,
	}, false, false)

	if h.agentTracer != nil && span != nil {
		h.agentTracer.RecordDecision(span, false, false, 0, 1.0, "injection_denied")
	}

	// Shadow mode is observation only, so an injection hit is reported through
	// the same would_have_* fields as every other denial instead of blocking.
	writeJSON(w, http.StatusOK, h.applyShadowMode(agentAuthorizeResponse{
		Allowed: false,
		Reason:  reason,
		TraceID: traceID,
	}))
	return true, nil, score
}

// injectionReviewReason is the decision reason for a low-confidence
// injection hit routed to review.
func injectionReviewReason(hit injection.Result) string {
	return fmt.Sprintf("possible prompt injection in %s (%s, score %.2f): %q; human review required", hit.Source, hit.Method, hit.Score, hit.Pattern)
}

// recordAsyncAnalytics fires the post-decision observability work that must not
// block the response: external confidence auditing and Phase-2 behavioral
// analytics (reputation, baseline, anomaly, drift). Each runs in its own
// goroutine and only when its dependencies are configured. Reputation is not
// recorded here — it comes from review verdicts, see handleQueueResolve — but
// reputation alerts are checked for a verified actor.
func (h *Handler) recordAsyncAnalytics(req agentAuthorizeRequest, actorVerified bool, confidenceScore float64, outcome string, totalLatency float64) {
	// ── External confidence audit (async — does not block response) ──────────
	if h.extAuditor != nil {
		auditActor := req.Actor
		auditAction := req.Action
		auditScore := confidenceScore
		auditTenant := req.TenantID
		auditActingFor := req.ActingFor
		auditPromptCtx := req.Scope // use scope as proxy prompt context; real prompt not in request
		go func() {
			auditReq := &confidence.AuditRequest{
				Prompt:          auditPromptCtx,
				Action:          auditAction,
				ActorConfidence: auditScore,
				ActingForUserID: auditActingFor,
				TenantID:        auditTenant,
			}
			result, err := h.extAuditor.Audit(auditReq)
			if err != nil {
				log.Printf("external auditor error for actor=%s: %v", auditActor, err)
				return
			}
			severity := h.confScorer.AssessSeverity(result)
			if _, err := h.confEscalator.EnqueueReview(context.Background(), auditReq, result, severity); err != nil {
				log.Printf("escalator enqueue error for actor=%s: %v", auditActor, err)
			}
		}()
	}

	// ── Phase 2: Behavioral Analytics Integration ────────────────────────────
	if h.reputationMgr != nil && h.anomalyDetector != nil && h.baselineMgr != nil && h.alertMgr != nil {
		go func() {
			// Run behavioral analytics in background to avoid blocking response
			ctx := context.Background()

			// 1. Reputation is not recorded here. The engine's own decision
			// is not an outcome: counting a denial as "incorrect" made
			// reliability the deny rate, and a low reliability causes more
			// denials. Reputation takes human review verdicts instead, in
			// handleQueueResolve (#74).

			// 2. Update behavioral baseline
			if err := h.baselineMgr.UpdateBaseline(ctx, req.Actor, req.Action, outcome, confidenceScore, time.Duration(totalLatency)*time.Millisecond); err != nil {
				log.Printf("Failed to update behavioral baseline: %v", err)
			}

			// 3. Perform anomaly detection
			anomalyResult, err := h.anomalyDetector.DetectAnomaly(ctx, req.Actor, "autonomous", req.Action, confidenceScore, time.Duration(totalLatency)*time.Millisecond, outcome)
			if err != nil {
				log.Printf("Failed to detect anomaly: %v", err)
			} else if anomalyResult != nil && anomalyResult.IsAnomaly {
				// 4. Check for anomaly alerts
				if err := h.alertMgr.CheckAnomalyAlert(ctx, anomalyResult); err != nil {
					log.Printf("Failed to check anomaly alert: %v", err)
				}
			}

			// 5. Check reputation-based alerts
			if actorVerified {
				if reputation, err := h.reputationMgr.GetReputation(ctx, req.Actor); err == nil {
					if err := h.alertMgr.CheckReputationAlert(ctx, req.Actor, reputation); err != nil {
						log.Printf("Failed to check reputation alert: %v", err)
					}
				}
			}

			// 6. Check for baseline drift
			if driftAnalysis, err := h.baselineMgr.DetectDrift(ctx, req.Actor); err == nil && driftAnalysis != nil {
				if err := h.alertMgr.CheckDriftAlert(ctx, driftAnalysis); err != nil {
					log.Printf("Failed to check drift alert: %v", err)
				}
			}
		}()
	}
}

// agentDecisionResult carries the outcome of evaluateAgentDecision back to the
// handler: the response to write plus the values the async analytics needs.
type agentDecisionResult struct {
	resp agentAuthorizeResponse
	// actor is the identity the decision was made for: the verified agent ID
	// when a workload token was presented, otherwise the self-reported name.
	// The handler's own request still carries the self-reported name, so the
	// async analytics must take the actor from here.
	actor           string
	actorVerified   bool
	confidenceScore float64
	allowed         bool
	requiresReview  bool
	outcome         string
	totalLatency    float64
}

// evaluateAgentDecision runs the confidence → policy → risk pipeline, merges the
// layers to a final decision (most-restrictive wins), builds the response, and
// records the synchronous side effects (audit, incident, anomaly tracking).
//
// It returns handled=true when it has already written a response — a
// confidence/policy error, or the missing-signal path — and the caller must
// stop. When handled=false the result carries the response plus the inputs the
// async analytics needs.
func (h *Handler) evaluateAgentDecision(ctx context.Context, w http.ResponseWriter, r *http.Request, req agentAuthorizeRequest, span trace.Span, start time.Time, inputHash string) (agentDecisionResult, bool) {
	// Optional verified identity: if the caller presents a signed WorkloadToken,
	// override the self-reported Actor with the identity the token actually
	// proves rather than trusting the request body's claim. A token that's
	// present but invalid fails closed rather than silently falling back to
	// the unverified claim — falling back would let an attacker probe for a
	// working token for free, with a wrong guess costing nothing.
	// resolveAgentActor (actor_binding.go) also accepts a named agent key as
	// proof, and enforces LELU_REQUIRE_VERIFIED_ACTOR. handleAgentAuthorize
	// has normally run it already; it runs here too for direct callers.
	if status, msg := h.resolveAgentActor(ctx, r, &req); status != 0 {
		writeError(w, status, msg)
		return agentDecisionResult{}, true
	}
	actorVerified := req.actorVerified

	// Same tenant override as handleAgentAuthorize — repeated here (not just
	// there) so this function stays correct on its own for callers that
	// invoke it directly, such as the internal tests. A no-op on the normal
	// request path, where handleAgentAuthorize already applied it.
	if principal, ok := principalFromContext(r.Context()); ok && !principal.IsStaticAdminKey && principal.UserID != "" {
		req.TenantID = principal.UserID
	}

	// MCP tool definition pinning, description injection scanning, and server
	// typosquatting check (#147). Runs after actor/tenant identity resolution
	// so audit and pin namespaces bind to the verified principal.
	mcpRes, mcpHandled := h.evaluateMCPToolForAuthorize(ctx, w, req, span, start)
	if mcpHandled {
		return agentDecisionResult{}, true
	}

	confidenceScore, missingSignal, confSource, err := h.resolveConfidence(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("confidence: %v", err))
		return agentDecisionResult{}, true
	}
	// A consistency signal is lower assurance than log-probs and is never
	// reported or treated as a provider signal (#378).
	providerSignalPresent := confSource == confidence.SourceLogProbs

	// Record confidence score metrics
	observability.RecordConfidenceScore(req.Actor, req.Action, confidenceScore)

	// Screen any supplied justification up front (before missingSignal) so both
	// paths enforce the length cap, injection screen, and audit recording.
	trimmedJust := strings.TrimSpace(req.Justification)
	if len(trimmedJust) > maxJustificationLen {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("justification exceeds maximum length of %d characters", maxJustificationLen))
		return agentDecisionResult{}, true
	}
	var justReviewReason string
	if trimmedJust != "" {
		if len(trimmedJust) < minJustificationLen {
			justReviewReason = fmt.Sprintf("justification must be at least %d characters; escalated to human review", minJustificationLen)
		} else if hit := injection.Detect("", map[string]string{"justification": trimmedJust}); hit.Detected {
			injectionAttemptsTotal.Inc()
			justReviewReason = fmt.Sprintf("prompt injection suspected in justification (%s); escalated to human review", hit.Pattern)
		}
	}

	if missingSignal {
		traceID := audit.NewTraceID()
		resp := h.decisionForMissingSignal(r.Context(), req, traceID, start, mcpRes, trimmedJust, justReviewReason)

		// Record enhanced metrics
		observability.RecordAgentRequest(req.Actor, observability.AgentTypeAutonomous, req.Action, "missing_signal")
		if resp.RequiresHumanReview {
			observability.RecordHumanReview(req.Actor, "missing_confidence_signal")
		}

		evt := incident.Event{
			Type:                eventTypeFrom(resp.Allowed, resp.RequiresHumanReview),
			Severity:            severityFrom(resp.Allowed, resp.RequiresHumanReview),
			TenantID:            req.TenantID,
			Actor:               req.Actor,
			ActingFor:           req.ActingFor,
			Action:              req.Action,
			TraceID:             traceID,
			Reason:              resp.Reason,
			Decision:            decisionString(resp.Allowed, resp.RequiresHumanReview),
			RequiresHumanReview: resp.RequiresHumanReview,
			ConfidenceUsed:      resp.ConfidenceUsed,
			Resource:            req.Resource,
		}
		reviewIncidentFields(&evt, req, resp.ReviewID)
		h.notifyIncidentArgs(r.Context(), req.Args, evt, resp.Allowed, resp.RequiresHumanReview)

		if h.agentTracer != nil && span != nil {
			h.agentTracer.RecordDecision(span, resp.Allowed, resp.RequiresHumanReview, resp.ConfidenceUsed, 0, "missing_signal")
		}

		resp = h.applyShadowMode(resp)
		writeJSON(w, http.StatusOK, resp)
		return agentDecisionResult{}, true
	}

	// 1. Confidence gate with timing.
	// Pipeline (paper Fig. 1): extract → calibrate → gate. Calibrate maps the
	// raw score to a calibrated confidence learned from human-review outcomes; it
	// is a no-op (returns the raw score) until the calibrator has been fitted, so
	// this never changes behavior until real ground-truth data exists. The raw
	// score continues to flow to analytics and the review queue so calibrator
	// feedback trains on raw confidences, not already-calibrated ones.
	confStart := time.Now()
	trustTier := observability.TrustTierSupervised
	if actorVerified && h.reputationMgr != nil {
		trustTier = h.reputationMgr.GetTrustTier(ctx, req.Actor)
	}
	calibratedScore := confidenceScore
	if adj := h.confCalibrator.Calibrate(confidenceScore); adj < calibratedScore {
		calibratedScore = adj
	}
	if h.reputationMgr != nil {
		if adj, applied := h.reputationMgr.CalibrateConfidence(ctx, req.Actor, confidenceScore, actorVerified); applied && adj < calibratedScore {
			calibratedScore = adj
		}
	}
	// A consistency signal is gated against its own, stricter thresholds.
	confDec, err := h.confGate.EvaluateSource(r.Context(), calibratedScore, confSource, h.confCfg.Consistency)
	confLatency := ms(confStart)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("confidence: %v", err))
		return agentDecisionResult{}, true
	}

	// 2. Policy evaluator with timing
	policyStart := time.Now()
	evalDec, err := h.eval.EvaluateAgent(ctx, evaluator.AgentAuthRequest{
		TenantID:    req.TenantID,
		Actor:       req.Actor,
		Action:      req.Action,
		Resource:    req.Resource,
		Confidence:  calibratedScore,
		ActingFor:   req.ActingFor,
		Scope:       req.Scope,
		Args:        req.Args,
		PolicyScope: req.policyScope,
		Agent:       req.agentIdentity,
		User:        req.userIdentity,
		TrustTier:   trustTier,
		// Exposed to policy so a rule can require a provider signal (#253)
		// or tell a consistency signal apart from log-probs (#378).
		ProviderSignalPresent: providerSignalPresent,
		ConfidenceSource:      string(confSource),
		// Lets a rule act on a score below the screen's review band (#217).
		InjectionScore: req.injectionScore,
		Justification:  req.Justification,
	})
	policyLatency := ms(policyStart)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return agentDecisionResult{}, true
	}

	// Record policy evaluation in span
	if h.agentTracer != nil && span != nil {
		h.agentTracer.RecordPolicyEvaluation(span, "default_policy", "1.0", fmt.Sprintf("%t", evalDec.Allowed), policyLatency)
	}

	// 3. Risk model with timing
	riskStart := time.Now()
	// Per-actor reputation only applies to a verified identity. An unverified
	// actor is a name the caller chose, so keying reputation on it let a
	// caller reset a bad score by renaming (#18). Unverified requests get the
	// configured default and are not recorded below.
	//
	// For verified actors, actorStat is the always-on, in-memory fallback:
	// correct with zero setup, but reliability resets to the new-actor default
	// on every restart and isn't shared across replicas. When persistence is
	// configured (db != nil, see New()), prefer the SQLite-backed reputation
	// history instead — human review verdicts (#74), which survive restarts
	// on this host. Verdicts are sparse, so fall back to actorStat until the
	// agent has MinDecisionsForScore of them: one denied review would
	// otherwise set reliability to 0. A brand-new actor keeps the same
	// "trusted until proven otherwise" default either way; reputationMgr's
	// own zero-history default (0.5) is calibrated for its separate
	// calibration-score use, not for this risk formula's reliability term,
	// so it must not leak in here.
	reliability := h.riskModel.cfg.UnverifiedActorReliability
	if actorVerified {
		reliability = h.actorStat.reliability(req.Actor)
		if h.reputationMgr != nil {
			if rep, err := h.reputationMgr.GetReputation(ctx, req.Actor); err == nil && h.reputationMgr.HasHistory(rep) {
				reliability = rep.AccuracyRate
			}
		}
	}
	anomalyCount := h.anomaly.currentCount(req.Actor)
	// anomalyFactorDivisor: number of denials in the sliding window that maps to a
	// 50% increase in risk score. anomalyFactorCap: maximum fractional increase.
	// Both values are tuned for a 60-second window with threshold=5 (see newAnomalyTracker).
	const anomalyFactorDivisor = 10.0
	const anomalyFactorCap = 0.5
	anomalyFactor := 1.0 + minFloat(float64(anomalyCount)/anomalyFactorDivisor, anomalyFactorCap)
	criticality, criticalitySource := h.criticalityFor(req)
	riskDec := h.riskModel.evaluateWithInjection(criticality, criticalitySource, confidenceScore, reliability, anomalyFactor, req.injectionScore)
	riskLatency := ms(riskStart)

	// Record risk score metrics
	observability.RecordRiskScore(req.Actor, req.Action, riskDec.Score)

	finalOutcome := outcomeAllow
	finalReason := evalDec.Reason

	if oc := confidenceOutcome(confDec); oc != outcomeAllow {
		merged := moreRestrictive(finalOutcome, oc)
		if merged != finalOutcome {
			finalOutcome = merged
			finalReason = confDec.Reason
		}
	}
	if !evalDec.RequiresJustification {
		if oe := evaluatorOutcome(evalDec.Allowed, evalDec.RequiresHumanReview, evalDec.DowngradedScope); oe != outcomeAllow {
			merged := moreRestrictive(finalOutcome, oe)
			if merged != finalOutcome {
				finalOutcome = merged
				finalReason = evalDec.Reason
			}
		}
	}
	if or := riskDec.Outcome; or != outcomeAllow {
		merged := moreRestrictive(finalOutcome, or)
		if merged != finalOutcome {
			finalOutcome = merged
			finalReason = riskDec.Reason
		}
	}
	// MCP tool guard layer (drift, typosquatting, and destructiveHint).
	// Merged strictly via moreRestrictive so untrusted MCP annotations can
	// only tighten a decision and never relax policy, confidence, or risk.
	mcpEscalated := false
	mcpOut, mcpReason := mcpOutcome(mcpRes)
	if mcpOut != outcomeAllow {
		merged := moreRestrictive(finalOutcome, mcpOut)
		if merged != finalOutcome {
			finalOutcome = merged
			finalReason = mcpReason
			mcpEscalated = true
		}
	}
	// Session taint (#151, #216): egress after a sensitive read or an
	// external taint, in the same session or by the same principal, goes to
	// review (session_taint.go). Like the MCP layer, it is about the session,
	// not the agent's own confidence, so it doesn't count toward reputation.
	// A tainted egress is never covered by a standing grant: the grant was
	// given for the action, not for sending data out after this read.
	taintEscalated := false
	taintOut, taintReason := outcomeAllow, ""
	if o, reason, escalated := h.applySessionTaint(ctx, req, actorVerified, finalOutcome, finalReason, time.Now()); escalated {
		finalOutcome, finalReason = o, reason
		mcpEscalated = true
		taintEscalated = true
		taintOut, taintReason = o, reason
	}
	// A low-confidence prompt-injection hit (see checkPromptInjection) needs
	// a human. Like the MCP layer it is about the request's content, not the
	// agent's own confidence, so the verdict doesn't count toward reputation.
	if req.injectionReview != nil {
		if merged := moreRestrictive(finalOutcome, outcomeReview); merged != finalOutcome {
			finalOutcome = merged
			finalReason = injectionReviewReason(*req.injectionReview)
		}
		mcpEscalated = true
	}
	// The same holds when the injection score is what raised the risk
	// outcome (#217).
	if riskDec.InjectionRaised {
		mcpEscalated = true
	}
	// LELU_REQUIRE_VERIFIED_ACTOR=review: a call whose actor nothing proves
	// needs a human, whatever the policy says (#230). It is about who is
	// calling, not the agent's confidence, so it counts toward nothing.
	if req.unverifiedReview {
		if merged := moreRestrictive(finalOutcome, outcomeReview); merged != finalOutcome {
			finalOutcome = merged
			finalReason = unverifiedActorReviewReason
		}
		mcpEscalated = true
	}

	// Every check that asked for something stricter than allow, for the
	// review item's "why" (#237).
	var whyChecks reviewChecks
	whyChecks.add("confidence", confidenceOutcome(confDec), confDec.Reason)
	if !evalDec.RequiresJustification {
		whyChecks.add("policy", evaluatorOutcome(evalDec.Allowed, evalDec.RequiresHumanReview, evalDec.DowngradedScope), evalDec.Reason)
	}
	whyChecks.add("risk", riskDec.Outcome, riskDec.Reason)
	whyChecks.add("mcp_tool", mcpOut, mcpReason)
	whyChecks.add("session_taint", taintOut, taintReason)
	if req.injectionReview != nil {
		whyChecks.add("injection", outcomeReview, injectionReviewReason(*req.injectionReview))
	}
	if req.unverifiedReview {
		whyChecks.add("actor_verification", outcomeReview, unverifiedActorReviewReason)
	}

	// A standing grant (approvals.go) can stand in for a human on a
	// human_review outcome only (never a deny or read_only) and only when the
	// review isn't one a grant must not cover.
	approvalsRequired := 0
	if evalDec.RequiresHumanReview {
		approvalsRequired = evalDec.ApprovalsRequired
	}
	grantEligible := grantableReview(mcpOut != outcomeAllow || req.injectionReview != nil || riskDec.InjectionRaised || req.unverifiedReview || taintEscalated || justReviewReason != "", anomalyCount, approvalsRequired)
	grantApplied := false
	if finalOutcome == outcomeReview && grantEligible {
		if g := h.matchStandingGrant(ctx, req, actorVerified); g != nil {
			finalOutcome = outcomeAllow
			finalReason = grantReason(g)
			grantApplied = true
		}
	}

	// Task-aligned auto-approve (#380, task_alignment.go): only for a call
	// held by a rule that opted in, and only when nothing else flagged it.
	var taskAlign *alignment.Decision
	if evalDec.AutoApprove == evaluator.AutoApproveTaskAligned && evalDec.RequiresHumanReview && !grantApplied {
		reqInjection, reqUnscreened := h.screenOriginalRequest(ctx, req.OriginalRequest)
		taskAlign = h.decideTaskAlignment(ctx, req, evalDec.RuleID, autoApproveFacts{
			outcome:           finalOutcome,
			confidenceSource:  confSource,
			confidenceOutcome: confidenceOutcome(confDec),
			riskOutcome:       riskDec.Outcome,
			criticality:       criticality,
			destructive:       isDestructiveCall(req),
			mcpOutcome:        mcpOut,
			taintEscalated:    taintEscalated,
			sessionTainted:    h.sessionTainted(ctx, req, actorVerified, time.Now()),
			injection:         req.injectionReview != nil,
			approvalsRequired: approvalsRequired,
			recentDenials:     anomalyCount,
			request:           req.OriginalRequest,
			requestInjection:  reqInjection,
			requestUnscreened: reqUnscreened,
			actorUnverified:   req.unverifiedReview,
		})
		if taskAlign.AutoApproved && finalOutcome == outcomeReview {
			finalOutcome = outcomeAllow
			finalReason = autoApproveReason(taskAlign, finalReason)
		}
		autoApproveTotal.WithLabelValues(fmt.Sprintf("%t", taskAlign.AutoApproved)).Inc()
	}

	allowed := false
	requiresReview := false
	requiresJustification := false
	justificationPrompt := ""
	justificationToken := ""
	recordedJustification := trimmedJust
	downgradedScope := ""
	effectiveScope := ""

	// `decision: justify` only gates calls that would otherwise be allowed;
	// it never loosens deny, read_only, or human_review from any other layer.
	if evalDec.RequiresJustification && finalOutcome == outcomeAllow {
		fp := effectFingerprintOf(req.Actor, req.TenantID, req.Action, req.Resource, req.Args, req.ActingFor, req.Scope, mcpToolRef(req))
		if trimmedJust == "" {
			requiresJustification = true
			justificationPrompt = evalDec.Reason
			justificationToken = h.issueJustifyChallenge(req.TenantID, req.Actor, fp)
			finalReason = evalDec.Reason
		} else if req.JustificationToken == "" || !h.consumeJustifyChallenge(req.JustificationToken, req.TenantID, req.Actor, fp) {
			finalOutcome = outcomeDeny
			finalReason = "justification_token is missing, invalid, expired, or does not match this call"
		} else if justReviewReason != "" {
			finalOutcome = outcomeReview
			finalReason = justReviewReason
		} else {
			finalReason = "action justified and authorized"
		}
	} else if justReviewReason != "" && finalOutcome == outcomeAllow {
		finalOutcome = outcomeReview
		finalReason = justReviewReason
	}

	switch finalOutcome {
	case outcomeAllow:
		allowed = true
		if requiresJustification {
			allowed = false
		}
	case outcomeReadOnly:
		// A read_only downgrade lets a read run and stops a write. A client
		// that checks only `allowed` must not run update_customer_record or
		// send_email because the scope was narrowed (#114).
		downgradedScope = "read_only"
		effectiveScope = "read_only"
		if isReadOnlyAction(req.Action) {
			allowed = true
		} else {
			finalReason += "; " + readOnlyWriteBlockedReason(req.Action)
		}
	case outcomeReview:
		requiresReview = true
	case outcomeDeny:
		// defaults are already deny.
	}

	if actorVerified {
		h.actorStat.record(req.Actor, finalOutcome)
	}

	// Record enhanced metrics and latency
	totalLatency := ms(start)
	outcome := "denied"
	if allowed {
		outcome = "allowed"
	} else if requiresReview {
		outcome = "review"
	}

	observability.RecordAgentRequest(req.Actor, observability.AgentTypeAutonomous, req.Action, outcome)
	observability.RecordDecisionLatency(req.Actor, "total", totalLatency/1000.0)
	observability.RecordDecisionLatency(req.Actor, "confidence_gate", confLatency/1000.0)
	observability.RecordDecisionLatency(req.Actor, "policy_eval", policyLatency/1000.0)
	observability.RecordDecisionLatency(req.Actor, "risk_eval", riskLatency/1000.0)

	// Record comprehensive span attributes
	if h.agentTracer != nil && span != nil {
		h.agentTracer.RecordDecision(span, allowed, requiresReview, confidenceScore, riskDec.Score, outcome)
		h.agentTracer.RecordLatency(span, totalLatency, confLatency, policyLatency, riskLatency)
	} else if span != nil {
		// Fallback span attributes
		span.SetAttributes(
			attribute.Float64("confidence_score", confidenceScore),
			attribute.Bool("allowed", allowed),
			attribute.Bool("requires_review", requiresReview),
			attribute.Float64("risk_score", riskDec.Score),
			attribute.Float64("latency_ms", totalLatency),
		)
	}

	traceID := audit.NewTraceID()

	authDecisionsTotal.WithLabelValues("agent", fmt.Sprintf("%t", allowed)).Inc()

	// Phase 2 — enqueue for human review when flagged.
	var reviewID string
	if requiresReview && h.queue != nil && h.mode != EnforcementModeShadow {
		// A verdict says something about the agent only when the agent is
		// proven and its own confidence or risk is what asked for a human.
		// When the policy reviews this action every time, the verdict is
		// about the action, so it doesn't count — even if a gate also
		// flagged it.
		reputationActor := ""
		if actorVerified && !evalDec.RequiresHumanReview && !mcpEscalated {
			reputationActor = req.Actor
		}
		item := reviewItemFor(req)
		if p, ok := principalFromContext(r.Context()); ok && p.Class == ClassAgent {
			item.CredentialName = p.CredentialName
		}
		item.ConfidenceScore = confidenceScore
		item.Reason = finalReason
		if recordedJustification != "" {
			item.Reason = fmt.Sprintf("%s (justification: %q)", finalReason, recordedJustification)
		}
		item.ReputationActor = reputationActor
		item.ApprovalsRequired = approvalsRequired
		item.ActorVerified = actorVerified
		item.PendingPool = pendingPool(r.Context(), req.TenantID, actorVerified)
		item.GrantEligible = grantEligible
		item.DueAt = h.reviewDueAt(evalDec.ReviewSLA, time.Now())
		item.Why = &queue.ReviewWhy{
			Checks:                whyChecks,
			Confidence:            confidenceScore,
			ProviderSignalPresent: providerSignalPresent,
			ConfidenceSource:      string(confSource),
			RiskScore:             riskDec.Score,
			RiskCriticality:       criticality,
			RecentDenials:         anomalyCount,
			TaskAlignment:         taskAlign,
		}
		if req.injectionScore > 0 {
			item.Why.InjectionScore = req.injectionScore
		}
		id, err := h.queue.EnqueueRequest(r.Context(), item)
		if errors.Is(err, queue.ErrPendingLimit) {
			// The actor already has as many reviews waiting as it may.
			// Deny: answering human_review would promise a review that was
			// never created.
			allowed, requiresReview, outcome = false, false, "denied"
			finalReason = h.pendingLimitReason(err)
		} else if err != nil {
			observability.RecordHumanReview(req.Actor, finalReason)
			// The decision itself still stands and is audit-logged below — but
			// without an ID there is nothing for a caller to poll or resolve,
			// so a human_review decision silently becomes unaddressable. Log
			// it; don't fail the request over a queue write.
			log.Printf("queue enqueue error for actor=%s action=%s: %v", req.Actor, req.Action, err)
		} else {
			observability.RecordHumanReview(req.Actor, finalReason)
			reviewID = id
			if mcpNeedsPendingReviewBinding(mcpRes) && h.mcpTools != nil {
				if aerr := h.mcpTools.AttachReviewID(r.Context(), req.TenantID, mcpRes.Server, mcpRes.ToolName, mcpRes.ToolHash, id); aerr != nil {
					log.Printf("mcp tool attach review_id error for %s/%s: %v", mcpRes.Server, mcpRes.ToolName, aerr)
				}
			}
		}
	}

	// Compute decision: evaluator approved but redirected to a safe alternative.
	// Compute is only honoured when the final outcome is allow (confidence + risk
	// didn't override it to deny/review).
	isCompute := evalDec.Compute && allowed && !requiresReview
	if allowed || isCompute {
		grantUserID := req.ActingFor
		if grantUserID == "" {
			grantUserID = req.TenantID
		}
		var mcpServer string
		if ref := mcpToolRef(req); ref != nil {
			mcpServer = ref.Server
		}
		h.recordInjectGrant(traceID, grantUserID, req.Actor, mcpServer)
	}

	// A compute decision is not permission to run the original action, so
	// allowed is false. LELU_LEGACY_COMPUTE=true restores the old
	// allowed:true for one release, for clients that have not moved to the
	// redirect field yet.
	respAllowed := allowed
	var redirect *computeRedirect
	safeArgs := evalDec.SafeArgs
	if isCompute {
		safeArgs = expandSafeArgs(evalDec.SafeArgs, req.Args, req.Resource, req.Action)
		redirect = &computeRedirect{Tool: evalDec.SafeTool, Args: safeArgs}
		respAllowed = h.legacyCompute
	}

	rawConfCopy := confidenceScore
	calConfCopy := calibratedScore
	resp := agentAuthorizeResponse{
		Allowed:               respAllowed,
		Redirect:              redirect,
		Reason:                finalReason,
		TraceID:               traceID,
		DowngradedScope:       downgradedScope,
		EffectiveScope:        effectiveScope,
		RequiresHumanReview:   requiresReview,
		RequiresJustification: requiresJustification,
		JustificationPrompt:   justificationPrompt,
		JustificationToken:    justificationToken,
		ReviewID:              reviewID,
		ConfidenceUsed:        confidenceScore,
		RawConfidence:         &rawConfCopy,
		CalibratedConfidence:  &calConfCopy,
		TrustTier:             trustTier,
		ProviderSignalPresent: providerSignalPresent,
		ConfidenceSource:      string(confSource),
		ActorVerified:         actorVerified,
		UserVerified:          req.userIdentity.Verified,
		RiskScore:             riskDec.Score,
		RiskCriticality:       riskDec.Criticality,
		RiskCriticalitySource: riskDec.CriticalitySource,
		RiskReliability:       riskDec.Reliability,
		RiskAnomalyFactor:     riskDec.AnomalyFactor,
		InjectionScore:        riskDec.InjectionScore,
		RiskInjectionFactor:   riskDec.InjectionFactor,
		Compute:               isCompute,
		SafeTool:              evalDec.SafeTool,
		SafeArgs:              safeArgs,
		PolicyDigest:          evalDec.PolicyDigest,
		InputHash:             inputHash,
	}
	if taskAlign != nil {
		resp.TaskAlignment = taskAlign
		resp.AutoApproved = taskAlign.AutoApproved && allowed
	}
	attachMCPFields(&resp, mcpRes)
	resp.OutputHash = payloadHash(struct {
		TraceID  string `json:"trace_id"`
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}{traceID, decisionStringFull(allowed, requiresReview, isCompute), finalReason})

	// Audit log with full forensic fields. External evidence is represented
	// only by its reference and digest, never by the complete provider payload.
	evidenceRef, evidenceReceiptDigest := externalEvidenceAuditRefs(req.Args)
	auditDecision := decisionStringFull(allowed, requiresReview, isCompute)
	if requiresJustification {
		auditDecision = "requires_justification"
	}
	h.audit.Log(audit.Event{
		TenantID:                      req.TenantID,
		TraceID:                       traceID,
		Actor:                         req.Actor,
		Action:                        req.Action,
		Resource:                      req.Resource,
		Args:                          req.Args,
		ConfidenceScore:               confidenceScore,
		RawConfidence:                 confidenceScore,
		CalibratedConfidence:          calibratedScore,
		TrustTier:                     trustTier,
		ProviderSignalPresent:         providerSignalPresent,
		ConfidenceSource:              string(confSource),
		ActorVerified:                 actorVerified,
		ActorMethod:                   req.agentIdentity.Method,
		ActorIssuer:                   req.agentIdentity.Issuer,
		DelegationChain:               delegationChain(req),
		Decision:                      auditDecision,
		Reason:                        finalReason,
		Justification:                 recordedJustification,
		DowngradedScope:               downgradedScope,
		LatencyMS:                     totalLatency,
		InputHash:                     inputHash,
		OutputHash:                    resp.OutputHash,
		PolicyDigest:                  evalDec.PolicyDigest,
		ExternalEvidenceRef:           evidenceRef,
		ExternalEvidenceReceiptDigest: evidenceReceiptDigest,
		TaskAlignment:                 auditTaskAlignment(taskAlign, req.OriginalRequest),
	})
	// A compute redirect reports allowed:false to the caller, but the agent
	// did nothing wrong: count it as permitted for incidents and anomalies.
	permitted := resp.Allowed || resp.Redirect != nil
	evt := incident.Event{
		Type:                eventTypeFrom(permitted, resp.RequiresHumanReview),
		Severity:            severityFrom(permitted, resp.RequiresHumanReview),
		TenantID:            req.TenantID,
		Actor:               req.Actor,
		ActingFor:           req.ActingFor,
		Action:              req.Action,
		TraceID:             traceID,
		Reason:              resp.Reason,
		Decision:            decisionString(permitted, resp.RequiresHumanReview),
		RequiresHumanReview: resp.RequiresHumanReview,
		ConfidenceUsed:      confidenceScore,
		Resource:            req.Resource,
	}
	reviewIncidentFields(&evt, req, resp.ReviewID)
	h.notifyIncidentArgs(r.Context(), req.Args, evt, permitted, resp.RequiresHumanReview)

	// Anomaly tracking — record denials to the sliding window tracker (challenges are not denials).
	if !permitted && !resp.RequiresHumanReview && !resp.RequiresJustification {
		if spike := h.anomaly.record(req.Actor); spike {
			anomalyAlertsTotal.WithLabelValues(req.Actor).Inc()
			observability.UpdateAgentAnomalyScore(req.Actor, 1.0) // High anomaly score during spike
			h.notifyIncident(r.Context(), incident.Event{
				Type:     "security.anomaly_spike",
				Severity: "high",
				TenantID: req.TenantID,
				Actor:    req.Actor,
				Action:   req.Action,
				TraceID:  traceID,
				Reason:   fmt.Sprintf("anomaly: actor %q exceeded denial spike threshold", req.Actor),
				Decision: "denied",
				Resource: req.Resource,
			}, false, false)
		}
	} else {
		// Normal behavior, lower anomaly score
		observability.UpdateAgentAnomalyScore(req.Actor, 0.1)
	}

	return agentDecisionResult{
		resp:            resp,
		actor:           req.Actor,
		actorVerified:   actorVerified,
		confidenceScore: confidenceScore,
		allowed:         allowed,
		requiresReview:  requiresReview,
		outcome:         outcome,
		totalLatency:    totalLatency,
	}, false
}

func (h *Handler) handleAgentAuthorize(w http.ResponseWriter, r *http.Request) {
	start := time.Now()

	req, errMsg := decodeAndValidateAgentAuthorizeRequest(r, h.identityReg != nil || h.tokenVerifier != nil)
	if errMsg != "" {
		writeError(w, http.StatusBadRequest, errMsg)
		return
	}

	// Compute input hash immediately after decode — tamper-proof record of the
	// request exactly as claimed, before any correction below.
	inputHash := payloadHash(req)

	// A platform-verified key's UserID is the trust boundary already
	// enforced elsewhere (handlePolicyPut, vault ownership, agent registry
	// scoping, rate limiting) — checkShadowAgent and checkPromptInjection
	// run before evaluateAgentDecision and build their own audit/incident
	// records, so the override has to happen here too, not only inside
	// evaluateAgentDecision, or those two paths keep attributing to
	// whatever TenantID the caller claimed. See Nate Howard's review,
	// finding #2.
	if principal, ok := principalFromContext(r.Context()); ok && !principal.IsStaticAdminKey && principal.UserID != "" {
		req.TenantID = principal.UserID
	}

	// Resolve who the actor is before anything records it, so the shadow
	// and injection checks below attribute to the verified actor too (#128).
	if status, msg := h.resolveAgentActor(r.Context(), r, &req); status != 0 {
		writeError(w, status, msg)
		return
	}

	// Start enhanced OpenTelemetry span with AI agent semantic conventions
	var span trace.Span
	ctx := r.Context()
	if h.agentTracer != nil {
		ctx, span = h.agentTracer.StartAuthorizationSpan(ctx, req.Actor, req.Action, getConfidenceFromRequest(req))
		defer span.End()

		// Add additional context attributes
		if span != nil {
			span.SetAttributes(
				attribute.String("tenant_id", req.TenantID),
				attribute.String(observability.AttrRequestActingFor, req.ActingFor),
				attribute.String(observability.AttrRequestScope, req.Scope),
			)
		}
	} else if h.tracer != nil {
		// Fallback to basic tracing
		ctx, span = h.tracer.Start(ctx, "agent.authorize")
		defer span.End()

		if span != nil {
			span.SetAttributes(
				attribute.String("actor", req.Actor),
				attribute.String("action", req.Action),
				attribute.String("tenant_id", req.TenantID),
			)
		}
	}

	if key := rateLimitKey(r.Context(), req.TenantID); h.rateLimit != nil && !h.rateLimit.AllowAuth(key) {
		h.writeRateLimitedAudited(w, r, key, "authorize", h.rateLimit.AuthRetryAfter(key))
		return
	}

	// ── Shadow agent detection ────────────────────────────────────────────────
	if h.checkShadowAgent(w, r, req) {
		return
	}

	// ── Prompt injection pre-filter (fastest path, before confidence gate) ──
	handled, injectionReview, injectionScore := h.checkPromptInjection(w, r, req, span, start)
	if handled {
		return
	}
	req.injectionReview = injectionReview
	req.injectionScore = injectionScore

	res, handled := h.evaluateAgentDecision(ctx, w, r, req, span, start, inputHash)
	if handled {
		return
	}

	// Analytics must be keyed on the identity the decision was made for, not
	// the name in the request body.
	req.Actor = res.actor
	h.recordAsyncAnalytics(req, res.actorVerified, res.confidenceScore, res.outcome, res.totalLatency)

	writeJSON(w, http.StatusOK, h.applyShadowMode(res.resp))
}

// resolveConfidence returns the confidence score to use, whether the request
// has no usable signal at all, and whether the score came from a
// caller-submitted provider signal (true) or a self-reported number accepted
// only because AllowUnverifiedConfidence is set (false). "true" here means
// confidence.ExtractScore accepted the signal's shape for that provider —
// not that Lelu confirmed it against the provider itself. See
// ProviderSignalPresent's doc comment on agentAuthorizeResponse.
//
// source says where the score came from (#378): SourceLogProbs for a
// token-level signal, SourceConsistency for a lower-assurance consistency
// block, SourceSelfReported for the fallback, SourceNone when missing. Only
// SourceLogProbs counts as a provider signal.
func (h *Handler) resolveConfidence(req agentAuthorizeRequest) (score float64, missingSignal bool, source confidence.Source, err error) {
	if req.Signal != nil {
		score, source, err = confidence.Extract(req.Signal, h.confCfg.Consistency.MinSamples)
		return score, false, source, err
	}
	if h.confCfg.AllowUnverifiedConfidence && req.Confidence != nil {
		return *req.Confidence, false, confidence.SourceSelfReported, nil
	}
	return 0, true, confidence.SourceNone, nil
}

func (h *Handler) decisionForMissingSignal(ctx context.Context, req agentAuthorizeRequest, traceID string, start time.Time, mcpRes *mcptools.CheckResult, trimmedJust, justReviewReason string) agentAuthorizeResponse {
	var reason string
	var allowed bool
	var requiresReview bool
	var downgradedScope string

	// The policy is consulted before the missing-signal fallback. Confidence
	// can only ever loosen a decision the policy would otherwise make, so if
	// the policy denies this action even at full confidence, a request that
	// omits confidence is a deny too. Routing it to review instead turned
	// every hard deny into an approvable item just by leaving out an
	// optional field.
	policyDenied, policyReview, policyJustify, policyReason, policyApprovals, policyExplicitAllow, policySLA := h.policyVerdictAtFullConfidence(ctx, req)
	if policyDenied {
		h.logMissingSignalDecision(ctx, req, false, policyReason, start)
		authDecisionsTotal.WithLabelValues("agent", "false").Inc()
		resp := agentAuthorizeResponse{
			Allowed:               false,
			Reason:                policyReason,
			TraceID:               traceID,
			ConfidenceUsed:        0,
			ProviderSignalPresent: false,
			ConfidenceSource:      string(confidence.SourceNone),
		}
		attachMCPFields(&resp, mcpRes)
		return resp
	}

	var requiresJustification bool
	var justificationPrompt string
	var justificationToken string

	// Only point at CONFIDENCE_MISSING_MODE=review when it isn't already the
	// mode — telling a user to set what lelu-mcp already set is confusing.
	missingSignalHint := " — pass a confidence_signal derived from your LLM provider's response"
	if h.confCfg.MissingSignalMode != MissingConfidenceReview {
		missingSignalHint += ", or set CONFIDENCE_MISSING_MODE=review on the engine during development"
	}
	// When the engine accepts self-reported confidence anyway (development
	// and lelu-mcp), an agent could send 0.99 and be allowed; sending
	// nothing shouldn't be worse than that for an action a policy rule
	// explicitly allows and that isn't high-risk. Otherwise the first session
	// of a client that leaves confidence out sends every read to review
	// (#273). High-criticality actions, MCP tool warnings, the injection
	// screen and session taint still apply below.
	criticality, _ := h.criticalityFor(req)
	explicitAllowWithoutSignal := h.confCfg.MissingSignalMode == MissingConfidenceReview &&
		h.confCfg.AllowUnverifiedConfidence &&
		policyExplicitAllow &&
		criticality < criticalityHigh

	missingOut := outcomeDeny
	switch h.confCfg.MissingSignalMode {
	case MissingConfidenceReview:
		if policyJustify {
			fp := effectFingerprintOf(req.Actor, req.TenantID, req.Action, req.Resource, req.Args, req.ActingFor, req.Scope, mcpToolRef(req))
			if trimmedJust == "" {
				missingOut = outcomeAllow
				requiresJustification = true
				justificationPrompt = policyReason
				justificationToken = h.issueJustifyChallenge(req.TenantID, req.Actor, fp)
				reason = policyReason
				break
			}
			if req.JustificationToken == "" || !h.consumeJustifyChallenge(req.JustificationToken, req.TenantID, req.Actor, fp) {
				reason = "justification_token is missing, invalid, expired, or does not match this call"
				break
			}
			if justReviewReason != "" {
				missingOut = outcomeReview
				requiresReview = true
				reason = justReviewReason
				break
			}
			// After a valid justification, apply the same check as explicitAllowWithoutSignal
			// so `justify` never loosens `allow` on missing-signal or high-criticality calls.
			if h.confCfg.AllowUnverifiedConfidence && criticality < criticalityHigh {
				missingOut = outcomeAllow
				allowed = true
				reason = "action justified and authorized (no confidence signal was supplied)"
			} else {
				missingOut = outcomeReview
				requiresReview = true
				reason = "action justified, but requires human review (no confidence signal was supplied)"
			}
			break
		}
		if justReviewReason != "" {
			missingOut = outcomeReview
			requiresReview = true
			reason = justReviewReason
			break
		}
		missingOut = outcomeReview
		if explicitAllowWithoutSignal {
			missingOut = outcomeAllow
			allowed = true
			reason = policyReason + " (no confidence signal was supplied; allowed because a policy rule explicitly allows this action)"
			break
		}
		reason = "no confidence signal detected; routed to human review" + missingSignalHint
		if policyReview {
			// The policy would have asked for a human anyway; say why, so a
			// reviewer sees the policy's reason rather than only the
			// missing-signal one.
			reason = policyReason + " (no confidence signal was supplied)"
		}
		requiresReview = true
	case MissingConfidenceReadOnly:
		missingOut = outcomeReadOnly
		reason = "no confidence signal detected; scope downgraded to read_only" + missingSignalHint
		downgradedScope = "read_only"
	case MissingConfidenceDeny:
		reason = "no confidence signal detected; request denied" + missingSignalHint
	default:
		reason = "no confidence signal detected; request denied" + missingSignalHint
	}

	// MCP drift, typosquatting, or destructiveHint=true can only tighten the
	// missing-signal outcome (e.g. read_only -> human_review) and never relax deny.
	mcpOut, mcpReason := mcpOutcome(mcpRes)
	// A low-confidence prompt-injection hit tightens this path the same way.
	if req.injectionReview != nil && mcpOut.severity() < outcomeReview.severity() {
		mcpOut, mcpReason = outcomeReview, injectionReviewReason(*req.injectionReview)
	}
	// So does LELU_REQUIRE_VERIFIED_ACTOR=review for an unverified actor.
	if req.unverifiedReview && mcpOut.severity() < outcomeReview.severity() {
		mcpOut, mcpReason = outcomeReview, unverifiedActorReviewReason
	}
	if allowed && mcpOut != outcomeAllow {
		allowed = false
		requiresReview = mcpOut != outcomeDeny
		reason = mcpReason + " (no confidence signal was supplied)"
	} else if mcpOut == outcomeReview {
		if downgradedScope != "" {
			downgradedScope = ""
			requiresReview = true
			reason = mcpReason
		} else if requiresReview && !policyReview {
			reason = mcpReason + " (no confidence signal was supplied)"
		}
	}

	// Session taint, as on the main path: egress from a tainted session goes
	// to review, and a sensitive read that may happen taints the session.
	taintEscalated := false
	taintOut, taintReason := outcomeAllow, ""
	if allowed || requiresReview {
		cur := outcomeAllow
		if requiresReview {
			cur = outcomeReview
		}
		if o, tr, escalated := h.applySessionTaint(ctx, req, req.actorVerified, cur, reason, time.Now()); escalated {
			taintOut, taintReason = o, tr
			taintEscalated = true
			allowed = false
			requiresReview = o == outcomeReview
			reason = tr
		}
	}

	// Same standing-grant rule as the main path. A tainted egress is never
	// covered by a standing grant.
	approvalsRequired := 0
	if policyReview {
		approvalsRequired = policyApprovals
	}
	grantEligible := grantableReview(mcpOut != outcomeAllow || taintEscalated || justReviewReason != "", h.anomaly.currentCount(req.Actor), approvalsRequired)
	if requiresReview && grantEligible {
		if g := h.matchStandingGrant(ctx, req, req.actorVerified); g != nil {
			requiresReview = false
			allowed = true
			reason = grantReason(g)
		}
	}

	var reviewID string
	if requiresReview && h.queue != nil && h.mode != EnforcementModeShadow {
		item := reviewItemFor(req)
		if p, ok := principalFromContext(ctx); ok && p.Class == ClassAgent {
			item.CredentialName = p.CredentialName
		}
		item.PendingPool = pendingPool(ctx, req.TenantID, req.actorVerified)
		item.Reason = reason
		if trimmedJust != "" {
			item.Reason = fmt.Sprintf("%s (justification: %q)", reason, trimmedJust)
		}
		item.ApprovalsRequired = approvalsRequired
		item.GrantEligible = grantEligible
		if policyReview {
			item.DueAt = h.reviewDueAt(policySLA, time.Now())
		} else {
			item.DueAt = h.reviewDueAt(0, time.Now())
		}
		// Why (#237): the missing-signal mode plus whatever else fired.
		var whyChecks reviewChecks
		whyChecks.add("missing_signal", missingOut, "no confidence signal was supplied (CONFIDENCE_MISSING_MODE="+string(h.confCfg.MissingSignalMode)+")")
		if policyReview {
			whyChecks.add("policy", outcomeReview, policyReason)
		}
		toolOut, toolReason := mcpOutcome(mcpRes)
		whyChecks.add("mcp_tool", toolOut, toolReason)
		if req.injectionReview != nil {
			whyChecks.add("injection", outcomeReview, injectionReviewReason(*req.injectionReview))
		}
		whyChecks.add("session_taint", taintOut, taintReason)
		if req.unverifiedReview {
			whyChecks.add("actor_verification", outcomeReview, unverifiedActorReviewReason)
		}
		item.Why = &queue.ReviewWhy{
			Checks:            whyChecks,
			ConfidenceMissing: true,
			ConfidenceSource:  string(confidence.SourceNone),
			RecentDenials:     h.anomaly.currentCount(req.Actor),
		}
		id, err := h.queue.EnqueueRequest(ctx, item)
		if errors.Is(err, queue.ErrPendingLimit) {
			allowed, requiresReview = false, false
			reason = h.pendingLimitReason(err)
		} else if err != nil {
			log.Printf("queue enqueue error for actor=%s action=%s: %v", req.Actor, req.Action, err)
		} else {
			reviewID = id
			if mcpNeedsPendingReviewBinding(mcpRes) && h.mcpTools != nil {
				if aerr := h.mcpTools.AttachReviewID(ctx, req.TenantID, mcpRes.Server, mcpRes.ToolName, mcpRes.ToolHash, id); aerr != nil {
					log.Printf("mcp tool attach review_id error for %s/%s: %v", mcpRes.Server, mcpRes.ToolName, aerr)
				}
			}
		}
	}

	// Logged after the enqueue, which can turn the review into a denial.
	msDecision := decisionStringFull(allowed, requiresReview, false)
	if requiresJustification {
		msDecision = "requires_justification"
	}
	h.audit.Log(audit.Event{
		TenantID:        req.TenantID,
		TraceID:         traceID,
		Actor:           req.Actor,
		ActorVerified:   req.actorVerified,
		ActorMethod:     req.agentIdentity.Method,
		ActorIssuer:     req.agentIdentity.Issuer,
		DelegationChain: delegationChain(req),
		Action:          req.Action,
		Resource:        req.Resource,
		Args:            req.Args,
		Decision:        msDecision,
		Reason:          reason,
		Justification:   trimmedJust,
		LatencyMS:       ms(start),
		PolicyDigest:    h.eval.PolicyDigest(),
		Timestamp:       time.Now().UTC(),
	})
	authDecisionsTotal.WithLabelValues("agent", fmt.Sprintf("%t", allowed)).Inc()

	resp := agentAuthorizeResponse{
		Allowed:               allowed,
		Reason:                reason,
		TraceID:               traceID,
		DowngradedScope:       downgradedScope,
		RequiresHumanReview:   requiresReview,
		RequiresJustification: requiresJustification,
		JustificationPrompt:   justificationPrompt,
		JustificationToken:    justificationToken,
		ReviewID:              reviewID,
		ConfidenceUsed:        0,
		ProviderSignalPresent: false,
		ConfidenceSource:      string(confidence.SourceNone),
		ActorVerified:         req.actorVerified,
		UserVerified:          req.userIdentity.Verified,
	}
	attachMCPFields(&resp, mcpRes)
	return resp
}

// policyVerdictAtFullConfidence evaluates the policy as if the caller had
// supplied maximum confidence. It reports whether the policy denies the
// action regardless of confidence (a rule-level or default deny), whether it
// routes the action to human review, and the policy's reason. Evaluation
// errors report neither, leaving the missing-signal mode to decide.
func (h *Handler) policyVerdictAtFullConfidence(ctx context.Context, req agentAuthorizeRequest) (denied, review, justify bool, reason string, approvalsRequired int, explicitAllow bool, reviewSLA time.Duration) {
	if h.eval == nil {
		return false, false, false, "", 0, false, 0
	}
	dec, err := h.eval.EvaluateAgent(ctx, evaluator.AgentAuthRequest{
		TenantID:    req.TenantID,
		Actor:       req.Actor,
		Action:      req.Action,
		Resource:    req.Resource,
		Confidence:  1.0,
		ActingFor:   req.ActingFor,
		Scope:       req.Scope,
		Args:        req.Args,
		PolicyScope: req.policyScope,
		Agent:       req.agentIdentity,
		User:        req.userIdentity,
		// No confidence was supplied (#378).
		ConfidenceSource: string(confidence.SourceNone),
		InjectionScore:   req.injectionScore,
		Justification:    req.Justification,
	})
	if err != nil || dec == nil {
		return false, false, false, "", 0, false, 0
	}
	if dec.RequiresHumanReview {
		return false, true, false, dec.Reason, dec.ApprovalsRequired, false, dec.ReviewSLA
	}
	if dec.RequiresJustification {
		return false, false, true, dec.Reason, 0, false, 0
	}
	if !dec.Allowed {
		return true, false, false, dec.Reason, 0, false, 0
	}
	// A compute redirect is not a plain allow, so it doesn't count here.
	return false, false, false, dec.Reason, 0, dec.ExplicitAllow && !dec.Compute, 0
}

// reviewChecks collects the checks that returned something stricter than
// allow, for a review item's "why" (#237).
type reviewChecks []queue.ReviewCheck

func (c *reviewChecks) add(check string, o decisionOutcome, reason string) {
	if o == outcomeAllow {
		return
	}
	*c = append(*c, queue.ReviewCheck{Check: check, Outcome: o.String(), Reason: reason})
}

// logMissingSignalDecision audits a decision made without a confidence
// signal. Like LogDecisionArgs, plus who proved the actor (#230).
func (h *Handler) logMissingSignalDecision(ctx context.Context, req agentAuthorizeRequest, allowed bool, reason string, start time.Time) {
	decision := "denied"
	if allowed {
		decision = "allowed"
	}
	h.audit.Log(audit.Event{
		TenantID:      req.TenantID,
		Actor:         req.Actor,
		Action:        req.Action,
		Resource:      req.Resource,
		Args:          req.Args,
		Decision:      decision,
		Reason:        reason,
		LatencyMS:     ms(start),
		ActorVerified: req.actorVerified,
		ActorMethod:   req.agentIdentity.Method,
		ActorIssuer:   req.agentIdentity.Issuer,
		// #231
		DelegationChain: delegationChain(req),
	})
}
