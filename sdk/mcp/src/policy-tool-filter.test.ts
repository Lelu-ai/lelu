import { describe, it, expect, vi } from "vitest";
import type { Tool } from "@modelcontextprotocol/sdk/types.js";
import { gateToolCall, PolicyToolFilter, type ProxyEngine, type UpstreamTools } from "./proxy.js";

function makeTool(name: string): Tool {
  return { name, description: `tool ${name}`, inputSchema: { type: "object", properties: {} } };
}

function mockEngine(overrides: Partial<ProxyEngine> = {}): ProxyEngine {
  return {
    authorize: vi.fn(async () => ({
      allowed: true,
      reason: "allowed",
      requires_human_review: false,
      policy_digest: "digest-1",
    })),
    waitReview: vi.fn(),
    redeem: vi.fn(),
    scanOutput: vi.fn(async () => ({ detected: false })),
    checkTool: vi.fn(),
    reportTaint: vi.fn(),
    ...overrides,
  };
}

describe("PolicyToolFilter", () => {
  it("hides always-denied tools, keeps human_review/allowed tools, and caches by policy_digest + TTL", async () => {
    let nowMs = 1_000;
    const visibleTools = vi.fn(async (_actor: string, _server: string, tools: string[]) => ({
      visible: tools.filter((t) => !t.includes("delete")),
      hidden: tools.filter((t) => t.includes("delete")).map((name) => ({ name, reason: "hard-denied" })),
      policy_digest: "digest-1",
    }));

    const logs: string[] = [];
    const onPolicyChanged = vi.fn();
    const filter = new PolicyToolFilter(mockEngine({ visibleTools }), {
      actor: "cloud_customer",
      serverName: "crm",
      log: (m) => logs.push(m),
      onPolicyChanged,
      maxCacheAgeMs: 60_000,
      now: () => nowMs,
    });

    const tools = [makeTool("delete_user"), makeTool("get_user"), makeTool("refund_order")];
    const r1 = await filter.filter(tools);
    expect(r1.visible.map((t) => t.name)).toEqual(["get_user", "refund_order"]);
    expect(r1.hidden).toEqual([{ name: "delete_user", reason: "hard-denied" }]);
    expect(visibleTools).toHaveBeenCalledTimes(1);
    expect(onPolicyChanged).not.toHaveBeenCalled();

    // Second listing within TTL uses cache (0 extra round trips).
    nowMs += 30_000;
    const r2 = await filter.filter(tools);
    expect(r2.visible.map((t) => t.name)).toEqual(["get_user", "refund_order"]);
    expect(visibleTools).toHaveBeenCalledTimes(1);

    // After TTL expires, re-checks even while idle.
    nowMs += 60_000;
    await filter.filter(tools);
    expect(visibleTools).toHaveBeenCalledTimes(2);
    expect(logs.some((l) => l.includes('hiding "delete_user" by policy'))).toBe(true);
  });

  it("clears cache and triggers onPolicyChanged when authorize returns a new policy_digest", async () => {
    let digest = "digest-1";
    const visibleTools = vi.fn(async (_actor: string, _server: string, tools: string[]) => ({
      visible: digest === "digest-1" ? tools.filter((t) => t !== "delete_repo") : tools,
      hidden: digest === "digest-1" ? [{ name: "delete_repo", reason: "denied" }] : [],
      policy_digest: digest,
    }));

    const engine = mockEngine({
      visibleTools,
      authorize: vi.fn(async () => ({
        allowed: true,
        reason: "ok",
        requires_human_review: false,
        policy_digest: digest,
      })),
    });

    const onPolicyChanged = vi.fn();
    const filter = new PolicyToolFilter(engine, {
      actor: "triage",
      serverName: "repo",
      onPolicyChanged,
    });

    const tools = [makeTool("read_file"), makeTool("delete_repo")];
    const first = await filter.filter(tools);
    expect(first.visible.map((t) => t.name)).toEqual(["read_file"]);

    // Policy updated on engine; next authorize call observes digest-2.
    digest = "digest-2";
    const upstream: UpstreamTools = {
      toolDefinition: async (name) => tools.find((t) => t.name === name),
      callTool: async () => ({ content: [{ type: "text", text: "ok" }] }),
    };

    await gateToolCall("read_file", {}, engine, upstream, {
      actor: "triage",
      serverName: "repo",
      reviewTimeoutMs: 5_000,
      scanOutputs: false,
      imageAllowlist: [],
      onPolicyDigest: (d) => filter.observePolicyDigest(d),
    });

    expect(onPolicyChanged).toHaveBeenCalledTimes(1);
    const second = await filter.filter(tools);
    expect(second.visible.map((t) => t.name)).toEqual(["read_file", "delete_repo"]);
    expect(visibleTools).toHaveBeenCalledTimes(2);
  });

  it("fails open and does not cache when visibleTools throws", async () => {
    const visibleTools = vi
      .fn()
      .mockRejectedValueOnce(new Error("engine timeout"))
      .mockResolvedValueOnce({
        visible: ["get_user"],
        hidden: [{ name: "delete_user", reason: "denied" }],
        policy_digest: "digest-1",
      });

    const logs: string[] = [];
    const filter = new PolicyToolFilter(mockEngine({ visibleTools }), {
      actor: "cloud_customer",
      serverName: "crm",
      log: (m) => logs.push(m),
    });

    const tools = [makeTool("delete_user"), makeTool("get_user")];
    const fallback = await filter.filter(tools);
    expect(fallback.visible.map((t) => t.name)).toEqual(["delete_user", "get_user"]);
    expect(fallback.hidden).toEqual([]);
    expect(logs.some((l) => l.includes("policy filter unavailable (engine timeout); showing all tools"))).toBe(true);

    // Failure was not cached, so next call retries visibleTools.
    const retried = await filter.filter(tools);
    expect(retried.visible.map((t) => t.name)).toEqual(["get_user"]);
    expect(visibleTools).toHaveBeenCalledTimes(2);
  });
});
