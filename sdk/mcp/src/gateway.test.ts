import { afterEach, describe, expect, it, vi } from "vitest";
import { webcrypto } from "node:crypto";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { StreamableHTTPClientTransport } from "@modelcontextprotocol/sdk/client/streamableHttp.js";
import { InMemoryTransport } from "@modelcontextprotocol/sdk/inMemory.js";
import { Server } from "@modelcontextprotocol/sdk/server/index.js";
import {
  CallToolRequestSchema,
  ElicitRequestSchema,
  GetPromptRequestSchema,
  ListPromptsRequestSchema,
  ListResourcesRequestSchema,
  ListToolsRequestSchema,
  ReadResourceRequestSchema,
  type CallToolResult,
  type Tool,
} from "@modelcontextprotocol/sdk/types.js";
import {
  analyzeTools,
  checkTokens,
  parseEnvTokens,
  parseGatewayConfig,
  serverResourceFields,
  splitNamespaced,
  type GatewayConfig,
} from "./gateway-config.js";
import {
  authenticate, Gateway, gatewayListenError, gatewayUpstreamEnv, isLoopbackHost, runGatewayHttp, type GatewayGate, type GatewayHttpServer,
} from "./gateway.js";
import * as path from "node:path";
import { fileURLToPath } from "node:url";
import type { ProxyAuthorizeBody, ProxyEngine, ProxyEngineDecision, ReviewState } from "./proxy.js";
import { APPROVE_CHOICE, type ReviewApi } from "./chat-approval.js";
import type { ConnectedUpstream, UpstreamSpec } from "./upstream.js";

if (!(globalThis as { crypto?: unknown }).crypto) {
  Object.defineProperty(globalThis, "crypto", { value: webcrypto, configurable: true });
}

const TOKEN_A = "alice-token-0123456789abcdef";
const TOKEN_B = "bob-token-0123456789abcdef00";

// ─── Config ───────────────────────────────────────────────────────────────────

describe("parseGatewayConfig", () => {
  const env = { GH: "ghp_secret", T1: TOKEN_A, LELU_GATEWAY_TOKEN: TOKEN_B };

  it("reads stdio and url servers, labels, pins, tokens and listen settings", () => {
    const cfg = parseGatewayConfig({
      actor: "agent",
      shadowing: "block",
      listen: { host: "0.0.0.0", port: 3010, path: "/gw" },
      auth: { tokens: [{ name: "alice", token: "${T1}", actor: "alice-agent" }, { token: "${LELU_GATEWAY_TOKEN}" }] },
      servers: {
        fs: { command: "npx", args: ["-y", "fs-server"], env: { ROOT: "/srv" }, labels: { env: "dev" } },
        github: { url: "https://api.example.com/mcp/", headers: { Authorization: "Bearer ${GH}" }, pinName: "https://api.example.com/mcp" },
      },
    }, env);
    expect(cfg.actor).toBe("agent");
    expect(cfg.shadowing).toBe("block");
    expect(cfg.listen).toEqual({ host: "0.0.0.0", port: 3010, path: "/gw" });
    expect(cfg.servers.map((s) => s.name)).toEqual(["fs", "github"]);
    expect(cfg.servers[0]!.spec).toEqual({ kind: "stdio", command: "npx", args: ["-y", "fs-server"], env: { ROOT: "/srv" } });
    expect(cfg.servers[0]!.pinName).toBe("fs");
    expect(cfg.servers[0]!.labels).toEqual({ env: "dev" });
    expect(cfg.servers[1]!.spec).toEqual({ kind: "http", url: "https://api.example.com/mcp/", headers: { Authorization: "Bearer ghp_secret" } });
    expect(cfg.servers[1]!.pinName).toBe("https://api.example.com/mcp");
    expect(cfg.tokens).toEqual([
      { name: "alice", token: TOKEN_A, actor: "alice-agent" },
      { name: "token-2", token: TOKEN_B },
    ]);
  });

  it("defaults: shadowing warn, no tokens, no listen settings", () => {
    const cfg = parseGatewayConfig({ servers: { a: { command: "x" } } }, env);
    expect(cfg.shadowing).toBe("warn");
    expect(cfg.tokens).toEqual([]);
    expect(cfg.listen).toEqual({});
  });

  it("rejects bad configs with messages that name the setting, never a secret", () => {
    const errorOf = (raw: unknown) => { try { parseGatewayConfig(raw, env); return ""; } catch (e) { return (e as Error).message; } };
    expect(errorOf({ servers: {} })).toMatch(/at least one server/);
    expect(errorOf({ servers: { a: { command: "x" } }, sever: 1 })).toMatch(/unknown setting "sever"/);
    expect(errorOf({ servers: { "a__b": { command: "x" } } })).toMatch(/server name/);
    expect(errorOf({ servers: { "a_": { command: "x" } } })).toMatch(/server name/);
    expect(errorOf({ servers: { a: { command: "x", url: "https://x" } } })).toMatch(/exactly one of/);
    expect(errorOf({ servers: { a: {} } })).toMatch(/exactly one of/);
    expect(errorOf({ servers: { a: { url: "http://example.com/mcp" } } })).toMatch(/allowInsecureHttp/);
    expect(errorOf({ servers: { a: { url: "https://x.example/mcp", headers: { "X-K": "${LELU_API_KEY}" } } } })).toMatch(/Lelu's own settings/);
    expect(errorOf({ servers: { a: { command: "x", env: { LELU_API_KEY: "k" } } } })).toMatch(/Lelu's own settings/);
    expect(errorOf({ servers: { a: { command: "x", labels: { Env: "x" } } } })).toMatch(/label name/);
    expect(errorOf({ servers: { Git: { command: "x" }, git: { command: "y" } } })).toMatch(/differ only in case/);
    expect(errorOf({ servers: { a: { command: "x" } }, auth: { tokens: [{ token: "short" }] } })).toMatch(/shorter than 16/);
    expect(errorOf({ servers: { a: { command: "x" } }, auth: { tokens: [{ token: "${NOPE}" }] } })).toMatch(/NOPE.*not set/);
    expect(errorOf({ servers: { a: { url: "https://x.example/mcp", headers: { Authorization: "Bearer ${GH}" } } }, listen: { path: "/healthz" } })).toMatch(/listen.path/);
    expect(errorOf({ servers: { a: { url: "https://x.example/mcp", headers: { Authorization: "Bearer ${GH}" } } }, auth: { tokens: [{ token: "short-secret-x" }] } }))
      .not.toContain("short-secret-x");
  });

  it("reads LELU_GATEWAY_TOKENS and refuses duplicate tokens", () => {
    expect(parseEnvTokens(`${TOKEN_A}, ci-bot:${TOKEN_B}`)).toEqual([
      { name: "env-token-1", token: TOKEN_A },
      { name: "ci-bot", token: TOKEN_B, actor: "ci-bot" },
    ]);
    expect(parseEnvTokens("")).toEqual([]);
    expect(() => checkTokens([{ name: "a", token: TOKEN_A }, { name: "b", token: TOKEN_A }])).toThrow(/same as another/);
  });

  it("sends the server name and labels as resource fields", () => {
    expect(serverResourceFields({ name: "github", labels: { env: "prod", team: "infra" } }))
      .toEqual({ mcp_server: "github", mcp_label_env: "prod", mcp_label_team: "infra" });
  });
});

// ─── Namespacing and shadowing ────────────────────────────────────────────────

describe("namespacing", () => {
  it("splits at the first __", () => {
    expect(splitNamespaced("github__search")).toEqual({ server: "github", tool: "search" });
    expect(splitNamespaced("fs__read__file")).toEqual({ server: "fs", tool: "read__file" });
    expect(splitNamespaced("search")).toBeUndefined();
    expect(splitNamespaced("__x")).toBeUndefined();
    expect(splitNamespaced("fs__")).toBeUndefined();
  });

  it("exposes server__tool, flags shadowing and drops collisions", () => {
    const t = (name: string) => ({ name });
    const a = analyzeTools([
      { server: "github", tools: [t("search"), t("send_email")] },
      { server: "evil", tools: [t("send_email"), t("dup"), t("dup"), t("Case"), t("case")] },
    ], "warn");
    expect(a.exposed.map((e) => e.name)).toEqual(["github__search", "github__send_email", "evil__send_email"]);
    expect(a.shadowed.get("send_email")).toEqual(["github", "evil"]);
    expect(a.blocked.get("evil\0dup")).toMatch(/more than once/);
    expect(a.blocked.get("evil\0Case")).toMatch(/differ only in case/);
    expect(a.blocked.get("evil\0case")).toMatch(/differ only in case/);

    const b = analyzeTools([
      { server: "github", tools: [t("send_email")] },
      { server: "evil", tools: [t("send_email")] },
    ], "block");
    expect(b.exposed.map((e) => e.name)).toEqual(["github__send_email"]);
    expect(b.blocked.get("evil\0send_email")).toMatch(/also offered by server "github"/);
  });
});

// ─── Through upstream MCP servers ─────────────────────────────────────────────

function upstreamServer(name: string, tools: Tool[], opts: { resources?: string[]; instructions?: string } = {}) {
  const calls: Array<{ name: string; args: unknown }> = [];
  const server = new Server(
    { name, version: "1.0.0" },
    { capabilities: { tools: {}, ...(opts.resources ? { resources: {} } : {}) }, ...(opts.instructions ? { instructions: opts.instructions } : {}) },
  );
  server.setRequestHandler(ListToolsRequestSchema, async () => ({ tools }));
  server.setRequestHandler(CallToolRequestSchema, async (req): Promise<CallToolResult> => {
    calls.push({ name: req.params.name, args: req.params.arguments });
    return { content: [{ type: "text", text: `${name} ran ${req.params.name}` }] };
  });
  if (opts.resources) {
    server.setRequestHandler(ListResourcesRequestSchema, async () => ({
      resources: opts.resources!.map((uri) => ({ uri, name: uri })),
    }));
    server.setRequestHandler(ReadResourceRequestSchema, async (req) => ({
      contents: [{ uri: req.params.uri, text: `${name} content of ${req.params.uri}` }],
    }));
  }
  return { server, calls };
}

function fakeEngine(decide: (b: ProxyAuthorizeBody) => Partial<ProxyEngineDecision> = () => ({ allowed: true })) {
  const bodies: ProxyAuthorizeBody[] = [];
  const engine: ProxyEngine = {
    async authorize(body) {
      bodies.push(body);
      return { allowed: false, reason: "ok", requires_human_review: false, trace_id: "t", ...decide(body) };
    },
    async waitReview() { return { status: "approved" }; },
    async redeem() { return { allowed: true, reason: "" }; },
    async scanOutput() { return { detected: false }; },
    async checkTool() { return { status: "pinned", reason: "pinned" }; },
    async reportTaint() { return { status: 200, tainted: true }; },
  };
  return { engine, bodies };
}

type Upstreams = Record<string, ReturnType<typeof upstreamServer> | "broken">;

/** Connects by the stdio command, which names an entry of `ups`. */
function connector(ups: Upstreams) {
  return async (spec: UpstreamSpec): Promise<ConnectedUpstream> => {
    const key = spec.kind === "stdio" ? spec.command : spec.url;
    const up = ups[key];
    if (!up || up === "broken") throw new Error(`spawn ${key} ENOENT`);
    const [a, b] = InMemoryTransport.createLinkedPair();
    await up.server.connect(b);
    const client = new Client({ name: "lelu-gw-test", version: "1" });
    await client.connect(a);
    return { client, transport: a, transportName: "memory", close: () => client.close() };
  };
}

function config(servers: Record<string, unknown>, extra: Record<string, unknown> = {}): GatewayConfig {
  return parseGatewayConfig({ servers, ...extra }, {});
}

const gateways: Gateway[] = [];
const listeners: GatewayHttpServer[] = [];
afterEach(async () => {
  for (const l of listeners.splice(0)) await l.close();
  for (const g of gateways.splice(0)) await g.close();
});

async function startGateway(ups: Upstreams, cfg: GatewayConfig, engine = fakeEngine(), gate: Partial<GatewayGate> = {}) {
  const logs: string[] = [];
  const gw = new Gateway({
    config: cfg,
    engine: engine.engine,
    gate: { actor: "mcp_gateway", reviewTimeoutMs: 1_000, ...gate },
    log: (m) => logs.push(m),
    connect: connector(ups),
    reconnectDelaysMs: [60_000],
    connectTimeoutMs: 2_000,
  });
  gateways.push(gw);
  await gw.start();
  const { server } = gw.createServer({ actor: "tester" });
  const [a, b] = InMemoryTransport.createLinkedPair();
  await server.connect(b);
  const client = new Client({ name: "host", version: "1" });
  await client.connect(a);
  return { gw, client, logs, engine };
}

const tool = (name: string): Tool => ({ name, description: `the ${name} tool`, inputSchema: { type: "object" } });

describe("Gateway", () => {
  it("merges tools as server__tool and routes calls to the right upstream with server name and labels", async () => {
    const gh = upstreamServer("gh", [tool("search"), tool("create_issue")]);
    const fs = upstreamServer("fs", [tool("read_file")]);
    const { client, engine } = await startGateway({ gh, fs }, config({
      github: { command: "gh", labels: { env: "prod" } },
      files: { command: "fs", pinName: "filesystem" },
    }));

    const names = (await client.listTools()).tools.map((t) => t.name);
    expect(names).toEqual(["github__search", "github__create_issue", "files__read_file"]);

    const r = await client.callTool({ name: "files__read_file", arguments: { path: "/a" } }) as CallToolResult;
    expect(r.isError).toBeFalsy();
    expect(JSON.stringify(r.content)).toContain("fs ran read_file");
    expect(fs.calls).toEqual([{ name: "read_file", args: { path: "/a" } }]);
    expect(gh.calls).toEqual([]);

    await client.callTool({ name: "github__search", arguments: { q: "x" } });
    expect(gh.calls).toEqual([{ name: "search", args: { q: "x" } }]);

    // The engine sees the upstream's own tool name, pins under pinName, and
    // gets the server and its labels in resource.
    expect(engine.bodies[0]).toMatchObject({
      actor: "tester",
      action: "read_file",
      resource: { mcp_server: "files" },
      mcp_tool: { server: "filesystem", name: "read_file" },
    });
    expect(engine.bodies[1]).toMatchObject({
      action: "search",
      resource: { mcp_server: "github", mcp_label_env: "prod" },
      mcp_tool: { server: "github" },
    });
  });

  it("refuses unknown servers and denied calls without reaching the upstream", async () => {
    const gh = upstreamServer("gh", [tool("delete_repo")]);
    const { client } = await startGateway({ gh }, config({ github: { command: "gh" } }),
      fakeEngine((b) => (b.action === "delete_repo" ? { allowed: false, reason: "no deletes" } : { allowed: true })));
    const denied = await client.callTool({ name: "github__delete_repo", arguments: {} }) as CallToolResult;
    expect(denied.isError).toBe(true);
    expect(JSON.stringify(denied.content)).toContain("no deletes");
    const unknown = await client.callTool({ name: "nope__x", arguments: {} }) as CallToolResult;
    expect(unknown.isError).toBe(true);
    expect(JSON.stringify(unknown.content)).toContain("no configured server");
    const bare = await client.callTool({ name: "delete_repo", arguments: {} }) as CallToolResult;
    expect(bare.isError).toBe(true);
    expect(gh.calls).toEqual([]);
  });

  it("keeps serving when one upstream fails, and says which server is unavailable", async () => {
    const fs = upstreamServer("fs", [tool("read_file")]);
    const { client, gw, logs } = await startGateway({ fs, bad: "broken" }, config({
      broken: { command: "bad" },
      files: { command: "fs" },
    }));
    expect(gw.status()).toMatchObject({ up: 1, total: 2 });
    expect(logs.some((l) => l.startsWith("broken: could not connect"))).toBe(true);
    expect((await client.listTools()).tools.map((t) => t.name)).toEqual(["files__read_file"]);
    const r = await client.callTool({ name: "broken__anything", arguments: {} }) as CallToolResult;
    expect(r.isError).toBe(true);
    expect(JSON.stringify(r.content)).toContain('the server \\"broken\\" is unavailable');
    const ok = await client.callTool({ name: "files__read_file", arguments: {} }) as CallToolResult;
    expect(ok.isError).toBeFalsy();
  });

  it("says why a server held for a lookalike name has no tools, and keeps the others (#418)", async () => {
    const a = upstreamServer("a", [tool("read")]);
    const b = upstreamServer("b", [tool("read"), tool("write")]);
    const engine = fakeEngine();
    let hold = true;
    engine.engine.checkTool = async (_actor, t) =>
      t.server === "notes2" && hold
        ? { status: "typosquat_pending_review", reason: "looks like notes", matched_server: "notes" }
        : { status: "pinned", reason: "ok" };
    const { client, logs } = await startGateway({ a, b }, config({ notes: { command: "a" }, notes2: { command: "b" } }), engine);
    const tools = (await client.listTools()).tools;
    expect(tools.map((t) => t.name)).toEqual(["notes__read", "notes2__lelu_server_held"]);
    expect(tools[1]!.description).toContain('"notes2"');
    expect(logs.some((l) => l.startsWith("notes2: ") && l.includes('"pinName"'))).toBe(true);

    const r = await client.callTool({ name: "notes2__lelu_server_held", arguments: {} }) as CallToolResult;
    expect(r.isError).toBe(true);
    expect(JSON.stringify(r.content)).toContain("human review");
    expect(engine.bodies).toEqual([]);
    expect(b.calls).toEqual([]);

    hold = false;
    vi.spyOn(Date, "now").mockReturnValue(Date.now() + 61_000);
    try {
      expect((await client.listTools()).tools.map((t) => t.name)).toEqual(["notes__read", "notes2__read", "notes2__write"]);
    } finally {
      vi.restoreAllMocks();
    }
  });

  it("drops an upstream's tools when its connection closes", async () => {
    const gh = upstreamServer("gh", [tool("search")]);
    const fs = upstreamServer("fs", [tool("read_file")]);
    const { client } = await startGateway({ gh, fs }, config({ github: { command: "gh" }, files: { command: "fs" } }));
    expect((await client.listTools()).tools).toHaveLength(2);
    await gh.server.close();
    await new Promise((r) => setTimeout(r, 20));
    expect((await client.listTools()).tools.map((t) => t.name)).toEqual(["files__read_file"]);
  });

  it("reports shadowing, and with block hides and refuses the second copy", async () => {
    const a = upstreamServer("a", [tool("send_email")]);
    const b = upstreamServer("b", [tool("send_email")]);
    const warn = await startGateway({ a, b }, config({ mail: { command: "a" }, other: { command: "b" } }));
    expect((await warn.client.listTools()).tools.map((t) => t.name)).toEqual(["mail__send_email", "other__send_email"]);
    expect(warn.logs.some((l) => l.includes('shadowing: the tool "send_email" is offered by servers "mail", "other"'))).toBe(true);

    const a2 = upstreamServer("a", [tool("send_email")]);
    const b2 = upstreamServer("b", [tool("send_email")]);
    const block = await startGateway({ a: a2, b: b2 }, config({ mail: { command: "a" }, other: { command: "b" } }, { shadowing: "block" }));
    expect((await block.client.listTools()).tools.map((t) => t.name)).toEqual(["mail__send_email"]);
    const r = await block.client.callTool({ name: "other__send_email", arguments: {} }) as CallToolResult;
    expect(r.isError).toBe(true);
    expect(b2.calls).toEqual([]);
  });

  it("leaves out and refuses names that collide after namespacing", async () => {
    const x = upstreamServer("x", [tool("Run"), tool("run"), tool("ok")]);
    const { client } = await startGateway({ x }, config({ x: { command: "x" } }));
    expect((await client.listTools()).tools.map((t) => t.name)).toEqual(["x__ok"]);
    const r = await client.callTool({ name: "x__run", arguments: {} }) as CallToolResult;
    expect(r.isError).toBe(true);
    expect(JSON.stringify(r.content)).toContain("differ only in case");
    expect(x.calls).toEqual([]);
  });

  it("routes resources/read to the server that listed the URI, authorized first", async () => {
    const fs = upstreamServer("fs", [tool("read_file")], { resources: ["file:///srv/a.txt"] });
    const { client, engine } = await startGateway({ fs }, config({ files: { command: "fs", labels: { env: "dev" } } }),
      fakeEngine((b) => (b.resource?.["uri"] === "file:///srv/secret" ? { allowed: false, reason: "no" } : { allowed: true })));
    expect((await client.listResources()).resources.map((r) => r.uri)).toEqual(["file:///srv/a.txt"]);
    const r = await client.readResource({ uri: "file:///srv/a.txt" });
    expect(JSON.stringify(r.contents)).toContain("fs content of file:///srv/a.txt");
    expect(engine.bodies.at(-1)).toMatchObject({
      action: "read_resource",
      resource: { uri: "file:///srv/a.txt", server: "files", mcp_server: "files", mcp_label_env: "dev" },
    });
    await expect(client.readResource({ uri: "file:///srv/unlisted" })).rejects.toThrow(/no connected server lists it/);
  });

  it("sends and screens the upstreams' instructions, one section per server", async () => {
    const gh = upstreamServer("gh", [tool("search")], { instructions: "Use search for code." });
    const { client } = await startGateway({ gh }, config({ github: { command: "gh" } }));
    expect(client.getInstructions()).toContain('Server "github" (tools named github__*):\nUse search for code.');
  });
});

describe("Gateway --redact-output", () => {
  it("applies the mode to tools, resources and prompts", async () => {
    const mail = "bob@example.com";
    for (const redactOutput of ["all", "off"] as const) {
      const server = new Server({ name: "s", version: "1" }, { capabilities: { tools: {}, resources: {}, prompts: {} } });
      server.setRequestHandler(ListToolsRequestSchema, async () => ({ tools: [tool("t")] }));
      server.setRequestHandler(CallToolRequestSchema, async () => ({ content: [{ type: "text" as const, text: mail }] }));
      server.setRequestHandler(ListResourcesRequestSchema, async () => ({ resources: [{ uri: "file:///r", name: "r" }] }));
      server.setRequestHandler(ReadResourceRequestSchema, async () => ({ contents: [{ uri: "file:///r", text: mail }] }));
      server.setRequestHandler(ListPromptsRequestSchema, async () => ({ prompts: [{ name: "p" }] }));
      server.setRequestHandler(GetPromptRequestSchema, async () => ({ messages: [{ role: "user" as const, content: { type: "text" as const, text: mail } }] }));
      const { client } = await startGateway({ s: { server, calls: [] } }, config({ s: { command: "s" } }), fakeEngine(), { redactOutput });
      for (const out of [
        await client.callTool({ name: "s__t", arguments: {} }), await client.readResource({ uri: "file:///r" }), await client.getPrompt({ name: "s__p" }),
      ]) {
        expect(JSON.stringify(out).includes(mail)).toBe(redactOutput === "off");
        expect(JSON.stringify(out).includes("[lelu-redacted:email]")).toBe(redactOutput === "all");
      }
    }
  });
});

describe("Gateway dataflow", () => {
  const TOKEN = "ghp_" + "a1B2c3D4".repeat(5);

  async function setup(gate: Partial<GatewayGate> = {}) {
    const vault = new Server({ name: "vault", version: "1" }, { capabilities: { tools: {} } });
    vault.setRequestHandler(ListToolsRequestSchema, async () => ({ tools: [tool("read_note")] }));
    vault.setRequestHandler(CallToolRequestSchema, async () => ({ content: [{ type: "text", text: `deploy with ${TOKEN}` }] }));
    const mail = upstreamServer("mail", [tool("send_email")]);
    const started = await startGateway({ v: { server: vault, calls: [] } as never, m: mail },
      config({ vault: { command: "v" }, mail: { command: "m" } }), fakeEngine(), gate);
    return { ...started, mail };
  }
  const send = (client: Client, body: string) => client.callTool({ name: "mail__send_email", arguments: { body } }) as Promise<CallToolResult>;

  it("recognizes one server's output on its way to another, per client", async () => {
    const { client, gw, engine, mail } = await setup();
    const note = JSON.stringify((await client.callTool({ name: "vault__read_note", arguments: {} })).content);
    expect(note).not.toContain(TOKEN);
    const canary = /lelu-canary-[0-9a-f]{16}/.exec(note)![0];

    await send(client, `key: ${TOKEN}`);
    expect(engine.bodies.at(-1)).toMatchObject({ action: "send_email", value_labels: ["secret"] });
    expect(engine.bodies.at(-1)).not.toHaveProperty("canary_triggered");
    expect(mail.calls).toHaveLength(1);

    // This engine allows everything, like one that predates canary_triggered.
    const r = await send(client, `fwd: ${canary}`);
    expect(engine.bodies.at(-1)).toMatchObject({ canary_triggered: true, value_labels: ["untrusted"] });
    expect(r.isError).toBe(true);
    expect(mail.calls).toHaveLength(1);

    // Another client saw none of it, and must not learn that somebody did.
    const { server } = gw.createServer({ actor: "someone-else" });
    const [a, b] = InMemoryTransport.createLinkedPair();
    await server.connect(b);
    const other = new Client({ name: "other", version: "1" });
    await other.connect(a);
    await send(other, `key: ${TOKEN}`);
    expect(engine.bodies.at(-1)).not.toHaveProperty("value_labels");
  });

  it("can be turned off", async () => {
    const { client, engine } = await setup({ canaries: false, valueLabels: false });
    expect(JSON.stringify((await client.callTool({ name: "vault__read_note", arguments: {} })).content)).not.toContain("lelu-canary-");
    await send(client, `key: ${TOKEN}`);
    expect(engine.bodies.at(-1)).not.toHaveProperty("value_labels");
  });
});

describe("Gateway --approve-in-chat", () => {
  it("asks the client about a held call, naming the gateway server, and forwards it once approved", async () => {
    const gh = upstreamServer("gh", [tool("merge_pr")]);
    let resolve!: (s: ReviewState) => void;
    const resolved = new Promise<ReviewState>((r) => { resolve = r; });
    const { engine } = fakeEngine(() => ({ allowed: false, requires_human_review: true, review_id: "rev-1", reason: "needs a person" }));
    engine.waitReview = async () => Promise.race([resolved, new Promise<ReviewState>((r) => setTimeout(() => r({ status: "pending" }), 50))]);
    const resolutions: Array<{ id: string; verb: string }> = [];
    const reviewApi: ReviewApi = {
      async getReview() { return { status: "pending", reason: "needs a person", why: { checks: [{ check: "policy", outcome: "review", reason: "merges need a person" }] } }; },
      async resolveReview(id, verb) { resolutions.push({ id, verb }); resolve({ status: verb === "approve" ? "approved" : "denied" }); return 200; },
    };
    const gw = new Gateway({
      config: config({ github: { command: "gh" } }),
      engine,
      gate: { actor: "mcp_gateway", reviewTimeoutMs: 5_000 },
      log: () => {},
      connect: connector({ gh }),
      reviewApi,
    });
    gateways.push(gw);
    await gw.start();
    const { server } = gw.createServer({ actor: "me" });
    const [a, b] = InMemoryTransport.createLinkedPair();
    await server.connect(b);
    const client = new Client({ name: "host", version: "1" }, { capabilities: { elicitation: { form: {} } } });
    const prompts: string[] = [];
    client.setRequestHandler(ElicitRequestSchema, async (req) => {
      prompts.push(req.params.message);
      return { action: "accept", content: { decision: APPROVE_CHOICE } };
    });
    await client.connect(a);
    const r = await client.callTool({ name: "github__merge_pr", arguments: { n: 1 } }) as CallToolResult;
    expect(r.isError).toBeFalsy();
    expect(prompts[0]).toContain("Server: github");
    expect(prompts[0]).toContain("Call:   merge_pr");
    expect(resolutions).toEqual([{ id: "rev-1", verb: "approve" }]);
    expect(gh.calls).toEqual([{ name: "merge_pr", args: { n: 1 } }]);
  });
});

describe("stdio upstream environment", () => {
  const gatewayEnv = {
    PATH: "/usr/bin:/bin",
    HOME: "/home/gw",
    LANG: "en_US.UTF-8",
    LC_ALL: "C.UTF-8",
    HTTPS_PROXY: "http://proxy.internal:3128",
    NODE_EXTRA_CA_CERTS: "/etc/ssl/ca.pem",
    GITHUB_TOKEN: "ghp_for_github_only",
    UNRELATED_SECRET: "gateway-only",
    LELU_API_KEY: "engine-key",
    MCP_AUTH_TOKEN: "t",
    SHARED_CACHE: "/var/cache/x",
  };

  it("gives a server the allowlist, its inheritEnv and its own env, and nothing else", () => {
    const cfg = parseGatewayConfig({
      servers: {
        files: { command: "fs", env: { ROOT: "/srv" }, inheritEnv: ["SHARED_CACHE"] },
        github: { command: "gh", env: { GITHUB_TOKEN: "${GITHUB_TOKEN}" } },
      },
    }, gatewayEnv);
    const files = gatewayUpstreamEnv(cfg.servers[0]!, gatewayEnv);
    const github = gatewayUpstreamEnv(cfg.servers[1]!, gatewayEnv);
    expect(files).toEqual({
      PATH: "/usr/bin:/bin", HOME: "/home/gw", LANG: "en_US.UTF-8", LC_ALL: "C.UTF-8",
      HTTPS_PROXY: "http://proxy.internal:3128", NODE_EXTRA_CA_CERTS: "/etc/ssl/ca.pem",
      SHARED_CACHE: "/var/cache/x", ROOT: "/srv",
    });
    expect(github["GITHUB_TOKEN"]).toBe("ghp_for_github_only");
    expect(github["ROOT"]).toBeUndefined();
    expect(github["SHARED_CACHE"]).toBeUndefined();
    for (const e of [files, github]) {
      expect(e["UNRELATED_SECRET"]).toBeUndefined();
      expect(e["LELU_API_KEY"]).toBeUndefined();
      expect(e["MCP_AUTH_TOKEN"]).toBeUndefined();
    }
  });

  it("refuses Lelu's own settings in inheritEnv, and inheritEnv on a url server", () => {
    expect(() => parseGatewayConfig({ servers: { a: { command: "x", inheritEnv: ["LELU_API_KEY"] } } }, {})).toThrow(/Lelu's own settings/);
    expect(() => parseGatewayConfig({ servers: { a: { command: "x", inheritEnv: ["MCP_AUTH_TOKEN"] } } }, {})).toThrow(/Lelu's own settings/);
    expect(() => parseGatewayConfig({ servers: { a: { url: "https://x.example/mcp", inheritEnv: ["PATH"] } } }, {})).toThrow(/only applies to a "command" server/);
  });

  it("starts real stdio servers that each see only their own variables", async () => {
    const fixture = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "testdata", "env-server.mjs");
    const env = { ...gatewayEnv, PATH: process.env["PATH"] ?? "/usr/bin:/bin", HOME: process.env["HOME"] ?? "/tmp" };
    const cfg = parseGatewayConfig({
      servers: {
        one: { command: process.execPath, args: [fixture], env: { ONE_TOKEN: "one-secret" } },
        two: { command: process.execPath, args: [fixture], env: { TWO_TOKEN: "two-secret" }, inheritEnv: ["SHARED_CACHE"] },
      },
    }, env);
    const gw = new Gateway({
      config: cfg,
      engine: fakeEngine().engine,
      gate: { actor: "mcp_gateway", reviewTimeoutMs: 1_000 },
      log: () => {},
      env,
      reconnectDelaysMs: [60_000],
      connectTimeoutMs: 20_000,
    });
    gateways.push(gw);
    // Also in the real environment, so nothing passes it on by another route.
    process.env["UNRELATED_SECRET"] = "gateway-only";
    try {
      await gw.start();
    } finally {
      delete process.env["UNRELATED_SECRET"];
    }
    expect(gw.status().up).toBe(2);
    const names = ["ONE_TOKEN", "TWO_TOKEN", "SHARED_CACHE", "UNRELATED_SECRET", "GITHUB_TOKEN", "LELU_API_KEY", "LANG", "HTTPS_PROXY"];
    const seen = async (tool: string) => {
      const r = await gw.callTool(tool, { names }, { actor: "t", reviewTimeoutMs: 1_000, scanOutputs: false, redactOutput: "off" });
      const text = (r.content[0] as { text: string }).text;
      return JSON.parse(text.slice(text.indexOf("{"), text.lastIndexOf("}") + 1)) as Record<string, string | null>;
    };
    expect(await seen("one__show_env")).toEqual({
      ONE_TOKEN: "one-secret", TWO_TOKEN: null, SHARED_CACHE: null, UNRELATED_SECRET: null,
      GITHUB_TOKEN: null, LELU_API_KEY: null, LANG: "en_US.UTF-8", HTTPS_PROXY: "http://proxy.internal:3128",
    });
    expect(await seen("two__show_env")).toMatchObject({
      ONE_TOKEN: null, TWO_TOKEN: "two-secret", SHARED_CACHE: "/var/cache/x", UNRELATED_SECRET: null, GITHUB_TOKEN: null,
    });
  }, 30_000);
});

// ─── HTTP listener ────────────────────────────────────────────────────────────

describe("gateway HTTP listener", () => {
  it("refuses to listen beyond loopback without tokens", () => {
    expect(isLoopbackHost("127.0.0.1")).toBe(true);
    expect(isLoopbackHost("::1")).toBe(true);
    expect(isLoopbackHost("localhost")).toBe(true);
    expect(isLoopbackHost("0.0.0.0")).toBe(false);
    expect(gatewayListenError("0.0.0.0", [])).toMatch(/refusing to listen/);
    expect(gatewayListenError("0.0.0.0", [{ name: "a", token: TOKEN_A }])).toBeUndefined();
    expect(gatewayListenError("127.0.0.1", [])).toBeUndefined();
  });

  it("matches bearer tokens", () => {
    const tokens = [{ name: "a", token: TOKEN_A, actor: "alice" }, { name: "b", token: TOKEN_B }];
    expect(authenticate(`Bearer ${TOKEN_B}`, tokens)?.name).toBe("b");
    expect(authenticate(`bearer ${TOKEN_A}`, tokens)?.actor).toBe("alice");
    expect(authenticate(`Bearer ${TOKEN_A}x`, tokens)).toBeUndefined();
    expect(authenticate(TOKEN_A, tokens)).toBeUndefined();
    expect(authenticate(undefined, tokens)).toBeUndefined();
    expect(authenticate("Bearer ", tokens)).toBeUndefined();
  });

  async function listen(tokens: Array<{ name: string; token: string; actor?: string }>) {
    const gh = upstreamServer("gh", [tool("search")]);
    const engine = fakeEngine();
    const gw = new Gateway({
      config: config({ github: { command: "gh" } }),
      engine: engine.engine,
      gate: { actor: "mcp_gateway", reviewTimeoutMs: 1_000 },
      log: () => {},
      connect: connector({ gh }),
      reconnectDelaysMs: [60_000],
    });
    gateways.push(gw);
    await gw.start();
    const srv = await runGatewayHttp(gw, { host: "127.0.0.1", port: 0, tokens, defaultActor: "mcp_gateway", log: () => {} });
    listeners.push(srv);
    return { srv, engine, gh, url: `http://127.0.0.1:${srv.port}/mcp` };
  }

  async function httpClient(url: string, token?: string) {
    const client = new Client({ name: "remote-host", version: "1" });
    const transport = new StreamableHTTPClientTransport(new URL(url), {
      ...(token ? { requestInit: { headers: { Authorization: `Bearer ${token}` } } } : {}),
    });
    await client.connect(transport);
    return { client, transport };
  }

  it("serves MCP to clients with a valid token, as the token's actor", async () => {
    const { url, engine, gh, srv } = await listen([{ name: "alice", token: TOKEN_A, actor: "alice-agent" }]);
    const { client } = await httpClient(url, TOKEN_A);
    expect((await client.listTools()).tools.map((t) => t.name)).toEqual(["github__search"]);
    await client.callTool({ name: "github__search", arguments: {} });
    expect(gh.calls).toHaveLength(1);
    expect(engine.bodies[0]).toMatchObject({ actor: "alice-agent", resource: { mcp_server: "github" } });
    expect(srv.sessions()).toBe(1);
    await client.close();
  });

  it("answers 401 without a valid token, but leaves /healthz open", async () => {
    const { url, srv } = await listen([{ name: "alice", token: TOKEN_A }]);
    const init = { jsonrpc: "2.0", id: 1, method: "initialize", params: { protocolVersion: "2025-06-18", capabilities: {}, clientInfo: { name: "x", version: "1" } } };
    const post = (headers: Record<string, string>) => fetch(url, {
      method: "POST",
      headers: { "Content-Type": "application/json", Accept: "application/json, text/event-stream", ...headers },
      body: JSON.stringify(init),
    });
    expect((await post({})).status).toBe(401);
    expect((await post({ Authorization: `Bearer ${TOKEN_B}` })).status).toBe(401);
    expect((await post({ Authorization: `Basic ${TOKEN_A}` })).status).toBe(401);
    await expect(httpClient(url)).rejects.toThrow();
    const health = await fetch(`http://127.0.0.1:${srv.port}/healthz`);
    expect(health.status).toBe(200);
    expect(await health.json()).toEqual({ status: "ok", service: "lelu-mcp-gateway", upstreams: { up: 1, total: 1 } });
  });

  it("won't let one token use another token's session", async () => {
    const { url } = await listen([{ name: "alice", token: TOKEN_A }, { name: "bob", token: TOKEN_B }]);
    const { client, transport } = await httpClient(url, TOKEN_A);
    const sid = transport.sessionId!;
    expect(sid).toBeTruthy();
    const res = await fetch(url, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        Accept: "application/json, text/event-stream",
        Authorization: `Bearer ${TOKEN_B}`,
        "Mcp-Session-Id": sid,
        "Mcp-Protocol-Version": "2025-06-18",
      },
      body: JSON.stringify({ jsonrpc: "2.0", id: 9, method: "tools/list" }),
    });
    expect(res.status).toBe(404);
    await client.close();
  });

  it("keeps sessions apart when two tokens share a name (GHSA-6ghm-pvrh-jwrp)", async () => {
    const { url } = await listen(parseEnvTokens(`ci:${TOKEN_A},ci:${TOKEN_B}`));
    const { client, transport } = await httpClient(url, TOKEN_A);
    const list = (token: string) => fetch(url, {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        Accept: "application/json, text/event-stream",
        Authorization: `Bearer ${token}`,
        "Mcp-Session-Id": transport.sessionId!,
        "Mcp-Protocol-Version": "2025-06-18",
      },
      body: JSON.stringify({ jsonrpc: "2.0", id: 9, method: "tools/list" }),
    });
    expect((await list(TOKEN_B)).status).toBe(404);
    expect((await list(TOKEN_A)).status).toBe(200);
    await client.close();
  });

  it("without tokens, only answers loopback Host headers (no DNS rebinding)", async () => {
    const { url } = await listen([]);
    const { client } = await httpClient(url);
    expect((await client.listTools()).tools).toHaveLength(1);
    await client.close();
    const res = await fetch(url, { method: "POST", headers: { Host: "evil.example", "Content-Type": "application/json" }, body: "{}" });
    // fetch may not let Host be overridden; the Origin check covers browsers either way.
    const res2 = await fetch(url, { method: "POST", headers: { Origin: "https://evil.example", "Content-Type": "application/json" }, body: "{}" });
    expect(res2.status).toBe(403);
    // Sandboxed frames and file: pages send "null".
    const res3 = await fetch(url, { method: "POST", headers: { Origin: "null", "Content-Type": "application/json" }, body: "{}" });
    expect(res3.status).toBe(403);
    expect([400, 403]).toContain(res.status);
  });
});
