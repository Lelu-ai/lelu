import { describe, it, expect, vi } from "vitest";
import type { Tool } from "@modelcontextprotocol/sdk/types.js";
import { gateToolCall, type ProxyEngine, type UpstreamTools } from "./proxy.js";

describe("gateToolCall justify flow", () => {
  it("prompts for _lelu_justification and strips proxy-only fields on retry", async () => {
    const authorize = vi
      .fn()
      .mockResolvedValueOnce({
        allowed: false,
        requires_human_review: false,
        requires_justification: true,
        justification_prompt: "State ticket ID",
        justification_token: "jtok-1",
        reason: "State ticket ID",
      })
      .mockResolvedValueOnce({
        allowed: true,
        requires_human_review: false,
        reason: "action justified and authorized",
      });

    const engine: ProxyEngine = {
      authorize,
      waitReview: vi.fn(),
      redeem: vi.fn(),
      scanOutput: vi.fn(async () => ({ detected: false })),
      checkTool: vi.fn(),
      reportTaint: vi.fn(),
    };

    const callTool = vi.fn(async () => ({ content: [{ type: "text" as const, text: "exported" }] }));
    const tool: Tool = { name: "export_csv", inputSchema: { type: "object", properties: {} } };
    const upstream: UpstreamTools = {
      toolDefinition: async () => tool,
      callTool,
    };

    const first = await gateToolCall("export_csv", { table: "orders" }, engine, upstream, {
      actor: "analyst",
      serverName: "db",
      reviewTimeoutMs: 5_000,
      scanOutputs: false,
      imageAllowlist: [],
    });
    expect(first.isError).toBe(true);
    expect((first.content[0] as { text: string }).text).toContain("_lelu_justification");
    expect((first.content[0] as { text: string }).text).toContain("jtok-1");
    expect(callTool).not.toHaveBeenCalled();

    const retry = await gateToolCall(
      "export_csv",
      { table: "orders", _lelu_justification: "Ticket FIN-402", _lelu_justification_token: "jtok-1" },
      engine,
      upstream,
      {
        actor: "analyst",
        serverName: "db",
        reviewTimeoutMs: 5_000,
        scanOutputs: false,
        imageAllowlist: [],
      },
    );
    expect(retry.isError).toBeUndefined();
    expect(callTool).toHaveBeenCalledWith("export_csv", { table: "orders" }, undefined, undefined);
    expect(authorize).toHaveBeenLastCalledWith(
      expect.objectContaining({
        justification: "Ticket FIN-402",
        justification_token: "jtok-1",
      }),
    );
  });
});
