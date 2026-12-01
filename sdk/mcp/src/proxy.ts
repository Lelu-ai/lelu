/**
 * lelu-mcp proxy: an enforcing MCP proxy.
 *
 * The proxy sits between an MCP host (Claude Code, Cursor, Claude Desktop) and
 * a real MCP server. The host talks to the proxy as if it were the server; the
 * proxy starts the server as a child process and forwards everything to it,
 * except that every tools/call is authorized by the Lelu engine first:
 *
 *   allow         → forwarded to the server
 *   deny          → not forwarded; the host gets an error result with the reason
 *   human_review  → held until a person approves or denies the review, then the
 *                   approval is redeemed against the exact same call before it
 *                   is forwarded (an approval for one call can't run another)
 *   compute       → the original tool is not called; the redirect's tool runs
 *                   with the redirect's arguments instead
 *
 * Unlike the lelu_agent_authorize tool, this does not depend on the model
 * choosing to ask: the model never reaches the server except through the
 * proxy. Anything that goes wrong (the engine is unreachable, a review times
 * out, a redirect names a tool the server doesn't offer) fails closed.
 *
 * Only tools/call is gated. Resources and prompts are passed through
 * unchanged.
 */

import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { StdioClientTransport } from "@modelcontextprotocol/sdk/client/stdio.js";
import { Server } from "@modelcontextprotocol/sdk/server/index.js";
import { StdioServerTransport } from "@modelcontextprotocol/sdk/server/stdio.js";
import {
  CallToolRequestSchema,
  GetPromptRequestSchema,
  ListPromptsRequestSchema,
  ListResourcesRequestSchema,
  ListResourceTemplatesRequestSchema,
  ListToolsRequestSchema,
  ReadResourceRequestSchema,
  ToolListChangedNotificationSchema,
  type CallToolResult,
  type ServerCapabilities,
  type Tool,
} from "@modelcontextprotocol/sdk/types.js";

// ─── Engine client ────────────────────────────────────────────────────────────

/** The body the proxy sends to /v1/agent/authorize and, unchanged, to /redeem. */
export interface ProxyAuthorizeBody {
  actor: string;
  action: string;
  args: Record<string, unknown>;
  confidence?: number;
  mcp_tool: {
    server: string;
    name: string;
    title?: string;
    description?: string;
    inputSchema?: Record<string, unknown>;
    outputSchema?: Record<string, unknown>;
    annotations?: Record<string, unknown>;
  };
}

/** The fields of the engine's authorize response the proxy acts on. */
export interface ProxyEngineDecision {
  allowed: boolean;
  reason: string;
  trace_id?: string;
  requires_human_review: boolean;
  review_id?: string;
  redirect?: { tool?: string; args?: Record<string, unknown> };
  /** Older engines: compute/safe_tool/safe_args, sent with allowed=true. */
  compute?: boolean;
  safe_tool?: string;
  safe_args?: Record<string, unknown>;
  shadow_mode?: boolean;
}

export interface ReviewState {
  status: string; // pending | approved | denied | expired
  resolution_note?: string;
}

export interface ProxyEngine {
  authorize(body: ProxyAuthorizeBody): Promise<ProxyEngineDecision>;
  /** Long-polls a review; returns its state when resolved or when the wait ends. */
  waitReview(reviewId: string, timeoutMs: number, signal?: AbortSignal): Promise<ReviewState>;
  redeem(reviewId: string, body: ProxyAuthorizeBody): Promise<{ allowed: boolean; reason: string }>;
}

export function httpEngine(engineUrl: string, apiKey: string | undefined, timeoutMs: number): ProxyEngine {
  const base = engineUrl.replace(/\/+$/, "");
  async function request(method: "GET" | "POST", path: string, body: unknown, ms: number, signal?: AbortSignal) {
    const ctrl = new AbortController();
    const timer = setTimeout(() => ctrl.abort(), ms);
    const onAbort = () => ctrl.abort();
    signal?.addEventListener("abort", onAbort);
    try {
      const headers: Record<string, string> = { "Content-Type": "application/json" };
      if (apiKey) headers["Authorization"] = `Bearer ${apiKey}`;
      const res = await fetch(`${base}${path}`, {
        method,
        headers,
        body: body === undefined ? undefined : JSON.stringify(body),
        signal: ctrl.signal,
      });
      const json = (await res.json().catch(() => ({}))) as Record<string, unknown>;
      return { status: res.status, json };
    } finally {
      clearTimeout(timer);
      signal?.removeEventListener("abort", onAbort);
    }
  }
  return {
    async authorize(body) {
      const { status, json } = await request("POST", "/v1/agent/authorize", body, timeoutMs);
      if (status !== 200) throw new Error(`engine returned ${status}: ${String(json["error"] ?? "")}`);
      return json as unknown as ProxyEngineDecision;
    },
    async waitReview(reviewId, waitMs, signal) {
      const path = `/v1/queue/${encodeURIComponent(reviewId)}/wait?timeout_ms=${Math.max(1, Math.round(waitMs))}`;
      // 200 = resolved, 408 = still pending when the wait ended.
      const { status, json } = await request("GET", path, undefined, waitMs + timeoutMs, signal);
      if (status !== 200 && status !== 408) throw new Error(`engine returned ${status}: ${String(json["error"] ?? "")}`);
      return { status: String(json["status"] ?? "pending"), resolution_note: json["resolution_note"] as string | undefined };
    },
    async redeem(reviewId, body) {
      const { status, json } = await request("POST", `/v1/queue/${encodeURIComponent(reviewId)}/redeem`, body, timeoutMs);
      if (status !== 200 && status !== 403) throw new Error(`engine returned ${status}: ${String(json["error"] ?? "")}`);
      return { allowed: json["allowed"] === true, reason: String(json["reason"] ?? "") };
    },
  };
}

// ─── The gate ─────────────────────────────────────────────────────────────────

/** What the gate needs from the upstream MCP server. */
export interface UpstreamTools {
  /** The server's definition of a tool, or undefined if it doesn't offer one by that name. */
  toolDefinition(name: string): Promise<Tool | undefined>;
  callTool(name: string, args: Record<string, unknown>, signal?: AbortSignal): Promise<CallToolResult>;
}

export interface GateOptions {
  actor: string;
  /** Name the engine pins tool definitions under (mcp_tool.server). */
  serverName: string;
  /**
   * Confidence reported to the engine. The proxy has no model signal; the
   * default of 1 lets policy and the risk model decide. undefined sends none,
   * so the engine's missing-signal mode decides.
   */
  confidence?: number;
  /** How long to hold a call waiting for a human. */
  reviewTimeoutMs: number;
  log?: (msg: string) => void;
  /** Called about every wait slice while a call is held for review. */
  onWaiting?: (reviewId: string, elapsedMs: number) => void;
}

function blocked(tool: string, reason: string, traceId?: string): CallToolResult {
  return {
    isError: true,
    content: [{
      type: "text",
      text: `Lelu blocked the call to "${tool}": ${reason}${traceId ? ` (trace_id ${traceId})` : ""}`,
    }],
  };
}

export function authorizeBody(def: Tool, args: Record<string, unknown>, opts: GateOptions): ProxyAuthorizeBody {
  return {
    actor: opts.actor,
    action: def.name,
    args,
    ...(opts.confidence !== undefined ? { confidence: opts.confidence } : {}),
    mcp_tool: {
      server: opts.serverName,
      name: def.name,
      ...(def.title !== undefined ? { title: def.title } : {}),
      ...(def.description !== undefined ? { description: def.description } : {}),
      ...(def.inputSchema !== undefined ? { inputSchema: def.inputSchema as Record<string, unknown> } : {}),
      ...(def.outputSchema !== undefined ? { outputSchema: def.outputSchema as Record<string, unknown> } : {}),
      ...(def.annotations !== undefined ? { annotations: def.annotations as Record<string, unknown> } : {}),
    },
  };
}

/** Holds a call until its review is resolved, the review timeout passes, or the host cancels. */
async function waitForVerdict(
  engine: ProxyEngine,
  reviewId: string,
  opts: GateOptions,
  signal?: AbortSignal,
): Promise<ReviewState> {
  const started = Date.now();
  const deadline = started + opts.reviewTimeoutMs;
  for (;;) {
    if (signal?.aborted) return { status: "cancelled" };
    const remaining = deadline - Date.now();
    if (remaining <= 0) return { status: "timeout" };
    opts.onWaiting?.(reviewId, Date.now() - started);
    const state = await engine.waitReview(reviewId, Math.min(30_000, remaining), signal);
    if (state.status !== "pending") return state;
  }
}

/**
 * Authorizes one tools/call and, if the engine permits it, performs it.
 * Every failure path returns an error result instead of calling the tool.
 */
export async function gateToolCall(
  name: string,
  rawArgs: Record<string, unknown> | undefined,
  engine: ProxyEngine,
  upstream: UpstreamTools,
  opts: GateOptions,
  signal?: AbortSignal,
): Promise<CallToolResult> {
  const log = opts.log ?? (() => {});
  const args = rawArgs ?? {};

  // Only forward calls to tools the server actually lists, so the engine
  // always sees (and pins) the definition the call is made against.
  const def = await upstream.toolDefinition(name);
  if (!def) return blocked(name, "the server does not offer a tool by that name");

  const body = authorizeBody(def, args, opts);
  let d: ProxyEngineDecision;
  try {
    d = await engine.authorize(body);
  } catch (err) {
    log(`authorize ${name} failed: ${err instanceof Error ? err.message : err}; failing closed`);
    return blocked(name, "the Lelu engine could not be reached, so the call was not made");
  }

  if (d.requires_human_review) {
    if (!d.review_id) return blocked(name, `${d.reason} (no review_id was returned)`, d.trace_id);
    log(`${name}: held for human review ${d.review_id} (${d.reason})`);
    let state: ReviewState;
    try {
      state = await waitForVerdict(engine, d.review_id, opts, signal);
    } catch (err) {
      log(`waiting on review ${d.review_id} failed: ${err instanceof Error ? err.message : err}`);
      return blocked(name, `waiting for review ${d.review_id} failed`, d.trace_id);
    }
    if (state.status === "timeout") {
      return blocked(name, `review ${d.review_id} was not resolved within ${Math.round(opts.reviewTimeoutMs / 1000)}s`, d.trace_id);
    }
    if (state.status === "cancelled") return blocked(name, "the call was cancelled while waiting for review", d.trace_id);
    if (state.status !== "approved") {
      const note = state.resolution_note ? `: ${state.resolution_note}` : "";
      return blocked(name, `review ${d.review_id} was ${state.status}${note}`, d.trace_id);
    }
    // Bind the approval to this exact call before running it.
    let redeemed: { allowed: boolean; reason: string };
    try {
      redeemed = await engine.redeem(d.review_id, body);
    } catch (err) {
      log(`redeem ${d.review_id} failed: ${err instanceof Error ? err.message : err}`);
      return blocked(name, `the approval for review ${d.review_id} could not be redeemed`, d.trace_id);
    }
    if (!redeemed.allowed) return blocked(name, `approval not redeemed: ${redeemed.reason}`, d.trace_id);
    log(`${name}: approved in review ${d.review_id}; forwarding`);
    return upstream.callTool(name, args, signal);
  }

  // Checked before `allowed`: older engines send compute with allowed=true.
  const redirect = d.redirect ?? (d.compute ? { tool: d.safe_tool, args: d.safe_args } : undefined);
  if (redirect) {
    const safeTool = typeof redirect.tool === "string" ? redirect.tool.trim() : "";
    if (!safeTool) return blocked(name, `${d.reason} (the redirect names no tool)`, d.trace_id);
    if (!(await upstream.toolDefinition(safeTool))) {
      return blocked(name, `redirected to "${safeTool}", which this server does not offer`, d.trace_id);
    }
    log(`${name}: redirected to ${safeTool}`);
    const result = await upstream.callTool(safeTool, redirect.args ?? {}, signal);
    return {
      ...result,
      content: [
        { type: "text", text: `Lelu redirected "${name}" to "${safeTool}": ${d.reason}` },
        ...(result.content ?? []),
      ],
    };
  }

  if (d.allowed) return upstream.callTool(name, args, signal);
  return blocked(name, d.reason, d.trace_id);
}

// ─── Wiring ───────────────────────────────────────────────────────────────────

export interface ProxyConfig {
  engineUrl: string;
  apiKey?: string;
  timeoutMs: number;
  upstream: { command: string; args: string[] };
  gate: Omit<GateOptions, "log" | "onWaiting">;
  /** Per-call timeout for the upstream server, in ms. */
  upstreamTimeoutMs?: number;
}

/**
 * The environment for the upstream server: the proxy's own, minus Lelu's
 * settings, so the server (and anything it runs) can't read the engine key.
 */
export function upstreamEnv(env: NodeJS.ProcessEnv = process.env): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(env)) {
    if (v === undefined) continue;
    if (/^LELU_/.test(k) || k === "MCP_AUTH_TOKEN") continue;
    out[k] = v;
  }
  return out;
}

/** Caches the upstream's tool list; refreshed on a miss and on list_changed. */
export class ToolCache {
  private tools = new Map<string, Tool>();
  private loaded = false;
  constructor(private readonly list: (cursor?: string) => Promise<{ tools: Tool[]; nextCursor?: string }>) {}

  remember(tools: Tool[]): void {
    for (const t of tools) this.tools.set(t.name, t);
  }

  clear(): void {
    this.tools.clear();
    this.loaded = false;
  }

  async get(name: string): Promise<Tool | undefined> {
    const hit = this.tools.get(name);
    if (hit || this.loaded) return hit;
    // A miss before a full listing: list every page once.
    let cursor: string | undefined;
    const seen = new Map<string, Tool>();
    do {
      const page = await this.list(cursor);
      for (const t of page.tools) seen.set(t.name, t);
      cursor = page.nextCursor;
    } while (cursor);
    this.tools = seen;
    this.loaded = true;
    return this.tools.get(name);
  }
}

export async function runProxy(cfg: ProxyConfig): Promise<void> {
  const log = (msg: string) => console.error(`[lelu-mcp proxy] ${msg}`);
  const engine = httpEngine(cfg.engineUrl, cfg.apiKey, cfg.timeoutMs);
  const upstreamTimeoutMs = cfg.upstreamTimeoutMs ?? 10 * 60_000;

  const client = new Client({ name: "lelu-mcp-proxy", version: "1" }, { capabilities: {} });
  const upstreamTransport = new StdioClientTransport({
    command: cfg.upstream.command,
    args: cfg.upstream.args,
    env: upstreamEnv(),
    stderr: "inherit",
  });
  await client.connect(upstreamTransport);

  const upstreamCaps: ServerCapabilities = client.getServerCapabilities() ?? {};
  const upstreamInfo = client.getServerVersion();
  log(`upstream ${upstreamInfo?.name ?? cfg.upstream.command} ${upstreamInfo?.version ?? ""} connected`);

  const cache = new ToolCache((cursor) => client.listTools(cursor ? { cursor } : undefined));
  const upstream: UpstreamTools = {
    toolDefinition: (name) => cache.get(name),
    callTool: async (name, args, signal) =>
      (await client.callTool({ name, arguments: args }, undefined, {
        timeout: upstreamTimeoutMs,
        resetTimeoutOnProgress: true,
        ...(signal ? { signal } : {}),
      })) as CallToolResult,
  };

  const capabilities: ServerCapabilities = {
    tools: { listChanged: true },
    ...(upstreamCaps.resources ? { resources: {} } : {}),
    ...(upstreamCaps.prompts ? { prompts: {} } : {}),
  };
  const instructions = client.getInstructions();
  const server = new Server(
    { name: `lelu-proxy:${cfg.gate.serverName}`, version: upstreamInfo?.version ?? "0.0.0" },
    { capabilities, ...(instructions ? { instructions } : {}) },
  );

  server.setRequestHandler(ListToolsRequestSchema, async (req) => {
    const res = await client.listTools(req.params);
    cache.remember(res.tools);
    return res;
  });

  server.setRequestHandler(CallToolRequestSchema, async (req, extra) => {
    const progressToken = req.params._meta?.progressToken;
    return gateToolCall(req.params.name, req.params.arguments, engine, upstream, {
      ...cfg.gate,
      log,
      // Progress while held for review, so hosts that reset their request
      // timeout on progress don't give up on a call a person is looking at.
      onWaiting: (reviewId, elapsedMs) => {
        if (progressToken === undefined) return;
        void extra.sendNotification({
          method: "notifications/progress",
          params: {
            progressToken,
            progress: Math.round(elapsedMs / 1000),
            message: `waiting for human review ${reviewId}`,
          },
        });
      },
    }, extra.signal);
  });

  if (upstreamCaps.resources) {
    server.setRequestHandler(ListResourcesRequestSchema, (req) => client.listResources(req.params));
    server.setRequestHandler(ListResourceTemplatesRequestSchema, (req) => client.listResourceTemplates(req.params));
    server.setRequestHandler(ReadResourceRequestSchema, (req) => client.readResource(req.params));
  }
  if (upstreamCaps.prompts) {
    server.setRequestHandler(ListPromptsRequestSchema, (req) => client.listPrompts(req.params));
    server.setRequestHandler(GetPromptRequestSchema, (req) => client.getPrompt(req.params));
  }

  client.setNotificationHandler(ToolListChangedNotificationSchema, async () => {
    cache.clear();
    await server.sendToolListChanged();
  });

  const upstreamClosed = new Promise<void>((resolve) => {
    upstreamTransport.onclose = () => resolve();
  });
  const stdinEnded = new Promise<void>((resolve) => {
    process.stdin.once("end", resolve);
    process.stdin.once("close", resolve);
  });

  await server.connect(new StdioServerTransport());
  log(`gating tools/call for actor "${cfg.gate.actor}" (server "${cfg.gate.serverName}")`);

  const which = await Promise.race([
    upstreamClosed.then(() => "upstream" as const),
    stdinEnded.then(() => "host" as const),
  ]);
  log(which === "upstream" ? "upstream server exited; shutting down" : "host closed stdin; shutting down");
  await client.close().catch(() => {});
  await server.close().catch(() => {});
}
