import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import { StdioServerTransport } from "@modelcontextprotocol/sdk/server/stdio.js";
import { SSEServerTransport } from "@modelcontextprotocol/sdk/server/sse.js";
import * as http from "http";
import * as crypto from "crypto";
import { createRequire } from "module";
import type { Readable, Writable } from "stream";
import { z } from "zod";
import { describeFetchError } from "./local-engine.js";
import { EngineHttpError, engineStatusError, nonJsonError, readEngineBody } from "./engine-http.js";
import { isHostedCloud } from "./options.js";

// ─── Config ───────────────────────────────────────────────────────────────────

export interface LeluMcpConfig {
  /** Lelu Engine base URL. Default: http://localhost:8082 */
  engineUrl?: string;
  /** Lelu Engine API key */
  apiKey?: string;
  /** Request timeout in ms. Default: 10_000 */
  timeoutMs?: number;
  /**
   * Gives the engine to call, waiting for it if it is still starting. Asked
   * before every request and used instead of engineUrl and apiKey. A rejection
   * becomes the tool call's error, so it never reads as a decision.
   */
  resolveEngine?: () => Promise<{ engineUrl: string; apiKey?: string }>;
}

/** lelu-mcp's own version. package.json sits one level above both src/ and dist/. */
export const LELU_MCP_VERSION: string =
  (createRequire(import.meta.url)("../package.json") as { version: string }).version;

/** Ends every "couldn't ask the engine" error: the agent must not read one as a yes. */
export const NO_DECISION = "No decision was made, so do not treat the action as allowed.";

// ─── HTTP helper ──────────────────────────────────────────────────────────────

async function call<T>(
  method: "GET" | "POST" | "DELETE",
  baseUrl: string,
  apiKey: string | undefined,
  timeoutMs: number,
  path: string,
  body?: unknown
): Promise<T> {
  const ctrl = new AbortController();
  const timer = setTimeout(() => ctrl.abort(), timeoutMs);
  try {
    const headers: Record<string, string> = { "Content-Type": "application/json" };
    if (apiKey) headers["Authorization"] = `Bearer ${apiKey}`;
    let res: Response;
    try {
      res = await fetch(`${baseUrl}${path}`, {
        method,
        headers,
        body: body !== undefined ? JSON.stringify(body) : undefined,
        // The engine never redirects. Following one would let another server
        // answer the authorization.
        redirect: "error",
        signal: ctrl.signal,
      });
    } catch (err) {
      // Node says only "fetch failed"; say what failed and what it means.
      const why = ctrl.signal.aborted ? `no answer within ${timeoutMs}ms` : describeFetchError(err);
      throw new Error(`Could not reach the Lelu engine at ${baseUrl} (${why}). ${NO_DECISION}`);
    }
    const read = await readEngineBody(res);
    if (!read.ok) throw nonJsonError(method, path, res.status, read);
    const json = read.json;
    if (!res.ok) {
      throw engineStatusError(
        method,
        path,
        res.status,
        json,
        (error) => `Lelu Engine error ${res.status}: ${error ?? JSON.stringify(json)}`,
      );
    }
    return json as T;
  } finally {
    clearTimeout(timer);
  }
}

// ─── Consistency signal ───────────────────────────────────────────────────────

/** The lelu_agent_authorize `consistency` parameter. */
export interface ConsistencyParam {
  samples?: number;
  agreeing?: number;
  verifier_score?: number;
}

/**
 * Builds the engine's confidence_signal from the `consistency` parameter: a
 * lower-assurance signal for models without log-probs, such as Claude
 * (#378). The provider is left out because the MCP server does not know
 * which model the client runs; the engine accepts that for consistency.
 */
export function consistencySignal(c: ConsistencyParam): Record<string, unknown> {
  if (c.verifier_score !== undefined) {
    return { consistency: { method: "verifier", score: c.verifier_score } };
  }
  return { consistency: { method: "self_consistency", samples: c.samples, agreeing: c.agreeing } };
}

/**
 * An engine older than 0.4.10 doesn't know the consistency signal and answers
 * 400 `unsupported confidence provider ""`, which tells the agent nothing.
 */
export function consistencyUnsupported(err: unknown, hosted: boolean): Error | undefined {
  if (!(err instanceof EngineHttpError) || err.status !== 400) return undefined;
  if (!err.message.includes('unsupported confidence provider ""')) return undefined;
  return new Error(
    `This Lelu engine does not support the consistency signal (added in engine 0.4.10). ${NO_DECISION} ` +
    (hosted
      ? "The hosted cloud has not been updated yet; until then only a caller with provider log-probs can be allowed there."
      : "Update the engine, or call again without consistency."),
  );
}

// ─── Agent decision formatting ────────────────────────────────────────────────

/** Subset of the engine's /v1/agent/authorize response that the tool surfaces. */
export interface EngineAgentDecision {
  allowed: boolean;
  reason: string;
  guidance?: string;
  trace_id: string;
  requires_human_review: boolean;
  confidence_used: number;
  provider_signal_present?: boolean;
  /** "logprobs", "consistency", "self_reported" or "none" (#378). Absent from older engines. */
  confidence_source?: string;
  downgraded_scope?: string;
  review_id?: string;
  /** Current engines: the safe alternative, sent with allowed=false. */
  redirect?: { tool?: string; args?: Record<string, unknown> };
  /** Older engines: compute=true plus safe_tool/safe_args, sent with allowed=true. */
  compute?: boolean;
  safe_tool?: string;
  safe_args?: Record<string, unknown>;
}

export type AgentDecisionStatus = "ALLOWED" | "DENIED" | "REQUIRES_HUMAN_REVIEW" | "COMPUTE";

export function agentDecisionStatus(d: EngineAgentDecision): AgentDecisionStatus {
  if (d.requires_human_review) return "REQUIRES_HUMAN_REVIEW";
  // Checked before `allowed`: the engine reports a compute redirect as
  // allowed=true, and an agent that only reads the status must not run the
  // original action when policy asked for the safe alternative.
  if (d.redirect || d.compute) return "COMPUTE";
  // Only the boolean true: "false" and 1 are truthy too.
  return d.allowed === true ? "ALLOWED" : "DENIED";
}

/** Shapes the engine response for the agent, keeping every field it can act on. */
export function formatAgentDecision(d: EngineAgentDecision): Record<string, unknown> {
  const status = agentDecisionStatus(d);
  return {
    status,
    // Derived from status so an older engine's legacy compute redirect
    // (allowed: true, compute: true) never reports allowed: true to an agent
    // that only checks `allowed`.
    allowed:               status === "ALLOWED",
    requires_human_review: d.requires_human_review,
    reason:                d.reason,
    ...(d.guidance ? { guidance: d.guidance, next_step: `Do this instead: ${d.guidance}` } : {}),
    // Handle for lelu_get_review. trace_id identifies the audit record only.
    ...(d.review_id ? { review_id: d.review_id } : {}),
    ...(d.redirect || d.compute
      ? {
          compute:   true,
          safe_tool: d.redirect ? d.redirect.tool : d.safe_tool,
          safe_args: (d.redirect ? d.redirect.args : d.safe_args) ?? {},
        }
      : {}),
    trace_id:              d.trace_id,
    confidence_used:       d.confidence_used,
    // false whenever this decision relied on a self-reported confidence
    // number (or none at all) rather than a submitted provider signal — see
    // the `confidence` param description. Not a claim the signal was
    // confirmed against the provider itself, only that one was submitted and
    // well-formed.
    provider_signal_present: d.provider_signal_present ?? false,
    // "consistency" marks a lower-assurance signal the engine gated against
    // its own, stricter thresholds (#378).
    ...(d.confidence_source ? { confidence_source: d.confidence_source } : {}),
    ...(d.downgraded_scope ? { downgraded_scope: d.downgraded_scope } : {}),
  };
}

/**
 * What an agent should do with a review in `status`. Without this, an agent
 * told "approved" tends to call lelu_agent_authorize again, which opens a
 * second review for the action a person just approved.
 */
export function reviewNextStep(status: string): string | undefined {
  switch (status) {
    case "pending":
      return "Wait for a person to decide, then call lelu_get_review again. Do not run the action yet.";
    case "approved":
      return "Run exactly this action, once, with the same resource and arguments. Do not call lelu_agent_authorize " +
        "for it again: that opens a new review. Anything different needs its own authorization.";
    case "denied":
      return "Do not run the action.";
    case "expired":
      return "Nobody decided in time. Do not run the action; to ask again, call lelu_agent_authorize.";
    default:
      return undefined;
  }
}

/**
 * Picks the token ID from lelu_revoke_token's arguments. `token_id` is the
 * name lelu_mint_token returns; `tokenId` is the older name, still accepted.
 */
export function resolveTokenIdArg(args: { token_id?: string; tokenId?: string }): string {
  if (args.token_id && args.tokenId && args.token_id !== args.tokenId) {
    throw new Error("token_id and tokenId were both given with different values; pass only token_id.");
  }
  const id = args.token_id ?? args.tokenId;
  if (!id) throw new Error("token_id is required: pass the token_id returned by lelu_mint_token.");
  return id;
}

// ─── Server factory ───────────────────────────────────────────────────────────

export function createLeluMcpServer(cfg: LeluMcpConfig = {}): McpServer {
  const baseUrl  = (cfg.engineUrl  ?? process.env["LELU_ENGINE_URL"] ?? "http://localhost:8082").replace(/\/$/, "");
  const apiKey   = cfg.apiKey      ?? process.env["LELU_API_KEY"];
  const timeout  = cfg.timeoutMs   ?? 10_000;

  const request = async <T>(method: "GET" | "POST" | "DELETE", path: string, body?: unknown): Promise<T> => {
    const engine = cfg.resolveEngine ? await cfg.resolveEngine() : { engineUrl: baseUrl, apiKey };
    return call<T>(method, engine.engineUrl, engine.apiKey, timeout, path, body);
  };
  // The hosted cloud serves authorize and reviews, not the rest of the engine
  // API, so the other tools would only ever fail there.
  const hosted = !cfg.resolveEngine && isHostedCloud(baseUrl);
  const post = <T>(path: string, body: unknown) => request<T>("POST", path, body);
  const get = <T>(path: string) => request<T>("GET", path);
  const del = <T>(path: string) => request<T>("DELETE", path);

  // ── MCP Server ──────────────────────────────────────────────────────────────

  const server = new McpServer({
    name:    "lelu",
    version: LELU_MCP_VERSION,
  });

  // ── Tool: agent_authorize ──────────────────────────────────────────────────
  server.tool(
    "lelu_agent_authorize",
    "Ask the Lelu Engine whether an AI agent is allowed to perform an action. " +
    "Lelu evaluates the action against your policy using behavioral signals. " +
    "In production, confidence comes from a submitted provider signal (logprobs/entropy), never agent self-reports. " +
    "Returns status ALLOWED | DENIED | REQUIRES_HUMAN_REVIEW | COMPUTE. On REQUIRES_HUMAN_REVIEW the result " +
    "carries review_id: check it with lelu_get_review, and do not ask again here for the same action: " +
    "while it is pending you get the same review back, and after a decision a new one is opened. On COMPUTE, do not run the original action: run safe_tool " +
    "with safe_args instead (a sandboxed alternative chosen by policy)." +
    (hosted
      ? " This engine is the hosted cloud: it denies a call without a confidence signal and ignores `confidence`, so send `consistency`."
      : ""),
    {
      actor:     z.string().describe("The agent or bot performing the action, e.g. 'invoice_bot'"),
      action:    z.string().describe("The action being requested, e.g. 'delete_records'"),
      resource:  z.string().optional().describe("Optional resource the action targets, e.g. 'invoice:42'"),
      actingFor: z.string().optional().describe("User ID the agent is acting on behalf of"),
      scope:     z.string().optional().describe("Requested permission scope, e.g. 'read:invoices'"),
      confidence: z.number().min(0).max(1).optional().describe(
        "Self-reported confidence (0–1) that this action is correct. Dev-mode only: honored when " +
        "the engine runs with CONFIDENCE_ALLOW_UNVERIFIED=true (the zero-config local default). " +
        "Production engines require a submitted provider signal instead; when omitted, the engine's " +
        "CONFIDENCE_MISSING_MODE decides (local default: an action a policy allow rule names is allowed " +
        "unless it is high-risk; anything else goes to human review)."
      ),
      consistency: z.union([
        z.object({
          samples:  z.number().int().min(1),
          agreeing: z.number().int().min(0),
        }).strict().refine((c) => c.agreeing <= c.samples, "agreeing cannot exceed samples"),
        z.object({ verifier_score: z.number().min(0).max(1) }).strict(),
      ]).optional().describe(
        "Lower-assurance confidence for models without log-probs (such as Claude). Either " +
        "{samples, agreeing}: you sampled the next tool call `samples` times (at least 3) and " +
        "`agreeing` of them proposed this same call; or {verifier_score}: a separate verifier " +
        "model's 0–1 score for this call. The engine gates it against stricter thresholds than " +
        "log-probs and reports confidence_source: \"consistency\". Report real counts only."
      ),
    },
    async ({ actor, action, resource, actingFor, scope, confidence, consistency }) => {
      const decide = () => post<EngineAgentDecision>("/v1/agent/authorize", {
        actor,
        action,
        // Engine expects resource as a string map, not a bare string.
        ...(resource ? { resource: { id: resource } } : {}),
        acting_for: actingFor,
        scope,
        ...(confidence !== undefined ? { confidence } : {}),
        ...(consistency ? { confidence_signal: consistencySignal(consistency) } : {}),
      });
      const data = await decide().catch((err: unknown) => {
        throw (consistency && consistencyUnsupported(err, hosted)) || err;
      });

      return {
        content: [
          { type: "text" as const, text: JSON.stringify(formatAgentDecision(data), null, 2) },
        ],
      };
    }
  );

  // ── Tool: get_review ───────────────────────────────────────────────────────
  // Read-only on purpose: an agent may check whether a human has decided, but
  // must never be able to resolve its own review from the same MCP session.
  server.tool(
    "lelu_get_review",
    "Look up a human-review item by the review_id returned from lelu_agent_authorize. " +
    "Returns its status (pending | approved | denied | expired), the resource, args and scope the reviewer is shown and the approval binds, " +
    "and, once resolved, who resolved it and their note. " +
    "next_step says what to do with that status. " +
    "Read-only: reviews are resolved by a human, not by the agent.",
    {
      // snake_case on purpose: it is the same name lelu_agent_authorize returns
      // and this description uses, so a model can pass the value straight back.
      review_id: z.string().describe("The review_id returned by lelu_agent_authorize"),
    },
    async ({ review_id: reviewId }) => {
      const item = await get<{
        id: string;
        actor: string;
        action: string;
        status: string;
        reason?: string;
        resource?: Record<string, string>;
        args?: Record<string, unknown>;
        scope?: string;
        args_truncated?: boolean;
        args_redacted?: boolean;
        enqueued_at?: string;
        resolved_at?: string;
        resolved_by?: string;
        resolution_note?: string;
      }>(`/v1/queue/${encodeURIComponent(reviewId)}`);

      return {
        content: [
          {
            type: "text" as const,
            text: JSON.stringify(
              {
                review_id:       item.id,
                status:          item.status,
                actor:           item.actor,
                action:          item.action,
                reason:          item.reason,
                ...(item.resource && Object.keys(item.resource).length > 0 ? { resource: item.resource } : {}),
                // What the approval binds: redeem must repeat exactly these.
                ...(item.args !== undefined ? { args: item.args } : {}),
                ...(item.scope ? { scope: item.scope } : {}),
                ...(item.args_truncated ? { args_truncated: true } : {}),
                ...(item.args_redacted ? { args_redacted: true } : {}),
                enqueued_at:     item.enqueued_at,
                ...(item.resolved_at     ? { resolved_at: item.resolved_at } : {}),
                ...(item.resolved_by     ? { resolved_by: item.resolved_by } : {}),
                ...(item.resolution_note ? { resolution_note: item.resolution_note } : {}),
                ...(reviewNextStep(item.status) ? { next_step: reviewNextStep(item.status) } : {}),
              },
              null,
              2
            ),
          },
        ],
      };
    }
  );

  if (!hosted) {
  // ── Tool: authorize (human) ────────────────────────────────────────────────
  server.tool(
    "lelu_authorize",
    "Check whether a human user is permitted to perform an action. " +
    "Use lelu_agent_authorize instead when the actor is an AI agent.",
    {
      userId:   z.string().describe("The user performing the action"),
      action:   z.string().describe("The action being requested"),
      resource: z.string().optional().describe("Optional resource identifier"),
    },
    async ({ userId, action, resource }) => {
      const data = await post<{
        allowed: boolean;
        reason: string;
        trace_id: string;
      }>("/v1/authorize", {
        user_id: userId,
        action,
        ...(resource ? { resource: { id: resource } } : {}),
      });

      return {
        content: [
          {
            type: "text" as const,
            text: JSON.stringify(
              {
                allowed:  data.allowed === true,
                reason:   data.reason,
                trace_id: data.trace_id,
              },
              null,
              2
            ),
          },
        ],
      };
    }
  );

  // ── Tool: mint_token ───────────────────────────────────────────────────────
  server.tool(
    "lelu_mint_token",
    "Mint a short-lived scoped JWT for an AI agent. The token expires after ttlSeconds (default 60 s). " +
    "Use this when you need to grant an agent temporary credentials for a specific scope rather than calling authorize on every action.",
    {
      scope:      z.string().describe("Permission scope to grant, e.g. 'read:invoices write:comments'"),
      actingFor:  z.string().optional().describe("User ID the agent is acting on behalf of"),
      ttlSeconds: z.number().int().min(1).max(3600).default(60).describe("Token lifetime in seconds (default 60, max 3600)"),
    },
    async ({ scope, actingFor, ttlSeconds }) => {
      const data = await post<{
        token: string;
        token_id: string;
        expires_at: number;
      }>("/v1/tokens/mint", {
        scope,
        acting_for: actingFor,
        ttl_seconds: ttlSeconds,
      });

      return {
        content: [
          {
            type: "text" as const,
            text: JSON.stringify(
              {
                token:      data.token,
                token_id:   data.token_id,
                expires_at: new Date(data.expires_at * 1000).toISOString(),
              },
              null,
              2
            ),
          },
        ],
      };
    }
  );

  // ── Tool: revoke_token ─────────────────────────────────────────────────────
  server.tool(
    "lelu_revoke_token",
    "Immediately revoke a JIT token by the token_id lelu_mint_token returned. " +
    "Use this when a task is complete or when suspicious activity is detected.",
    {
      // snake_case on purpose: lelu_mint_token returns "token_id", so a model
      // passing the value straight back must not fail input validation.
      // "tokenId" was the original name and stays accepted for existing callers.
      token_id: z.string().min(1).optional().describe("The token_id returned by lelu_mint_token"),
      tokenId:  z.string().min(1).optional().describe("Deprecated alias for token_id"),
    },
    async (args) => {
      const tokenId = resolveTokenIdArg(args);
      const data = await del<{ success: boolean }>(`/v1/tokens/${encodeURIComponent(tokenId)}`);

      return {
        content: [
          {
            type: "text" as const,
            text: JSON.stringify({ success: data.success }, null, 2),
          },
        ],
      };
    }
  );

  }

  // ── Tool: health ───────────────────────────────────────────────────────────
  server.tool(
    "lelu_health",
    "Check whether the Lelu Engine is reachable and healthy. Returns the engine status and version, and whether it accepts the configured API key.",
    {},
    async () => {
      const data = await get<{ status: string; version?: string }>("/healthz");
      // /healthz is open, so it says nothing about the key. Looking up a review
      // that can't exist does: the engine checks the key first, then answers 404.
      const authenticated = await get("/v1/queue/lelu-health-check").then(
        () => true,
        (err: unknown) => {
          if (!(err instanceof EngineHttpError)) return undefined;
          // A 404 that isn't JSON comes from a server without this route.
          if (err.status === 404) return err.contentType === undefined ? true : undefined;
          return err.status === 401 ? false : undefined;
        },
      );

      return {
        content: [
          {
            type: "text" as const,
            text: JSON.stringify(
              {
                healthy: data.status === "ok",
                status: data.status,
                version: data.version,
                ...(authenticated !== undefined ? { authenticated } : {}),
                ...(authenticated === false
                  ? { problem: "The engine is running but rejects this API key, so every authorization will fail. Check LELU_API_KEY." }
                  : {}),
              },
              null,
              2
            ),
          },
        ],
      };
    }
  );

  return server;
}

// ─── Stdio runner ─────────────────────────────────────────────────────────────

export interface StdioStreams {
  /** Defaults to process.stdin. */
  stdin?: Readable;
  /** Defaults to process.stdout. */
  stdout?: Writable;
}

/**
 * Serves MCP over stdio and resolves once the client closes stdin (end of
 * input), after closing the server.
 *
 * The SDK's stdio transport does not react to end of input on its own, so a
 * client that exited or closed the pipe used to leave this process, and the
 * local engine it spawned, running until something sent SIGTERM. Callers
 * should shut down when this resolves; the CLI stops the engine and exits.
 *
 * Resolves with how many requests the client made.
 */
export async function runStdio(cfg?: LeluMcpConfig, streams: StdioStreams = {}): Promise<{ requests: number }> {
  const stdin  = streams.stdin  ?? process.stdin;
  const stdout = streams.stdout ?? process.stdout;
  const ended = new Promise<void>((resolve) => {
    if (stdin.readableEnded || stdin.destroyed) return resolve();
    stdin.once("end", resolve);
    stdin.once("close", resolve);
  });

  const server    = createLeluMcpServer(cfg);
  const transport = new StdioServerTransport(stdin, stdout);
  await server.connect(transport);

  // Count requests still being answered, so that a client which writes its
  // last request and then closes stdin (e.g. `echo ... | lelu-mcp`) still
  // gets the response before shutdown.
  let pending = 0;
  let requests = 0;
  let onIdle: (() => void) | undefined;
  const isRequest = (m: object) => "method" in m && "id" in m;
  const isResponse = (m: object) => "id" in m && ("result" in m || "error" in m);
  const onmessage = transport.onmessage;
  transport.onmessage = (message, ...rest) => {
    if (isRequest(message)) { pending++; requests++; }
    onmessage?.(message, ...rest);
  };
  const send = transport.send.bind(transport);
  transport.send = async (message, ...rest) => {
    try {
      return await send(message, ...rest);
    } finally {
      if (isResponse(message) && pending > 0 && --pending === 0) onIdle?.();
    }
  };

  await ended;
  if (pending > 0) {
    // With resolveEngine, a call may wait once for the engine and once for its answer.
    const graceMs = (cfg?.timeoutMs ?? 10_000) * (cfg?.resolveEngine ? 2 : 1) + 2_000;
    await new Promise<void>((resolve) => {
      const timer = setTimeout(resolve, graceMs);
      onIdle = () => { clearTimeout(timer); resolve(); };
    });
  }
  await server.close();
  return { requests };
}

// ─── HTTP/SSE runner ──────────────────────────────────────────────────────────

/**
 * Constant-time string comparison, so a wrong token cannot be discovered a
 * character at a time from response timing.
 */
function safeEqual(a: string, b: string): boolean {
  const ab = Buffer.from(a, "utf8");
  const bb = Buffer.from(b, "utf8");
  // timingSafeEqual requires equal lengths; hash first so that length itself
  // is not the thing being compared.
  const ah = crypto.createHash("sha256").update(ab).digest();
  const bh = crypto.createHash("sha256").update(bb).digest();
  return crypto.timingSafeEqual(ah, bh);
}

/**
 * Runs the MCP server over HTTP/SSE.
 *
 * This process holds LELU_API_KEY and authenticates to the engine on its
 * caller's behalf, so every tool it exposes — including `lelu_mint_token`,
 * which mints real signed agent tokens — is reachable by whoever can reach
 * this port. Listening without checking a credential therefore made this an
 * unauthenticated proxy onto the authenticated engine API: anyone who could
 * reach the host could list the tools and mint tokens with no credential of
 * their own.
 *
 * MCP_AUTH_TOKEN is required for that reason, and startup fails without it
 * rather than falling back to open. The bind address also defaults to
 * loopback: a deployment that wants this reachable from elsewhere should say
 * so deliberately via MCP_BIND_ADDR.
 *
 * The stdio transport is unaffected — there the peer is the process that
 * spawned this one, which is a different trust situation entirely.
 */
export async function runHttp(cfg?: LeluMcpConfig, port = 3001): Promise<void> {
  // A Map, not an object: the session id comes from the URL, and "constructor"
  // would find an inherited property.
  const transports = new Map<string, SSEServerTransport>();

  const authToken = (process.env["MCP_AUTH_TOKEN"] ?? "").trim();
  if (!authToken) {
    throw new Error(
      "[lelu-mcp] MCP_AUTH_TOKEN is required for the HTTP/SSE transport. " +
      "This server holds the engine's API key and mints agent tokens on behalf of its callers, " +
      "so an unauthenticated listener hands those capabilities to anyone who can reach the port. " +
      "Set MCP_AUTH_TOKEN to a strong secret, or use the stdio transport (--transport stdio)."
    );
  }
  if (authToken.length < 16) {
    throw new Error("[lelu-mcp] MCP_AUTH_TOKEN must be at least 16 characters.");
  }

  const bindAddr = process.env["MCP_BIND_ADDR"] ?? "127.0.0.1";

  /** Extracts the presented bearer token from the request. */
  const presentedToken = (req: http.IncomingMessage): string => {
    const header = req.headers["authorization"];
    if (typeof header === "string" && header.startsWith("Bearer ")) {
      return header.slice("Bearer ".length).trim();
    }
    const alt = req.headers["x-lelu-mcp-token"];
    return typeof alt === "string" ? alt.trim() : "";
  };

  const handle = async (req: http.IncomingMessage, res: http.ServerResponse): Promise<void> => {
    // CORS. Credentials are never reflected and the allowed origin stays
    // wildcard only because no cookie or credentialed request is involved —
    // authentication here is an explicit header the caller must supply.
    res.setHeader("Access-Control-Allow-Origin", "*");
    res.setHeader("Access-Control-Allow-Methods", "GET, POST, OPTIONS");
    res.setHeader("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Lelu-MCP-Token");
    if (req.method === "OPTIONS") { res.writeHead(204); res.end(); return; }

    // Health probe (used by Docker healthcheck). Deliberately unauthenticated
    // and deliberately says nothing beyond liveness.
    if (req.url === "/healthz" && req.method === "GET") {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ status: "ok", service: "lelu-mcp" }));
      return;
    }

    // Everything below this line reaches the engine under LELU_API_KEY.
    const token = presentedToken(req);
    if (!token || !safeEqual(token, authToken)) {
      res.writeHead(401, {
        "Content-Type": "application/json",
        "WWW-Authenticate": 'Bearer realm="lelu-mcp"',
      });
      res.end(JSON.stringify({ error: "unauthorized" }));
      return;
    }

    // SSE endpoint — agent opens GET /sse to establish a session
    if (req.url === "/sse" && req.method === "GET") {
      const server    = createLeluMcpServer(cfg);
      const transport = new SSEServerTransport("/messages", res);
      transports.set(transport.sessionId, transport);
      res.on("close", () => { transports.delete(transport.sessionId); });
      await server.connect(transport);
      return;
    }

    // Messages endpoint — agent POSTs to /messages?sessionId=<id>
    if (req.url?.startsWith("/messages") && req.method === "POST") {
      const sessionId = new URL(req.url, "http://x").searchParams.get("sessionId") ?? "";
      const transport = transports.get(sessionId);
      if (!transport) {
        res.writeHead(404, { "Content-Type": "application/json" });
        res.end(JSON.stringify({ error: "session not found" }));
        return;
      }
      await transport.handlePostMessage(req, res);
      return;
    }

    res.writeHead(404);
    res.end();
  };

  const httpServer = http.createServer((req, res) => {
    // An unhandled rejection would end the process, and every session with it.
    handle(req, res).catch((err) => {
      console.error(`[lelu-mcp] HTTP request failed: ${err instanceof Error ? err.message : String(err)}`);
      if (res.headersSent) { res.end(); return; }
      res.writeHead(500, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ error: "internal error" }));
    });
  });

  await new Promise<void>((resolve) => httpServer.listen(port, bindAddr, resolve));
  console.error(`[lelu-mcp] HTTP/SSE server listening on http://${bindAddr}:${port}`);
  console.error(`[lelu-mcp]   SSE endpoint  : GET  /sse            (requires Authorization: Bearer <MCP_AUTH_TOKEN>)`);
  console.error(`[lelu-mcp]   Post endpoint : POST /messages?sessionId=<id>  (same)`);
  console.error(`[lelu-mcp]   Health check  : GET  /healthz        (open)`);
  if (bindAddr === "0.0.0.0") {
    console.error(`[lelu-mcp] WARNING: bound to 0.0.0.0 — this port fronts the engine's API key. Ensure MCP_AUTH_TOKEN is strong and the port is firewalled.`);
  }

  // Keep alive
  await new Promise<void>((_, reject) => httpServer.on("error", reject));
}
