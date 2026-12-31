import { z } from "zod";

// ─── Request schemas ──────────────────────────────────────────────────────────

/**
 * Verified confidence signal — raw token-level data from your LLM provider's
 * response. The engine extracts the score itself, so agents cannot self-report.
 * Build one with LeluClient.signalFrom.openai(response) / .bedrock(response),
 * or construct it directly for local models.
 */
/**
 * Lower-assurance consistency signal for providers without log-probs, such
 * as Anthropic (#378): either agreement across `samples` samples of the
 * proposed tool call (`self_consistency`, the default), or a verifier
 * model's `score` in [0,1] (`verifier`). The engine scores it against its
 * own, stricter thresholds and reports it as `confidenceSource:
 * "consistency"`, never as a provider signal.
 */
export const ConsistencySignalSchema = z.object({
  method: z.enum(["self_consistency", "verifier"]).optional(),
  /** Number of samples drawn (self_consistency). The engine requires at least 3 by default. */
  samples: z.number().int().positive().optional(),
  /** Samples that proposed the same tool call (self_consistency). */
  agreeing: z.number().int().nonnegative().optional(),
  /** Verifier model score in [0,1] (verifier). */
  score: z.number().min(0).max(1).optional(),
});

export type ConsistencySignal = z.infer<typeof ConsistencySignalSchema>;

export const ConfidenceSignalSchema = z.object({
  // "anthropic" is valid only with a consistency block: Anthropic's API
  // exposes no token-level log-probs or probabilities on any model, so
  // token data claiming that provenance is necessarily fabricated by the
  // caller. The engine rejects it too (confidence/extract.go).
  provider: z.enum(["openai", "anthropic", "bedrock", "local"]),
  /** Token log-probs (OpenAI/Bedrock log-prob families). */
  tokenLogProbs: z.array(z.number()).optional(),
  /** Token probabilities in [0,1] (Bedrock/local). */
  tokenProbabilities: z.array(z.number()).optional(),
  /** Output-distribution entropy (local models). */
  entropy: z.number().optional(),
  /** Max entropy used to normalise `entropy` (local models). */
  entropyMax: z.number().optional(),
  /** Lower-assurance consistency signal. Not combinable with token data. */
  consistency: ConsistencySignalSchema.optional(),
}).superRefine((sig, ctx) => {
  const hasTokens = !!sig.tokenLogProbs || !!sig.tokenProbabilities ||
    sig.entropy !== undefined || sig.entropyMax !== undefined;
  if (sig.consistency && hasTokens) {
    ctx.addIssue({ code: z.ZodIssueCode.custom, message: "a confidence signal carries either token data or consistency, not both" });
  }
  if (sig.provider === "anthropic" && !sig.consistency) {
    ctx.addIssue({ code: z.ZodIssueCode.custom, message: "Anthropic exposes no token-level data; send a consistency signal (LeluClient.signalFrom.consistency) or omit the signal" });
  }
});

export type ConfidenceSignal = z.infer<typeof ConfidenceSignalSchema>;

export const AgentContextSchema = z.object({
  /**
   * Verified confidence signal derived from your LLM provider's response.
   * Preferred over `confidence`: the engine extracts the score from the raw
   * token data, so it works against production engines with unverified
   * confidence disabled.
   */
  signal: ConfidenceSignalSchema.optional(),
  /**
   * Self-reported confidence score (0.0–1.0). Dev-mode only: honored when the
   * engine runs with CONFIDENCE_ALLOW_UNVERIFIED=true; production engines
   * ignore it. Prefer `signal`. Omit both to let the engine apply its
   * MissingSignalMode policy (default: deny).
   */
  confidence: z.number().min(0).max(1).optional(),
  /** User the agent is acting on behalf of */
  actingFor: z.string().optional(),
  /** Requested agent scope */
  scope: z.string().optional(),
  /**
   * Groups calls from one agent session. With a `session_rules` block in the
   * policy, egress after a sensitive read in the same session goes to human
   * review. Use one stable id per conversation or run.
   */
  sessionId: z.string().max(256).optional(),
  /**
   * The user's request that started this task, as your harness captured it
   * (for example Claude Code's `UserPromptSubmit` prompt). Only a policy rule
   * with `auto_approve: task_aligned` reads it, to approve a low-risk held
   * call that the request clearly asks for. It is not part of the payload an
   * approval is bound to. See docs/TASK_ALIGNED_AUTO_APPROVE.md.
   */
  originalRequest: z.string().optional(),
});

/**
 * Resource attributes. Numbers and booleans are sent as strings, which every
 * engine version accepts: 100 and "100" are the same resource to policy.
 */
export const ResourceSchema = z.record(z.string(), z.union([z.string(), z.number().finite(), z.boolean()]));

/** Primary authorization request — send this to lelu.authorize(). */
export const AuthorizeRequestSchema = z.object({
  tool: z.string().min(1, "tool is required").max(128),
  /**
   * Agent identity — selects the agent_scopes policy. A self-hosted engine
   * rejects a request without one, unless it carries a verified agent token.
   */
  actor: z.string().optional(),
  context: AgentContextSchema.optional(),
  args: z.record(z.string(), z.unknown()).optional(),
  /**
   * The resource the action targets, as key/value pairs. Values are strings,
   * numbers or booleans; policy sees them all as strings. Available to policy
   * as input.resource, and part of the payload an approval is bound to.
   */
  resource: ResourceSchema.optional(),
});

// Legacy schemas kept for backward compatibility
export const AuthRequestSchema = z.object({
  userId: z.string().min(1, "userId is required"),
  action: z.string().min(1, "action is required"),
  resource: ResourceSchema.optional(),
});

export const AgentAuthRequestSchema = z.object({
  actor: z.string().min(1, "actor is required"),
  action: z.string().min(1, "action is required"),
  resource: ResourceSchema.optional(),
  /** Structured call arguments, forwarded to policy as input.args. */
  args: z.record(z.string(), z.unknown()).optional(),
  /**
   * Optional, as it is for the engine: without a confidence or signal the
   * engine applies its MissingSignalMode policy.
   */
  context: AgentContextSchema.optional(),
});

export const MintTokenRequestSchema = z.object({
  scope: z.string().min(1),
  actingFor: z.string().optional(),
  ttlSeconds: z.number().int().positive().optional(),
});

export const DelegateScopeRequestSchema = z.object({
  delegator: z.string().min(1, "delegator is required"),
  delegatee: z.string().min(1, "delegatee is required"),
  scopedTo: z.array(z.string().min(1)).optional(),
  ttlSeconds: z.number().int().positive().optional(),
  confidence: z.number().min(0).max(1).optional(),
  actingFor: z.string().optional(),
  tenantId: z.string().optional(),
});

// ─── Decision types ───────────────────────────────────────────────────────────

export interface AuthDecision {
  requestId: string;
  tool: string;
  decision: "allow" | "deny" | "human_review" | "compute";
  reason: string;
  rule: string;
  policyName?: string;
  latencyMs: number;
  mode: "live" | "sandbox";
  keyId?: string;
  timestamp: string;
  /**
   * True only when decision === "allow": run the tool you asked for. False
   * for "compute" (run `safeTool` instead), "human_review" and "deny".
   */
  allowed: boolean;
  /**
   * Present when decision === "compute", and only then.
   * The safe alternative tool the agent should call instead. A compute
   * decision from the engine with no safe tool is returned as "deny".
   */
  safeTool?: string;
  /**
   * Present when decision === "compute".
   * Replacement args the agent should use with safeTool.
   */
  safeArgs?: Record<string, unknown>;
  /** True when decision === "compute" — agent should use safeTool/safeArgs. */
  computed: boolean;
  /**
   * Set when the engine downgraded the requested scope instead of a clean
   * allow (e.g. "read_only") — `allowed` is still `true` in this case, so
   * callers MUST check this field before running the original action at
   * full scope, and MUST NOT run it unmodified when this is set.
   */
  downgradedScope?: string;
  /** The scope the engine actually granted, when different from what was requested. */
  effectiveScope?: string;
  /**
   * Queue item ID when decision === "human_review" — needed to poll
   * getQueueItem()/waitForApproval(), or resolve via approveQueueItem()/
   * denyQueueItem(). Without this, a human_review decision is unaddressable.
   */
  reviewId?: string;
  /** SHA-256 of the request payload — tamper-proof record of what was asked. */
  inputHash?: string;
  /** SHA-256 of the decision response — tamper-proof record of what was decided. */
  outputHash?: string;
  /** SHA-256 of the policy bytes active at evaluation time. */
  policyDigest?: string;
  /**
   * True when the engine's confidence came from the `confidence_signal` you
   * sent (provider log-probs), false when it was a self-reported number or
   * none. Policy can require it (`context.provider_signal_present`). It
   * checks the signal's shape, not that a provider produced it.
   */
  providerSignalPresent?: boolean;
  /**
   * Where the engine's confidence came from: "logprobs", "consistency" (a
   * lower-assurance signal scored against its own thresholds), "self_reported"
   * or "none". Policy can read it (`context.confidence_source`). Absent from
   * engines that predate it.
   */
  confidenceSource?: "logprobs" | "consistency" | "self_reported" | "none";
  /**
   * True when a rule with `auto_approve: task_aligned` allowed the call
   * without a reviewer. Absent otherwise.
   */
  autoApproved?: boolean;
  /**
   * Set when the rule that held the call opted into auto-approve: whether it
   * applied, which causes ruled it out, and the judge's verdict.
   */
  taskAlignment?: TaskAlignment;
}

/** The engine's record of a task-aligned auto-approve decision (#380). */
export interface TaskAlignment {
  mode: "task_aligned";
  rule?: string;
  auto_approved: boolean;
  /** Causes that ruled auto-approval out, e.g. "session_taint", "injection". */
  excluded?: string[];
  original_request_sha256?: string;
  original_request_bytes: number;
  judgment?: {
    judge: string;
    aligned: boolean;
    reason: string;
    /** Which parts of the call were grounded in the request; never their values. */
    fields?: { field: string; grounded: boolean; how: string }[];
  };
}

/** @deprecated Use AuthDecision. Kept for backward compatibility. */
export interface AgentAuthDecision extends AuthDecision {
  requiresHumanReview: boolean;
  confidenceUsed: number;
  traceId: string;
}

export interface MintTokenResult {
  token: string;
  tokenId: string;
  expiresAt: Date;
}

export interface DelegateScopeRequest {
  delegator: string;
  delegatee: string;
  scopedTo?: string[];
  ttlSeconds?: number;
  confidence?: number;
  actingFor?: string;
  tenantId?: string;
}

export interface DelegateScopeResult {
  token: string;
  tokenId: string;
  expiresAt: Date;
  delegator: string;
  delegatee: string;
  grantedScopes: string[];
  traceId: string;
}

export interface RevokeTokenResult {
  success: boolean;
}

// ─── Audit types ──────────────────────────────────────────────────────────────

export interface AuditEvent {
  id: number;
  traceId: string;
  userId?: string;
  keyId?: string;
  actor: string;
  action: string;
  decision: "allowed" | "denied" | "human_review" | "compute";
  reason: string;
  rule: string;
  policyName?: string;
  confidence: number;
  latencyMs: number;
  mode: string;
  inputHash?: string;
  outputHash?: string;
  policyDigest?: string;
  createdAt: string;
}

export interface ListAuditEventsRequest {
  limit?: number;
  cursor?: number;
  actor?: string;
  action?: string;
  decision?: string;
  traceId?: string;
  from?: string;
  to?: string;
}

export interface ListAuditEventsResult {
  events: AuditEvent[];
  count: number;
  limit: number;
  cursor: number;
  nextCursor: number;
}

// ─── Vault types ─────────────────────────────────────────────────────────────

export interface VaultStoreRequest {
  agentId: string;
  userId: string;
  provider: string;
  accessToken: string;
  refreshToken?: string;
  scopes?: string[];
  /** Seconds until the access token expires. 0 = non-expiring. */
  expiresIn?: number;
}

export interface VaultStoreResult {
  id: string;
  agentId: string;
  userId: string;
  provider: string;
  scopes: string[];
  expiresAt: string;
  createdAt: string;
}

export interface VaultTokenResult {
  agentId: string;
  userId: string;
  provider: string;
  accessToken: string;
  scopes: string[];
  expiresAt: string;
  /** True when the token was transparently refreshed before returning. */
  refreshed: boolean;
}

export interface VaultCredentialSummary {
  id: string;
  agentId: string;
  userId: string;
  provider: string;
  scopes: string[];
  /** ISO timestamp or undefined when non-expiring. */
  expiresAt: string | undefined;
  /** True when the stored access token is already past its expiry. */
  expired: boolean;
  createdAt: string;
  updatedAt: string;
}

// ─── Typed input types ────────────────────────────────────────────────────────

export type AuthorizeRequest = z.infer<typeof AuthorizeRequestSchema>;
export type AuthRequest = z.infer<typeof AuthRequestSchema>;
export type AgentAuthRequest = z.infer<typeof AgentAuthRequestSchema>;
export type AgentContext = z.infer<typeof AgentContextSchema>;
export type MintTokenRequest = z.infer<typeof MintTokenRequestSchema>;

// ─── Client config ────────────────────────────────────────────────────────────

export interface ClientConfig {
  baseUrl?: string;
  timeoutMs?: number;
  apiKey?: string;
}

// ─── Error type ───────────────────────────────────────────────────────────────

/** Where a failed request went and what came back, when known. */
export interface AuthEngineErrorInfo {
  /** HTTP method of the failed request, e.g. "GET". */
  method?: string;
  /** Request path without the base URL or query string, e.g. "/v1/queue/pending". */
  path?: string;
  /** The response's Content-Type header, when it had one. */
  contentType?: string;
  /** At most the first 100 characters of a non-JSON response body. */
  bodyPreview?: string;
  /** The underlying error, for a request the engine never answered. */
  cause?: unknown;
}

/**
 * A request to the engine failed. `status` is the HTTP status, or undefined
 * when the engine never answered (unreachable, or timed out); `cause` is then
 * the underlying error.
 */
export class AuthEngineError extends Error {
  public readonly method?: string;
  public readonly path?: string;
  public readonly contentType?: string;
  public readonly bodyPreview?: string;

  constructor(
    message: string,
    public readonly status?: number,
    public readonly details?: unknown,
    info: AuthEngineErrorInfo = {}
  ) {
    super(message, info.cause !== undefined ? { cause: info.cause } : undefined);
    this.name = "AuthEngineError";
    if (info.method !== undefined) this.method = info.method;
    if (info.path !== undefined) this.path = info.path;
    if (info.contentType !== undefined) this.contentType = info.contentType;
    if (info.bodyPreview !== undefined) this.bodyPreview = info.bodyPreview;
  }
}

// ─── Policy types ────────────────────────────────────────────────────────────

export interface PolicyRule {
  id: string;
  pattern: string;
  decision: "allow" | "deny" | "human_review";
  reason: string;
}

export interface Policy {
  id: string;
  userId: string;
  name: string;
  description: string;
  rules: PolicyRule[];
  isActive: boolean;
  createdAt: string;
  updatedAt: string;
}

export interface ListPoliciesRequest {
  limit?: number;
}

export interface ListPoliciesResult {
  policies: Policy[];
  count: number;
}

export interface GetPolicyRequest {
  id: string;
}

export interface UpsertPolicyRequest {
  name: string;
  description?: string;
  rules: PolicyRule[];
  isActive?: boolean;
}

export interface DeletePolicyRequest {
  id: string;
}

export interface DeletePolicyResult {
  deleted: boolean;
}

// ─── Phase 2: Behavioral Analytics Types ─────────────────────────────────────

export interface AgentReputation {
  agent_id: string;
  reputation_score: number;
  decision_count: number;
  accuracy_rate: number;
  calibration_score: number;
  last_updated: string;
  confidence_sum: number;
  correct_decisions: number;
  high_conf_errors: number;
  low_conf_correct: number;
}

export interface AnomalyResult {
  agent_id: string;
  timestamp: string;
  anomaly_score: number;
  is_anomaly: boolean;
  severity: "none" | "low" | "medium" | "high" | "severe";
  features: Record<string, number>;
  explanation: string;
  action: string;
  confidence: number;
  latency: number;
  outcome: string;
}

export interface BaselineHealth {
  agent_id: string;
  overall_health: number;
  sample_count: number;
  age: number;
  last_updated: string;
  confidence_variance: number;
  latency_variance: number;
  action_diversity: number;
  temporal_coverage: number;
  confidence_drift: number;
  latency_drift: number;
  pattern_drift: number;
  needs_refresh: boolean;
  recommended_actions: string[];
}

export interface DriftAnalysis {
  agent_id: string;
  detected_at: string;
  drift_score: number;
  drift_type: "none" | "confidence" | "latency" | "pattern" | "combined";
  severity: "none" | "low" | "medium" | "high" | "critical";
  baseline_age: number;
  recent_samples: number;
  explanation: string;
  recommendations: string[];
}

export interface Alert {
  id: string;
  rule_id: string;
  agent_id: string;
  timestamp: string;
  title: string;
  description: string;
  severity: "low" | "medium" | "high" | "critical";
  priority: number;
  trigger_data: Record<string, unknown>;
  context: Record<string, unknown>;
  status: "active" | "acknowledged" | "resolved";
  acked_by?: string;
  acked_at?: string;
  resolved_at?: string;
  group_id?: string;
  group_count: number;
  tags: Record<string, string>;
  channels: string[];
}

export interface ReputationListResponse {
  agents: AgentReputation[];
  total: number;
  sort: "top" | "problematic";
  threshold?: number;
}

export interface AnomaliesResponse {
  agent_id: string;
  anomalies: AnomalyResult[];
  total: number;
  since: string;
}

export interface BaselineResponse {
  agent_id: string;
  health: BaselineHealth;
  drift: DriftAnalysis;
}

export interface AlertsResponse {
  alerts: Alert[];
  total: number;
}

export interface AcknowledgeAlertRequest {
  acknowledged_by: string;
}

// ─── Agent Identity Registry ──────────────────────────────────────────────────

export type AgentType = "autonomous" | "assistant" | "workflow";
export type AgentStatus = "active" | "suspended" | "revoked";

export interface RegisterAgentRequest {
  name: string;
  description?: string;
  agentType?: AgentType;
  ownerEmail?: string;
  scopes?: string[];
  metadata?: Record<string, unknown>;
}

export interface RegisteredAgent {
  id: string;
  tenantId: string;
  name: string;
  description: string;
  agentType: AgentType;
  ownerEmail: string;
  status: AgentStatus;
  scopes: string[];
  metadata: Record<string, unknown>;
  createdAt: string;
  updatedAt: string;
}

export interface ListAgentsResult {
  agents: RegisteredAgent[];
  count: number;
}

export interface AgentWorkloadToken {
  token: string;
  agentId: string;
  scopes: string[];
  expiresAt: string;
  issuedAt: string;
}

export interface AgentStatusResult {
  agentId: string;
  status: AgentStatus;
}

// ─── MCP OAuth 2.1 ───────────────────────────────────────────────────────────

export interface RegisterOAuthClientRequest {
  clientName?: string;
  redirectUris?: string[];
  grantTypes?: string[];
  scope?: string;
  tokenEndpointAuthMethod?: "client_secret_basic" | "client_secret_post" | "none";
}

export interface OAuthClient {
  clientId: string;
  clientSecret: string | undefined;
  clientName: string;
  redirectUris: string[];
  grantTypes: string[];
  scope: string;
  tokenEndpointAuthMethod: string;
  clientIdIssuedAt: number;
}

// ─── NHI Discovery + ISPM ────────────────────────────────────────────────────

export type NHIType = "registered_agent" | "shadow_agent" | "credential" | "policy_scope" | "local_tool";
export type NHIStatus = "active" | "shadow" | "suspended" | "revoked" | "stale" | "enforced" | "unenforced";
export type NHIRiskLevel = "critical" | "high" | "medium" | "low" | "none";

export interface OWASPFinding {
  checkId: string;       // e.g. "NHI-05" or "COMBO-01"
  title: string;
  severity: "critical" | "high" | "medium" | "low";
  description: string;
  remediation: string;
}

export interface NHIEntry {
  id: string;
  tenantId: string;
  type: NHIType;
  name: string;
  status: NHIStatus;
  scopes: string[];
  riskScore: number;      // 0.0–1.0
  riskLevel: NHIRiskLevel;
  findings: OWASPFinding[];
  lastSeen: string;
  createdAt: string;
  // type-specific
  agentType?: string;
  ownerEmail?: string;
  provider?: string;
  requestCount?: number;
  expiresAt?: string;
  // local_tool: an MCP server or Skill reported by `lelu-mcp audit --report`
  host?: string;
  agent?: string;
  kind?: "mcp_server" | "skill";
  source?: string;
  launch?: string;
  coverage?: "proxy" | "hook" | "hook_shadow" | "lelu" | "none";
}

export interface NHIListResult {
  nhis: NHIEntry[];
  count: number;
}

export interface NHITopRisksResult {
  topRisks: NHIEntry[];
  count: number;
}

export interface NHIScanResult {
  tenantId: string;
  scannedAt: string;
  totalNhis: number;
  byType: Record<string, number>;
  byStatus: Record<string, number>;
  byRiskLevel: Record<string, number>;
  topRisks: NHIEntry[];
  findingCounts: Record<string, number>;
}

export interface NHIStats {
  tenantId: string;
  totalNhis: number;
  byType: Record<string, number>;
  byStatus: Record<string, number>;
  byRiskLevel: Record<string, number>;
  generatedAt: string;
}

// ─── Shadow Mode ──────────────────────────────────────────────────────────────

export interface ShadowBucket {
  allow: number;
  review: number;
  deny: number;
}

export interface ShadowSummaryBucket extends ShadowBucket {
  minute: string;
}

export interface ShadowSummaryResponse {
  mode: string;
  window_minutes: number;
  generated_at: string;
  totals: ShadowBucket;
  buckets: ShadowSummaryBucket[];
}

// ─── Human Review Queue ───────────────────────────────────────────────────────

export type QueueItemStatus = "pending" | "approved" | "denied";

/**
 * The outcome of redeeming a human approval against a specific request.
 *
 * `allowed` is false for every failure — mismatched payload, still pending,
 * denied, expired, or already spent — so a caller has one thing to check
 * rather than five. `reason` says which.
 */
export interface RedeemResult {
  allowed: boolean;
  reason: string;
  reviewId?: string;
  traceId?: string;
}

export interface ReviewQueueItem {
  id: string;
  tenant_id: string;
  actor: string;
  action: string;
  resource?: Record<string, string>;
  confidence_score: number;
  reason: string;
  acting_for?: string;
  /**
   * The call arguments the item's payload_fingerprint was computed over, so a
   * reviewer sees what an approval binds. Can be a preview
   * (`args_truncated`), redacted (`args_redacted`, under
   * LELU_AUDIT_PAYLOAD_MODE=redact or hash) or dropped after resolution
   * (`args_cleared`); the fingerprint always covers the full original args.
   */
  args?: Record<string, unknown>;
  /** The call's scope, also bound by the fingerprint. */
  scope?: string;
  /** True when `args` is a preview of arguments over 64 KiB of JSON. */
  args_truncated?: boolean;
  /** Size in bytes of the full arguments' JSON when `args_truncated`. */
  args_bytes?: number;
  /** True when values in `args` were replaced under a payload privacy mode. */
  args_redacted?: boolean;
  /** True when `args` was dropped after the item resolved (privacy mode). */
  args_cleared?: boolean;
  /** Hash binding the approval to actor, action, resource, args, acting_for and scope. */
  payload_fingerprint?: string;
  /** The pinned MCP tool definition the fingerprint also binds, for MCP tool calls. */
  mcp_tool?: { server: string; name: string; hash: string };
  enqueued_at: string;
  status: QueueItemStatus;
  resolved_at?: string;
  resolved_by?: string;
  resolution_note?: string;
  /** Distinct reviewers the item needs (from the rule's approvals_required). Absent means one. */
  approvals_required?: number;
  /** Approvals recorded so far, one per reviewer. */
  approvals?: Array<{ by: string; at: string; note?: string }>;
  /** When a review.escalated event was sent for this item. */
  escalated_at?: string;
  /** What the agent reported after running the redeemed call. */
  execution?: ExecutionReport;
  /**
   * When the item should be decided by: the rule's `review_sla`, or the
   * engine's LELU_REVIEW_ESCALATE_AFTER. Absent when neither is set.
   */
  due_at?: string;
  /** True while the item is still pending past `due_at`. */
  sla_breached?: boolean;
  /** Why the call was held: every check that fired and the signals used. */
  why?: ReviewWhy;
}

/** One engine check that asked for something stricter than allow. */
export interface ReviewCheck {
  /** confidence | policy | risk | mcp_tool | session_taint | injection | missing_signal */
  check: string;
  /** What this check alone asked for: review | read_only | deny. */
  outcome: string;
  /** The check's explanation. It can quote the call: treat it as untrusted. */
  reason: string;
}

/** Why a review item was held. */
export interface ReviewWhy {
  checks: ReviewCheck[];
  /** The confidence the decision used; 0 when none was sent. */
  confidence: number;
  /** True when that confidence came from a provider signal. */
  provider_signal_present: boolean;
  /** "logprobs", "consistency" (lower assurance), "self_reported" or "none". Absent from older engines. */
  confidence_source?: "logprobs" | "consistency" | "self_reported" | "none";
  /** True when the call sent no confidence at all. */
  confidence_missing?: boolean;
  risk_score?: number;
  risk_criticality?: number;
  /** The actor's denials in the engine's anomaly window. */
  recent_denials?: number;
  /**
   * Set when the rule that held the call opted into `auto_approve:
   * task_aligned` and the engine still held it: what ruled auto-approval out.
   */
  task_alignment?: TaskAlignment;
}

/**
 * What an approval covers. "once" (the default) approves this call only.
 * "same_call" and "action" also create a standing grant for `ttlSeconds`:
 * later calls with the same payload ("same_call") or the same actor and
 * action with any arguments ("action") are allowed without a new review.
 * Grants need an authenticated reviewer (LELU_REVIEWER_KEYS).
 */
export type ApprovalScope = "once" | "same_call" | "action";

/** A reviewer's standing approval (engine GET /v1/grants). */
export interface StandingGrant {
  id: string;
  tenant_id?: string;
  actor: string;
  actor_verified: boolean;
  action: string;
  scope: "same_call" | "action";
  fingerprint?: string;
  review_id: string;
  granted_by: string;
  created_at: string;
  expires_at: string;
  revoked_at?: string;
  revoked_by?: string;
}

/** Result of approving a review item. */
export interface ApproveResult {
  success: boolean;
  resolved_by?: string;
  reviewer_authenticated?: boolean;
  /** "pending" when a quorum still needs more approvals. */
  status?: "pending";
  approvals?: number;
  approvals_required?: number;
  /** The standing grant created by a same_call or action approval. */
  grant?: StandingGrant;
  /** Set when the approval succeeded but its grant could not be stored. */
  grant_error?: string;
}

/** What happened when the agent ran a redeemed call. */
export interface ExecutionReport {
  status: "succeeded" | "failed";
  output_hash?: string;
  error?: string;
  reported_at?: string;
}

// ─── Output Scan ──────────────────────────────────────────────────────────────

export interface ToolOutputScanResult {
  safe: boolean;
  detected: boolean;
  pattern?: string;
  source?: string;
  method?: string;
  score?: number;
}

// ─── Engine Policy (engine /v1/policy) ────────────────────────────────────────

/** Metadata about the policy currently loaded in the engine. */
export interface EnginePolicyInfo {
  digest: string;
  policy_path?: string;
  source?: string;
}

/** Result of validating policy bytes against a throwaway evaluator. */
export interface PolicyValidationResult {
  valid: boolean;
  digest?: string;
}

/** Result of replacing the engine's active policy. */
export interface PolicyUpdateResult {
  digest: string;
  previous_digest?: string;
  loaded_at?: string;
}

// ─── Policy Simulator ─────────────────────────────────────────────────────────

export interface SimulatorTraceItem {
  id?: string;
  kind: "human" | "agent";
  tenant_id: string;
  user_id?: string;
  actor?: string;
  action: string;
  resource?: Record<string, string>;
  acting_for?: string;
  scope?: string;
  confidence?: number;
}

export interface SimulatorDecision {
  allowed: boolean;
  requires_human_review: boolean;
  downgraded_scope?: string;
  reason: string;
  outcome: "allow" | "review" | "deny";
  confidence_used?: number;
}

export interface SimulatorReplayDelta {
  id?: string;
  index: number;
  kind: string;
  action: string;
  actor?: string;
  user_id?: string;
  changed: boolean;
  before: SimulatorDecision;
  after: SimulatorDecision;
}

export interface SimulatorReplaySummary {
  total: number;
  changed: number;
  allow_to_deny: number;
  allow_to_review: number;
  review_to_deny: number;
  deny_to_allow: number;
  review_to_allow: number;
  deny_to_review: number;
  other_changes: number;
}

export interface SimulatorReplayRequest {
  proposed_policy_yaml: string;
  traces: SimulatorTraceItem[];
}

export interface SimulatorReplayResponse {
  summary: SimulatorReplaySummary;
  items: SimulatorReplayDelta[];
}
