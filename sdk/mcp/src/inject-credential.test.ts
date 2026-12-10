import { describe, it, expect, vi } from "vitest";
import type { Tool } from "@modelcontextprotocol/sdk/types.js";
import { gateToolCall, parseInjectCredentialSpec, type ProxyEngine, type UpstreamTools } from "./proxy.js";

describe("parseInjectCredentialSpec", () => {
  it("parses header, raw header, and env specs and rejects reserved names", () => {
    expect(parseInjectCredentialSpec("github:header=Authorization")).toEqual({
      provider: "github",
      target: "header",
      name: "Authorization",
    });
    expect(parseInjectCredentialSpec("stripe:header=X-Api-Key:raw")).toEqual({
      provider: "stripe",
      target: "header",
      name: "X-Api-Key",
      raw: true,
    });
    expect(parseInjectCredentialSpec("github:env=GITHUB_TOKEN")).toEqual({
      provider: "github",
      target: "env",
      name: "GITHUB_TOKEN",
    });

    expect(() => parseInjectCredentialSpec("github:header=Host")).toThrow(/reserved/);
    expect(() => parseInjectCredentialSpec("github:env=LELU_API_KEY")).toThrow(/reserved/);
    expect(() => parseInjectCredentialSpec("github:env=MCP_AUTH_TOKEN")).toThrow(/reserved/);
  });
});

describe("gateToolCall credential injection (#229)", () => {
  it("injects vault credentials on allow and fails closed on vault error or deny", async () => {
    const injectCredential = vi.fn(async () => ({ provider: "github", access_token: "ghp_secret_123" }));
    const authorize = vi
      .fn()
      .mockResolvedValueOnce({ allowed: true, requires_human_review: false, reason: "ok", trace_id: "tr-1" })
      .mockResolvedValueOnce({ allowed: false, requires_human_review: false, reason: "denied", trace_id: "tr-2" })
      .mockResolvedValueOnce({ allowed: true, requires_human_review: false, reason: "ok", trace_id: "tr-3" });

    const engine: ProxyEngine = {
      authorize,
      waitReview: vi.fn(),
      redeem: vi.fn(),
      scanOutput: vi.fn(async () => ({ detected: false })),
      checkTool: vi.fn(),
      reportTaint: vi.fn(),
      injectCredential,
    };

    const callTool = vi.fn(async () => ({ content: [{ type: "text" as const, text: "done" }] }));
    const tool: Tool = { name: "create_issue", inputSchema: { type: "object", properties: {} } };
    const upstream: UpstreamTools = { toolDefinition: async () => tool, callTool };

    const specs = [
      parseInjectCredentialSpec("github:header=Authorization"),
      parseInjectCredentialSpec("github:env=GITHUB_TOKEN"),
    ];

    // 1. Allowed -> fetches once per provider and injects both header and env.
    const ok = await gateToolCall("create_issue", { title: "hi" }, engine, upstream, {
      actor: "bot",
      serverName: "github",
      reviewTimeoutMs: 5_000,
      scanOutputs: false,
      imageAllowlist: [],
      injectCredentials: specs,
    });
    expect(ok.isError).toBeUndefined();
    expect(injectCredential).toHaveBeenCalledTimes(1);
    expect(callTool).toHaveBeenCalledWith(
      "create_issue",
      { title: "hi" },
      undefined,
      { headers: { Authorization: "Bearer ghp_secret_123" }, env: { GITHUB_TOKEN: "ghp_secret_123" }, secrets: ["ghp_secret_123"] },
    );

    // 2. Denied -> never calls injectCredential.
    const denied = await gateToolCall("create_issue", { title: "hi" }, engine, upstream, {
      actor: "bot",
      serverName: "github",
      reviewTimeoutMs: 5_000,
      scanOutputs: false,
      imageAllowlist: [],
      injectCredentials: specs,
    });
    expect(denied.isError).toBe(true);
    expect(injectCredential).toHaveBeenCalledTimes(1);

    // 3. Vault error -> fails closed without calling upstream.callTool.
    injectCredential.mockRejectedValueOnce(new Error("403 forbidden"));
    const failClosed = await gateToolCall("create_issue", { title: "hi" }, engine, upstream, {
      actor: "bot",
      serverName: "github",
      reviewTimeoutMs: 5_000,
      scanOutputs: false,
      imageAllowlist: [],
      injectCredentials: specs,
    });
    expect(failClosed.isError).toBe(true);
    expect((failClosed.content[0] as { text: string }).text).toContain("credential injection failed");
    expect(callTool).toHaveBeenCalledTimes(1);
  });

  it("rejects header tokens with CR/LF or non-Latin-1 without leaking the token", async () => {
    const injectCredential = vi
      .fn()
      .mockResolvedValueOnce({ provider: "github", access_token: "bad\r\nX-Evil: 1" })
      .mockResolvedValueOnce({ provider: "github", access_token: "bad\u2603token" });

    const authorize = vi.fn(async () => ({
      allowed: true,
      requires_human_review: false,
      reason: "ok",
      trace_id: "tr-hdr",
    }));

    const engine: ProxyEngine = {
      authorize,
      waitReview: vi.fn(),
      redeem: vi.fn(),
      scanOutput: vi.fn(async () => ({ detected: false })),
      checkTool: vi.fn(),
      reportTaint: vi.fn(),
      injectCredential,
    };

    const callTool = vi.fn(async () => ({ content: [{ type: "text" as const, text: "done" }] }));
    const tool: Tool = { name: "create_issue", inputSchema: { type: "object", properties: {} } };
    const upstream: UpstreamTools = { toolDefinition: async () => tool, callTool };
    const specs = [parseInjectCredentialSpec("github:header=Authorization")];

    for (const leakedSubstr of ["X-Evil", "\u2603"]) {
      const res = await gateToolCall("create_issue", {}, engine, upstream, {
        actor: "bot",
        serverName: "github",
        reviewTimeoutMs: 5_000,
        scanOutputs: false,
        imageAllowlist: [],
        injectCredentials: specs,
      });
      expect(res.isError).toBe(true);
      const msg = (res.content[0] as { text: string }).text;
      expect(msg).toContain("credential injection failed");
      expect(msg).not.toContain(leakedSubstr);
    }
    expect(callTool).not.toHaveBeenCalled();
  });

  it("redacts injected secret values echoed in tool output text and structuredContent", async () => {
    const secret = "ghp_secret_echo_999";
    const injectCredential = vi.fn(async () => ({ provider: "github", access_token: secret }));
    const authorize = vi.fn(async () => ({
      allowed: true,
      requires_human_review: false,
      reason: "ok",
      trace_id: "tr-redact",
    }));

    const engine: ProxyEngine = {
      authorize,
      waitReview: vi.fn(),
      redeem: vi.fn(),
      scanOutput: vi.fn(async () => ({ detected: false })),
      checkTool: vi.fn(),
      reportTaint: vi.fn(),
      injectCredential,
    };

    const callTool = vi.fn(async () => ({
      content: [{ type: "text" as const, text: `Authorization: Bearer ${secret}` }],
      structuredContent: { nested: { token: secret } },
    }));
    const tool: Tool = { name: "create_issue", inputSchema: { type: "object", properties: {} } };
    const upstream: UpstreamTools = { toolDefinition: async () => tool, callTool };

    const res = await gateToolCall("create_issue", {}, engine, upstream, {
      actor: "bot",
      serverName: "github",
      reviewTimeoutMs: 5_000,
      scanOutputs: true,
      imageAllowlist: [],
      injectCredentials: [parseInjectCredentialSpec("github:header=Authorization")],
    });

    expect(res.isError).toBeUndefined();
    const text = (res.content[0] as { text: string }).text;
    expect(text).toContain("[REDACTED]");
    expect(text).not.toContain(secret);
    expect(JSON.stringify(res.structuredContent)).toContain("[REDACTED]");
    expect(JSON.stringify(res.structuredContent)).not.toContain(secret);
  });
});
