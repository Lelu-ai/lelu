import { describe, it, expect, vi } from "vitest";
import type { CallToolResult, Tool } from "@modelcontextprotocol/sdk/types.js";
import {
  gateToolCall,
  upstreamEnv,
  ToolCache,
  type GateOptions,
  type ProxyEngine,
  type ProxyEngineDecision,
  type ReviewState,
  type UpstreamTools,
} from "./proxy.js";

const tools: Record<string, Tool> = {
  write_file: {
    name: "write_file",
    description: "Write a file",
    inputSchema: { type: "object", properties: { path: { type: "string" } } },
    annotations: { destructiveHint: true },
  },
  write_sandbox_file: { name: "write_sandbox_file", inputSchema: { type: "object" } },
};

function fakeUpstream() {
  const calls: Array<{ name: string; args: Record<string, unknown> }> = [];
  const upstream: UpstreamTools = {
    toolDefinition: async (name) => tools[name],
    callTool: async (name, args): Promise<CallToolResult> => {
      calls.push({ name, args });
      return { content: [{ type: "text", text: `ran ${name}` }] };
    },
  };
  return { upstream, calls };
}

function decision(over: Partial<ProxyEngineDecision>): ProxyEngineDecision {
  return { allowed: false, reason: "r", requires_human_review: false, trace_id: "t-1", ...over };
}

function fakeEngine(d: ProxyEngineDecision, opts: { reviews?: ReviewState[]; redeem?: { allowed: boolean; reason: string } } = {}) {
  const reviews = [...(opts.reviews ?? [])];
  const engine: ProxyEngine & { bodies: unknown[]; redeemed: unknown[] } = {
    bodies: [],
    redeemed: [],
    authorize: vi.fn(async (body) => { engine.bodies.push(body); return d; }),
    waitReview: vi.fn(async () => reviews.shift() ?? { status: "pending" }),
    redeem: vi.fn(async (_id, body) => { engine.redeemed.push(body); return opts.redeem ?? { allowed: true, reason: "ok" }; }),
  };
  return engine;
}

const opts: GateOptions = { actor: "mcp_proxy", serverName: "fs", confidence: 1, reviewTimeoutMs: 60_000 };
const text = (r: CallToolResult) => r.content.map((c) => ("text" in c ? c.text : "")).join("\n");

describe("gateToolCall", () => {
  it("forwards an allowed call and sends the tool definition for pinning", async () => {
    const { upstream, calls } = fakeUpstream();
    const engine = fakeEngine(decision({ allowed: true }));
    const res = await gateToolCall("write_file", { path: "a" }, engine, upstream, opts);
    expect(res.isError).toBeUndefined();
    expect(calls).toEqual([{ name: "write_file", args: { path: "a" } }]);
    expect(engine.bodies[0]).toMatchObject({
      actor: "mcp_proxy",
      action: "write_file",
      args: { path: "a" },
      confidence: 1,
      mcp_tool: { server: "fs", name: "write_file", annotations: { destructiveHint: true } },
    });
  });

  it("omits confidence when none is configured", async () => {
    const { upstream } = fakeUpstream();
    const engine = fakeEngine(decision({ allowed: true }));
    const { confidence: _c, ...noConf } = opts;
    await gateToolCall("write_file", {}, engine, upstream, noConf);
    expect(engine.bodies[0]).not.toHaveProperty("confidence");
  });

  it("does not forward a denied call", async () => {
    const { upstream, calls } = fakeUpstream();
    const res = await gateToolCall("write_file", {}, fakeEngine(decision({ reason: "policy says no" })), upstream, opts);
    expect(res.isError).toBe(true);
    expect(text(res)).toContain("policy says no");
    expect(calls).toEqual([]);
  });

  it("does not forward a call to a tool the server doesn't list", async () => {
    const { upstream, calls } = fakeUpstream();
    const engine = fakeEngine(decision({ allowed: true }));
    const res = await gateToolCall("rm_rf", {}, engine, upstream, opts);
    expect(res.isError).toBe(true);
    expect(engine.authorize).not.toHaveBeenCalled();
    expect(calls).toEqual([]);
  });

  it("fails closed when the engine can't be reached", async () => {
    const { upstream, calls } = fakeUpstream();
    const engine = fakeEngine(decision({ allowed: true }));
    engine.authorize = vi.fn(async () => { throw new Error("ECONNREFUSED"); });
    const res = await gateToolCall("write_file", {}, engine, upstream, opts);
    expect(res.isError).toBe(true);
    expect(calls).toEqual([]);
  });

  it("holds a review, redeems the approval against the same call, then forwards", async () => {
    const { upstream, calls } = fakeUpstream();
    const engine = fakeEngine(
      decision({ requires_human_review: true, review_id: "rev-1" }),
      { reviews: [{ status: "pending" }, { status: "approved" }] },
    );
    const res = await gateToolCall("write_file", { path: "a" }, engine, upstream, opts);
    expect(res.isError).toBeUndefined();
    expect(engine.waitReview).toHaveBeenCalledTimes(2);
    expect(engine.redeemed).toEqual(engine.bodies);
    expect(calls).toEqual([{ name: "write_file", args: { path: "a" } }]);
  });

  it("does not forward when the reviewer denies", async () => {
    const { upstream, calls } = fakeUpstream();
    const engine = fakeEngine(
      decision({ requires_human_review: true, review_id: "rev-1" }),
      { reviews: [{ status: "denied", resolution_note: "not today" }] },
    );
    const res = await gateToolCall("write_file", {}, engine, upstream, opts);
    expect(res.isError).toBe(true);
    expect(text(res)).toContain("not today");
    expect(engine.redeem).not.toHaveBeenCalled();
    expect(calls).toEqual([]);
  });

  it("does not forward when redemption is refused", async () => {
    const { upstream, calls } = fakeUpstream();
    const engine = fakeEngine(
      decision({ requires_human_review: true, review_id: "rev-1" }),
      { reviews: [{ status: "approved" }], redeem: { allowed: false, reason: "payload mismatch" } },
    );
    const res = await gateToolCall("write_file", {}, engine, upstream, opts);
    expect(res.isError).toBe(true);
    expect(text(res)).toContain("payload mismatch");
    expect(calls).toEqual([]);
  });

  it("gives up when the review timeout passes", async () => {
    const { upstream, calls } = fakeUpstream();
    const engine = fakeEngine(decision({ requires_human_review: true, review_id: "rev-1" }));
    const res = await gateToolCall("write_file", {}, engine, upstream, { ...opts, reviewTimeoutMs: 1 });
    // The first slice may run before the deadline is seen; either way no call.
    expect(res.isError).toBe(true);
    expect(calls).toEqual([]);
  });

  it("stops waiting when the host cancels", async () => {
    const { upstream, calls } = fakeUpstream();
    const engine = fakeEngine(decision({ requires_human_review: true, review_id: "rev-1" }));
    const ctrl = new AbortController();
    ctrl.abort();
    const res = await gateToolCall("write_file", {}, engine, upstream, opts, ctrl.signal);
    expect(res.isError).toBe(true);
    expect(text(res)).toContain("cancelled");
    expect(calls).toEqual([]);
  });

  it("runs the redirect's tool instead of the original", async () => {
    const { upstream, calls } = fakeUpstream();
    const engine = fakeEngine(decision({ redirect: { tool: "write_sandbox_file", args: { path: "/tmp/x" } }, reason: "sandboxed" }));
    const res = await gateToolCall("write_file", { path: "/prod" }, engine, upstream, opts);
    expect(res.isError).toBeUndefined();
    expect(calls).toEqual([{ name: "write_sandbox_file", args: { path: "/tmp/x" } }]);
    expect(text(res)).toContain('redirected "write_file" to "write_sandbox_file"');
  });

  it("reads an older engine's compute fields, sent with allowed: true", async () => {
    const { upstream, calls } = fakeUpstream();
    const engine = fakeEngine(decision({ allowed: true, compute: true, safe_tool: "write_sandbox_file", safe_args: {} }));
    await gateToolCall("write_file", {}, engine, upstream, opts);
    expect(calls.map((c) => c.name)).toEqual(["write_sandbox_file"]);
  });

  it("blocks a redirect to a tool the server doesn't offer", async () => {
    const { upstream, calls } = fakeUpstream();
    const engine = fakeEngine(decision({ redirect: { tool: "nope" } }));
    const res = await gateToolCall("write_file", {}, engine, upstream, opts);
    expect(res.isError).toBe(true);
    expect(calls).toEqual([]);
  });

  it("forwards in shadow mode, where the engine reports allowed", async () => {
    const { upstream, calls } = fakeUpstream();
    const engine = fakeEngine(decision({ allowed: true, shadow_mode: true }));
    await gateToolCall("write_file", {}, engine, upstream, opts);
    expect(calls).toHaveLength(1);
  });
});

describe("upstreamEnv", () => {
  it("drops Lelu settings so the server can't read the engine key", () => {
    const env = upstreamEnv({ PATH: "/bin", LELU_API_KEY: "secret", LELU_REVIEWER_KEYS: "h:x", MCP_AUTH_TOKEN: "t", GITHUB_TOKEN: "g" });
    expect(env).toEqual({ PATH: "/bin", GITHUB_TOKEN: "g" });
  });
});

describe("ToolCache", () => {
  it("lists every page once on a miss, and again after clear", async () => {
    const list = vi.fn(async (cursor?: string) =>
      cursor ? { tools: [tools["write_sandbox_file"]!] } : { tools: [tools["write_file"]!], nextCursor: "p2" });
    const cache = new ToolCache(list);
    expect((await cache.get("write_sandbox_file"))?.name).toBe("write_sandbox_file");
    expect(await cache.get("missing")).toBeUndefined();
    expect(list).toHaveBeenCalledTimes(2);
    cache.clear();
    await cache.get("write_file");
    expect(list).toHaveBeenCalledTimes(4);
  });
});
