import { describe, it, expect, vi } from "vitest";
import type { Tool } from "@modelcontextprotocol/sdk/types.js";
import { PolicyToolFilter, type ProxyEngine } from "./proxy.js";

function makeTool(name: string): Tool {
  return { name, description: `tool ${name}`, inputSchema: { type: "object", properties: {} } };
}

function mockEngine(visibleImpl: ProxyEngine["visibleTools"]): ProxyEngine {
  return {
    authorize: vi.fn(),
    waitReview: vi.fn(),
    redeem: vi.fn(),
    scanOutput: vi.fn(),
    checkTool: vi.fn(),
    reportTaint: vi.fn(),
    visibleTools: visibleImpl,
  };
}

describe("PolicyToolFilter", () => {
  it("hides always-denied tools, keeps human_review/allowed tools, and caches by policy_digest", async () => {
    const visibleTools = vi.fn(async (_actor: string, _server: string, tools: string[]) => ({
      visible: tools.filter((t) => !t.includes("delete")),
      hidden: tools.filter((t) => t.includes("delete")).map((name) => ({ name, reason: "hard-denied" })),
      policy_digest: "digest-1",
    }));

    const logs: string[] = [];
    const onPolicyChanged = vi.fn();
    const filter = new PolicyToolFilter(mockEngine(visibleTools), {
      actor: "cloud_customer",
      serverName: "crm",
      log: (m) => logs.push(m),
      onPolicyChanged,
    });

    const tools = [makeTool("delete_user"), makeTool("get_user"), makeTool("refund_order")];
    const r1 = await filter.filter(tools);
    expect(r1.visible.map((t) => t.name)).toEqual(["get_user", "refund_order"]);
    expect(r1.hidden).toEqual([{ name: "delete_user", reason: "hard-denied" }]);
    expect(visibleTools).toHaveBeenCalledTimes(1);
    expect(onPolicyChanged).not.toHaveBeenCalled();

    // Second listing with same policy_digest uses cache (0 extra round trips).
    const r2 = await filter.filter(tools);
    expect(r2.visible.map((t) => t.name)).toEqual(["get_user", "refund_order"]);
    expect(visibleTools).toHaveBeenCalledTimes(1);

    // When policy_digest changes, cache is invalidated and onPolicyChanged fires.
    filter.observePolicyDigest("digest-2");
    expect(onPolicyChanged).toHaveBeenCalledTimes(1);

    await filter.filter(tools);
    expect(visibleTools).toHaveBeenCalledTimes(2);
    expect(logs.some((l) => l.includes('hiding "delete_user" by policy'))).toBe(true);
  });
});
