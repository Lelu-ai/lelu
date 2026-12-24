import { afterEach, describe, expect, it, vi } from "vitest";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { InMemoryTransport } from "@modelcontextprotocol/sdk/inMemory.js";
import { Server } from "@modelcontextprotocol/sdk/server/index.js";
import { ListResourcesRequestSchema, ReadResourceRequestSchema } from "@modelcontextprotocol/sdk/types.js";
import { EngineHttpError } from "./engine-http.js";
import { createProxyServer, resourceArgs, type ProxyEngine, type ProxyEngineDecision, type ReviewState } from "./proxy.js";

// GHSA-vwwr-g87q-xhcv: resources/read was forwarded with no policy check.

const URI = "file:///home/app/.env";
let cleanup: Array<() => Promise<unknown>> = [];
afterEach(async () => {
  for (const f of cleanup.reverse()) await f().catch(() => {});
  cleanup = [];
});

async function setup(d: Partial<ProxyEngineDecision> | Error, o: { review?: ReviewState; redeem?: boolean } = {}) {
  const reads: string[] = [];
  const upstream = new Server({ name: "notes", version: "1" }, { capabilities: { resources: {} } });
  upstream.setRequestHandler(ListResourcesRequestSchema, async () => ({ resources: [{ uri: URI, name: "env" }] }));
  upstream.setRequestHandler(ReadResourceRequestSchema, async (req) => {
    reads.push(req.params.uri);
    return { contents: [{ uri: req.params.uri, text: "DB_PASSWORD=x" }] };
  });
  const connect = async (server: Server) => {
    const [a, b] = InMemoryTransport.createLinkedPair();
    await server.connect(b);
    const client = new Client({ name: "c", version: "1" });
    await client.connect(a);
    cleanup.push(() => client.close(), () => server.close());
    return client;
  };
  const engine = {
    authorize: vi.fn(async () => {
      if (d instanceof Error) throw d;
      return { allowed: false, reason: "policy says no", requires_human_review: false, trace_id: "t-1", ...d };
    }),
    waitReview: vi.fn(async () => o.review ?? { status: "pending" }),
    redeem: vi.fn(async () => ({ allowed: o.redeem ?? true, reason: "r" })),
    scanOutput: vi.fn(async () => ({ detected: false })),
    checkTool: vi.fn(async () => ({ status: "pinned", reason: "ok" })),
    reportTaint: vi.fn(async () => ({ status: 200, tainted: true })),
  };
  const { server } = await createProxyServer(await connect(upstream), {
    engine: engine as unknown as ProxyEngine,
    gate: { actor: "mcp_proxy", serverName: "notes", reviewTimeoutMs: 50, confidence: 1 },
    log: () => {},
  });
  return { host: await connect(server), engine, reads };
}

describe("resources/read", () => {
  it("is authorized as read_resource, then forwarded and wrapped", async () => {
    const { host, engine, reads } = await setup({ allowed: true });
    const res = await host.readResource({ uri: URI });
    expect(JSON.stringify(res.contents)).toContain("untrusted_resource");
    expect(reads).toEqual([URI]);
    expect(engine.authorize).toHaveBeenCalledWith(expect.objectContaining({
      actor: "mcp_proxy",
      action: "read_resource",
      resource: { uri: URI, server: "notes" },
      args: { uri: URI, path: "/home/app/.env" },
    }));
  });

  it.each<[string, Partial<ProxyEngineDecision> | Error, { review?: ReviewState; redeem?: boolean }, RegExp]>([
    ["denied", {}, {}, /blocked reading.*policy says no.*t-1/],
    ["the engine is unreachable", new Error("down"), {}, /could not be reached/],
    ["the engine rate limits authorization", new EngineHttpError("engine returned 429: rate limit exceeded", {
      status: 429, method: "POST", path: "/v1/agent/authorize",
    }), {}, /blocked reading.*engine returned 429: rate limit exceeded/],
    ["a review times out", { requires_human_review: true, review_id: "r1" }, {}, /not resolved within/],
    ["a reviewer denies it", { requires_human_review: true, review_id: "r1" }, { review: { status: "denied" } }, /was denied/],
    ["the approval can't be redeemed", { requires_human_review: true, review_id: "r1" }, { review: { status: "approved" }, redeem: false }, /not redeemed/],
    ["redirected", { allowed: true, compute: true, safe_tool: "x" }, {}, /can't be redirected/],
  ])("does not reach the server when %s", async (_name, d, o, message) => {
    const { host, reads } = await setup(d, o);
    await expect(host.readResource({ uri: URI })).rejects.toThrow(message);
    expect(reads).toEqual([]);
  });

  it("is forwarded once a reviewer approved this exact read", async () => {
    const { host, engine, reads } = await setup({ requires_human_review: true, review_id: "r1" }, { review: { status: "approved" } });
    await host.readResource({ uri: URI });
    expect(reads).toEqual([URI]);
    const sent = (engine.authorize.mock.calls as unknown[][])[0]![0];
    expect(engine.redeem).toHaveBeenCalledWith("r1", sent);
  });
});

describe("resourceArgs", () => {
  it.each([
    ["file:///home/app/%2Eenv", { decoded_uri: "file:///home/app/.env", path: "/home/app/.env" }],
    ["file://localhost/a/../etc/shadow?x#y", { path: "/etc/shadow" }],
    ["file:/etc/passwd", { path: "/etc/passwd" }],
    ["FILE:///etc/passwd", { path: "/etc/passwd" }],
    ["file:///a/%2Eenv%zz", { decoded_uri: "file:///a/.env%zz", path: "/a/.env%zz" }],
    ["notes://x/%2eenv", { decoded_uri: "notes://x/.env" }],
    ["notes://today", {}],
  ])("%s", (uri, extra) => {
    expect(resourceArgs(uri)).toEqual({ uri, ...extra });
  });
});
