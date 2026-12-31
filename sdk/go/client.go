package lelu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// LeluCloudURL is the Lelu cloud endpoint. It is never used by default: an API
// key alone does not select the cloud. Pass it as ClientConfig.BaseURL to opt in.
const LeluCloudURL = "https://lelu-ai.com"

// ClientConfig configures the Lelu client.
type ClientConfig struct {
	BaseURL    string
	APIKey     string
	Timeout    time.Duration
	HTTPClient *http.Client
}

// Client is the Go SDK entry-point for the Lelu Auth Engine.
type Client struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
}

// NewClient constructs a new Lelu SDK client.
//
// The engine is ClientConfig.BaseURL when set. Otherwise it is the engine
// `npx lelu-mcp start` is running on this machine (see DiscoverLocalEngine),
// else http://localhost:8080. It is never the cloud unless BaseURL says so.
//
// The key is ClientConfig.APIKey when set; with a discovered engine and no
// APIKey, it is that engine's recorded key. The Go SDK does not read
// LELU_BASE_URL or LELU_API_KEY.
func NewClient(cfg ClientConfig) *Client {
	// Sending actions and context to a hosted service because a key happens to
	// be set would be a silent data-flow decision, so the default is always a
	// local engine. To use the cloud, set BaseURL (e.g. LeluCloudURL).
	defaultURL := "http://localhost:8080"

	baseURL := strings.TrimSuffix(cfg.BaseURL, "/")
	apiKey := cfg.APIKey
	if baseURL == "" {
		baseURL = defaultURL
		// Zero-config: use the engine lelu-mcp is running here. Its port is
		// random per start, so it is recorded in ~/.lelu/engine.json.
		if local, ok := DiscoverLocalEngine(); ok {
			baseURL = strings.TrimSuffix(local.BaseURL, "/")
			if apiKey == "" {
				apiKey = local.APIKey
			}
		}
	}

	hc := cfg.HTTPClient
	if hc == nil {
		timeout := cfg.Timeout
		if timeout <= 0 {
			timeout = 5 * time.Second
		}
		hc = &http.Client{Timeout: timeout}
	}

	return &Client{
		baseURL:    baseURL,
		apiKey:     apiKey,
		httpClient: hc,
	}
}

// ─── Authorization Types ──────────────────────────────────────────────────────

// ConfidenceSignal is the raw confidence data from an LLM provider's response.
// The engine derives the confidence score from it, so it is accepted by
// production engines that ignore a self-reported Confidence. It is sent as the
// engine's confidence_signal field.
//
// Provider is "openai", "anthropic", "bedrock" or "local". The engine rejects
// token data for "anthropic": Anthropic's API exposes no token-level log-probs
// or probabilities, so such a signal could only be made up. A Claude-based
// agent sends Consistency instead (see ConsistencySignalFor).
type ConfidenceSignal struct {
	Provider string `json:"provider"`
	// TokenLogProbs are token log-probabilities (OpenAI, Bedrock log-prob families).
	TokenLogProbs []float64 `json:"token_logprobs,omitempty"`
	// TokenProbabilities are token probabilities in [0,1] (Bedrock, local).
	TokenProbabilities []float64 `json:"token_probabilities,omitempty"`
	// Entropy is the output distribution's entropy (local models).
	Entropy *float64 `json:"entropy,omitempty"`
	// EntropyMax normalises Entropy (local models).
	EntropyMax *float64 `json:"entropy_max,omitempty"`
	// Consistency is a lower-assurance signal for providers without
	// log-probs. It may not be combined with the token fields above.
	Consistency *Consistency `json:"consistency,omitempty"`
}

// Consistency is a lower-assurance confidence signal for providers without
// log-probs, such as Claude. Method "self_consistency" (the default): Agreeing
// of Samples samples of the next tool call proposed the same call. Method
// "verifier": a second model rated the proposed call Score in [0,1]. The
// engine scores it against its own, stricter thresholds and reports
// ConfidenceSource "consistency", never ProviderSignalPresent.
type Consistency struct {
	Method   string   `json:"method,omitempty"`
	Samples  int      `json:"samples,omitempty"`
	Agreeing int      `json:"agreeing,omitempty"`
	Score    *float64 `json:"score,omitempty"`
}

// ConsistencySignalFor builds an "anthropic" self-consistency signal:
// agreeing of samples samples proposed the same tool call.
func ConsistencySignalFor(samples, agreeing int) *ConfidenceSignal {
	return &ConfidenceSignal{Provider: "anthropic", Consistency: &Consistency{Method: "self_consistency", Samples: samples, Agreeing: agreeing}}
}

// VerifierSignalFor builds an "anthropic" verifier signal from a verifier
// model's score in [0,1].
func VerifierSignalFor(score float64) *ConfidenceSignal {
	return &ConfidenceSignal{Provider: "anthropic", Consistency: &Consistency{Method: "verifier", Score: &score}}
}

// AuthorizeRequest asks whether an AI agent may call a tool. Authorize sends it
// to the engine's POST /v1/agent/authorize, Tool as the engine's action.
//
// Pass the same AuthorizeRequest to RedeemReview after a human_review
// decision: the engine binds an approval to the actor, action, resource, args,
// acting_for and scope it saw, and refuses a request that differs.
type AuthorizeRequest struct {
	Tool string `json:"tool"`
	// Deprecated: the hosted platform's old free-text context. The engine has
	// no such field and it is not sent. Use Signal, ActingFor, Scope and
	// SessionID.
	Context *string                `json:"context,omitempty"`
	Args    map[string]interface{} `json:"args,omitempty"`

	// Actor names the agent and selects its agent_scopes policy. Omit it for
	// the default scope.
	Actor string `json:"actor,omitempty"`
	// Resource is the resource the action targets, available to policy as
	// input.resource and part of the payload an approval is bound to.
	Resource map[string]string `json:"resource,omitempty"`
	// Signal is the provider confidence signal. Prefer it over Confidence.
	Signal *ConfidenceSignal `json:"confidence_signal,omitempty"`
	// Confidence is a self-reported score in [0,1]. Only engines run with
	// CONFIDENCE_ALLOW_UNVERIFIED=true use it. Leave both Signal and
	// Confidence unset to let the engine's CONFIDENCE_MISSING_MODE decide.
	Confidence *float64 `json:"confidence,omitempty"`
	// ActingFor is the user the agent acts for.
	ActingFor string `json:"acting_for,omitempty"`
	// Scope is the requested agent scope.
	Scope string `json:"scope,omitempty"`
	// SessionID groups the calls of one agent session for session taint
	// rules. Use one stable ID per conversation or run.
	SessionID string `json:"session_id,omitempty"`
	// TenantID is the engine tenant. Engines bound to an account replace it
	// with the caller's own.
	TenantID string `json:"tenant_id,omitempty"`
	// OriginalRequest is the user's request that started this task, as your
	// harness captured it (for example Claude Code's UserPromptSubmit
	// prompt). Only a policy rule with auto_approve: task_aligned reads it,
	// to approve a low-risk held call that the request clearly asks for.
	// It is not part of the payload an approval is bound to. See
	// docs/TASK_ALIGNED_AUTO_APPROVE.md.
	OriginalRequest string `json:"original_request,omitempty"`
}

// TaskAlignment says whether a call held by a rule with auto_approve:
// task_aligned was approved without a reviewer, and why.
type TaskAlignment struct {
	Mode                  string   `json:"mode"`
	Rule                  string   `json:"rule,omitempty"`
	AutoApproved          bool     `json:"auto_approved"`
	Excluded              []string `json:"excluded,omitempty"`
	OriginalRequestSHA256 string   `json:"original_request_sha256,omitempty"`
	OriginalRequestBytes  int      `json:"original_request_bytes"`
	Judgment              *struct {
		Judge   string `json:"judge"`
		Aligned bool   `json:"aligned"`
		Reason  string `json:"reason"`
		Fields  []struct {
			Field    string `json:"field"`
			Grounded bool   `json:"grounded"`
			How      string `json:"how"`
		} `json:"fields,omitempty"`
	} `json:"judgment,omitempty"`
}

// AuthDecision is the result of Authorize.
//
// Decision is "allow", "deny", "human_review" or "compute". Allowed() is true
// only for "allow": a compute decision means run SafeTool with SafeArgs
// instead, and a human_review decision carries the ReviewID to wait for and
// redeem.
type AuthDecision struct {
	// RequestID is the engine's trace ID for this call (also in TraceID).
	// It is not the review ID: use ReviewID with WaitForReview and RedeemReview.
	RequestID  string  `json:"requestId"`
	Tool       string  `json:"tool"`
	Decision   string  `json:"decision"` // "allow" | "deny" | "human_review" | "compute"
	Reason     string  `json:"reason"`
	Rule       string  `json:"rule"` // "engine": the engine does not name the matching rule
	PolicyName *string `json:"policyName,omitempty"`
	// LatencyMS is the round trip as the caller saw it, network included.
	LatencyMS float64 `json:"latencyMs"`
	Mode      string  `json:"mode"` // "live"
	KeyID     *string `json:"keyId,omitempty"`
	Timestamp string  `json:"timestamp"`
	// Compute decision fields: set only when Decision == "compute".
	SafeTool *string                `json:"safeTool,omitempty"`
	SafeArgs map[string]interface{} `json:"safeArgs,omitempty"`
	// Forensic fields for tamper-proof audit trails.
	InputHash    string `json:"inputHash,omitempty"`
	OutputHash   string `json:"outputHash,omitempty"`
	PolicyDigest string `json:"policyDigest,omitempty"`

	// TraceID is the engine's trace ID, the same value as RequestID.
	TraceID string `json:"traceId,omitempty"`
	// ReviewID is the review queue item to wait for and redeem. Set only on
	// a human_review decision.
	ReviewID string `json:"reviewId,omitempty"`
	// DowngradedScope is set when the engine granted a narrower scope.
	DowngradedScope string `json:"downgradedScope,omitempty"`
	// EffectiveScope is the scope the decision applies to.
	EffectiveScope string `json:"effectiveScope,omitempty"`
	// ConfidenceUsed is the confidence score the engine evaluated.
	ConfidenceUsed float64 `json:"confidenceUsed"`
	// ProviderSignalPresent is true when ConfidenceUsed came from a
	// well-formed provider Signal rather than a self-reported score.
	ProviderSignalPresent bool `json:"providerSignalPresent"`
	// ConfidenceSource is "logprobs", "consistency" (lower assurance),
	// "self_reported" or "none"; empty from engines that don't report it.
	ConfidenceSource string `json:"confidenceSource,omitempty"`
	// ActorVerified is true when a signed agent token or a named agent key
	// proves the actor.
	ActorVerified bool    `json:"actorVerified"`
	RiskScore     float64 `json:"riskScore,omitempty"`
	// Shadow mode: the engine allowed the call but reports what enforcement
	// would have decided.
	ShadowMode       bool   `json:"shadowMode,omitempty"`
	WouldHaveAllowed *bool  `json:"wouldHaveAllowed,omitempty"`
	WouldHaveReason  string `json:"wouldHaveReason,omitempty"`
	// AutoApproved is true when a rule with auto_approve: task_aligned
	// allowed the call without a reviewer.
	AutoApproved bool `json:"autoApproved,omitempty"`
	// TaskAlignment is set when the rule that held the call opted into
	// auto-approve.
	TaskAlignment *TaskAlignment `json:"taskAlignment,omitempty"`
}

// Allowed returns true when the decision is "allow".
func (d *AuthDecision) Allowed() bool {
	return d != nil && d.Decision == "allow"
}

// RequiresHumanReview returns true when the decision is "human_review".
func (d *AuthDecision) RequiresHumanReview() bool {
	return d != nil && d.Decision == "human_review"
}

// Computed returns true when the decision is "compute" — the agent should
// proceed using SafeTool and SafeArgs instead of the original request.
func (d *AuthDecision) Computed() bool {
	return d != nil && d.Decision == "compute"
}

// AgentAuthRequest is the confidence-aware agent authorization request payload.
//
// Deprecated: Use AuthorizeRequest with Authorize() instead.
type AgentAuthRequest struct {
	Actor  string `json:"actor"`
	Action string `json:"action"`
	// Confidence is sent as a self-reported score when it is not zero.
	Confidence float64                `json:"confidence"`
	ActingFor  string                 `json:"acting_for,omitempty"`
	Scope      string                 `json:"scope,omitempty"`
	Resource   map[string]string      `json:"resource,omitempty"`
	Args       map[string]interface{} `json:"args,omitempty"`
	Signal     *ConfidenceSignal      `json:"confidence_signal,omitempty"`
	SessionID  string                 `json:"session_id,omitempty"`
}

// AgentAuthDecision is the response from agent authorization.
//
// Deprecated: Use AuthDecision with Authorize() instead.
type AgentAuthDecision struct {
	AuthDecision
	ConfidenceUsed  float64 `json:"confidence_used"`
	TraceID         string  `json:"trace_id"`
	DowngradedScope *string `json:"downgraded_scope,omitempty"`
}

// agentAuthorizeBody is the engine's agentAuthorizeRequest
// (engine/internal/server). Built in one place for Authorize and RedeemReview:
// the engine fingerprints this body to bind an approval to a payload, so the
// two must build it the same way.
type agentAuthorizeBody struct {
	TenantID   string                 `json:"tenant_id,omitempty"`
	Actor      string                 `json:"actor,omitempty"`
	Action     string                 `json:"action"`
	Resource   map[string]string      `json:"resource,omitempty"`
	Confidence *float64               `json:"confidence,omitempty"`
	Signal     *ConfidenceSignal      `json:"confidence_signal,omitempty"`
	ActingFor  string                 `json:"acting_for,omitempty"`
	Scope      string                 `json:"scope,omitempty"`
	SessionID  string                 `json:"session_id,omitempty"`
	Args       map[string]interface{} `json:"args,omitempty"`
	// OriginalRequest is outside the approval fingerprint on the engine.
	OriginalRequest string `json:"original_request,omitempty"`
}

func authorizeBody(req AuthorizeRequest) (*agentAuthorizeBody, error) {
	if strings.TrimSpace(req.Tool) == "" {
		return nil, errors.New("tool is required")
	}
	if req.Confidence != nil && (*req.Confidence < 0 || *req.Confidence > 1) {
		return nil, errors.New("confidence must be between 0 and 1")
	}
	return &agentAuthorizeBody{
		TenantID:   req.TenantID,
		Actor:      req.Actor,
		Action:     req.Tool,
		Resource:   req.Resource,
		Confidence: req.Confidence,
		Signal:     req.Signal,
		ActingFor:  req.ActingFor,
		Scope:      req.Scope,
		SessionID:  req.SessionID,
		Args:       req.Args,

		OriginalRequest: req.OriginalRequest,
	}, nil
}

// agentAuthorizeWire is the engine's agentAuthorizeResponse, the fields the
// SDK reads.
type agentAuthorizeWire struct {
	Allowed               bool                   `json:"allowed"`
	Reason                string                 `json:"reason"`
	TraceID               string                 `json:"trace_id"`
	DowngradedScope       string                 `json:"downgraded_scope"`
	EffectiveScope        string                 `json:"effective_scope"`
	RequiresHumanReview   bool                   `json:"requires_human_review"`
	ActorVerified         bool                   `json:"actor_verified"`
	ReviewID              string                 `json:"review_id"`
	ConfidenceUsed        float64                `json:"confidence_used"`
	ProviderSignalPresent bool                   `json:"provider_signal_present"`
	ConfidenceSource      string                 `json:"confidence_source"`
	RiskScore             float64                `json:"risk_score"`
	ShadowMode            bool                   `json:"shadow_mode"`
	WouldHaveAllowed      *bool                  `json:"would_have_allowed"`
	WouldHaveReason       string                 `json:"would_have_reason"`
	Redirect              *computeRedirectWire   `json:"redirect"`
	Compute               bool                   `json:"compute"`
	SafeTool              string                 `json:"safe_tool"`
	SafeArgs              map[string]interface{} `json:"safe_args"`
	InputHash             string                 `json:"input_hash"`
	OutputHash            string                 `json:"output_hash"`
	PolicyDigest          string                 `json:"policy_digest"`
	AutoApproved          bool                   `json:"auto_approved"`
	TaskAlignment         *TaskAlignment         `json:"task_alignment"`
}

type computeRedirectWire struct {
	Tool string                 `json:"tool"`
	Args map[string]interface{} `json:"args"`
}

// toDecision maps the engine's response to an AuthDecision the way the
// TypeScript and Python SDKs do.
func (w *agentAuthorizeWire) toDecision(tool string, latency time.Duration) *AuthDecision {
	// Current engines send a compute decision as redirect {tool, args} with
	// allowed=false; older ones as compute=true, safe_tool, safe_args with
	// allowed=true. Both mean "do not run the tool you asked for". A compute
	// decision with no safe tool has nothing safe to run, so it is a deny.
	isRedirect := w.Redirect != nil || w.Compute
	safeTool, safeArgs := w.SafeTool, w.SafeArgs
	if w.Redirect != nil {
		safeTool, safeArgs = w.Redirect.Tool, w.Redirect.Args
	}
	reason := w.Reason
	var decision string
	switch {
	case isRedirect && strings.TrimSpace(safeTool) == "":
		decision = "deny"
		reason = "compute decision without a safe tool"
		if w.Reason != "" {
			reason += ": " + w.Reason
		}
	case isRedirect:
		decision = "compute"
	case w.RequiresHumanReview:
		decision = "human_review"
	case w.Allowed:
		decision = "allow"
	default:
		decision = "deny"
	}

	d := &AuthDecision{
		RequestID:             w.TraceID,
		TraceID:               w.TraceID,
		Tool:                  tool,
		Decision:              decision,
		Reason:                reason,
		Rule:                  "engine",
		LatencyMS:             float64(latency) / float64(time.Millisecond),
		Mode:                  "live",
		Timestamp:             time.Now().UTC().Format(time.RFC3339Nano),
		InputHash:             w.InputHash,
		OutputHash:            w.OutputHash,
		PolicyDigest:          w.PolicyDigest,
		ReviewID:              w.ReviewID,
		DowngradedScope:       w.DowngradedScope,
		EffectiveScope:        w.EffectiveScope,
		ConfidenceUsed:        w.ConfidenceUsed,
		ProviderSignalPresent: w.ProviderSignalPresent,
		ConfidenceSource:      w.ConfidenceSource,
		ActorVerified:         w.ActorVerified,
		RiskScore:             w.RiskScore,
		ShadowMode:            w.ShadowMode,
		WouldHaveAllowed:      w.WouldHaveAllowed,
		WouldHaveReason:       w.WouldHaveReason,
		AutoApproved:          w.AutoApproved,
		TaskAlignment:         w.TaskAlignment,
	}
	// Only a compute decision carries a safe tool to run; the engine can echo
	// a rule's safe_tool on a deny or a review, which is not a redirect.
	if decision == "compute" {
		st := safeTool
		d.SafeTool = &st
		d.SafeArgs = safeArgs
	}
	return d
}

// ─── Token Types ──────────────────────────────────────────────────────────────

// MintTokenRequest is the request payload for token minting.
type MintTokenRequest struct {
	Scope      string `json:"scope"`
	ActingFor  string `json:"acting_for,omitempty"`
	TTLSeconds int64  `json:"ttl_seconds,omitempty"`
}

// MintTokenResult is the response from /v1/tokens/mint.
type MintTokenResult struct {
	Token     string    `json:"token"`
	TokenID   string    `json:"token_id"`
	ExpiresAt time.Time `json:"-"`
}

// RevokeTokenResult is the response from token revocation.
type RevokeTokenResult struct {
	Success bool `json:"success"`
}

// ─── Audit Types ──────────────────────────────────────────────────────────────

// AuditEvent represents a single audit event from the platform.
type AuditEvent struct {
	ID           int64   `json:"id"`
	TraceID      string  `json:"traceId"`
	UserID       *string `json:"userId,omitempty"`
	KeyID        *string `json:"keyId,omitempty"`
	Actor        string  `json:"actor"`
	Action       string  `json:"action"`
	Decision     string  `json:"decision"` // "allowed" | "denied" | "human_review" | "compute"
	Reason       string  `json:"reason"`
	Rule         string  `json:"rule"`
	PolicyName   *string `json:"policyName,omitempty"`
	Confidence   float64 `json:"confidence"`
	LatencyMS    float64 `json:"latencyMs"`
	Mode         string  `json:"mode"`
	InputHash    string  `json:"inputHash,omitempty"`
	OutputHash   string  `json:"outputHash,omitempty"`
	PolicyDigest string  `json:"policyDigest,omitempty"`
	CreatedAt    string  `json:"createdAt"`
}

// ListAuditEventsRequest configures audit event listing.
type ListAuditEventsRequest struct {
	Limit    int64  `json:"limit,omitempty"`
	Cursor   int64  `json:"cursor,omitempty"`
	Actor    string `json:"actor,omitempty"`
	Action   string `json:"action,omitempty"`
	Decision string `json:"decision,omitempty"`
	TraceID  string `json:"trace_id,omitempty"`
	From     string `json:"from,omitempty"`
	To       string `json:"to,omitempty"`
}

// ListAuditEventsResult contains the audit events response.
type ListAuditEventsResult struct {
	Events     []AuditEvent `json:"events"`
	Count      int          `json:"count"`
	Limit      int64        `json:"limit"`
	Cursor     int64        `json:"cursor"`
	NextCursor int64        `json:"next_cursor"`
}

// ─── Policy Types ─────────────────────────────────────────────────────────────

// PolicyRule represents a single rule within a policy.
type PolicyRule struct {
	ID       string `json:"id"`
	Pattern  string `json:"pattern"`
	Decision string `json:"decision"` // "allow" | "deny" | "human_review"
	Reason   string `json:"reason"`
}

// Policy represents a policy stored in the platform.
type Policy struct {
	ID          string       `json:"id"`
	UserID      string       `json:"userId"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Rules       []PolicyRule `json:"rules"`
	IsActive    bool         `json:"isActive"`
	CreatedAt   string       `json:"createdAt"`
	UpdatedAt   string       `json:"updatedAt"`
}

// ListPoliciesRequest configures policy listing.
type ListPoliciesRequest struct{}

// ListPoliciesResult contains the policies response.
type ListPoliciesResult struct {
	Policies []Policy `json:"policies"`
	Count    int      `json:"count"`
}

// GetPolicyRequest configures getting a specific policy.
type GetPolicyRequest struct {
	ID string `json:"id"`
}

// UpsertPolicyRequest configures creating or updating a policy.
type UpsertPolicyRequest struct {
	Name        string       `json:"name"`
	Description string       `json:"description,omitempty"`
	Rules       []PolicyRule `json:"rules"`
	IsActive    bool         `json:"isActive"`
}

// DeletePolicyRequest configures deleting a policy.
type DeletePolicyRequest struct {
	ID string `json:"id"`
}

// DeletePolicyResult contains the policy deletion response.
type DeletePolicyResult struct {
	Deleted bool `json:"deleted"`
}

// ─── Phase 2: Behavioral Analytics Types ─────────────────────────────────────

// AgentReputation represents an agent's reputation metrics
type AgentReputation struct {
	AgentID          string  `json:"agent_id"`
	ReputationScore  float64 `json:"reputation_score"`
	DecisionCount    int64   `json:"decision_count"`
	AccuracyRate     float64 `json:"accuracy_rate"`
	CalibrationScore float64 `json:"calibration_score"`
	LastUpdated      string  `json:"last_updated"`
	ConfidenceSum    float64 `json:"confidence_sum"`
	CorrectDecisions int64   `json:"correct_decisions"`
	HighConfErrors   int64   `json:"high_conf_errors"`
	LowConfCorrect   int64   `json:"low_conf_correct"`
}

// AnomalyResult represents an anomaly detection result
type AnomalyResult struct {
	AgentID      string             `json:"agent_id"`
	Timestamp    string             `json:"timestamp"`
	AnomalyScore float64            `json:"anomaly_score"`
	IsAnomaly    bool               `json:"is_anomaly"`
	Severity     string             `json:"severity"`
	Features     map[string]float64 `json:"features"`
	Explanation  string             `json:"explanation"`
	Action       string             `json:"action"`
	Confidence   float64            `json:"confidence"`
	Latency      float64            `json:"latency"`
	Outcome      string             `json:"outcome"`
}

// BaselineHealth represents behavioral baseline health information
type BaselineHealth struct {
	AgentID            string   `json:"agent_id"`
	OverallHealth      float64  `json:"overall_health"`
	SampleCount        int64    `json:"sample_count"`
	Age                float64  `json:"age"`
	LastUpdated        string   `json:"last_updated"`
	ConfidenceVariance float64  `json:"confidence_variance"`
	LatencyVariance    float64  `json:"latency_variance"`
	ActionDiversity    int64    `json:"action_diversity"`
	TemporalCoverage   float64  `json:"temporal_coverage"`
	ConfidenceDrift    float64  `json:"confidence_drift"`
	LatencyDrift       float64  `json:"latency_drift"`
	PatternDrift       float64  `json:"pattern_drift"`
	NeedsRefresh       bool     `json:"needs_refresh"`
	RecommendedActions []string `json:"recommended_actions"`
}

// DriftAnalysis represents behavioral drift analysis
type DriftAnalysis struct {
	AgentID         string   `json:"agent_id"`
	DetectedAt      string   `json:"detected_at"`
	DriftScore      float64  `json:"drift_score"`
	DriftType       string   `json:"drift_type"`
	Severity        string   `json:"severity"`
	BaselineAge     float64  `json:"baseline_age"`
	RecentSamples   int64    `json:"recent_samples"`
	Explanation     string   `json:"explanation"`
	Recommendations []string `json:"recommendations"`
}

// Alert represents alert information
type Alert struct {
	ID          string                 `json:"id"`
	RuleID      string                 `json:"rule_id"`
	AgentID     string                 `json:"agent_id"`
	Timestamp   string                 `json:"timestamp"`
	Title       string                 `json:"title"`
	Description string                 `json:"description"`
	Severity    string                 `json:"severity"`
	Priority    int                    `json:"priority"`
	TriggerData map[string]interface{} `json:"trigger_data"`
	Context     map[string]interface{} `json:"context"`
	Status      string                 `json:"status"`
	AckedBy     *string                `json:"acked_by,omitempty"`
	AckedAt     *string                `json:"acked_at,omitempty"`
	ResolvedAt  *string                `json:"resolved_at,omitempty"`
	GroupID     *string                `json:"group_id,omitempty"`
	GroupCount  int                    `json:"group_count"`
	Tags        map[string]string      `json:"tags"`
	Channels    []string               `json:"channels"`
}

// API Response types for Phase 2
type ReputationListResponse struct {
	Agents    []AgentReputation `json:"agents"`
	Total     int               `json:"total"`
	Sort      string            `json:"sort"`
	Threshold *float64          `json:"threshold,omitempty"`
}

type AnomaliesResponse struct {
	AgentID   string          `json:"agent_id"`
	Anomalies []AnomalyResult `json:"anomalies"`
	Total     int             `json:"total"`
	Since     string          `json:"since"`
}

type BaselineResponse struct {
	AgentID string         `json:"agent_id"`
	Health  BaselineHealth `json:"health"`
	Drift   DriftAnalysis  `json:"drift"`
}

type AlertsResponse struct {
	Alerts []Alert `json:"alerts"`
	Total  int     `json:"total"`
}

type AcknowledgeAlertRequest struct {
	AcknowledgedBy string `json:"acknowledged_by"`
}

// ─── Wire types ───────────────────────────────────────────────────────────────

type mintTokenWire struct {
	Token     string `json:"token"`
	TokenID   string `json:"token_id"`
	ExpiresAt int64  `json:"expires_at"`
}

type policyWrapper struct {
	Policy Policy `json:"policy"`
}

// EngineError represents non-2xx responses from the Lelu Engine.
type EngineError struct {
	Message string
	Status  int
	Body    string
}

func (e *EngineError) Error() string {
	if e == nil {
		return ""
	}
	if e.Status > 0 {
		return fmt.Sprintf("engine error (%d): %s", e.Status, e.Message)
	}
	return "engine error: " + e.Message
}

type errorBody struct {
	Error string `json:"error"`
}

// ─── Authorization Methods ────────────────────────────────────────────────────

// Authorize asks the engine whether an AI agent may call a tool, via
// POST /v1/agent/authorize.
//
// On a human_review decision, wait for and redeem the approval with
// WaitAndRedeem (or WaitForReview and RedeemReview), passing the same req.
func (c *Client) Authorize(ctx context.Context, req AuthorizeRequest) (*AuthDecision, error) {
	body, err := authorizeBody(req)
	if err != nil {
		return nil, err
	}

	started := time.Now()
	var out agentAuthorizeWire
	if err := c.postJSON(ctx, "/v1/agent/authorize", body, &out); err != nil {
		return nil, err
	}
	return out.toDecision(req.Tool, time.Since(started)), nil
}

// AgentAuthorize checks whether an agent is authorized for an action. It sends
// Actor, Action, Resource, Args, Signal, ActingFor, Scope and SessionID to
// POST /v1/agent/authorize, and Confidence when it is not zero.
//
// Deprecated: Use Authorize() instead. Kept for backward compatibility.
func (c *Client) AgentAuthorize(ctx context.Context, req AgentAuthRequest) (*AgentAuthDecision, error) {
	if strings.TrimSpace(req.Actor) == "" {
		return nil, errors.New("actor is required")
	}
	if strings.TrimSpace(req.Action) == "" {
		return nil, errors.New("action is required")
	}
	if req.Confidence < 0 || req.Confidence > 1 {
		return nil, errors.New("confidence must be between 0 and 1")
	}

	tracer := GetAgentTracer()
	return c.withAgentSpan(ctx, tracer, "ai.agent.authorize", req.Actor, func(ctx context.Context, span trace.Span) (*AgentAuthDecision, error) {
		span.SetAttributes(
			attribute.String(AttrRequestIntent, req.Action),
			attribute.Float64(AttrRequestConfidence, req.Confidence),
			attribute.String(AttrRequestActingFor, req.ActingFor),
			attribute.String(AttrRequestScope, req.Scope),
		)

		areq := AuthorizeRequest{
			Tool:      req.Action,
			Actor:     req.Actor,
			Resource:  req.Resource,
			Args:      req.Args,
			Signal:    req.Signal,
			ActingFor: req.ActingFor,
			Scope:     req.Scope,
			SessionID: req.SessionID,
		}
		// Zero is the field's unset value; sending it would be a made-up
		// lowest score instead of letting the engine's missing-signal mode
		// decide.
		if req.Confidence != 0 {
			conf := req.Confidence
			areq.Confidence = &conf
		}
		decision, err := c.Authorize(ctx, areq)
		if err != nil {
			return nil, err
		}

		outcome := "denied"
		if decision.RequiresHumanReview() {
			outcome = "review"
		} else if decision.Allowed() {
			outcome = "allowed"
		}

		confidenceUsed := decision.ConfidenceUsed
		if confidenceUsed == 0 {
			confidenceUsed = req.Confidence
		}

		tracer.RecordDecision(span, decision.Allowed(), decision.RequiresHumanReview(), confidenceUsed, 0.0, outcome)
		tracer.RecordLatency(span, decision.LatencyMS, 0, 0, 0)

		span.SetAttributes(
			attribute.String("lelu.request_id", decision.RequestID),
			attribute.Bool("lelu.engine_decision", decision.Allowed()),
		)

		out := &AgentAuthDecision{
			AuthDecision:   *decision,
			ConfidenceUsed: confidenceUsed,
			TraceID:        decision.TraceID,
		}
		if decision.DowngradedScope != "" {
			ds := decision.DowngradedScope
			out.DowngradedScope = &ds
		}
		return out, nil
	})
}

// ─── JIT Token Methods ────────────────────────────────────────────────────────

// MintToken mints a scoped JIT token for agents.
func (c *Client) MintToken(ctx context.Context, req MintTokenRequest) (*MintTokenResult, error) {
	if strings.TrimSpace(req.Scope) == "" {
		return nil, errors.New("scope is required")
	}
	if req.TTLSeconds < 0 {
		return nil, errors.New("ttl_seconds cannot be negative")
	}
	if req.TTLSeconds == 0 {
		req.TTLSeconds = 60
	}

	var wire mintTokenWire
	if err := c.postJSON(ctx, "/v1/tokens/mint", req, &wire); err != nil {
		return nil, err
	}

	return &MintTokenResult{
		Token:     wire.Token,
		TokenID:   wire.TokenID,
		ExpiresAt: time.Unix(wire.ExpiresAt, 0).UTC(),
	}, nil
}

// RevokeToken revokes a previously minted token by ID.
func (c *Client) RevokeToken(ctx context.Context, tokenID string) (*RevokeTokenResult, error) {
	if strings.TrimSpace(tokenID) == "" {
		return nil, errors.New("tokenID is required")
	}

	escaped := url.PathEscape(tokenID)
	var out RevokeTokenResult
	if err := c.doJSON(ctx, http.MethodDelete, "/v1/tokens/"+escaped, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ─── Multi-agent Delegation ───────────────────────────────────────────────────

// DelegateScopeRequest is the request payload for multi-agent delegation.
type DelegateScopeRequest struct {
	Delegator  string   `json:"delegator"`
	Delegatee  string   `json:"delegatee"`
	ScopedTo   []string `json:"scoped_to,omitempty"`
	TTLSeconds int64    `json:"ttl_seconds,omitempty"`
	Confidence float64  `json:"confidence,omitempty"`
	ActingFor  string   `json:"acting_for,omitempty"`
	TenantID   string   `json:"tenant_id,omitempty"`
}

// DelegateScopeResult is the response from /v1/agent/delegate.
type DelegateScopeResult struct {
	Token         string    `json:"-"`
	TokenID       string    `json:"-"`
	ExpiresAt     time.Time `json:"-"`
	Delegator     string    `json:"delegator"`
	Delegatee     string    `json:"delegatee"`
	GrantedScopes []string  `json:"granted_scopes"`
	TraceID       string    `json:"trace_id"`
}

type delegateScopeWire struct {
	Token         string   `json:"token"`
	TokenID       string   `json:"token_id"`
	ExpiresAt     int64    `json:"expires_at"`
	Delegator     string   `json:"delegator"`
	Delegatee     string   `json:"delegatee"`
	GrantedScopes []string `json:"granted_scopes"`
	TraceID       string   `json:"trace_id"`
}

// DelegateScope delegates a constrained sub-scope from one agent to another.
func (c *Client) DelegateScope(ctx context.Context, req DelegateScopeRequest) (*DelegateScopeResult, error) {
	if strings.TrimSpace(req.Delegator) == "" {
		return nil, errors.New("delegator is required")
	}
	if strings.TrimSpace(req.Delegatee) == "" {
		return nil, errors.New("delegatee is required")
	}
	if req.Confidence < 0 || req.Confidence > 1 {
		return nil, errors.New("confidence must be between 0 and 1")
	}
	if req.TTLSeconds == 0 {
		req.TTLSeconds = 60
	}

	tracer := GetAgentTracer()
	return c.withDelegationSpan(ctx, tracer, "ai.agent.delegate", req.Delegator, func(ctx context.Context, span trace.Span) (*DelegateScopeResult, error) {
		tracer.InjectCorrelationContext(span, fmt.Sprintf("%s→%s", req.Delegator, req.Delegatee))
		span.SetAttributes(
			attribute.String(AttrParentAgent, req.Delegator),
			attribute.String(AttrChildAgent, req.Delegatee),
			attribute.StringSlice("ai.delegation.scoped_to", req.ScopedTo),
			attribute.Int64("ai.delegation.ttl_seconds", req.TTLSeconds),
			attribute.Float64(AttrRequestConfidence, req.Confidence),
			attribute.String(AttrRequestActingFor, req.ActingFor),
		)

		var wire delegateScopeWire
		if err := c.postJSON(ctx, "/v1/agent/delegate", req, &wire); err != nil {
			tracer.RecordDecision(span, false, false, req.Confidence, 1.0, "delegation_denied")
			return nil, err
		}

		start := time.Now()
		totalLatency := float64(time.Since(start).Microseconds()) / 1000
		tracer.RecordDecision(span, true, false, req.Confidence, 0.0, "delegation_allowed")
		tracer.RecordLatency(span, totalLatency, 0, 0, 0)

		span.SetAttributes(
			attribute.String("lelu.trace_id", wire.TraceID),
			attribute.String("lelu.token_id", wire.TokenID),
			attribute.StringSlice("lelu.granted_scopes", wire.GrantedScopes),
			attribute.Bool("lelu.delegation_success", true),
		)

		return &DelegateScopeResult{
			Token:         wire.Token,
			TokenID:       wire.TokenID,
			ExpiresAt:     time.Unix(wire.ExpiresAt, 0).UTC(),
			Delegator:     wire.Delegator,
			Delegatee:     wire.Delegatee,
			GrantedScopes: wire.GrantedScopes,
			TraceID:       wire.TraceID,
		}, nil
	})
}

// ─── Health Check ─────────────────────────────────────────────────────────────

// IsHealthy returns true when the engine or platform at BaseURL is reachable.
// It asks the engine's /healthz first, then the hosted platform's
// /api/config-check, which deployments without /healthz serve.
func (c *Client) IsHealthy(ctx context.Context) bool {
	status := c.probe(ctx, "/healthz")
	if status == http.StatusNotFound {
		status = c.probe(ctx, "/api/config-check")
	}
	return status >= 200 && status < 300
}

// probe GETs path and returns the HTTP status, or 0 when the request failed.
func (c *Client) probe(ctx context.Context, path string) int {
	hreq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return 0
	}
	if c.apiKey != "" {
		hreq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := c.httpClient.Do(hreq)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

// ─── Audit Log ────────────────────────────────────────────────────────────────

// ListAuditEvents fetches audit events from the platform API.
func (c *Client) ListAuditEvents(ctx context.Context, req *ListAuditEventsRequest) (*ListAuditEventsResult, error) {
	if req == nil {
		req = &ListAuditEventsRequest{Limit: 20}
	}
	if req.Limit <= 0 {
		req.Limit = 20
	}
	if req.Limit > 500 {
		req.Limit = 500
	}

	params := url.Values{}
	if req.Limit != 20 {
		params.Set("limit", fmt.Sprintf("%d", req.Limit))
	}
	if req.Cursor > 0 {
		params.Set("cursor", fmt.Sprintf("%d", req.Cursor))
	}
	if req.Actor != "" {
		params.Set("actor", req.Actor)
	}
	if req.Action != "" {
		params.Set("action", req.Action)
	}
	if req.Decision != "" {
		params.Set("decision", req.Decision)
	}
	if req.TraceID != "" {
		params.Set("trace_id", req.TraceID)
	}
	if req.From != "" {
		params.Set("from", req.From)
	}
	if req.To != "" {
		params.Set("to", req.To)
	}

	path := "/api/v1/audit"
	if len(params) > 0 {
		path += "?" + params.Encode()
	}

	hreq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	hreq.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		hreq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.httpClient.Do(hreq)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, c.parseError(resp.StatusCode, respBytes)
	}

	var result ListAuditEventsResult
	if err := json.Unmarshal(respBytes, &result); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return &result, nil
}

// ─── Policy Management ────────────────────────────────────────────────────────

// ListPolicies lists all policies for the authenticated user.
func (c *Client) ListPolicies(ctx context.Context, _ *ListPoliciesRequest) (*ListPoliciesResult, error) {
	hreq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/policies", nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	hreq.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		hreq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.httpClient.Do(hreq)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, c.parseError(resp.StatusCode, respBytes)
	}

	var result ListPoliciesResult
	if err := json.Unmarshal(respBytes, &result); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return &result, nil
}

// GetPolicy gets a specific policy by ID.
func (c *Client) GetPolicy(ctx context.Context, req *GetPolicyRequest) (*Policy, error) {
	if req == nil || strings.TrimSpace(req.ID) == "" {
		return nil, errors.New("policy ID is required")
	}

	path := fmt.Sprintf("/api/policies/%s", url.PathEscape(req.ID))
	hreq, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	hreq.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		hreq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.httpClient.Do(hreq)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, c.parseError(resp.StatusCode, respBytes)
	}

	var wrapper policyWrapper
	if err := json.Unmarshal(respBytes, &wrapper); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return &wrapper.Policy, nil
}

// UpsertPolicy creates or updates a policy.
func (c *Client) UpsertPolicy(ctx context.Context, req *UpsertPolicyRequest) (*Policy, error) {
	if req == nil || strings.TrimSpace(req.Name) == "" {
		return nil, errors.New("policy name is required")
	}

	payload := map[string]interface{}{
		"name":        req.Name,
		"description": req.Description,
		"rules":       req.Rules,
		"isActive":    req.IsActive,
	}

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/policies", bytes.NewReader(payloadBytes))
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	hreq.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		hreq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.httpClient.Do(hreq)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, c.parseError(resp.StatusCode, respBytes)
	}

	var wrapper policyWrapper
	if err := json.Unmarshal(respBytes, &wrapper); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return &wrapper.Policy, nil
}

// DeletePolicy deletes a policy by ID.
func (c *Client) DeletePolicy(ctx context.Context, req *DeletePolicyRequest) (*DeletePolicyResult, error) {
	if req == nil || strings.TrimSpace(req.ID) == "" {
		return nil, errors.New("policy ID is required")
	}

	path := fmt.Sprintf("/api/policies/%s", url.PathEscape(req.ID))
	hreq, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.baseURL+path, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	hreq.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		hreq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.httpClient.Do(hreq)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, c.parseError(resp.StatusCode, respBytes)
	}

	var result DeletePolicyResult
	if err := json.Unmarshal(respBytes, &result); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return &result, nil
}

// ─── Phase 2: Behavioral Analytics Methods ────────────────────────────────────

// GetAgentReputation retrieves reputation information for a specific agent.
func (c *Client) GetAgentReputation(ctx context.Context, agentID string) (*AgentReputation, error) {
	if strings.TrimSpace(agentID) == "" {
		return nil, errors.New("agentID is required")
	}

	path := fmt.Sprintf("/v1/analytics/reputation/%s", url.PathEscape(agentID))
	var result AgentReputation
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// ListAgentReputations retrieves reputation information for all agents.
func (c *Client) ListAgentReputations(ctx context.Context, sort string, threshold *float64) (*ReputationListResponse, error) {
	params := url.Values{}
	if sort != "" {
		params.Set("sort", sort)
	}
	if threshold != nil {
		params.Set("threshold", fmt.Sprintf("%.3f", *threshold))
	}

	path := "/v1/analytics/reputation"
	if len(params) > 0 {
		path += "?" + params.Encode()
	}

	var result ReputationListResponse
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// GetAgentAnomalies retrieves recent anomalies for a specific agent.
func (c *Client) GetAgentAnomalies(ctx context.Context, agentID string, since *string) (*AnomaliesResponse, error) {
	if strings.TrimSpace(agentID) == "" {
		return nil, errors.New("agentID is required")
	}

	params := url.Values{}
	if since != nil {
		params.Set("since", *since)
	}

	path := fmt.Sprintf("/v1/analytics/anomalies/%s", url.PathEscape(agentID))
	if len(params) > 0 {
		path += "?" + params.Encode()
	}

	var result AnomaliesResponse
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// GetAgentBaseline retrieves behavioral baseline information for a specific agent.
func (c *Client) GetAgentBaseline(ctx context.Context, agentID string) (*BaselineResponse, error) {
	if strings.TrimSpace(agentID) == "" {
		return nil, errors.New("agentID is required")
	}

	path := fmt.Sprintf("/v1/analytics/baseline/%s", url.PathEscape(agentID))
	var result BaselineResponse
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// RefreshAgentBaseline triggers a refresh of the behavioral baseline for a specific agent.
func (c *Client) RefreshAgentBaseline(ctx context.Context, agentID string) error {
	if strings.TrimSpace(agentID) == "" {
		return errors.New("agentID is required")
	}

	path := fmt.Sprintf("/v1/analytics/baseline/%s/refresh", url.PathEscape(agentID))
	return c.doJSON(ctx, http.MethodPost, path, nil, nil)
}

// GetAlerts retrieves active alerts.
func (c *Client) GetAlerts(ctx context.Context, agentID *string, severity *string, status *string) (*AlertsResponse, error) {
	params := url.Values{}
	if agentID != nil {
		params.Set("agent_id", *agentID)
	}
	if severity != nil {
		params.Set("severity", *severity)
	}
	if status != nil {
		params.Set("status", *status)
	}

	path := "/v1/analytics/alerts"
	if len(params) > 0 {
		path += "?" + params.Encode()
	}

	var result AlertsResponse
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// AcknowledgeAlert acknowledges a specific alert.
func (c *Client) AcknowledgeAlert(ctx context.Context, alertID string, acknowledgedBy string) error {
	if strings.TrimSpace(alertID) == "" {
		return errors.New("alertID is required")
	}
	if strings.TrimSpace(acknowledgedBy) == "" {
		return errors.New("acknowledgedBy is required")
	}

	path := fmt.Sprintf("/v1/analytics/alerts/%s/acknowledge", url.PathEscape(alertID))
	req := AcknowledgeAlertRequest{AcknowledgedBy: acknowledgedBy}
	return c.doJSON(ctx, http.MethodPost, path, req, nil)
}

// ResolveAlert resolves a specific alert.
func (c *Client) ResolveAlert(ctx context.Context, alertID string) error {
	if strings.TrimSpace(alertID) == "" {
		return errors.New("alertID is required")
	}

	path := fmt.Sprintf("/v1/analytics/alerts/%s/resolve", url.PathEscape(alertID))
	return c.doJSON(ctx, http.MethodPost, path, nil, nil)
}

// ─── HTTP helpers ─────────────────────────────────────────────────────────────

// withAgentSpan executes a function within an agent span context
func (c *Client) withAgentSpan(ctx context.Context, tracer *AgentTracer, operationName string, agentID string, fn func(context.Context, trace.Span) (*AgentAuthDecision, error)) (*AgentAuthDecision, error) {
	ctx, span := tracer.StartAgentSpan(ctx, operationName, agentID)
	defer span.End()

	result, err := fn(ctx, span)
	if err != nil {
		span.RecordError(err)
		return nil, err
	}

	return result, nil
}

// withDelegationSpan executes a function within a delegation span context
func (c *Client) withDelegationSpan(ctx context.Context, tracer *AgentTracer, operationName string, agentID string, fn func(context.Context, trace.Span) (*DelegateScopeResult, error)) (*DelegateScopeResult, error) {
	ctx, span := tracer.StartAgentSpan(ctx, operationName, agentID)
	defer span.End()

	result, err := fn(ctx, span)
	if err != nil {
		span.RecordError(err)
		return nil, err
	}

	return result, nil
}

func (c *Client) postJSON(ctx context.Context, path string, in any, out any) error {
	return c.doJSON(ctx, http.MethodPost, path, in, out)
}

func (c *Client) doJSON(ctx context.Context, method, path string, in any, out any) error {
	_, err := c.doJSONStatus(ctx, c.httpClient, method, path, in, out)
	return err
}

// doJSONStatus is doJSON with the HTTP client to use, and a list of non-2xx
// statuses whose JSON body is an answer rather than an error (408 from a
// review wait, 403 from a refused redemption). It returns the status code.
func (c *Client) doJSONStatus(ctx context.Context, hc *http.Client, method, path string, in any, out any, answerStatuses ...int) (int, error) {
	return c.doJSONHeaders(ctx, hc, method, path, nil, in, out, answerStatuses...)
}

// doJSONHeaders is doJSONStatus with extra request headers.
func (c *Client) doJSONHeaders(ctx context.Context, hc *http.Client, method, path string, headers map[string]string, in any, out any, answerStatuses ...int) (int, error) {
	var body io.Reader
	if in != nil {
		payload, err := json.Marshal(in)
		if err != nil {
			return 0, fmt.Errorf("marshal request: %w", err)
		}
		body = bytes.NewReader(payload)
	}

	hreq, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return 0, fmt.Errorf("build request: %w", err)
	}
	hreq.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		hreq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	for name, value := range headers {
		hreq.Header.Set(name, value)
	}

	resp, err := hc.Do(hreq)
	if err != nil {
		return 0, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, fmt.Errorf("read response: %w", err)
	}

	ok := resp.StatusCode >= 200 && resp.StatusCode < 300
	for _, st := range answerStatuses {
		if resp.StatusCode == st {
			ok = true
		}
	}
	if !ok {
		return resp.StatusCode, c.parseError(resp.StatusCode, respBytes)
	}

	if out == nil || len(respBytes) == 0 {
		return resp.StatusCode, nil
	}
	if err := json.Unmarshal(respBytes, out); err != nil {
		return resp.StatusCode, fmt.Errorf("decode response from %s %s (status %d): %w", method, path, resp.StatusCode, err)
	}
	return resp.StatusCode, nil
}

func (c *Client) parseError(status int, body []byte) error {
	msg := strings.TrimSpace(string(body))
	var eb errorBody
	if len(body) > 0 && json.Unmarshal(body, &eb) == nil && eb.Error != "" {
		msg = eb.Error
	}
	if msg == "" {
		msg = "request failed"
	}
	return &EngineError{Message: msg, Status: status, Body: string(body)}
}
