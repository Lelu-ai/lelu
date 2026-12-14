import { McpServer } from '@modelcontextprotocol/sdk/server/mcp.js';
import { StdioServerTransport } from '@modelcontextprotocol/sdk/server/stdio.js';
import { SSEServerTransport } from '@modelcontextprotocol/sdk/server/sse.js';
import * as http from 'http';
import * as crypto from 'crypto';
import { z } from 'zod';

// src/server.ts

// src/engine-http.ts
var MISSING_ENDPOINT_HINT = "This endpoint may not exist on this server; the hosted cloud (lelu-ai.com) does not serve the review queue yet.";
var BODY_PREVIEW_CHARS = 100;
var EngineHttpError = class extends Error {
  status;
  method;
  path;
  /** The response's Content-Type, for a body that wasn't JSON. */
  contentType;
  /** At most the first 100 characters of a body that wasn't JSON. */
  bodyPreview;
  constructor(message, info) {
    super(message);
    this.name = "EngineHttpError";
    this.status = info.status;
    this.method = info.method;
    this.path = info.path;
    if (info.contentType !== void 0) this.contentType = info.contentType;
    if (info.bodyPreview !== void 0) this.bodyPreview = info.bodyPreview;
  }
};
async function readEngineBody(res) {
  const contentType = res.headers.get("content-type") ?? "";
  const text = await res.text();
  if (text.trim() === "") return { ok: true, json: {} };
  try {
    const parsed = JSON.parse(text);
    return {
      ok: true,
      json: parsed !== null && typeof parsed === "object" ? parsed : {}
    };
  } catch {
    return { ok: false, contentType, bodyPreview: text.slice(0, BODY_PREVIEW_CHARS) };
  }
}
function pathOnly(path) {
  return path.split("?")[0] ?? path;
}
function nonJsonError(method, path, status, body) {
  const p = pathOnly(path);
  return new EngineHttpError(
    `${method} ${p} returned HTTP ${status} with a non-JSON body (${body.contentType || "no content-type"}). ${MISSING_ENDPOINT_HINT}`,
    {
      status,
      method,
      path: p,
      ...body.contentType ? { contentType: body.contentType } : {},
      bodyPreview: body.bodyPreview
    }
  );
}
function engineStatusError(method, path, status, json, legacy) {
  const p = pathOnly(path);
  const error = typeof json["error"] === "string" && json["error"] ? json["error"] : void 0;
  let message;
  if (status === 404 || status === 501) {
    message = error ? `${method} ${p} returned HTTP ${status}: ${error}` : `${method} ${p} returned HTTP ${status}. ${MISSING_ENDPOINT_HINT}`;
  } else {
    message = legacy(error);
  }
  return new EngineHttpError(message, { status, method, path: p });
}

// src/server.ts
async function call(method, baseUrl, apiKey, timeoutMs, path, body) {
  const ctrl = new AbortController();
  const timer = setTimeout(() => ctrl.abort(), timeoutMs);
  try {
    const headers = { "Content-Type": "application/json" };
    if (apiKey) headers["Authorization"] = `Bearer ${apiKey}`;
    const res = await fetch(`${baseUrl}${path}`, {
      method,
      headers,
      body: body !== void 0 ? JSON.stringify(body) : void 0,
      signal: ctrl.signal
    });
    const read = await readEngineBody(res);
    if (!read.ok) throw nonJsonError(method, path, res.status, read);
    const json = read.json;
    if (!res.ok) {
      throw engineStatusError(
        method,
        path,
        res.status,
        json,
        (error) => `Lelu Engine error ${res.status}: ${error ?? JSON.stringify(json)}`
      );
    }
    return json;
  } finally {
    clearTimeout(timer);
  }
}
function agentDecisionStatus(d) {
  if (d.requires_human_review) return "REQUIRES_HUMAN_REVIEW";
  if (d.redirect || d.compute) return "COMPUTE";
  return d.allowed ? "ALLOWED" : "DENIED";
}
function formatAgentDecision(d) {
  return {
    status: agentDecisionStatus(d),
    allowed: d.allowed,
    requires_human_review: d.requires_human_review,
    reason: d.reason,
    // Handle for lelu_get_review. trace_id identifies the audit record only.
    ...d.review_id ? { review_id: d.review_id } : {},
    ...d.redirect || d.compute ? {
      compute: true,
      safe_tool: d.redirect ? d.redirect.tool : d.safe_tool,
      safe_args: (d.redirect ? d.redirect.args : d.safe_args) ?? {}
    } : {},
    trace_id: d.trace_id,
    confidence_used: d.confidence_used,
    // false whenever this decision relied on a self-reported confidence
    // number (or none at all) rather than a submitted provider signal — see
    // the `confidence` param description. Not a claim the signal was
    // confirmed against the provider itself, only that one was submitted and
    // well-formed.
    provider_signal_present: d.provider_signal_present ?? false,
    ...d.downgraded_scope ? { downgraded_scope: d.downgraded_scope } : {}
  };
}
function resolveTokenIdArg(args) {
  if (args.token_id && args.tokenId && args.token_id !== args.tokenId) {
    throw new Error("token_id and tokenId were both given with different values; pass only token_id.");
  }
  const id = args.token_id ?? args.tokenId;
  if (!id) throw new Error("token_id is required: pass the token_id returned by lelu_mint_token.");
  return id;
}
function createLeluMcpServer(cfg = {}) {
  const baseUrl = (cfg.engineUrl ?? process.env["LELU_ENGINE_URL"] ?? "http://localhost:8082").replace(/\/$/, "");
  const apiKey = cfg.apiKey ?? process.env["LELU_API_KEY"];
  const timeout = cfg.timeoutMs ?? 1e4;
  const post = (path, body) => call("POST", baseUrl, apiKey, timeout, path, body);
  const get = (path) => call("GET", baseUrl, apiKey, timeout, path);
  const del = (path) => call("DELETE", baseUrl, apiKey, timeout, path);
  const server = new McpServer({
    name: "lelu",
    version: "1.0.0"
  });
  server.tool(
    "lelu_agent_authorize",
    "Ask the Lelu Engine whether an AI agent is allowed to perform an action. Lelu evaluates the action against your policy using behavioral signals. In production, confidence comes from a submitted provider signal (logprobs/entropy), never agent self-reports. Returns status ALLOWED | DENIED | REQUIRES_HUMAN_REVIEW | COMPUTE. On REQUIRES_HUMAN_REVIEW the result carries review_id, which lelu_get_review accepts. On COMPUTE, do not run the original action: run safe_tool with safe_args instead (a sandboxed alternative chosen by policy).",
    {
      actor: z.string().describe("The agent or bot performing the action, e.g. 'invoice_bot'"),
      action: z.string().describe("The action being requested, e.g. 'delete_records'"),
      resource: z.string().optional().describe("Optional resource the action targets, e.g. 'invoice:42'"),
      actingFor: z.string().optional().describe("User ID the agent is acting on behalf of"),
      scope: z.string().optional().describe("Requested permission scope, e.g. 'read:invoices'"),
      confidence: z.number().min(0).max(1).optional().describe(
        "Self-reported confidence (0\u20131) that this action is correct. Dev-mode only: honored when the engine runs with CONFIDENCE_ALLOW_UNVERIFIED=true (the zero-config local default). Production engines require a submitted provider signal instead; when omitted, the engine's CONFIDENCE_MISSING_MODE decides (local default: route to human review)."
      )
    },
    async ({ actor, action, resource, actingFor, scope, confidence }) => {
      const data = await post("/v1/agent/authorize", {
        actor,
        action,
        // Engine expects resource as a string map, not a bare string.
        ...resource ? { resource: { id: resource } } : {},
        acting_for: actingFor,
        scope,
        ...confidence !== void 0 ? { confidence } : {}
      });
      return {
        content: [
          { type: "text", text: JSON.stringify(formatAgentDecision(data), null, 2) }
        ]
      };
    }
  );
  server.tool(
    "lelu_get_review",
    "Look up a human-review item by the review_id returned from lelu_agent_authorize. Returns its status (pending | approved | denied | expired), the args and scope the reviewer is shown and the approval binds, and, once resolved, who resolved it and their note. Read-only: reviews are resolved by a human, not by the agent.",
    {
      // snake_case on purpose: it is the same name lelu_agent_authorize returns
      // and this description uses, so a model can pass the value straight back.
      review_id: z.string().describe("The review_id returned by lelu_agent_authorize")
    },
    async ({ review_id: reviewId }) => {
      const item = await get(`/v1/queue/${encodeURIComponent(reviewId)}`);
      return {
        content: [
          {
            type: "text",
            text: JSON.stringify(
              {
                review_id: item.id,
                status: item.status,
                actor: item.actor,
                action: item.action,
                reason: item.reason,
                // What the approval binds: redeem must repeat exactly these.
                ...item.args !== void 0 ? { args: item.args } : {},
                ...item.scope ? { scope: item.scope } : {},
                ...item.args_truncated ? { args_truncated: true } : {},
                ...item.args_redacted ? { args_redacted: true } : {},
                enqueued_at: item.enqueued_at,
                ...item.resolved_at ? { resolved_at: item.resolved_at } : {},
                ...item.resolved_by ? { resolved_by: item.resolved_by } : {},
                ...item.resolution_note ? { resolution_note: item.resolution_note } : {}
              },
              null,
              2
            )
          }
        ]
      };
    }
  );
  server.tool(
    "lelu_authorize",
    "Check whether a human user is permitted to perform an action. Use lelu_agent_authorize instead when the actor is an AI agent.",
    {
      userId: z.string().describe("The user performing the action"),
      action: z.string().describe("The action being requested"),
      resource: z.string().optional().describe("Optional resource identifier")
    },
    async ({ userId, action, resource }) => {
      const data = await post("/v1/authorize", {
        user_id: userId,
        action,
        ...resource ? { resource: { id: resource } } : {}
      });
      return {
        content: [
          {
            type: "text",
            text: JSON.stringify(
              {
                allowed: data.allowed,
                reason: data.reason,
                trace_id: data.trace_id
              },
              null,
              2
            )
          }
        ]
      };
    }
  );
  server.tool(
    "lelu_mint_token",
    "Mint a short-lived scoped JWT for an AI agent. The token expires after ttlSeconds (default 60 s). Use this when you need to grant an agent temporary credentials for a specific scope rather than calling authorize on every action.",
    {
      scope: z.string().describe("Permission scope to grant, e.g. 'read:invoices write:comments'"),
      actingFor: z.string().optional().describe("User ID the agent is acting on behalf of"),
      ttlSeconds: z.number().int().min(1).max(3600).default(60).describe("Token lifetime in seconds (default 60, max 3600)")
    },
    async ({ scope, actingFor, ttlSeconds }) => {
      const data = await post("/v1/tokens/mint", {
        scope,
        acting_for: actingFor,
        ttl_seconds: ttlSeconds
      });
      return {
        content: [
          {
            type: "text",
            text: JSON.stringify(
              {
                token: data.token,
                token_id: data.token_id,
                expires_at: new Date(data.expires_at * 1e3).toISOString()
              },
              null,
              2
            )
          }
        ]
      };
    }
  );
  server.tool(
    "lelu_revoke_token",
    "Immediately revoke a JIT token by the token_id lelu_mint_token returned. Use this when a task is complete or when suspicious activity is detected.",
    {
      // snake_case on purpose: lelu_mint_token returns "token_id", so a model
      // passing the value straight back must not fail input validation.
      // "tokenId" was the original name and stays accepted for existing callers.
      token_id: z.string().min(1).optional().describe("The token_id returned by lelu_mint_token"),
      tokenId: z.string().min(1).optional().describe("Deprecated alias for token_id")
    },
    async (args) => {
      const tokenId = resolveTokenIdArg(args);
      const data = await del(`/v1/tokens/${encodeURIComponent(tokenId)}`);
      return {
        content: [
          {
            type: "text",
            text: JSON.stringify({ success: data.success }, null, 2)
          }
        ]
      };
    }
  );
  server.tool(
    "lelu_health",
    "Check whether the Lelu Engine is reachable and healthy. Returns the engine status and version.",
    {},
    async () => {
      const data = await get("/healthz");
      return {
        content: [
          {
            type: "text",
            text: JSON.stringify(
              { healthy: data.status === "ok", status: data.status, version: data.version },
              null,
              2
            )
          }
        ]
      };
    }
  );
  return server;
}
async function runStdio(cfg, streams = {}) {
  const stdin = streams.stdin ?? process.stdin;
  const stdout = streams.stdout ?? process.stdout;
  const ended = new Promise((resolve) => {
    if (stdin.readableEnded || stdin.destroyed) return resolve();
    stdin.once("end", resolve);
    stdin.once("close", resolve);
  });
  const server = createLeluMcpServer(cfg);
  const transport = new StdioServerTransport(stdin, stdout);
  await server.connect(transport);
  let pending = 0;
  let onIdle;
  const isRequest = (m) => "method" in m && "id" in m;
  const isResponse = (m) => "id" in m && ("result" in m || "error" in m);
  const onmessage = transport.onmessage;
  transport.onmessage = (message, ...rest) => {
    if (isRequest(message)) pending++;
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
    const graceMs = (cfg?.timeoutMs ?? 1e4) + 2e3;
    await new Promise((resolve) => {
      const timer = setTimeout(resolve, graceMs);
      onIdle = () => {
        clearTimeout(timer);
        resolve();
      };
    });
  }
  await server.close();
}
function safeEqual(a, b) {
  const ab = Buffer.from(a, "utf8");
  const bb = Buffer.from(b, "utf8");
  const ah = crypto.createHash("sha256").update(ab).digest();
  const bh = crypto.createHash("sha256").update(bb).digest();
  return crypto.timingSafeEqual(ah, bh);
}
async function runHttp(cfg, port = 3001) {
  const transports = {};
  const authToken = (process.env["MCP_AUTH_TOKEN"] ?? "").trim();
  if (!authToken) {
    throw new Error(
      "[lelu-mcp] MCP_AUTH_TOKEN is required for the HTTP/SSE transport. This server holds the engine's API key and mints agent tokens on behalf of its callers, so an unauthenticated listener hands those capabilities to anyone who can reach the port. Set MCP_AUTH_TOKEN to a strong secret, or use the stdio transport (--transport stdio)."
    );
  }
  if (authToken.length < 16) {
    throw new Error("[lelu-mcp] MCP_AUTH_TOKEN must be at least 16 characters.");
  }
  const bindAddr = process.env["MCP_BIND_ADDR"] ?? "127.0.0.1";
  const presentedToken = (req) => {
    const header = req.headers["authorization"];
    if (typeof header === "string" && header.startsWith("Bearer ")) {
      return header.slice("Bearer ".length).trim();
    }
    const alt = req.headers["x-lelu-mcp-token"];
    return typeof alt === "string" ? alt.trim() : "";
  };
  const httpServer = http.createServer(async (req, res) => {
    res.setHeader("Access-Control-Allow-Origin", "*");
    res.setHeader("Access-Control-Allow-Methods", "GET, POST, OPTIONS");
    res.setHeader("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Lelu-MCP-Token");
    if (req.method === "OPTIONS") {
      res.writeHead(204);
      res.end();
      return;
    }
    if (req.url === "/healthz" && req.method === "GET") {
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ status: "ok", service: "lelu-mcp" }));
      return;
    }
    const token = presentedToken(req);
    if (!token || !safeEqual(token, authToken)) {
      res.writeHead(401, {
        "Content-Type": "application/json",
        "WWW-Authenticate": 'Bearer realm="lelu-mcp"'
      });
      res.end(JSON.stringify({ error: "unauthorized" }));
      return;
    }
    if (req.url === "/sse" && req.method === "GET") {
      const server = createLeluMcpServer(cfg);
      const transport = new SSEServerTransport("/messages", res);
      transports[transport.sessionId] = transport;
      res.on("close", () => {
        delete transports[transport.sessionId];
      });
      await server.connect(transport);
      return;
    }
    if (req.url?.startsWith("/messages") && req.method === "POST") {
      const sessionId = new URL(req.url, "http://x").searchParams.get("sessionId") ?? "";
      const transport = transports[sessionId];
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
  });
  await new Promise((resolve) => httpServer.listen(port, bindAddr, resolve));
  console.error(`[lelu-mcp] HTTP/SSE server listening on http://${bindAddr}:${port}`);
  console.error(`[lelu-mcp]   SSE endpoint  : GET  /sse            (requires Authorization: Bearer <MCP_AUTH_TOKEN>)`);
  console.error(`[lelu-mcp]   Post endpoint : POST /messages?sessionId=<id>  (same)`);
  console.error(`[lelu-mcp]   Health check  : GET  /healthz        (open)`);
  if (bindAddr === "0.0.0.0") {
    console.error(`[lelu-mcp] WARNING: bound to 0.0.0.0 \u2014 this port fronts the engine's API key. Ensure MCP_AUTH_TOKEN is strong and the port is firewalled.`);
  }
  await new Promise((_, reject) => httpServer.on("error", reject));
}

export { agentDecisionStatus, createLeluMcpServer, engineStatusError, formatAgentDecision, nonJsonError, readEngineBody, resolveTokenIdArg, runHttp, runStdio };
//# sourceMappingURL=chunk-CNL77YLM.js.map
//# sourceMappingURL=chunk-CNL77YLM.js.map