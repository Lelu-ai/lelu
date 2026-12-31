import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { LeluClient, AuthEngineError } from "../src/index.js";

// ── Mock fetch globally ────────────────────────────────────────────────────────

const mockFetch = vi.fn();
vi.stubGlobal("fetch", mockFetch);

function mockOK(body: unknown) {
  mockFetch.mockResolvedValueOnce({
    ok: true,
    status: 200,
    json: async () => body,
  });
}

function mockError(status: number, errorMsg: string) {
  mockFetch.mockResolvedValueOnce({
    ok: false,
    status,
    json: async () => ({ error: errorMsg }),
  });
}

// Mirrors the engine's POST /v1/agent/authorize response (agentAuthorizeResponse
// in engine/internal/server/server.go). The engine emits boolean flags — there is
// no top-level `decision` field; the SDK derives it from allowed/requires_human_review/compute.
function authorizeResponse(
  decision: "allow" | "deny" | "human_review" | "compute",
  reqId = "req-1"
) {
  return {
    // The engine sends allowed: true with compute: true.
    allowed: decision === "allow" || decision === "compute",
    requires_human_review: decision === "human_review",
    compute: decision === "compute",
    reason: decision === "allow" ? "action allowed" : "action denied",
    trace_id: reqId,
    confidence_used: 0,
  };
}

// Mirrors RegisteredAgent in engine/internal/identity/registry.go.
function engineAgent() {
  return {
    id: "agent-1",
    tenant_id: "default",
    name: "invoice_bot",
    description: "Processes invoices",
    agent_type: "autonomous",
    owner_email: "owner@example.com",
    status: "active",
    scopes: ["read:invoices"],
    metadata: { team: "billing" },
    created_at: "2026-11-04T01:00:00Z",
    updated_at: "2026-11-04T02:00:00Z",
  };
}

const expectedAgent = {
  id: "agent-1",
  tenantId: "default",
  name: "invoice_bot",
  description: "Processes invoices",
  agentType: "autonomous",
  ownerEmail: "owner@example.com",
  status: "active",
  scopes: ["read:invoices"],
  metadata: { team: "billing" },
  createdAt: "2026-11-04T01:00:00Z",
  updatedAt: "2026-11-04T02:00:00Z",
};

// ─────────────────────────────────────────────────────────────────────────────

describe("LeluClient", () => {
  let client: LeluClient;

  beforeEach(() => {
    vi.clearAllMocks();
    client = new LeluClient({ baseUrl: "http://localhost:8080" });
  });

  // ── authorize ──────────────────────────────────────────────────────────────

  describe("authorize()", () => {
    it("returns allowed decision", async () => {
      mockOK(authorizeResponse("allow", "t1"));
      const dec = await client.authorize({ tool: "approve_refunds" });
      expect(dec.allowed).toBe(true);
      expect(dec.requestId).toBe("t1");
    });

    it("returns denied decision", async () => {
      mockOK(authorizeResponse("deny", "t2"));
      const dec = await client.authorize({ tool: "delete_invoices" });
      expect(dec.allowed).toBe(false);
    });

    it("returns human_review decision", async () => {
      mockOK(authorizeResponse("human_review", "t3"));
      const dec = await client.authorize({ tool: "wire_transfer" });
      expect(dec.allowed).toBe(false);
      expect(dec.decision).toBe("human_review");
    });

    it("returns compute decision with safeTool and safeArgs", async () => {
      mockOK({
        ...authorizeResponse("compute", "t-compute"),
        safe_tool: "fs.write_file",
        safe_args: { path: "/dev/sandbox/config.yaml" },
      });
      const dec = await client.authorize({
        tool: "fs.write_file",
        args: { path: "/prod/config.yaml" },
      });
      expect(dec.decision).toBe("compute");
      expect(dec.computed).toBe(true);
      expect(dec.allowed).toBe(false);
      expect(dec.safeTool).toBe("fs.write_file");
      expect(dec.safeArgs).toEqual({ path: "/dev/sandbox/config.yaml" });
    });

    it("reports allowed: false for compute even though the engine sends allowed: true", async () => {
      const engine = {
        ...authorizeResponse("compute", "t-compute"),
        safe_tool: "refund_sandbox",
        safe_args: { amount: 0 },
      };
      expect(engine.allowed).toBe(true);
      mockOK(engine);
      const dec = await client.authorize({ tool: "refund" });
      expect(dec.decision).toBe("compute");
      expect(dec.allowed).toBe(false);
      expect(dec.computed).toBe(true);
      expect(dec.safeTool).toBe("refund_sandbox");
      expect(dec.safeArgs).toEqual({ amount: 0 });
    });

    it("reads a redirect sent with allowed: false (#115)", async () => {
      mockOK({
        ...authorizeResponse("deny", "t-redirect"),
        reason: "redirected",
        redirect: { tool: "refund_sandbox", args: { amount: 0 } },
        // The engine still sends the older fields for one release; the
        // redirect wins when they disagree.
        compute: true,
        safe_tool: "stale_tool",
      });
      const dec = await client.authorize({ tool: "refund" });
      expect(dec.decision).toBe("compute");
      expect(dec.allowed).toBe(false);
      expect(dec.computed).toBe(true);
      expect(dec.safeTool).toBe("refund_sandbox");
      expect(dec.safeArgs).toEqual({ amount: 0 });
    });

    it("treats a redirect with no tool as deny", async () => {
      mockOK({ ...authorizeResponse("deny", "t-redirect-empty"), redirect: { tool: " " } });
      const dec = await client.authorize({ tool: "refund" });
      expect(dec.decision).toBe("deny");
      expect(dec.computed).toBe(false);
      expect(dec).not.toHaveProperty("safeTool");
    });

    it("denies a downgraded write the engine reports as allowed: false (#114)", async () => {
      mockOK({
        ...authorizeResponse("deny", "t-ro"),
        downgraded_scope: "read_only",
        effective_scope: "read_only",
      });
      const dec = await client.authorize({ tool: "send_email" });
      expect(dec.decision).toBe("deny");
      expect(dec.allowed).toBe(false);
      expect(dec.downgradedScope).toBe("read_only");
    });

    it.each([
      ["missing", undefined],
      ["empty", ""],
      ["blank", "   "],
    ])("treats compute with a %s safe tool as deny", async (_label, safeTool) => {
      mockOK({
        ...authorizeResponse("compute", "t-nosafe"),
        reason: "redirect rule matched",
        ...(safeTool !== undefined ? { safe_tool: safeTool } : {}),
        safe_args: { amount: 0 },
      });
      const dec = await client.authorize({ tool: "refund" });
      expect(dec.decision).toBe("deny");
      expect(dec.allowed).toBe(false);
      expect(dec.computed).toBe(false);
      expect(dec.reason).toContain("compute decision without a safe tool");
      expect(dec.reason).toContain("redirect rule matched");
      expect(dec).not.toHaveProperty("safeTool");
      expect(dec).not.toHaveProperty("safeArgs");
    });

    it("does not pass on a safe tool the engine echoes with a deny", async () => {
      mockOK({ ...authorizeResponse("deny", "t-deny"), safe_tool: "refund_sandbox" });
      const dec = await client.authorize({ tool: "refund" });
      expect(dec.decision).toBe("deny");
      expect(dec).not.toHaveProperty("safeTool");
    });

    it("agentAuthorize reports allowed: false for compute too", async () => {
      mockOK({ ...authorizeResponse("compute", "t-ac"), safe_tool: "refund_sandbox" });
      const dec = await client.agentAuthorize({ actor: "bot", action: "refund", context: {} });
      expect(dec.decision).toBe("compute");
      expect(dec.allowed).toBe(false);
      expect(dec.safeTool).toBe("refund_sandbox");
    });

    it("throws AuthEngineError on HTTP error", async () => {
      mockError(500, "internal error");
      await expect(
        client.authorize({ tool: "approve_refunds" })
      ).rejects.toBeInstanceOf(AuthEngineError);
    });

    it("throws Zod validation error on missing tool", async () => {
      await expect(
        // @ts-expect-error – intentional bad input
        client.authorize({ action: "approve_refunds" })
      ).rejects.toThrow();
    });
  });

  // ── agentAuthorize ────────────────────────────────────────────────────────

  describe("agentAuthorize()", () => {
    it("returns allowed with full confidence", async () => {
      mockOK(authorizeResponse("allow", "t4"));
      const dec = await client.agentAuthorize({
        actor: "invoice_bot",
        action: "approve_refunds",
        context: { confidence: 0.95, actingFor: "user_123" },
      });
      expect(dec.allowed).toBe(true);
      expect(dec.requiresHumanReview).toBe(false);
      expect(dec.confidenceUsed).toBe(0.95);
    });

    it("forwards the actor to the engine (agent_scopes selector)", async () => {
      mockOK(authorizeResponse("allow", "t-actor"));
      await client.agentAuthorize({
        actor: "invoice_bot",
        action: "approve_refunds",
        context: { confidence: 0.95 },
      });
      const body = JSON.parse((mockFetch.mock.calls[0][1] as { body: string }).body);
      expect(body.actor).toBe("invoice_bot");
      expect(body.action).toBe("approve_refunds");
    });

    it("forwards the session id for session taint (#151)", async () => {
      mockOK(authorizeResponse("allow", "t-session"));
      await client.authorize({ tool: "http_post", context: { sessionId: "run-42" } });
      const body = JSON.parse((mockFetch.mock.calls[0][1] as { body: string }).body);
      expect(body.session_id).toBe("run-42");
    });

    it("returns requires_human_review at 0.80 confidence", async () => {
      mockOK(authorizeResponse("human_review", "t5"));
      const dec = await client.agentAuthorize({
        actor: "invoice_bot",
        action: "approve_refunds",
        context: { confidence: 0.80 },
      });
      expect(dec.requiresHumanReview).toBe(true);
      expect(dec.allowed).toBe(false);
    });

    it("returns denied decision at low confidence", async () => {
      mockOK(authorizeResponse("deny", "t6"));
      const dec = await client.agentAuthorize({
        actor: "invoice_bot",
        action: "approve_refunds",
        context: { confidence: 0.65 },
      });
      expect(dec.allowed).toBe(false);
      expect(dec.requiresHumanReview).toBe(false);
      expect(dec.traceId).toBe("t6");
    });

    it("validates confidence is between 0 and 1", async () => {
      await expect(
        client.agentAuthorize({
          actor: "bot",
          action: "act",
          context: { confidence: 1.5 },
        })
      ).rejects.toThrow();
    });

    it("sends resource, args, scope and acting_for in the engine's shape", async () => {
      mockOK(authorizeResponse("allow", "t-res"));
      await client.agentAuthorize({
        actor: "invoice_bot",
        action: "approve_refunds",
        resource: { invoice_id: "inv-7", region: "eu" },
        args: { amount: 120 },
        context: { confidence: 0.9, actingFor: "user_123", scope: "billing" },
      });
      const body = JSON.parse((mockFetch.mock.calls[0][1] as { body: string }).body);
      expect(body).toEqual({
        action: "approve_refunds",
        actor: "invoice_bot",
        resource: { invoice_id: "inv-7", region: "eu" },
        args: { amount: 120 },
        confidence: 0.9,
        acting_for: "user_123",
        scope: "billing",
      });
    });

    it("accepts a call without context, as the engine does", async () => {
      mockOK(authorizeResponse("deny", "t-noctx"));
      const dec = await client.agentAuthorize({ actor: "bot", action: "read_file" });
      const body = JSON.parse((mockFetch.mock.calls[0][1] as { body: string }).body);
      expect(body).toEqual({ action: "read_file", actor: "bot" });
      expect(dec.confidenceUsed).toBe(0);
    });

    it("sends number and boolean resource values as strings", async () => {
      mockOK(authorizeResponse("allow", "t-scalar"));
      await client.agentAuthorize({ actor: "bot", action: "act", resource: { id: 7, rate: 0.5, test: true, name: "x" } });
      const body = JSON.parse((mockFetch.mock.calls[0][1] as { body: string }).body);
      expect(body.resource).toEqual({ id: "7", rate: "0.5", test: "true", name: "x" });
    });

    it("rejects a resource with object or non-finite values", async () => {
      await expect(client.agentAuthorize({ actor: "bot", action: "act", resource: { id: NaN } })).rejects.toThrow();
      await expect(
        client.agentAuthorize({
          actor: "bot",
          action: "act",
          // @ts-expect-error – resource values must be strings, numbers or booleans
          resource: { id: { n: 7 } },
        })
      ).rejects.toThrow();
    });
  });

  describe("authorize() resource", () => {
    it("sends resource to the engine", async () => {
      mockOK(authorizeResponse("allow", "t-ares"));
      await client.authorize({ tool: "read_file", resource: { path: "/tmp/a" } });
      const body = JSON.parse((mockFetch.mock.calls[0][1] as { body: string }).body);
      expect(body.resource).toEqual({ path: "/tmp/a" });
    });
  });

  // ── Non-JSON and missing-endpoint responses ───────────────────────────────

  describe("error responses", () => {
    const html = "<!DOCTYPE html><html><head><title>404</title></head><body>" + "x".repeat(500) + "</body></html>";

    function mockRaw(status: number, body: string, contentType: string) {
      mockFetch.mockResolvedValueOnce(
        new Response(body, { status, headers: { "content-type": contentType } }),
      );
    }

    it("turns an HTML 404 into a clear AuthEngineError", async () => {
      mockRaw(404, html, "text/html; charset=utf-8");
      const err = await client.getQueueItem("rv-1").catch((e: unknown) => e);
      expect(err).toBeInstanceOf(AuthEngineError);
      const e = err as AuthEngineError;
      expect(e.message).toBe(
        "GET /v1/queue/rv-1 returned HTTP 404 with a non-JSON body (text/html; charset=utf-8). " +
          "This endpoint may not exist on this server; the hosted cloud (lelu-ai.com) does not serve the review queue yet.",
      );
      expect(e.message).not.toContain("DOCTYPE");
      expect(e.status).toBe(404);
      expect(e.method).toBe("GET");
      expect(e.path).toBe("/v1/queue/rv-1");
      expect(e.contentType).toBe("text/html; charset=utf-8");
      expect(e.bodyPreview).toHaveLength(100);
    });

    it("handles a non-JSON 200 too (a server that serves HTML for every path)", async () => {
      mockRaw(200, html, "text/html");
      const err = await client.listQueue().catch((e: unknown) => e);
      expect(err).toBeInstanceOf(AuthEngineError);
      expect((err as Error).message).toContain("GET /v1/queue/pending returned HTTP 200 with a non-JSON body (text/html)");
    });

    it("names the long-poll path without its query string", async () => {
      mockRaw(404, html, "text/html");
      const err = await client.waitForApproval("rv-2", { timeoutMs: 30 }).catch((e: unknown) => e);
      expect((err as Error).message).toContain("GET /v1/queue/rv-2/wait returned HTTP 404 with a non-JSON body");
    });

    it("surfaces the error field of a JSON 404 with the request and status", async () => {
      mockRaw(404, JSON.stringify({ error: "review item not found" }), "application/json");
      const err = (await client.getQueueItem("rv-9").catch((e: unknown) => e)) as AuthEngineError;
      expect(err.message).toBe("GET /v1/queue/rv-9 returned HTTP 404: review item not found");
      expect(err.details).toEqual({ error: "review item not found" });
    });

    it("surfaces the error field of a JSON 501", async () => {
      mockRaw(501, JSON.stringify({ error: "not implemented" }), "application/json");
      const err = (await client.authorize({ tool: "x" }).catch((e: unknown) => e)) as AuthEngineError;
      expect(err.message).toBe("POST /v1/agent/authorize returned HTTP 501: not implemented");
      expect(err.status).toBe(501);
    });

    it("keeps the engine's error message as-is for other statuses", async () => {
      mockRaw(403, JSON.stringify({ error: "forbidden" }), "application/json");
      const err = (await client.listQueue().catch((e: unknown) => e)) as AuthEngineError;
      expect(err.message).toBe("forbidden");
      expect(err.status).toBe(403);
    });
  });

  // ── mintToken ─────────────────────────────────────────────────────────────

  describe("mintToken()", () => {
    it("returns minted token", async () => {
      const expiresAt = Math.floor(Date.now() / 1000) + 60;
      mockOK({ token: "jwt.token.here", token_id: "tid1", expires_at: expiresAt });

      const result = await client.mintToken({ scope: "invoice_bot", actingFor: "user_123" });
      expect(result.token).toBe("jwt.token.here");
      expect(result.tokenId).toBe("tid1");
      expect(result.expiresAt).toBeInstanceOf(Date);
    });
  });

  // ── revokeToken ───────────────────────────────────────────────────────────

  describe("revokeToken()", () => {
    it("returns success on revoke", async () => {
      mockOK({ success: true });
      const result = await client.revokeToken("tid1");
      expect(result.success).toBe(true);
    });
  });

  // ── delegateScope ────────────────────────────────────────────────────────

  describe("delegateScope()", () => {
    it("returns delegated token payload", async () => {
      const expiresAt = Math.floor(Date.now() / 1000) + 120;
      mockOK({
        token: "child.jwt.token",
        token_id: "dtid1",
        expires_at: expiresAt,
        delegator: "orchestrator_agent",
        delegatee: "research_agent",
        granted_scopes: ["research"],
        trace_id: "td1",
      });

      const result = await client.delegateScope({
        delegator: "orchestrator_agent",
        delegatee: "research_agent",
        scopedTo: ["research"],
        confidence: 0.92,
      });

      expect(result.token).toBe("child.jwt.token");
      expect(result.tokenId).toBe("dtid1");
      expect(result.grantedScopes).toEqual(["research"]);
      expect(result.traceId).toBe("td1");
      expect(result.expiresAt).toBeInstanceOf(Date);
    });

    it("validates confidence is between 0 and 1", async () => {
      await expect(
        client.delegateScope({
          delegator: "orchestrator_agent",
          delegatee: "research_agent",
          confidence: 1.1,
        })
      ).rejects.toThrow();
    });
  });

  // ── isHealthy ─────────────────────────────────────────────────────────────

  describe("isHealthy()", () => {
    it("returns true on ok status", async () => {
      mockOK({ status: "ok" });
      expect(await client.isHealthy()).toBe(true);
    });

    it("returns false when fetch throws", async () => {
      mockFetch.mockRejectedValueOnce(new Error("connection refused"));
      expect(await client.isHealthy()).toBe(false);
    });
  });

  // ── Engine policy ─────────────────────────────────────────────────────────

  describe("getEnginePolicy()", () => {
    it("returns policy digest info", async () => {
      mockOK({ digest: "sha256:abc", policy_path: "/etc/lelu/policy.yaml", source: "engine" });
      const info = await client.getEnginePolicy();
      expect(info.digest).toBe("sha256:abc");
      expect(info.source).toBe("engine");
    });
  });

  describe("validatePolicy()", () => {
    it("posts raw YAML and returns the validation result", async () => {
      mockOK({ valid: true, digest: "sha256:def" });
      const result = await client.validatePolicy("rules: []");
      expect(result.valid).toBe(true);

      const [url, init] = mockFetch.mock.calls[0];
      expect(url).toBe("http://localhost:8080/v1/policy/validate");
      expect(init.method).toBe("POST");
      expect(init.headers["Content-Type"]).toBe("application/x-yaml");
      expect(init.body).toBe("rules: []");
    });

    it("surfaces validation failures", async () => {
      mockOK({ valid: false });
      const result = await client.validatePolicy("not: valid: yaml:");
      expect(result.valid).toBe(false);
    });
  });

  describe("putEnginePolicy()", () => {
    it("puts raw YAML with an If-Match header", async () => {
      mockOK({ digest: "sha256:new", previous_digest: "sha256:def" });
      const result = await client.putEnginePolicy("rules: []", "sha256:def");
      expect(result.digest).toBe("sha256:new");

      const [url, init] = mockFetch.mock.calls[0];
      expect(url).toBe("http://localhost:8080/v1/policy");
      expect(init.method).toBe("PUT");
      expect(init.headers["If-Match"]).toBe("sha256:def");
    });

    it("omits If-Match when not provided", async () => {
      mockOK({ digest: "sha256:new" });
      await client.putEnginePolicy("rules: []");
      const [, init] = mockFetch.mock.calls[0];
      expect(init.headers["If-Match"]).toBeUndefined();
    });
  });

  describe("agent registry", () => {
    it("registerAgent() maps the engine response to camelCase", async () => {
      mockOK(engineAgent());
      await expect(client.registerAgent({ name: "invoice_bot" })).resolves.toEqual(expectedAgent);
      const [url, init] = mockFetch.mock.calls[0];
      expect(url).toContain("/v1/agents");
      expect(JSON.parse(init.body)).toEqual({ name: "invoice_bot" });
    });

    it("getAgent() maps the engine response to camelCase", async () => {
      mockOK(engineAgent());
      await expect(client.getAgent("agent-1")).resolves.toEqual(expectedAgent);
    });

    it("listAgents() maps each agent and keeps the count", async () => {
      mockOK({ agents: [engineAgent()], count: 1 });
      await expect(client.listAgents()).resolves.toEqual({ agents: [expectedAgent], count: 1 });
    });

    it("listAgents() handles an empty list", async () => {
      mockOK({ agents: [], count: 0 });
      await expect(client.listAgents()).resolves.toEqual({ agents: [], count: 0 });
    });

    it("a registered agent's id can be used to issue a token", async () => {
      mockOK(engineAgent());
      const agent = await client.registerAgent({ name: "invoice_bot" });
      mockOK({
        token: "jwt",
        agent_id: "agent-1",
        scopes: ["read:invoices"],
        expires_at: "2026-11-04T03:00:00Z",
        issued_at: "2026-11-04T02:00:00Z",
      });
      await client.issueAgentToken(agent.id);
      expect(mockFetch.mock.calls[1][0]).toContain("/v1/agents/agent-1/token");
    });
  });

  // ── waitForApproval / waitAndRedeem ───────────────────────────────────────

  describe("waiting on a review", () => {
    // The engine's /wait answers 408 with the item while it is still pending
    // at the end of the long-poll, and 200 once it is resolved.
    const pendingItem = { id: "rv-1", status: "pending" };

    function engineStillPending() {
      mockFetch.mockImplementation(async (url: string) =>
        String(url).includes("/wait?")
          ? { ok: false, status: 408, json: async () => pendingItem }
          : { ok: true, status: 200, json: async () => pendingItem },
      );
    }

    afterEach(() => {
      mockFetch.mockReset();
    });

    it("waitForApproval returns the pending item when the wait times out (408)", async () => {
      engineStillPending();
      const item = await client.waitForApproval("rv-1", { timeoutMs: 30 });
      expect(item.status).toBe("pending");
      expect(mockFetch.mock.calls.some(([u]) => String(u).includes("/wait?"))).toBe(true);
    });

    it("waitForApproval never asks the engine to wait past timeoutMs", async () => {
      const random = vi.spyOn(Math, "random").mockReturnValue(0.999);
      try {
        for (const [timeoutMs, most] of [[1_000, 1_000], [5_000, 5_000], [120_000, 30_000]] as const) {
          mockFetch.mockReset();
          mockFetch.mockResolvedValueOnce({ ok: true, status: 200, json: async () => ({ id: "rv-1", status: "approved" }) });
          await client.waitForApproval("rv-1", { timeoutMs });
          const asked = new URL(String(mockFetch.mock.calls[0]![0])).searchParams.get("timeout_ms");
          expect(asked).toMatch(/^[1-9]\d*$/);
          expect(Number(asked)).toBeLessThanOrEqual(most);
          expect(Number(asked)).toBeGreaterThan(most * 0.9);
        }
      } finally {
        random.mockRestore();
      }
    });

    it("waitForApproval rethrows the caller's own abort as it is", async () => {
      mockFetch.mockImplementation((_url: string, init: { signal: AbortSignal }) =>
        new Promise((_resolve, reject) => init.signal.addEventListener("abort", () => reject(init.signal.reason))));
      const ctrl = new AbortController();
      const wait = client.waitForApproval("rv-1", { timeoutMs: 5_000, signal: ctrl.signal });
      ctrl.abort();
      await expect(wait).rejects.toMatchObject({ name: "AbortError" });
    });

    it("waitAndRedeem returns allowed: false instead of throwing when still pending", async () => {
      engineStillPending();
      const result = await client.waitAndRedeem("rv-1", { tool: "wire_transfer" }, { timeoutMs: 30 });
      expect(result).toEqual({
        allowed: false,
        reason: "still pending after 30ms",
        reviewId: "rv-1",
      });
      // Never redeemed: nothing was approved.
      expect(mockFetch.mock.calls.some(([u]) => String(u).includes("/redeem"))).toBe(false);
    });

    it("waitForApproval still throws on other HTTP errors from the wait", async () => {
      mockFetch.mockResolvedValueOnce({
        ok: false,
        status: 404,
        json: async () => ({ error: "review not found" }),
      });
      await expect(client.waitForApproval("rv-x", { timeoutMs: 30 })).rejects.toBeInstanceOf(
        AuthEngineError,
      );
    });

    it("waitAndRedeem redeems once the wait reports approved", async () => {
      mockFetch.mockResolvedValueOnce({
        ok: true,
        status: 200,
        json: async () => ({ id: "rv-1", status: "approved" }),
      });
      mockOK({ allowed: true, reason: "approved", review_id: "rv-1" });
      const result = await client.waitAndRedeem("rv-1", { tool: "wire_transfer" }, { timeoutMs: 30 });
      expect(result.allowed).toBe(true);
      expect(mockFetch.mock.calls[1][0]).toContain("/v1/queue/rv-1/redeem");
    });
  });

  // ── redeemReview ──────────────────────────────────────────────────────────

  describe("redeemReview()", () => {
    it("returns the refusal result on 403 instead of throwing", async () => {
      mockFetch.mockResolvedValueOnce({
        ok: false,
        status: 403,
        json: async () => ({ allowed: false, reason: "payload mismatch" }),
      });
      const result = await client.redeemReview("rv-1", { tool: "approve_refunds" });
      expect(result.allowed).toBe(false);
      expect(result.reason).toBe("payload mismatch");
    });

    it("returns the allowed result on 200", async () => {
      mockOK({ allowed: true, reason: "approved", review_id: "rv-1" });
      const result = await client.redeemReview("rv-1", { tool: "approve_refunds" });
      expect(result.allowed).toBe(true);
      expect(result.reason).toBe("approved");
    });
    it("maps review_id and trace_id from the engine to reviewId and traceId on 200", async () => {
      mockOK({ allowed: true, reason: "approved", review_id: "rv-1", trace_id: "tr-9" });
      const result = await client.redeemReview("rv-1", { tool: "approve_refunds" });
      expect(result.reviewId).toBe("rv-1");
      expect(result.traceId).toBe("tr-9");
      expect(result).not.toHaveProperty("review_id");
      expect(result).not.toHaveProperty("trace_id");
    });

    it("maps review_id and trace_id on the 403 refusal path too", async () => {
      mockFetch.mockResolvedValueOnce({
        ok: false,
        status: 403,
        json: async () => ({ allowed: false, reason: "payload mismatch", review_id: "rv-1", trace_id: "tr-10" }),
      });
      const result = await client.redeemReview("rv-1", { tool: "approve_refunds" });
      expect(result.allowed).toBe(false);
      expect(result.reviewId).toBe("rv-1");
      expect(result.traceId).toBe("tr-10");
    });

    it("leaves reviewId and traceId unset when the engine does not send them", async () => {
      mockOK({ allowed: true, reason: "approved" });
      const result = await client.redeemReview("rv-1", { tool: "approve_refunds" });
      expect(result).toEqual({ allowed: true, reason: "approved" });
    });

    it("throws AuthEngineError on other HTTP errors", async () => {
      mockError(500, "engine error");
      await expect(
        client.redeemReview("rv-1", { tool: "approve_refunds" })
      ).rejects.toBeInstanceOf(AuthEngineError);
    });
  });
});
