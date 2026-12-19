import {
  AuthEngineError,
  AuthorizeRequestSchema,
  AgentAuthRequestSchema,
  MintTokenRequestSchema,
  DelegateScopeRequestSchema,
  type AuthDecision,
  type TaskAlignment,
  type AgentAuthDecision,
  type RedeemResult,
  type ApprovalScope,
  type ApproveResult,
  type StandingGrant,
  type ExecutionReport,
  type MintTokenResult,
  type DelegateScopeResult,
  type DelegateScopeRequest,
  type RevokeTokenResult,
  type AgentAuthRequest,
  type MintTokenRequest,
  type ClientConfig,
  type AuthorizeRequest,
  type AuditEvent,
  type ListAuditEventsRequest,
  type ListAuditEventsResult,
  type Policy,
  type ListPoliciesRequest,
  type ListPoliciesResult,
  type GetPolicyRequest,
  type UpsertPolicyRequest,
  type DeletePolicyRequest,
  type DeletePolicyResult,
  type AgentReputation,
  type AnomaliesResponse,
  type BaselineResponse,
  type AlertsResponse,
  type ReputationListResponse,
  type AcknowledgeAlertRequest,
  type VaultStoreRequest,
  type VaultStoreResult,
  type VaultTokenResult,
  type VaultCredentialSummary,
  type ShadowSummaryResponse,
  type ReviewQueueItem,
  type SimulatorReplayRequest,
  type SimulatorReplayResponse,
  type RegisterAgentRequest,
  type RegisteredAgent,
  type ListAgentsResult,
  type AgentWorkloadToken,
  type AgentStatusResult,
  type RegisterOAuthClientRequest,
  type OAuthClient,
  type NHIListResult,
  type NHIEntry,
  type NHITopRisksResult,
  type NHIScanResult,
  type NHIStats,
  type ToolOutputScanResult,
  type ConfidenceSignal,
  type EnginePolicyInfo,
  type PolicyValidationResult,
  type PolicyUpdateResult,
} from "./types.js";
import { agentTracer } from "./observability/tracer.js";
import { discoverLocalEngine } from "./local.js";

/** Added to errors for a response that suggests the endpoint isn't served here. */
const MISSING_ENDPOINT_HINT =
  "This endpoint may not exist on this server; the hosted cloud (lelu-ai.com) does not serve the review queue yet.";

/** Number and boolean resource values as the strings the engine uses. */
function resourceStrings(resource: Record<string, string | number | boolean>): Record<string, string> {
  return Object.fromEntries(Object.entries(resource).map(([k, v]) => [k, String(v)]));
}

/** Longest piece of a non-JSON body kept on an error. */
const BODY_PREVIEW_CHARS = 100;

type JsonBody =
  | { ok: true; json: Record<string, unknown> }
  | { ok: false; contentType: string; bodyPreview: string };

/**
 * Parses a response body as JSON without throwing on HTML or text. An empty
 * body reads as `{}`. Falls back to res.json() for minimal Response-like
 * objects that have no text().
 */
async function readJsonBody(res: Response): Promise<JsonBody> {
  const contentType = res.headers?.get?.("content-type") ?? "";
  if (typeof res.text !== "function") {
    try {
      return { ok: true, json: (await res.json()) as Record<string, unknown> };
    } catch {
      return { ok: false, contentType, bodyPreview: "" };
    }
  }
  const text = await res.text();
  if (text.trim() === "") return { ok: true, json: {} };
  try {
    return { ok: true, json: JSON.parse(text) as Record<string, unknown> };
  } catch {
    return { ok: false, contentType, bodyPreview: text.slice(0, BODY_PREVIEW_CHARS) };
  }
}

/** The engine's reviewer credential header (see LELU_REVIEWER_KEYS). */
function reviewerHeaders(reviewerKey: string | undefined): Record<string, string> | undefined {
  return reviewerKey ? { "X-Lelu-Reviewer-Key": reviewerKey } : undefined;
}

// ─── Engine responses ─────────────────────────────────────────────────────────

/** RegisteredAgent in engine/internal/identity/registry.go, as sent over the wire. */
interface EngineRegisteredAgent {
  id: string;
  tenant_id: string;
  name: string;
  description: string;
  agent_type: RegisteredAgent["agentType"];
  owner_email: string;
  status: RegisteredAgent["status"];
  scopes: string[];
  metadata: Record<string, unknown>;
  created_at: string;
  updated_at: string;
}

function toRegisteredAgent(d: EngineRegisteredAgent): RegisteredAgent {
  return {
    id: d.id,
    tenantId: d.tenant_id,
    name: d.name,
    description: d.description,
    agentType: d.agent_type,
    ownerEmail: d.owner_email,
    status: d.status,
    scopes: d.scopes,
    metadata: d.metadata,
    createdAt: d.created_at,
    updatedAt: d.updated_at,
  };
}

// ─── Client ───────────────────────────────────────────────────────────────────

/**
 * LeluClient — authorization engine for AI agents.
 *
 * @example
 * ```ts
 * import { createClient } from "lelu-agent-auth";
 *
 * const lelu = createClient({ apiKey: process.env.LELU_API_KEY });
 *
 * const { decision, reason } = await lelu.authorize({ tool: "delete_file" });
 * if (decision === "deny") throw new Error(reason);
 * ```
 */
export class LeluClient {
  private readonly baseUrl: string;
  private readonly timeoutMs: number;
  private readonly apiKey: string | undefined;

  /**
   * Lelu hosted cloud URL. Serves POST /v1/agent/authorize (a confidence
   * signal is required) and the platform API (audit via /api/v1/*). Other
   * engine endpoints, including the review queue, answer 501 there: tokens,
   * queue and grant calls need a running engine (self-hosted or the one
   * `npx lelu-mcp` starts for you).
   */
  static readonly CLOUD_URL = "https://lelu-ai.com";

  /**
   * Derives a verified confidence score from an LLM provider response.
   * Use the result as `confidence_signal` in agent authorize calls — never
   * let the agent supply its own confidence value.
   *
   * @example
   * ```ts
   * const resp = await openai.chat.completions.create({ logprobs: true, ... });
   * const score = LeluClient.confidenceFrom.openai(resp);  // null if no logprobs
   * ```
   */
  static readonly confidenceFrom = {
    /**
     * Derives confidence from OpenAI logprobs (requires `logprobs: true` in the
     * API call). Returns `null` when logprobs are absent — never returns a
     * fabricated default.
     */
    openai(
      response: {
        choices?: Array<{
          logprobs?: { content?: Array<{ logprob: number }> | null } | null;
        }>;
      }
    ): number | null {
      const tokens = response?.choices?.[0]?.logprobs?.content;
      if (!tokens?.length) return null;
      const avg = tokens.reduce((s, t) => s + t.logprob, 0) / tokens.length;
      return Math.max(0, Math.min(1, Math.exp(avg)));
    },

    /**
     * Anthropic does not expose token-level log-probs.
     * Always returns `null` — use a judge-model scorer instead.
     */
    anthropic(_response: unknown): null {
      return null;
    },

    /**
     * Derives confidence from an Amazon Bedrock model response, for the model
     * families that expose token-level data — e.g. Cohere `token_likelihoods`,
     * or any log-prob array you pass through as `logprobs`. Returns `null` when
     * no token signal is present (notably Anthropic Claude on Bedrock, which has
     * no log-probs): omit the signal and let the engine's MissingSignalMode
     * decide rather than fabricating a value.
     *
     * @example
     * ```ts
     * // Cohere Command on Bedrock (InvokeModel response body)
     * const score = LeluClient.confidenceFrom.bedrock(JSON.parse(body)); // null for Claude
     * ```
     */
    bedrock(
      response: {
        generations?: Array<{
          token_likelihoods?: Array<{ likelihood: number }> | null;
        } | null> | null;
        logprobs?: number[];
      }
    ): number | null {
      const logprobs =
        response?.logprobs ??
        response?.generations?.[0]?.token_likelihoods?.map((t) => t.likelihood);
      if (!logprobs?.length) return null;
      const avg = logprobs.reduce((s, lp) => s + lp, 0) / logprobs.length;
      return Math.max(0, Math.min(1, Math.exp(avg)));
    },
  } as const;

  /**
   * Builds a verified `confidence_signal` from an LLM provider response.
   * Pass the result as `context.signal` in authorize calls — the engine
   * extracts the score from the raw token data itself, so this works against
   * production engines where self-reported confidence is disabled.
   *
   * @example
   * ```ts
   * const resp = await openai.chat.completions.create({ logprobs: true, ... });
   * const signal = LeluClient.signalFrom.openai(resp);   // null if no logprobs
   * const result = await lelu.authorize({
   *   tool: "refund_payment",
   *   context: signal ? { signal } : {},                  // omit → MissingSignalMode
   * });
   * ```
   */
  static readonly signalFrom = {
    /** OpenAI chat completions with `logprobs: true`. Returns null without logprobs. */
    openai(
      response: {
        choices?: Array<{
          logprobs?: { content?: Array<{ logprob: number }> | null } | null;
        }>;
      }
    ): ConfidenceSignal | null {
      const tokens = response?.choices?.[0]?.logprobs?.content;
      if (!tokens?.length) return null;
      return { provider: "openai", tokenLogProbs: tokens.map((t) => t.logprob) };
    },

    /**
     * Anthropic does not expose token-level log-probs — always returns null.
     * Send a lower-assurance `signalFrom.consistency(...)` instead, or omit
     * the signal and let the engine's MissingSignalMode decide.
     */
    anthropic(_response: unknown): null {
      return null;
    },

    /**
     * Lower-assurance signal for providers without log-probs (e.g. Claude):
     * sample the model `samples` times for the next tool call and count how
     * many `agreeing` samples proposed the same call. The engine scores it
     * against its own, stricter thresholds and reports
     * `confidenceSource: "consistency"`.
     */
    consistency(
      data: { samples: number; agreeing: number },
      provider: ConfidenceSignal["provider"] = "anthropic"
    ): ConfidenceSignal {
      return { provider, consistency: { method: "self_consistency", samples: data.samples, agreeing: data.agreeing } };
    },

    /**
     * Lower-assurance signal from a verifier model's score in [0,1] for the
     * proposed tool call. Scored like `consistency`.
     */
    verifier(
      score: number,
      provider: ConfidenceSignal["provider"] = "anthropic"
    ): ConfidenceSignal {
      return { provider, consistency: { method: "verifier", score } };
    },

    /**
     * Amazon Bedrock model families that expose token-level data (e.g. Cohere
     * `token_likelihoods`, or a raw `logprobs` array). Returns null when the
     * model exposes none (notably Anthropic Claude on Bedrock).
     */
    bedrock(
      response: {
        generations?: Array<{
          token_likelihoods?: Array<{ likelihood: number }> | null;
        } | null> | null;
        logprobs?: number[];
      }
    ): ConfidenceSignal | null {
      const logprobs =
        response?.logprobs ??
        response?.generations?.[0]?.token_likelihoods?.map((t) => t.likelihood);
      if (!logprobs?.length) return null;
      return { provider: "bedrock", tokenLogProbs: logprobs };
    },

    /** Local models: pass token probabilities in [0,1], or entropy (+ max). */
    local(
      data: { tokenProbabilities?: number[]; entropy?: number; entropyMax?: number }
    ): ConfidenceSignal | null {
      if (data.tokenProbabilities?.length) {
        return { provider: "local", tokenProbabilities: data.tokenProbabilities };
      }
      if (data.entropy !== undefined) {
        return {
          provider: "local",
          entropy: data.entropy,
          ...(data.entropyMax !== undefined ? { entropyMax: data.entropyMax } : {}),
        };
      }
      return null;
    },
  } as const;

  constructor(cfg: ClientConfig = {}) {
    const env = typeof process !== "undefined" && process.env ? process.env : undefined;
    const envBaseUrl = env?.["LELU_BASE_URL"];

    // The hosted cloud serves only authorize of the engine API, so an apiKey
    // alone must not silently target it. Set baseUrl (or LELU_BASE_URL) explicitly
    // to point anywhere other than a local engine.
    const defaultUrl = "http://localhost:8080";

    let baseUrl = cfg.baseUrl ?? envBaseUrl;
    let apiKey = cfg.apiKey;

    // Zero-config: with no explicit target, connect to the engine that
    // `lelu-mcp` is already running on this machine (recorded in ~/.lelu).
    if (baseUrl === undefined) {
      const local = discoverLocalEngine();
      if (local.baseUrl) {
        baseUrl = local.baseUrl;
        apiKey = apiKey ?? local.apiKey;
      }
    }

    // LELU_API_KEY, as the Python SDK reads it. After discovery, so a
    // discovered local engine keeps its own recorded key.
    apiKey = apiKey ?? env?.["LELU_API_KEY"];

    this.baseUrl = (baseUrl ?? defaultUrl).replace(/\/$/, "");
    this.timeoutMs = cfg.timeoutMs ?? 5_000;
    this.apiKey = apiKey;
  }

  // ── Authorization ──────────────────────────────────────────────────────────

  /**
   * Checks whether an AI agent is permitted to call a tool.
   *
   * @example
   * ```ts
   * const { decision, reason, reviewId } = await lelu.authorize({ tool: "send_email" });
   * if (decision === "deny") return `Blocked: ${reason}`;
   * if (decision === "human_review") return `Awaiting approval (review: ${reviewId})`;
   * ```
   */
  /**
   * Builds the engine's agent-authorize body. `tool` maps to `action`;
   * confidence is sent only when present, so the engine's MissingSignalMode
   * decides on absence rather than a fabricated perfect score.
   *
   * Shared by authorize() and redeemReview() on purpose. The engine
   * fingerprints the effect-determining fields of this body to bind an
   * approval to a payload; if the two call sites built the body even slightly
   * differently, an unmodified request would fail redemption for no reason the
   * caller could see.
   */
  private authorizeBody(req: AuthorizeRequest): Record<string, unknown> {
    const validated = AuthorizeRequestSchema.parse(req);
    const ctx = validated.context;

    const body: Record<string, unknown> = { action: validated.tool };
    if (validated.actor)               body.actor       = validated.actor;
    if (ctx?.signal) {
      const sig = ctx.signal;
      body.confidence_signal = {
        provider: sig.provider,
        ...(sig.tokenLogProbs      ? { token_logprobs:      sig.tokenLogProbs      } : {}),
        ...(sig.tokenProbabilities ? { token_probabilities: sig.tokenProbabilities } : {}),
        ...(sig.entropy    !== undefined ? { entropy:     sig.entropy    } : {}),
        ...(sig.entropyMax !== undefined ? { entropy_max: sig.entropyMax } : {}),
        ...(sig.consistency ? { consistency: sig.consistency } : {}),
      };
    }
    if (ctx?.confidence !== undefined) body.confidence = ctx.confidence;
    if (ctx?.actingFor)                body.acting_for = ctx.actingFor;
    if (ctx?.scope)                    body.scope       = ctx.scope;
    if (ctx?.sessionId)                body.session_id  = ctx.sessionId;
    if (ctx?.originalRequest)          body.original_request = ctx.originalRequest;
    if (validated.args)                body.args        = validated.args;
    if (validated.resource)            body.resource    = resourceStrings(validated.resource);
    return body;
  }

  async authorize(req: AuthorizeRequest): Promise<AuthDecision> {
    const validated = AuthorizeRequestSchema.parse(req);
    const body = this.authorizeBody(validated);
    const started = Date.now();

    const data = await this.post<{
      allowed: boolean;
      reason: string;
      trace_id: string;
      requires_human_review: boolean;
      redirect?: { tool?: string; args?: Record<string, unknown> };
      compute?: boolean;
      safe_tool?: string;
      safe_args?: Record<string, unknown>;
      downgraded_scope?: string;
      effective_scope?: string;
      review_id?: string;
      input_hash?: string;
      output_hash?: string;
      policy_digest?: string;
      provider_signal_present?: boolean;
      confidence_source?: "logprobs" | "consistency" | "self_reported" | "none";
      auto_approved?: boolean;
      task_alignment?: TaskAlignment;
    }>("/v1/agent/authorize", body);

    // A compute decision redirects to a safe alternative. Current engines
    // send `redirect: {tool, args}` with `allowed: false`; older ones send
    // `compute: true, safe_tool, safe_args` with `allowed: true`. Both mean
    // "do not run the tool you asked for". `allowed` here is true only for a
    // plain allow. A compute decision without a safe tool to run instead has
    // nothing safe to offer, so it is a deny.
    const isRedirect = !!data.redirect || !!data.compute;
    const rawSafeTool = data.redirect ? data.redirect.tool : data.safe_tool;
    const rawSafeArgs = data.redirect ? data.redirect.args : data.safe_args;
    const hasSafeTool = typeof rawSafeTool === "string" && rawSafeTool.trim() !== "";
    const computeWithoutSafeTool = isRedirect && !hasSafeTool;
    const decision: "allow" | "deny" | "human_review" | "compute" =
      computeWithoutSafeTool     ? "deny"         :
      isRedirect                 ? "compute"      :
      data.requires_human_review ? "human_review" :
      data.allowed               ? "allow"        :
                                   "deny";
    const isCompute = decision === "compute";
    const reason = computeWithoutSafeTool
      ? `compute decision without a safe tool${data.reason ? `: ${data.reason}` : ""}`
      : data.reason;

    return {
      // The engine's trace id, which is also the id the hosted audit log
      // records for this call.
      requestId: data.trace_id,
      tool:      validated.tool,
      decision,
      reason,
      // Every decision here comes from the engine's pipeline, as REST's live
      // calls report it; the matching policy rule isn't returned by the engine.
      rule:      "engine",
      // Round trip as the caller saw it, including the network.
      latencyMs: Date.now() - started,
      mode:      "live",
      timestamp: new Date().toISOString(),
      allowed:   decision === "allow",
      computed:  isCompute,
      // Only a compute decision carries a safe tool to run; the engine may
      // echo the rule's safe_tool on a deny or a review, which is not an
      // instruction to run anything.
      ...(isCompute                               ? { safeTool: rawSafeTool as string } : {}),
      ...(isCompute && rawSafeArgs !== undefined ? { safeArgs: rawSafeArgs }           : {}),
      ...(data.downgraded_scope !== undefined ? { downgradedScope: data.downgraded_scope } : {}),
      ...(data.effective_scope  !== undefined ? { effectiveScope:  data.effective_scope  } : {}),
      ...(data.review_id        !== undefined ? { reviewId:        data.review_id        } : {}),
      ...(data.input_hash    !== undefined ? { inputHash:    data.input_hash    } : {}),
      ...(data.output_hash   !== undefined ? { outputHash:   data.output_hash   } : {}),
      ...(data.policy_digest !== undefined ? { policyDigest: data.policy_digest } : {}),
      ...(typeof data.provider_signal_present === "boolean"
        ? { providerSignalPresent: data.provider_signal_present }
        : {}),
      ...(typeof data.confidence_source === "string"
        ? { confidenceSource: data.confidence_source }
        : {}),
      ...(data.auto_approved === true ? { autoApproved: true } : {}),
      ...(data.task_alignment ? { taskAlignment: data.task_alignment } : {}),
    };
  }

  // ── Agent authorization (backward compat) ──────────────────────────────────

  /**
   * @deprecated Use authorize() instead.
   * Kept for backward compatibility — maps agentAuthorize inputs to authorize().
   */
  async agentAuthorize(req: AgentAuthRequest): Promise<AgentAuthDecision> {
    const validated = AgentAuthRequestSchema.parse(req);
    const ctx = validated.context;

    return await agentTracer.withAgentSpan(
      "ai.agent.authorize",
      {
        agentId: validated.actor,
        action: validated.action,
        ...(ctx?.confidence !== undefined ? { confidence: ctx.confidence } : {}),
        ...(ctx?.actingFor ? { actingFor: ctx.actingFor } : {}),
        ...(ctx?.scope ? { scope: ctx.scope } : {}),
      },
      async () => {
        // resource and args go through too: they are policy input, and part
        // of the payload an approval is bound to.
        const decision = await this.authorize({
          tool: validated.action,
          actor: validated.actor,
          ...(ctx !== undefined ? { context: ctx } : {}),
          ...(validated.resource !== undefined ? { resource: validated.resource } : {}),
          ...(validated.args !== undefined ? { args: validated.args } : {}),
        });
        return {
          ...decision,
          requiresHumanReview: decision.decision === "human_review",
          confidenceUsed: ctx?.confidence ?? 0,
          traceId: decision.requestId,
        };
      }
    );
  }

  // ── JIT Token minting ──────────────────────────────────────────────────────

  async mintToken(req: MintTokenRequest): Promise<MintTokenResult> {
    const validated = MintTokenRequestSchema.parse(req);
    const body = {
      scope: validated.scope,
      acting_for: validated.actingFor,
      ttl_seconds: validated.ttlSeconds ?? 60,
    };
    const data = await this.post<{
      token: string;
      token_id: string;
      expires_at: number;
    }>("/v1/tokens/mint", body);

    return {
      token: data.token,
      tokenId: data.token_id,
      expiresAt: new Date(data.expires_at * 1000),
    };
  }

  // ── Token revocation ───────────────────────────────────────────────────────

  async revokeToken(tokenId: string): Promise<RevokeTokenResult> {
    const data = await this.delete<{ success: boolean }>(
      `/v1/tokens/${encodeURIComponent(tokenId)}`
    );
    return { success: data.success };
  }

  // ── Multi-agent delegation ─────────────────────────────────────────────────

  async delegateScope(req: DelegateScopeRequest): Promise<DelegateScopeResult> {
    const validated = DelegateScopeRequestSchema.parse(req);

    return await agentTracer.withAgentSpan(
      "ai.agent.delegate",
      {
        agentId: validated.delegator,
        action: "delegate",
        ...(validated.confidence !== undefined && { confidence: validated.confidence }),
        ...(validated.actingFor && { actingFor: validated.actingFor }),
      },
      async () => {
        const body = {
          delegator: validated.delegator,
          delegatee: validated.delegatee,
          scoped_to: validated.scopedTo ?? [],
          ttl_seconds: validated.ttlSeconds ?? 60,
          confidence: validated.confidence ?? 0.0,
          acting_for: validated.actingFor ?? "",
          tenant_id: validated.tenantId ?? "",
        };

        const data = await this.post<{
          token: string;
          token_id: string;
          expires_at: number;
          delegator: string;
          delegatee: string;
          granted_scopes: string[];
          trace_id: string;
        }>("/v1/agent/delegate", body);

        return {
          token: data.token,
          tokenId: data.token_id,
          expiresAt: new Date(data.expires_at * 1000),
          delegator: data.delegator,
          delegatee: data.delegatee,
          grantedScopes: data.granted_scopes,
          traceId: data.trace_id,
        };
      }
    );
  }

  // ── Health check ───────────────────────────────────────────────────────────

  async isHealthy(): Promise<boolean> {
    try {
      const ctrl = new AbortController();
      const timer = setTimeout(() => ctrl.abort(), this.timeoutMs);
      try {
        const res = await fetch(`${this.baseUrl}/healthz`, {
          method: "GET",
          headers: this.headers(),
          signal: ctrl.signal,
        });
        return res.ok;
      } finally {
        clearTimeout(timer);
      }
    } catch {
      return false;
    }
  }

  // ── Shadow mode summary ────────────────────────────────────────────────────

  async getShadowSummary(windowMinutes = 60): Promise<ShadowSummaryResponse> {
    return this.get<ShadowSummaryResponse>(
      `/v1/shadow/summary?window_minutes=${windowMinutes}`
    );
  }

  // ── Human review queue ─────────────────────────────────────────────────────

  async listQueue(): Promise<{ items: ReviewQueueItem[]; count: number; total?: number }> {
    // `total` counts every pending item; `items` is the newest page.
    return this.get<{ items: ReviewQueueItem[]; count: number; total?: number }>("/v1/queue/pending");
  }

  async getQueueItem(id: string): Promise<ReviewQueueItem> {
    return this.get<ReviewQueueItem>(`/v1/queue/${encodeURIComponent(id)}`);
  }

  /**
   * Resolves a review handle from either the decision itself or a raw id.
   *
   * Prefer passing the AuthDecision. A decision carries two ids —
   * `requestId` (trace/correlation) and `reviewId` (the queue key) — and
   * reaching for "the request's id" gets you the wrong one, with no visible
   * symptom until redemption fails.
   */
  private reviewIdOf(review: string | AuthDecision): string {
    if (typeof review === "string") return review;
    if (!review.reviewId) {
      throw new Error(
        "this decision has no reviewId — only a human_review decision has one. " +
        "Did you mean requestId? That is the trace id and will not redeem.",
      );
    }
    return review.reviewId;
  }

  /**
   * Checks an approval against the request you are about to execute.
   *
   * Pass the AuthDecision you got back from authorize() (or its `reviewId`),
   * plus the same AuthorizeRequest you passed in. The engine fingerprinted
   * that request's effect-determining fields — actor, tenant, action,
   * resource, args, acting_for, scope — when it paused for review, and
   * compares them again here. A request altered in between is refused rather
   * than executing under an approval granted for something else.
   *
   * Confidence is deliberately outside that comparison: a reviewer approves an
   * effect, not the model's confidence in it, so an agent that recomputed
   * confidence in the meantime still redeems fine.
   *
   * Returns a RedeemResult rather than throwing on refusal — "not allowed" is
   * an answer, not an error. Requires engine >= 0.2.0.
   */
  async redeemReview(review: string | AuthDecision, req: AuthorizeRequest): Promise<RedeemResult> {
    const reviewId = this.reviewIdOf(review);
    // The engine answers in snake_case on both 200 and 403 (handleQueueRedeem).
    const data = await this.post<{
      allowed: boolean;
      reason: string;
      review_id?: string;
      trace_id?: string;
    }>(
      `/v1/queue/${encodeURIComponent(reviewId)}/redeem`,
      this.authorizeBody(req),
      undefined,
      { allowStatuses: [403] },
    );
    return {
      allowed: data.allowed,
      reason: data.reason,
      ...(data.review_id !== undefined ? { reviewId: data.review_id } : {}),
      ...(data.trace_id  !== undefined ? { traceId:  data.trace_id  } : {}),
    };
  }

  /**
   * Waits for a human decision, then redeems the approval against `req`.
   *
   * This is the path you want after a `human_review` decision. Waiting alone
   * only tells you a reviewer said yes to *something*; it does not bind that
   * yes to what you then execute. This waits, and on approval re-checks this
   * exact request against what was approved.
   *
   * `allowed` is false for every failure — timed out while pending, denied, or
   * payload no longer matching — so the caller has one thing to check rather
   * than three.
   */
  async waitAndRedeem(
    review: string | AuthDecision,
    req: AuthorizeRequest,
    opts?: { timeoutMs?: number; signal?: AbortSignal },
  ): Promise<RedeemResult> {
    const reviewId = this.reviewIdOf(review);
    const item = await this.waitForApproval(reviewId, opts);

    if (item.status === "pending") {
      return {
        allowed: false,
        reason: `still pending after ${opts?.timeoutMs ?? 30_000}ms`,
        reviewId,
      };
    }
    if (item.status !== "approved") {
      return { allowed: false, reason: `review was ${item.status}`, reviewId };
    }
    return this.redeemReview(reviewId, req);
  }

  /**
   * Approves a human-review item. When the engine sets `LELU_REVIEWER_KEYS`,
   * pass one of those secrets as `opts.reviewerKey`: the engine then records
   * the reviewer named by that key and ignores `resolvedBy`.
   *
   * `opts.scope` ("same_call" or "action") with `opts.ttlSeconds` also
   * creates a standing grant (see {@link ApprovalScope}). For an item that
   * needs several reviewers, the result has `status: "pending"` until the
   * last approval arrives.
   */
  async approveQueueItem(
    id: string,
    resolvedBy: string,
    note = "",
    opts?: { reviewerKey?: string | undefined; scope?: ApprovalScope; ttlSeconds?: number }
  ): Promise<ApproveResult> {
    return this.post<ApproveResult>(
      `/v1/queue/${encodeURIComponent(id)}/approve`,
      {
        resolved_by: resolvedBy,
        note,
        ...(opts?.scope !== undefined ? { scope: opts.scope } : {}),
        ...(opts?.ttlSeconds !== undefined ? { ttl_seconds: opts.ttlSeconds } : {}),
      },
      reviewerHeaders(opts?.reviewerKey)
    );
  }

  /** Lists standing grants. `activeOnly` hides expired and revoked ones. */
  async listGrants(opts?: { activeOnly?: boolean }): Promise<{ grants: StandingGrant[]; count: number }> {
    return this.get<{ grants: StandingGrant[]; count: number }>(
      `/v1/grants${opts?.activeOnly ? "?active=true" : ""}`
    );
  }

  /** Revokes a standing grant now. */
  async revokeGrant(id: string): Promise<{ grant: StandingGrant }> {
    return this.delete<{ grant: StandingGrant }>(`/v1/grants/${encodeURIComponent(id)}`);
  }

  /**
   * Reports what happened when the agent ran a call it redeemed, so the
   * review's record reads proposed → approved → redeemed → executed. Call it
   * once, after a successful {@link redeemReview} or {@link waitAndRedeem}
   * and after the action ran. `outputHash` is a hash of the result you
   * choose to record (never the result itself).
   */
  async reportExecution(
    review: string | AuthDecision,
    report: { status: "succeeded" | "failed"; outputHash?: string; error?: string },
  ): Promise<{ review_id: string; execution: ExecutionReport; trace_id: string }> {
    const reviewId = this.reviewIdOf(review);
    return this.post<{ review_id: string; execution: ExecutionReport; trace_id: string }>(
      `/v1/queue/${encodeURIComponent(reviewId)}/executed`,
      {
        status: report.status,
        ...(report.outputHash !== undefined ? { output_hash: report.outputHash } : {}),
        ...(report.error !== undefined ? { error: report.error } : {}),
      },
    );
  }

  /** Denies a human-review item. See {@link approveQueueItem} for `opts.reviewerKey`. */
  async denyQueueItem(
    id: string,
    resolvedBy: string,
    note = "",
    opts?: { reviewerKey?: string | undefined }
  ): Promise<{ success: boolean }> {
    return this.post<{ success: boolean }>(
      `/v1/queue/${encodeURIComponent(id)}/deny`,
      { resolved_by: resolvedBy, note },
      reviewerHeaders(opts?.reviewerKey)
    );
  }

  /**
   * Blocks until a human-review request is resolved (approved or denied) or the
   * caller's timeout elapses. Re-polls the server automatically — callers may
   * pass any `timeoutMs` regardless of the server-side 60 s cap per long-poll.
   *
   * Returns the item with `status === "approved" | "denied"` on resolution, or
   * with `status === "pending"` when the caller's deadline passes first.
   *
   * @example
   * ```ts
   * const { decision, reviewId } = await lelu.authorize({ tool: "wire_transfer" });
   * if (decision === "human_review" && reviewId) {
   *   const item = await lelu.waitForApproval(reviewId, { timeoutMs: 5 * 60_000 });
   *   if (item.status !== "approved") throw new Error("Not approved");
   * }
   * ```
   */
  async waitForApproval(
    reviewId: string,
    opts?: { timeoutMs?: number; signal?: AbortSignal }
  ): Promise<ReviewQueueItem> {
    // Server caps each individual long-poll at 60 s. We loop, issuing back-to-back
    // long-polls with ≤30 s each (plus ≤2 s jitter to stagger reconnects), until
    // the item resolves or the caller's deadline passes.
    const POLL_CAP_MS = 30_000;
    const totalMs = opts?.timeoutMs ?? 30_000;
    const deadline = Date.now() + totalMs;

    const ctrl = new AbortController();
    // Hard abort at deadline + 5 s network headroom.
    const hardTimer = setTimeout(() => ctrl.abort(), totalMs + 5_000);
    opts?.signal?.addEventListener("abort", () => ctrl.abort(), { once: true });

    try {
      while (true) {
        const remaining = deadline - Date.now();
        if (remaining <= 0) {
          // Deadline passed — one quick point-in-time GET to return current state.
          return this.get<ReviewQueueItem>(`/v1/queue/${encodeURIComponent(reviewId)}`);
        }

        // Cap each poll at POLL_CAP_MS (minus optional jitter on multi-poll waits)
        // and never exceed the caller's remaining timeout window.
        const maxPoll = remaining > POLL_CAP_MS
          ? POLL_CAP_MS - Math.floor(Math.random() * 2_000)
          : remaining;
        const pollMs = Math.max(1, maxPoll);
        const params = new URLSearchParams({ timeout_ms: pollMs.toString() });

        let res: Response;
        try {
          res = await fetch(
            `${this.baseUrl}/v1/queue/${encodeURIComponent(reviewId)}/wait?${params}`,
            { method: "GET", headers: this.headers(), signal: ctrl.signal }
          );
        } catch (err) {
          throw this.networkError("GET", `/v1/queue/${encodeURIComponent(reviewId)}/wait`, err);
        }

        // The engine answers 408 with the item when it is still pending at the
        // end of the long-poll. That is an answer, not an error: loop, and the
        // deadline check above returns the pending item.
        const item = await this.parseResponse<ReviewQueueItem>(
          res, "GET", `/v1/queue/${encodeURIComponent(reviewId)}/wait`, [408],
        );
        if (item.status !== "pending") return item;
        // Still pending — loop and issue the next long-poll.
      }
    } finally {
      clearTimeout(hardTimer);
    }
  }

  /**
   * Scans tool output for indirect prompt-injection attempts before the agent
   * acts on the result. Returns { safe: true } when clean.
   *
   * @example
   * ```ts
   * const raw = await callExternalTool();
   * const scan = await lelu.scanToolResult(raw);
   * if (!scan.safe) throw new Error(`Injection detected: ${scan.pattern}`);
   * ```
   */
  async scanToolResult(
    output: string,
    meta?: { actor?: string; action?: string; resource?: Record<string, string | number | boolean> }
  ): Promise<ToolOutputScanResult> {
    return this.post<ToolOutputScanResult>("/v1/scan/output", {
      output,
      ...(meta?.actor    !== undefined ? { actor:    meta.actor    } : {}),
      ...(meta?.action   !== undefined ? { action:   meta.action   } : {}),
      ...(meta?.resource !== undefined ? { resource: resourceStrings(meta.resource) } : {}),
    });
  }

  // ── Policy simulator ───────────────────────────────────────────────────────

  async simulatorReplay(req: SimulatorReplayRequest): Promise<SimulatorReplayResponse> {
    return this.post<SimulatorReplayResponse>("/v1/simulator/replay", req);
  }

  // ── Engine policy (engine /v1/policy) ──────────────────────────────────────

  /** Digest and source of the policy currently loaded in the engine. */
  async getEnginePolicy(): Promise<EnginePolicyInfo> {
    return this.get<EnginePolicyInfo>("/v1/policy");
  }

  /** Validate policy bytes without touching the live policy. */
  async validatePolicy(policy: string): Promise<PolicyValidationResult> {
    const ctrl = new AbortController();
    const timer = setTimeout(() => ctrl.abort(), this.timeoutMs);
    try {
      const res = await fetch(`${this.baseUrl}/v1/policy/validate`, {
        method: "POST",
        headers: this.headers("application/x-yaml"),
        body: policy,
        signal: ctrl.signal,
      });
      return await this.parseResponse<PolicyValidationResult>(res, "POST", "/v1/policy/validate");
    } finally {
      clearTimeout(timer);
    }
  }

  /**
   * Replace the engine's active policy (requires the admin API key).
   * Pass `ifMatch` (the digest from `getEnginePolicy()`) for optimistic
   * concurrency — the engine rejects the write if the policy changed.
   */
  async putEnginePolicy(policy: string, ifMatch?: string): Promise<PolicyUpdateResult> {
    const ctrl = new AbortController();
    const timer = setTimeout(() => ctrl.abort(), this.timeoutMs);
    try {
      const headers = this.headers("application/x-yaml");
      if (ifMatch) headers["If-Match"] = ifMatch;
      const res = await fetch(`${this.baseUrl}/v1/policy`, {
        method: "PUT",
        headers,
        body: policy,
        signal: ctrl.signal,
      });
      return await this.parseResponse<PolicyUpdateResult>(res, "PUT", "/v1/policy");
    } finally {
      clearTimeout(timer);
    }
  }

  // ── Fallback status ────────────────────────────────────────────────────────

  async getFallbackStatus(): Promise<{ status: string }> {
    return this.get<{ status: string }>("/v1/fallback/status");
  }

  // ── Audit log (platform API — only available via lelu-ai.com) ─────────────

  async listAuditEvents(req: ListAuditEventsRequest = {}): Promise<ListAuditEventsResult> {
    const params = new URLSearchParams();
    if (req.limit !== undefined) params.set("limit", req.limit.toString());
    if (req.cursor !== undefined) params.set("cursor", req.cursor.toString());
    if (req.actor) params.set("actor", req.actor);
    if (req.action) params.set("action", req.action);
    if (req.decision) params.set("decision", req.decision);
    if (req.traceId) params.set("trace_id", req.traceId);
    if (req.from) params.set("from", req.from);
    if (req.to) params.set("to", req.to);

    const ctrl = new AbortController();
    const timer = setTimeout(() => ctrl.abort(), this.timeoutMs);
    try {
      const url = `${this.baseUrl}/api/v1/audit${params.toString() ? `?${params.toString()}` : ""}`;
      const res = await fetch(url, { method: "GET", headers: this.headers(), signal: ctrl.signal });

      const data = await this.parseResponse<{
        events: AuditEvent[];
        count: number;
        limit: number;
        cursor: number;
        next_cursor: number;
      }>(res, "GET", "/api/v1/audit");

      return {
        events: data.events || [],
        count: data.count,
        limit: data.limit,
        cursor: data.cursor,
        nextCursor: data.next_cursor,
      };
    } finally {
      clearTimeout(timer);
    }
  }

  // ── Policy management (platform API — only available via lelu-ai.com) ──────

  async listPolicies(_req: ListPoliciesRequest = {}): Promise<ListPoliciesResult> {
    const ctrl = new AbortController();
    const timer = setTimeout(() => ctrl.abort(), this.timeoutMs);
    try {
      const res = await fetch(`${this.baseUrl}/api/policies`, {
        method: "GET",
        headers: this.headers(),
        signal: ctrl.signal,
      });
      const data = await this.parseResponse<{ policies: Policy[]; count: number }>(res, "GET", "/api/policies");
      return { policies: data.policies || [], count: data.count };
    } finally {
      clearTimeout(timer);
    }
  }

  async getPolicy(req: GetPolicyRequest): Promise<Policy> {
    const ctrl = new AbortController();
    const timer = setTimeout(() => ctrl.abort(), this.timeoutMs);
    try {
      const res = await fetch(`${this.baseUrl}/api/policies/${encodeURIComponent(req.id)}`, {
        method: "GET",
        headers: this.headers(),
        signal: ctrl.signal,
      });
      const data = await this.parseResponse<{ policy: Policy }>(
        res, "GET", `/api/policies/${encodeURIComponent(req.id)}`,
      );
      return data.policy;
    } finally {
      clearTimeout(timer);
    }
  }

  async upsertPolicy(req: UpsertPolicyRequest): Promise<Policy> {
    const body = {
      name: req.name,
      description: req.description ?? "",
      rules: req.rules,
      isActive: req.isActive ?? true,
    };
    const data = await this.post<{ policy: Policy }>("/api/policies", body);
    return data.policy;
  }

  async deletePolicy(req: DeletePolicyRequest): Promise<DeletePolicyResult> {
    const ctrl = new AbortController();
    const timer = setTimeout(() => ctrl.abort(), this.timeoutMs);
    try {
      const res = await fetch(`${this.baseUrl}/api/policies/${encodeURIComponent(req.id)}`, {
        method: "DELETE",
        headers: this.headers(),
        signal: ctrl.signal,
      });
      return await this.parseResponse<DeletePolicyResult>(
        res, "DELETE", `/api/policies/${encodeURIComponent(req.id)}`,
      );
    } finally {
      clearTimeout(timer);
    }
  }

  // ── Phase 2: Behavioral Analytics ─────────────────────────────────────────

  async getAgentReputation(agentId: string): Promise<AgentReputation> {
    return await this.get<AgentReputation>(`/v1/analytics/reputation/${encodeURIComponent(agentId)}`);
  }

  async listAgentReputations(options: {
    sort: "top" | "problematic";
    limit?: number;
    threshold?: number;
  }): Promise<ReputationListResponse> {
    const params = new URLSearchParams();
    params.set("sort", options.sort);
    if (options.limit) params.set("limit", options.limit.toString());
    if (options.threshold) params.set("threshold", options.threshold.toString());
    return await this.get<ReputationListResponse>(`/v1/analytics/reputation?${params.toString()}`);
  }

  async getAgentAnomalies(agentId: string, since?: Date): Promise<AnomaliesResponse> {
    const params = new URLSearchParams();
    if (since) params.set("since", since.toISOString());
    const path = `/v1/analytics/anomalies/${encodeURIComponent(agentId)}${params.toString() ? `?${params.toString()}` : ""}`;
    return await this.get<AnomaliesResponse>(path);
  }

  async getAgentBaseline(agentId: string): Promise<BaselineResponse> {
    return await this.get<BaselineResponse>(`/v1/analytics/baseline/${encodeURIComponent(agentId)}`);
  }

  async refreshAgentBaseline(agentId: string): Promise<{ agent_id: string; status: string }> {
    return await this.post<{ agent_id: string; status: string }>(
      `/v1/analytics/baseline/${encodeURIComponent(agentId)}/refresh`,
      {}
    );
  }

  async getAlerts(agentId?: string): Promise<AlertsResponse> {
    const params = new URLSearchParams();
    if (agentId) params.set("agent_id", agentId);
    const path = `/v1/analytics/alerts${params.toString() ? `?${params.toString()}` : ""}`;
    return await this.get<AlertsResponse>(path);
  }

  async acknowledgeAlert(alertId: string, acknowledgedBy: string): Promise<{ alert_id: string; status: string }> {
    const body: AcknowledgeAlertRequest = { acknowledged_by: acknowledgedBy };
    return await this.post<{ alert_id: string; status: string }>(
      `/v1/analytics/alerts/${encodeURIComponent(alertId)}/acknowledge`,
      body
    );
  }

  async resolveAlert(alertId: string): Promise<{ alert_id: string; status: string }> {
    return await this.post<{ alert_id: string; status: string }>(
      `/v1/analytics/alerts/${encodeURIComponent(alertId)}/resolve`,
      {}
    );
  }

  // ── OAuth Token Vault ──────────────────────────────────────────────────────

  /**
   * Stores an OAuth credential (access token + optional refresh token) in the
   * encrypted vault, bound to the given agent and user.
   */
  async vaultStore(req: VaultStoreRequest): Promise<VaultStoreResult> {
    const body: Record<string, unknown> = {
      agent_id: req.agentId,
      user_id: req.userId,
      provider: req.provider,
      access_token: req.accessToken,
    };
    if (req.refreshToken) body.refresh_token = req.refreshToken;
    if (req.scopes?.length) body.scopes = req.scopes;
    if (req.expiresIn) body.expires_in = req.expiresIn;
    const d = await this.post<{
      id: string; agent_id: string; user_id: string; provider: string;
      scopes: string[]; expires_at: string; created_at: string;
    }>("/v1/vault/store", body);
    return { id: d.id, agentId: d.agent_id, userId: d.user_id, provider: d.provider,
      scopes: d.scopes, expiresAt: d.expires_at, createdAt: d.created_at };
  }

  /**
   * Retrieves a stored access token for (agentId, userId, provider).
   * The vault transparently refreshes expiring tokens when a refresh token
   * and provider config are available.
   */
  async vaultGetToken(agentId: string, userId: string, provider: string): Promise<VaultTokenResult> {
    const params = new URLSearchParams({ agent_id: agentId, user_id: userId, provider });
    const d = await this.get<{
      agent_id: string; user_id: string; provider: string; access_token: string;
      scopes: string[]; expires_at: string; refreshed: boolean;
    }>(`/v1/vault/token?${params}`);
    return { agentId: d.agent_id, userId: d.user_id, provider: d.provider,
      accessToken: d.access_token, scopes: d.scopes, expiresAt: d.expires_at,
      refreshed: d.refreshed };
  }

  /**
   * Revokes and deletes a stored credential for (agentId, userId, provider).
   */
  async vaultRevoke(agentId: string, userId: string, provider: string): Promise<{ success: boolean }> {
    const params = new URLSearchParams({ agent_id: agentId, user_id: userId, provider });
    return await this.delete<{ success: boolean }>(`/v1/vault/credential?${params}`);
  }

  /**
   * Lists all stored credential summaries (no tokens exposed) for an agent.
   */
  async vaultList(agentId: string): Promise<VaultCredentialSummary[]> {
    const d = await this.get<{
      credentials: Array<{
        id: string; agent_id: string; user_id: string; provider: string;
        scopes: string[]; expires_at?: string; expired: boolean;
        created_at: string; updated_at: string;
      }>
    }>(`/v1/vault/list?agent_id=${encodeURIComponent(agentId)}`);
    return (d.credentials ?? []).map(c => ({
      id: c.id, agentId: c.agent_id, userId: c.user_id, provider: c.provider,
      scopes: c.scopes, expiresAt: c.expires_at, expired: c.expired,
      createdAt: c.created_at, updatedAt: c.updated_at,
    }));
  }

  /**
   * Returns the names of all OAuth providers configured in the engine vault.
   */
  async vaultProviders(): Promise<string[]> {
    const d = await this.get<{ providers: string[] }>("/v1/vault/providers");
    return d.providers ?? [];
  }

  // ── Agent Identity Registry ────────────────────────────────────────────────

  /**
   * Registers a new agent identity in Lelu's durable registry.
   * The returned `id` is stable across deployments and API key rotations.
   */
  async registerAgent(req: RegisterAgentRequest): Promise<RegisteredAgent> {
    const body: Record<string, unknown> = { name: req.name };
    if (req.description !== undefined) body.description = req.description;
    if (req.agentType !== undefined) body.agent_type = req.agentType;
    if (req.ownerEmail !== undefined) body.owner_email = req.ownerEmail;
    if (req.scopes !== undefined) body.scopes = req.scopes;
    if (req.metadata !== undefined) body.metadata = req.metadata;
    return toRegisteredAgent(await this.post<EngineRegisteredAgent>("/v1/agents", body));
  }

  /** Lists all registered agents, optionally filtered by tenant. */
  async listAgents(tenantId?: string): Promise<ListAgentsResult> {
    const path = tenantId
      ? `/v1/agents?tenant_id=${encodeURIComponent(tenantId)}`
      : "/v1/agents";
    const d = await this.get<{ agents: EngineRegisteredAgent[]; count: number }>(path);
    return { agents: d.agents.map(toRegisteredAgent), count: d.count };
  }

  /** Gets a single registered agent by its stable ID. */
  async getAgent(agentId: string): Promise<RegisteredAgent> {
    return toRegisteredAgent(
      await this.get<EngineRegisteredAgent>(`/v1/agents/${encodeURIComponent(agentId)}`)
    );
  }

  /**
   * Permanently revokes an agent identity — all future token issuances for
   * this agent will be rejected.
   */
  async revokeAgent(agentId: string): Promise<AgentStatusResult> {
    const d = await this.delete<{ agent_id: string; status: string }>(
      `/v1/agents/${encodeURIComponent(agentId)}`
    );
    return { agentId: d.agent_id, status: d.status as "revoked" };
  }

  /** Suspends an agent (reversible; use revokeAgent for permanent revocation). */
  async suspendAgent(agentId: string): Promise<AgentStatusResult> {
    const d = await this.post<{ agent_id: string; status: string }>(
      `/v1/agents/${encodeURIComponent(agentId)}/suspend`,
      {}
    );
    return { agentId: d.agent_id, status: d.status as "suspended" };
  }

  /**
   * Issues a short-lived OIDC-compatible RS256 JWT for a registered agent.
   * Third-party services can verify it offline via `/.well-known/jwks.json`.
   */
  async issueAgentToken(agentId: string): Promise<AgentWorkloadToken> {
    const d = await this.post<{
      token: string;
      agent_id: string;
      scopes: string[];
      expires_at: string;
      issued_at: string;
    }>(`/v1/agents/${encodeURIComponent(agentId)}/token`, {});
    return {
      token: d.token,
      agentId: d.agent_id,
      scopes: d.scopes,
      expiresAt: d.expires_at,
      issuedAt: d.issued_at,
    };
  }

  // ── MCP OAuth 2.1 ─────────────────────────────────────────────────────────

  /**
   * Dynamically registers an OAuth 2.1 client with Lelu's MCP authorization
   * server (RFC 7591). Returns client credentials for use in the token flow.
   */
  async registerOAuthClient(req: RegisterOAuthClientRequest): Promise<OAuthClient> {
    const body: Record<string, unknown> = {};
    if (req.clientName !== undefined) body.client_name = req.clientName;
    if (req.redirectUris !== undefined) body.redirect_uris = req.redirectUris;
    if (req.grantTypes !== undefined) body.grant_types = req.grantTypes;
    if (req.scope !== undefined) body.scope = req.scope;
    if (req.tokenEndpointAuthMethod !== undefined)
      body.token_endpoint_auth_method = req.tokenEndpointAuthMethod;

    const d = await this.post<{
      client_id: string;
      client_secret?: string;
      client_name: string;
      redirect_uris: string[];
      grant_types: string[];
      scope: string;
      token_endpoint_auth_method: string;
      client_id_issued_at: number;
    }>("/oauth/clients", body);

    return {
      clientId: d.client_id,
      clientSecret: d.client_secret,
      clientName: d.client_name,
      redirectUris: d.redirect_uris,
      grantTypes: d.grant_types,
      scope: d.scope,
      tokenEndpointAuthMethod: d.token_endpoint_auth_method,
      clientIdIssuedAt: d.client_id_issued_at,
    };
  }

  // ── NHI Discovery + ISPM ──────────────────────────────────────────────────

  /**
   * Returns all non-human identities (registered agents, shadow agents, OAuth
   * credentials) with OWASP NHI risk findings and scores, sorted by risk desc.
   */
  async listNHI(tenantId?: string): Promise<NHIListResult> {
    const path = tenantId
      ? `/v1/nhi/inventory?tenant_id=${encodeURIComponent(tenantId)}`
      : "/v1/nhi/inventory";
    const d = await this.get<{ nhis: NHIEntry[]; count: number }>(path);
    return { nhis: d.nhis ?? [], count: d.count };
  }

  /** Returns a single NHI by ID with full OWASP findings and remediation. */
  async getNHI(id: string): Promise<NHIEntry> {
    return this.get<NHIEntry>(`/v1/nhi/inventory/${encodeURIComponent(id)}`);
  }

  /** Returns the top-N highest-risk NHIs (default 10). */
  async getTopRisks(options: { tenantId?: string; limit?: number } = {}): Promise<NHITopRisksResult> {
    const params = new URLSearchParams();
    if (options.tenantId) params.set("tenant_id", options.tenantId);
    if (options.limit) params.set("limit", String(options.limit));
    const path = `/v1/nhi/risks${params.size ? "?" + params.toString() : ""}`;
    const d = await this.get<{ top_risks: NHIEntry[]; count: number }>(path);
    return { topRisks: d.top_risks ?? [], count: d.count };
  }

  /**
   * Triggers a full NHI scan across all data sources for a tenant.
   * Returns aggregate counts by type, status, risk level, and top risks.
   */
  async triggerNHIScan(tenantId?: string): Promise<NHIScanResult> {
    const path = tenantId
      ? `/v1/nhi/scan?tenant_id=${encodeURIComponent(tenantId)}`
      : "/v1/nhi/scan";
    const d = await this.post<{
      tenant_id: string;
      scanned_at: string;
      total_nhis: number;
      by_type: Record<string, number>;
      by_status: Record<string, number>;
      by_risk_level: Record<string, number>;
      top_risks: NHIEntry[];
      finding_counts: Record<string, number>;
    }>(path, {});
    return {
      tenantId: d.tenant_id,
      scannedAt: d.scanned_at,
      totalNhis: d.total_nhis,
      byType: d.by_type,
      byStatus: d.by_status,
      byRiskLevel: d.by_risk_level,
      topRisks: d.top_risks ?? [],
      findingCounts: d.finding_counts,
    };
  }

  /** Returns lightweight aggregate NHI counts without running full checks. */
  async getNHIStats(tenantId?: string): Promise<NHIStats> {
    const path = tenantId
      ? `/v1/nhi/stats?tenant_id=${encodeURIComponent(tenantId)}`
      : "/v1/nhi/stats";
    const d = await this.get<{
      tenant_id: string;
      total_nhis: number;
      by_type: Record<string, number>;
      by_status: Record<string, number>;
      by_risk_level: Record<string, number>;
      generated_at: string;
    }>(path);
    return {
      tenantId: d.tenant_id,
      totalNhis: d.total_nhis,
      byType: d.by_type,
      byStatus: d.by_status,
      byRiskLevel: d.by_risk_level,
      generatedAt: d.generated_at,
    };
  }

  // ── HTTP helpers ───────────────────────────────────────────────────────────

  private headers(contentType = "application/json"): Record<string, string> {
    const h: Record<string, string> = { "Content-Type": contentType };
    if (this.apiKey) h["Authorization"] = `Bearer ${this.apiKey}`;
    return h;
  }

  private networkError(method: string, path: string, err: unknown): AuthEngineError {
    const cleanPath = path.split("?")[0] ?? path;
    return new AuthEngineError(
      `${method} ${cleanPath} failed: ${err instanceof Error ? err.message : String(err)}`,
      undefined,
      err,
      { method, path: cleanPath },
    );
  }

  private async requestJson<T>(
    method: string,
    path: string,
    init: RequestInit,
    allowStatuses?: number[],
  ): Promise<T> {
    const ctrl = new AbortController();
    const timer = setTimeout(() => ctrl.abort(), this.timeoutMs);
    try {
      let res: Response;
      try {
        res = await fetch(`${this.baseUrl}${path}`, { ...init, method, signal: ctrl.signal });
      } catch (err) {
        throw this.networkError(method, path, err);
      }
      return this.parseResponse<T>(res, method, path, allowStatuses);
    } finally {
      clearTimeout(timer);
    }
  }

  private async post<T>(
    path: string,
    body: unknown,
    extraHeaders?: Record<string, string>,
    opts?: { allowStatuses?: number[] },
  ): Promise<T> {
    return this.requestJson<T>(
      "POST",
      path,
      { headers: { ...this.headers(), ...extraHeaders }, body: JSON.stringify(body) },
      opts?.allowStatuses,
    );
  }

  private async delete<T>(path: string): Promise<T> {
    return this.requestJson<T>("DELETE", path, { headers: this.headers() });
  }

  private async get<T>(path: string): Promise<T> {
    return this.requestJson<T>("GET", path, { headers: this.headers() });
  }

  /**
   * Reads a JSON response, or throws an AuthEngineError that says what went
   * wrong. A server that does not serve `path` (the hosted cloud does not
   * serve the review queue, for one) often answers with an HTML page; that
   * becomes a clear error naming the request and status rather than a JSON
   * SyntaxError.
   */
  private async parseResponse<T>(
    res: Response,
    method: string,
    path: string,
    allowStatuses: number[] = [],
  ): Promise<T> {
    const where = `${method} ${path.split("?")[0]}`;
    const read = await readJsonBody(res);
    if (!read.ok) {
      const contentType = read.contentType || "no content-type";
      throw new AuthEngineError(
        `${where} returned HTTP ${res.status} with a non-JSON body (${contentType}). ${MISSING_ENDPOINT_HINT}`,
        res.status,
        { contentType: read.contentType, bodyPreview: read.bodyPreview },
        {
          method,
          path: path.split("?")[0]!,
          ...(read.contentType ? { contentType: read.contentType } : {}),
          bodyPreview: read.bodyPreview,
        },
      );
    }
    const json = read.json;
    if (!res.ok && !allowStatuses.includes(res.status)) {
      const err = typeof json?.["error"] === "string" ? (json["error"] as string) : undefined;
      const info = { method, path: path.split("?")[0]! };
      if (res.status === 404 || res.status === 501) {
        throw new AuthEngineError(
          err ? `${where} returned HTTP ${res.status}: ${err}` : `${where} returned HTTP ${res.status}. ${MISSING_ENDPOINT_HINT}`,
          res.status,
          json,
          info,
        );
      }
      throw new AuthEngineError(err ?? "engine error", res.status, json, info);
    }
    return json as T;
  }
}
