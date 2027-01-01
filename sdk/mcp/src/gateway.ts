/**
 * lelu-mcp gateway: several upstream MCP servers behind one endpoint.
 *
 * Each upstream gets what `lelu-mcp proxy` gives one server: every tools/call
 * is authorized by the engine (gateToolCall), tool definitions are pinned and
 * screened under the upstream's own pin name (ToolScreen), always-denied tools
 * are left out of the list (PolicyToolFilter), and output is screened before
 * the model sees it. On top of that the gateway:
 *
 *   - names every tool server__tool and routes calls back by that prefix
 *   - leaves out names that collide after namespacing, and reports (or, with
 *     shadowing "block", hides) a tool name offered by two servers
 *   - sends the server's name and labels to the engine as resource.mcp_server
 *     and resource.mcp_label_<key>, so policy can scope rules per server
 *   - keeps serving when an upstream fails: its tools drop out of tools/list,
 *     calls to it get an error result, and it is reconnected in the background
 *
 * It is served over stdio (desktop use, one client) or over Streamable HTTP
 * (a shared service: many clients, bearer-token auth, one session each).
 *
 * Resources keep their URIs; a resources/read goes to the one server that
 * listed the URI, and is authorized (like the proxy) before it is forwarded.
 * Prompts are namespaced like tools and screened like the proxy screens them.
 * With approveInChat (stdio only), a held call is also put to the person at
 * the client, as `lelu-mcp proxy --approve-in-chat` does.
 */

import * as http from "node:http";
import * as crypto from "node:crypto";
import { Server } from "@modelcontextprotocol/sdk/server/index.js";
import { StdioServerTransport } from "@modelcontextprotocol/sdk/server/stdio.js";
import { StreamableHTTPServerTransport } from "@modelcontextprotocol/sdk/server/streamableHttp.js";
import {
  CallToolRequestSchema,
  ErrorCode,
  GetPromptRequestSchema,
  ListPromptsRequestSchema,
  ListResourcesRequestSchema,
  ListToolsRequestSchema,
  PromptListChangedNotificationSchema,
  ReadResourceRequestSchema,
  ResourceListChangedNotificationSchema,
  ToolListChangedNotificationSchema,
  isInitializeRequest,
  type CallToolResult,
  type GetPromptResult,
  type Prompt,
  type ReadResourceResult,
  type RequestId,
  type Resource,
  type ServerNotification,
  type Tool,
} from "@modelcontextprotocol/sdk/types.js";
import { askInChat, type ReviewApi } from "./chat-approval.js";
import {
  analyzeTools,
  blockKey,
  namespacedName,
  serverResourceFields,
  splitNamespaced,
  type GatewayConfig,
  type GatewayServerConfig,
  type GatewayToken,
  type ServerToolList,
} from "./gateway-config.js";
import {
  gateResourceRead,
  gateToolCall,
  newProxySession,
  trackDataflow,
  screenPromptResult,
  screenResourceResult,
  PolicyToolFilter,
  screenInstructions,
  SERVER_HELD_TOOL,
  serverHeldNotice,
  serverHeldResult,
  serverHeldTool,
  ToolScreen,
  type GateOptions,
  type ProxyEngine,
  type ProxySession,
  type UpstreamTools,
} from "./proxy.js";
import { connectUpstream, type ConnectedUpstream, type UpstreamSpec } from "./upstream.js";

// ─── Upstreams ────────────────────────────────────────────────────────────────

export type GatewayGate = Omit<GateOptions, "log" | "onWaiting" | "session" | "serverName" | "resourceFields" | "injectCredentials">;

export interface GatewayOptions {
  config: GatewayConfig;
  engine: ProxyEngine;
  /** Gate settings shared by every upstream; actor is the default for clients without their own. */
  gate: GatewayGate;
  log: (msg: string) => void;
  /** How long connecting to an upstream and listing its tools may take. Default 30s. */
  connectTimeoutMs?: number;
  /** Per-call timeout for an upstream tool call. Default 10 minutes. */
  upstreamTimeoutMs?: number;
  /** Filter always-denied tools from tools/list (default true). */
  filterTools?: boolean;
  /** Waits between reconnect attempts; the last one repeats. Default 1s, 2s, 5s, 10s, 30s, 60s. */
  reconnectDelaysMs?: number[];
  /**
   * Also ask about held calls in the client (--approve-in-chat), approving
   * with the local engine's reviewer key. Only for one person at one client:
   * the CLI allows it with the stdio transport only.
   */
  reviewApi?: ReviewApi;
  /** The gateway's environment, which stdio upstreams take only allowlisted variables from. Default process.env. */
  env?: NodeJS.ProcessEnv;
  /** How to connect to an upstream (tests swap this out). */
  connect?: (spec: UpstreamSpec, log: (m: string) => void) => Promise<ConnectedUpstream>;
}

type UpstreamStatus = "connecting" | "up" | "down";

class Upstream {
  status: UpstreamStatus = "down";
  conn: ConnectedUpstream | undefined;
  lastError = "not connected yet";
  tools: Tool[] | undefined;
  listing: Promise<Tool[]> | undefined;
  resources: Resource[] | undefined;
  prompts: Prompt[] | undefined;
  instructions: string | undefined;
  attempt = 0;
  timer: NodeJS.Timeout | undefined;
  /** Set while the listing holds only the notice that this server's name is held as a lookalike. */
  heldNotice: string | undefined;
  readonly toolScreen: ToolScreen;
  readonly filters = new Map<string, PolicyToolFilter>();
  constructor(readonly cfg: GatewayServerConfig, toolScreen: ToolScreen) {
    this.toolScreen = toolScreen;
  }
}

/**
 * What a stdio upstream gets from the gateway's environment by default:
 * what a process needs to run (find binaries, a home and temp dir, locale,
 * time zone), and to reach the network through a proxy with a private CA
 * (npx-launched servers often need these). Everything else, such as another
 * server's token, stays out unless the server's config names it in
 * `inheritEnv` or sets it in `env`. Plus every LC_* variable.
 */
export const GATEWAY_BASE_ENV: readonly string[] = [
  "PATH", "HOME", "USER", "LOGNAME", "SHELL", "TERM", "LANG", "LANGUAGE", "TZ",
  "TMPDIR", "TEMP", "TMP",
  "NODE_EXTRA_CA_CERTS", "SSL_CERT_FILE", "SSL_CERT_DIR",
  "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy",
  // Windows
  "SystemRoot", "SystemDrive", "windir", "ComSpec", "PATHEXT", "APPDATA", "LOCALAPPDATA",
  "USERPROFILE", "HOMEDRIVE", "HOMEPATH", "ProgramFiles", "ProgramData",
];

function lelusOwn(name: string): boolean {
  return /^LELU_/i.test(name) || name.toUpperCase() === "MCP_AUTH_TOKEN";
}

/**
 * The environment a stdio upstream is started with: the allowlisted part of
 * the gateway's environment, the variables its config lists in inheritEnv,
 * then its own `env` (already expanded). Never Lelu's own settings.
 */
export function gatewayUpstreamEnv(
  cfg: Pick<GatewayServerConfig, "spec" | "inheritEnv">,
  env: NodeJS.ProcessEnv = process.env,
): Record<string, string> {
  const out: Record<string, string> = {};
  const take = (name: string) => {
    const v = env[name];
    if (v !== undefined && !lelusOwn(name)) out[name] = v;
  };
  for (const name of GATEWAY_BASE_ENV) take(name);
  for (const name of Object.keys(env)) if (/^LC_/.test(name)) take(name);
  for (const name of cfg.inheritEnv ?? []) take(name);
  if (cfg.spec.kind === "stdio") {
    for (const [k, v] of Object.entries(cfg.spec.env ?? {})) if (!lelusOwn(k)) out[k] = v;
  }
  return out;
}

const DEFAULT_RECONNECT_DELAYS = [1_000, 2_000, 5_000, 10_000, 30_000, 60_000];

function errText(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

function unavailable(tool: string, server: string, why: string): CallToolResult {
  return {
    isError: true,
    content: [{ type: "text", text: `Lelu could not call "${tool}": the server "${server}" is unavailable right now (${why}). Try again later.` }],
  };
}

function refused(tool: string, reason: string): CallToolResult {
  return { isError: true, content: [{ type: "text", text: `Lelu blocked the call to "${tool}": ${reason}` }] };
}

/** Rejects after ms, closing a connection that arrives late. */
async function connectWithin(p: Promise<ConnectedUpstream>, ms: number): Promise<ConnectedUpstream> {
  let timer: NodeJS.Timeout | undefined;
  let timedOut = false;
  try {
    return await Promise.race([
      p,
      new Promise<never>((_, reject) => {
        timer = setTimeout(() => { timedOut = true; reject(new Error(`no answer within ${Math.round(ms / 1000)}s`)); }, ms);
      }),
    ]);
  } finally {
    clearTimeout(timer);
    if (timedOut) p.then((c) => c.close()).catch(() => {});
  }
}

export interface GatewayClient {
  /** Actor the engine sees for this client's calls. */
  actor: string;
  /** Shown in logs. */
  label?: string;
  session?: ProxySession;
}

export class Gateway {
  private readonly upstreams: Upstream[];
  private readonly byName = new Map<string, Upstream>();
  private readonly servers = new Set<Server>();
  private readonly warned = new Set<string>();
  private closed = false;

  constructor(private readonly o: GatewayOptions) {
    this.upstreams = o.config.servers.map((cfg) => new Upstream(cfg, new ToolScreen(o.engine, {
      actor: o.gate.actor,
      serverName: cfg.pinName,
      nameSetting: `its name or "pinName" in the gateway config`,
      log: (m) => o.log(`${cfg.name}: ${m}`),
    })));
    for (const u of this.upstreams) this.byName.set(u.cfg.name, u);
  }

  /** Connects every upstream at once and returns when each has connected or failed. One failing doesn't stop the rest. */
  async start(): Promise<void> {
    await Promise.allSettled(this.upstreams.map((u) => this.connect(u)));
    const up = this.upstreams.filter((u) => u.status === "up").length;
    this.o.log(`${up} of ${this.upstreams.length} upstream servers connected`);
  }

  status(): { up: number; total: number; servers: Array<{ name: string; status: UpstreamStatus; error?: string }> } {
    return {
      up: this.upstreams.filter((u) => u.status === "up").length,
      total: this.upstreams.length,
      servers: this.upstreams.map((u) => ({
        name: u.cfg.name,
        status: u.status,
        ...(u.status !== "up" ? { error: u.lastError } : {}),
      })),
    };
  }

  private notifyToolsChanged(): void {
    for (const s of this.servers) {
      void s.sendToolListChanged().catch(() => {});
      void s.sendResourceListChanged().catch(() => {});
      void s.sendPromptListChanged().catch(() => {});
    }
  }

  private scheduleReconnect(u: Upstream): void {
    if (this.closed || u.timer) return;
    const delays = this.o.reconnectDelaysMs ?? DEFAULT_RECONNECT_DELAYS;
    const delay = delays[Math.min(u.attempt, delays.length - 1)] ?? 60_000;
    u.attempt++;
    u.timer = setTimeout(() => {
      u.timer = undefined;
      void this.connect(u);
    }, delay);
    u.timer.unref?.();
  }

  private async connect(u: Upstream): Promise<void> {
    if (this.closed) return;
    const log = (m: string) => this.o.log(`${u.cfg.name}: ${m}`);
    u.status = "connecting";
    // A child process gets a minimal environment plus its own settings, not
    // the gateway's: other servers' secrets stay out of it.
    const spec: UpstreamSpec = u.cfg.spec.kind === "stdio"
      ? { ...u.cfg.spec, env: gatewayUpstreamEnv(u.cfg, this.o.env ?? process.env) }
      : u.cfg.spec;
    let conn: ConnectedUpstream;
    try {
      conn = await connectWithin((this.o.connect ?? connectUpstream)(spec, log), this.o.connectTimeoutMs ?? 30_000);
    } catch (err) {
      u.status = "down";
      const msg = errText(err);
      // Each new reason is logged once, not every retry.
      if (msg !== u.lastError || u.attempt === 0) log(`could not connect (${msg}); retrying in the background`);
      u.lastError = msg;
      this.scheduleReconnect(u);
      return;
    }
    if (this.closed) { await conn.close().catch(() => {}); return; }
    u.conn = conn;
    u.tools = undefined;
    u.listing = undefined;
    u.resources = undefined;
    u.prompts = undefined;
    u.attempt = 0;
    conn.client.onclose = () => {
      if (u.conn !== conn) return;
      u.conn = undefined;
      u.status = "down";
      u.tools = undefined;
      u.lastError = "the connection closed";
      log("connection closed; its tools are left out until it reconnects");
      this.notifyToolsChanged();
      this.scheduleReconnect(u);
    };
    conn.client.setNotificationHandler(ToolListChangedNotificationSchema, async () => {
      if (u.conn !== conn) return;
      u.tools = undefined;
      u.listing = undefined;
      this.notifyToolsChanged();
    });
    conn.client.setNotificationHandler(ResourceListChangedNotificationSchema, async () => {
      if (u.conn !== conn) return;
      u.resources = undefined;
      for (const s of this.servers) void s.sendResourceListChanged().catch(() => {});
    });
    conn.client.setNotificationHandler(PromptListChangedNotificationSchema, async () => {
      if (u.conn !== conn) return;
      u.prompts = undefined;
      for (const s of this.servers) void s.sendPromptListChanged().catch(() => {});
    });
    u.instructions = await screenInstructions(conn.client.getInstructions(), this.o.engine, {
      actor: this.o.gate.actor,
      ...(this.o.gate.scanOutputs !== undefined ? { scanOutputs: this.o.gate.scanOutputs } : {}),
      ...(this.o.gate.imageAllowlist ? { imageAllowlist: this.o.gate.imageAllowlist } : {}),
      ...(this.o.gate.redactOutput ? { redactOutput: this.o.gate.redactOutput } : {}),
      log,
    });
    u.status = "up";
    const info = conn.client.getServerVersion();
    log(`connected (${conn.transportName}${info?.name ? `, ${info.name} ${info.version ?? ""}`.trimEnd() : ""})`);
    this.notifyToolsChanged();
  }

  /** The upstream's full tool list (every page), cached until it says the list changed. */
  private listTools(u: Upstream): Promise<Tool[]> {
    if (u.tools) return Promise.resolve(u.tools);
    if (u.listing) return u.listing;
    const conn = u.conn;
    if (!conn || u.status !== "up") return Promise.reject(new Error(u.lastError));
    const listing = (async () => {
      const all: Tool[] = [];
      let cursor: string | undefined;
      do {
        const page = await conn.client.listTools(cursor ? { cursor } : undefined, { timeout: this.o.connectTimeoutMs ?? 30_000 });
        all.push(...page.tools);
        cursor = page.nextCursor;
      } while (cursor);
      return all;
    })();
    u.listing = listing;
    listing.then(
      (tools) => { if (u.listing === listing && u.conn === conn) u.tools = tools; },
      () => {},
    ).finally(() => { if (u.listing === listing) u.listing = undefined; });
    return listing;
  }

  /** The tool lists of every upstream that answers, in config order. A failing one is left out. */
  private async rawLists(): Promise<Array<ServerToolList<Tool> & { upstream: Upstream }>> {
    const results = await Promise.all(this.upstreams.map(async (u) => {
      if (u.status !== "up") return undefined;
      try {
        return { server: u.cfg.name, tools: await this.listTools(u), upstream: u };
      } catch (err) {
        this.warnOnce(`list:${u.cfg.name}:${errText(err)}`, `${u.cfg.name}: tools/list failed (${errText(err)}); its tools are left out of this listing`);
        return undefined;
      }
    }));
    return results.filter((r): r is NonNullable<typeof r> => r !== undefined);
  }

  private warnOnce(key: string, msg: string): void {
    if (this.warned.has(key)) return;
    this.warned.add(key);
    this.o.log(msg);
  }

  private analyze(lists: ServerToolList<Tool>[]) {
    const a = analyzeTools(lists, this.o.config.shadowing);
    for (const [name, servers] of a.shadowed) {
      this.warnOnce(`shadow:${name}:${servers.join(",")}`,
        `shadowing: the tool "${name}" is offered by servers ${servers.map((s) => `"${s}"`).join(", ")}` +
        (this.o.config.shadowing === "block" ? `; only "${servers[0]}" keeps it` : `; each is exposed under its own server__ prefix`));
    }
    for (const [key, why] of a.blocked) this.warnOnce(`blocked:${key}:${why}`, `tools/list: leaving out ${key.replace("\0", "__")}: ${why}`);
    return a;
  }

  private policyFilter(u: Upstream, actor: string): PolicyToolFilter | undefined {
    if (this.o.filterTools === false) return undefined;
    let f = u.filters.get(actor);
    if (!f) {
      f = new PolicyToolFilter(this.o.engine, {
        actor,
        serverName: u.cfg.pinName,
        log: (m) => this.o.log(`${u.cfg.name}: ${m}`),
        onPolicyChanged: () => this.notifyToolsChanged(),
      });
      u.filters.set(actor, f);
    }
    return f;
  }

  /** What tools/list returns to a client: every reachable server's screened tools, namespaced. */
  async listToolsFor(actor: string): Promise<Tool[]> {
    const lists = await this.rawLists();
    const a = this.analyze(lists);
    const perServer = await Promise.all(lists.map(async ({ upstream: u }) => {
      const mine = a.exposed.filter((e) => e.server === u.cfg.name).map((e) => e.tool);
      const filter = this.policyFilter(u, actor);
      const allowed = filter ? (await filter.filter(mine)).visible : mine;
      const screened = await u.toolScreen.screen(allowed);
      const notice = serverHeldNotice(u.cfg.pinName, screened);
      // A client whose policy hides every tool says nothing about the name.
      if (allowed.length > 0) u.heldNotice = notice;
      if (notice) return [serverHeldTool(notice, namespacedName(u.cfg.name, SERVER_HELD_TOOL))];
      return screened.visible.map((t) => ({ ...t, name: namespacedName(u.cfg.name, t.name) }));
    }));
    return perServer.flat();
  }

  /** Routes server__tool to its upstream and runs it through the gate. */
  async callTool(
    name: string,
    args: Record<string, unknown> | undefined,
    gate: Omit<GateOptions, "serverName" | "resourceFields">,
    signal?: AbortSignal,
  ): Promise<CallToolResult> {
    const split = splitNamespaced(name);
    const u = split ? this.byName.get(split.server) : undefined;
    if (!split || !u) {
      return refused(name, `no configured server offers it (tool names look like server${"__"}tool; servers: ${[...this.byName.keys()].join(", ")})`);
    }
    if (u.status !== "up" || !u.conn) return unavailable(name, u.cfg.name, u.lastError);
    if (u.heldNotice && split.tool === SERVER_HELD_TOOL) return serverHeldResult(u.heldNotice);

    // Refuse what the listing leaves out for collisions or shadowing, even
    // if the client never listed.
    const a = this.analyze(await this.rawLists());
    const why = a.blocked.get(blockKey(u.cfg.name, split.tool));
    if (why) return refused(name, why);

    const conn = u.conn;
    const upstreamTimeoutMs = this.o.upstreamTimeoutMs ?? 10 * 60_000;
    const tools: UpstreamTools = {
      toolDefinition: async (tool) => {
        let list = await this.listTools(u).catch(() => [] as Tool[]);
        let def = list.find((t) => t.name === tool);
        if (!def && u.tools) {
          // The server may have added it since the last listing.
          u.tools = undefined;
          list = await this.listTools(u).catch(() => [] as Tool[]);
          def = list.find((t) => t.name === tool);
        }
        return def;
      },
      refreshDefinition: async (tool) => {
        u.tools = undefined;
        return (await this.listTools(u)).find((t) => t.name === tool);
      },
      callTool: async (tool, toolArgs, sig) => {
        try {
          return (await conn.client.callTool({ name: tool, arguments: toolArgs }, undefined, {
            timeout: upstreamTimeoutMs,
            resetTimeoutOnProgress: true,
            ...(sig ? { signal: sig } : {}),
          })) as CallToolResult;
        } catch (err) {
          return { isError: true, content: [{ type: "text", text: `The server "${u.cfg.name}" failed to run "${tool}": ${errText(err)}` }] };
        }
      },
    };
    return gateToolCall(split.tool, args, this.o.engine, tools, {
      ...gate,
      serverName: u.cfg.pinName,
      resourceFields: serverResourceFields(u.cfg),
      onPolicyDigest: (d) => this.policyFilter(u, gate.actor)?.observePolicyDigest(d),
    }, signal);
  }

  /** Every page of a list call, with the connect timeout on each. */
  private async allPages<T>(
    fetchPage: (cursor: string | undefined, timeout: number) => Promise<{ items: T[]; nextCursor?: string }>,
  ): Promise<T[]> {
    const all: T[] = [];
    let cursor: string | undefined;
    do {
      const page = await fetchPage(cursor, this.o.connectTimeoutMs ?? 30_000);
      all.push(...page.items);
      cursor = page.nextCursor;
    } while (cursor);
    return all;
  }

  /** Resources of every reachable upstream that has them, in config order. A failing one is left out. */
  private async resourceLists(refresh = false): Promise<Array<{ upstream: Upstream; resources: Resource[] }>> {
    const out = await Promise.all(this.upstreams.map(async (u) => {
      const conn = u.conn;
      if (u.status !== "up" || !conn || !conn.client.getServerCapabilities()?.resources) return undefined;
      if (refresh || !u.resources) {
        try {
          const list = await this.allPages(async (cursor, timeout) => {
            const r = await conn.client.listResources(cursor ? { cursor } : undefined, { timeout });
            return { items: r.resources, ...(r.nextCursor ? { nextCursor: r.nextCursor } : {}) };
          });
          if (u.conn === conn) u.resources = list;
          return { upstream: u, resources: list };
        } catch (err) {
          this.warnOnce(`resources:${u.cfg.name}:${errText(err)}`, `${u.cfg.name}: resources/list failed (${errText(err)}); its resources are left out`);
          return undefined;
        }
      }
      return { upstream: u, resources: u.resources };
    }));
    return out.filter((r): r is NonNullable<typeof r> => r !== undefined);
  }

  /** resources/list: every server's resources, URIs unchanged. */
  async listResources(): Promise<Resource[]> {
    return (await this.resourceLists()).flatMap((l) => l.resources);
  }

  /**
   * resources/read: goes to the one server that lists the URI, after the
   * engine authorizes it as that server's read. A URI no server lists, or
   * that two servers list, is refused.
   */
  async readResource(
    uri: string,
    gate: Omit<GateOptions, "serverName" | "resourceFields">,
    signal?: AbortSignal,
  ): Promise<ReadResourceResult> {
    const fail = (msg: string): never => {
      throw Object.assign(new Error(`Lelu blocked reading the resource "${uri}": ${msg}`), { code: ErrorCode.InvalidRequest });
    };
    let owners = (await this.resourceLists()).filter((l) => l.resources.some((r) => r.uri === uri));
    if (owners.length === 0) owners = (await this.resourceLists(true)).filter((l) => l.resources.some((r) => r.uri === uri));
    if (owners.length === 0) return fail("no connected server lists it (resource templates are not forwarded by the gateway)");
    if (owners.length > 1) {
      return fail(`it is listed by more than one server (${owners.map((o) => `"${o.upstream.cfg.name}"`).join(", ")}), so which one would answer is ambiguous`);
    }
    const u = owners[0]!.upstream;
    const conn = u.conn;
    if (!conn) return fail(`the server "${u.cfg.name}" is unavailable right now`);
    const opts: GateOptions = { ...gate, serverName: u.cfg.pinName, resourceFields: serverResourceFields(u.cfg) };
    await gateResourceRead(uri, this.o.engine, opts, signal);
    const result = await conn.client.readResource({ uri }, { timeout: this.o.upstreamTimeoutMs ?? 10 * 60_000, ...(signal ? { signal } : {}) });
    return screenResourceResult(result, this.o.engine, opts);
  }

  private async promptLists(): Promise<Array<ServerToolList<Prompt> & { upstream: Upstream }>> {
    const out = await Promise.all(this.upstreams.map(async (u) => {
      const conn = u.conn;
      if (u.status !== "up" || !conn || !conn.client.getServerCapabilities()?.prompts) return undefined;
      if (!u.prompts) {
        try {
          const list = await this.allPages(async (cursor, timeout) => {
            const r = await conn.client.listPrompts(cursor ? { cursor } : undefined, { timeout });
            return { items: r.prompts, ...(r.nextCursor ? { nextCursor: r.nextCursor } : {}) };
          });
          if (u.conn === conn) u.prompts = list;
          return { server: u.cfg.name, tools: list, upstream: u };
        } catch (err) {
          this.warnOnce(`prompts:${u.cfg.name}:${errText(err)}`, `${u.cfg.name}: prompts/list failed (${errText(err)}); its prompts are left out`);
          return undefined;
        }
      }
      return { server: u.cfg.name, tools: u.prompts, upstream: u };
    }));
    return out.filter((r): r is NonNullable<typeof r> => r !== undefined);
  }

  /** prompts/list: server__prompt, with colliding names left out. */
  async listPrompts(): Promise<Prompt[]> {
    // Same prompt names on two servers are harmless (the user picks prompts), so only collisions count.
    return analyzeTools(await this.promptLists(), "warn").exposed.map((e) => ({ ...e.tool, name: e.name }));
  }

  /** prompts/get: routed by its server__ prefix, screened like the proxy screens prompts. */
  async getPrompt(name: string, args: Record<string, string> | undefined, screen: { actor: string; session: ProxySession; log: (m: string) => void }): Promise<GetPromptResult> {
    const fail = (msg: string): never => {
      throw Object.assign(new Error(`Lelu could not get the prompt "${name}": ${msg}`), { code: ErrorCode.InvalidParams });
    };
    const split = splitNamespaced(name);
    const u = split ? this.byName.get(split.server) : undefined;
    if (!split || !u) return fail("no configured server offers it");
    if (u.status !== "up" || !u.conn) return fail(`the server "${u.cfg.name}" is unavailable right now (${u.lastError})`);
    const why = analyzeTools(await this.promptLists(), "warn").blocked.get(blockKey(u.cfg.name, split.tool));
    if (why) return fail(why);
    const result = await u.conn.client.getPrompt({ name: split.tool, ...(args ? { arguments: args } : {}) }, { timeout: this.o.connectTimeoutMs ?? 30_000 });
    return screenPromptResult(name, result, this.o.engine, {
      actor: screen.actor,
      session: screen.session,
      log: screen.log,
      ...(this.o.gate.scanOutputs !== undefined ? { scanOutputs: this.o.gate.scanOutputs } : {}),
      ...(this.o.gate.imageAllowlist ? { imageAllowlist: this.o.gate.imageAllowlist } : {}),
      ...(this.o.gate.redactOutput ? { redactOutput: this.o.gate.redactOutput } : {}),
    });
  }

  /** The upstreams' instructions (already screened), one section per server. */
  private instructions(): string | undefined {
    const parts = this.upstreams
      .filter((u) => u.status === "up" && u.instructions)
      .map((u) => `Server "${u.cfg.name}" (tools named ${u.cfg.name}__*):\n${u.instructions}`);
    return parts.length ? parts.join("\n\n") : undefined;
  }

  /** The MCP server one client talks to. Each client gets its own (and its own session id). */
  createServer(client: GatewayClient, version = "0.0.0"): { server: Server; session: ProxySession } {
    const session = client.session ?? newProxySession();
    // Per client, over all its servers: a secret one server returned is
    // recognized on its way to another.
    trackDataflow(session, this.o.gate);
    const log = (m: string) => this.o.log(client.label ? `[${client.label}] ${m}` : m);
    log(`session_id ${session.id} (actor "${client.actor}")`);
    const instructions = this.instructions();
    const server = new Server(
      { name: "lelu-gateway", version },
      {
        capabilities: { tools: { listChanged: true }, resources: { listChanged: true }, prompts: { listChanged: true } },
        ...(instructions ? { instructions } : {}),
      },
    );
    const reviewApi = this.o.reviewApi;
    if (reviewApi) {
      server.oninitialized = () => {
        if (server.getClientCapabilities()?.elicitation?.form === undefined) {
          log("this MCP client can't show approval prompts, so held calls wait for an answer elsewhere");
          return;
        }
        // The TypeScript SDK client ignores the cancellation of request 0, so
        // the first prompt could not be withdrawn; this uses that id up.
        void server.ping().catch(() => {});
      };
    }
    const chatPrompt = (api: ReviewApi, relatedRequestId: RequestId): NonNullable<GateOptions["askInChat"]> =>
      (reviewId, body, signal) => {
        const tool = body.mcp_tool;
        const clientName = server.getClientVersion()?.name;
        const serverName = String(body.resource?.["mcp_server"] ?? tool?.server ?? "");
        return askInChat(
          {
            reviewId,
            serverName,
            action: body.action,
            args: body.args ?? {},
            ...(tool?.annotations ? { annotations: tool.annotations } : {}),
          },
          {
            api,
            canAsk: () => server.getClientCapabilities()?.elicitation?.form !== undefined,
            ask: (prompt, sig) => server.elicitInput(prompt, { signal: sig, timeout: this.o.gate.reviewTimeoutMs, relatedRequestId }),
            ...(tool ? { toolStatus: async () => (await this.o.engine.checkTool(client.actor, tool)).status } : {}),
            ...(clientName ? { clientName } : {}),
            log,
          },
          signal,
        );
      };
    const callGate = (
      progressToken: string | number | undefined,
      extra: { requestId: RequestId; sendNotification: (n: ServerNotification) => Promise<void> },
    ): Omit<GateOptions, "serverName" | "resourceFields"> => ({
      ...this.o.gate,
      actor: client.actor,
      session,
      log,
      ...(reviewApi ? { askInChat: chatPrompt(reviewApi, extra.requestId) } : {}),
      // Progress while held for review, so hosts that reset their request
      // timeout on progress don't give up on a call a person is looking at.
      onWaiting: (reviewId, elapsedMs) => {
        if (progressToken === undefined) return;
        void extra.sendNotification({
          method: "notifications/progress",
          params: { progressToken, progress: Math.round(elapsedMs / 1000), message: `waiting for human review ${reviewId}` },
        } as ServerNotification);
      },
    });
    server.setRequestHandler(ListToolsRequestSchema, async () => ({ tools: await this.listToolsFor(client.actor) }));
    server.setRequestHandler(CallToolRequestSchema, async (req, extra) =>
      this.callTool(req.params.name, req.params.arguments, callGate(req.params._meta?.progressToken, extra), extra.signal));
    server.setRequestHandler(ListResourcesRequestSchema, async () => ({ resources: await this.listResources() }));
    server.setRequestHandler(ReadResourceRequestSchema, async (req, extra) =>
      this.readResource(req.params.uri, callGate(req.params._meta?.progressToken, extra), extra.signal));
    server.setRequestHandler(ListPromptsRequestSchema, async () => ({ prompts: await this.listPrompts() }));
    server.setRequestHandler(GetPromptRequestSchema, async (req) =>
      this.getPrompt(req.params.name, req.params.arguments, { actor: client.actor, session, log }));
    this.servers.add(server);
    const prevClose = server.onclose;
    server.onclose = () => {
      this.servers.delete(server);
      prevClose?.();
    };
    return { server, session };
  }

  async close(): Promise<void> {
    this.closed = true;
    for (const u of this.upstreams) {
      clearTimeout(u.timer);
      u.timer = undefined;
      const c = u.conn;
      u.conn = undefined;
      u.status = "down";
      await c?.close().catch(() => {});
    }
    for (const s of [...this.servers]) await s.close().catch(() => {});
  }
}

// ─── Serving over stdio ───────────────────────────────────────────────────────

/** Serves one client over stdio until it closes stdin. */
export async function runGatewayStdio(gw: Gateway, actor: string, version?: string): Promise<void> {
  const { server } = gw.createServer({ actor }, version);
  const stdinEnded = new Promise<void>((resolve) => {
    process.stdin.once("end", resolve);
    process.stdin.once("close", resolve);
  });
  await server.connect(new StdioServerTransport());
  await stdinEnded;
  await gw.close();
}

// ─── Serving over Streamable HTTP ─────────────────────────────────────────────

/** Whether an address only this machine can reach. */
export function isLoopbackHost(host: string): boolean {
  const h = host.replace(/^\[|\]$/g, "").toLowerCase();
  return h === "localhost" || h === "::1" || /^127\.\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(h);
}

/** Constant-time string comparison (hashing first, so length is not what is compared). */
export function safeEqual(a: string, b: string): boolean {
  const ah = crypto.createHash("sha256").update(a, "utf8").digest();
  const bh = crypto.createHash("sha256").update(b, "utf8").digest();
  return crypto.timingSafeEqual(ah, bh);
}

/** The token a request presents, matched against every configured token (no early exit). */
export function authenticate(header: string | undefined, tokens: readonly GatewayToken[]): GatewayToken | undefined {
  const m = typeof header === "string" ? /^Bearer[ \t]+(\S+)[ \t]*$/i.exec(header) : null;
  const presented = m ? m[1]! : "";
  let found: GatewayToken | undefined;
  for (const t of tokens) {
    if (safeEqual(presented, t.token) && presented !== "") found ??= t;
  }
  return found;
}

export interface GatewayHttpOptions {
  host: string;
  port: number;
  /** MCP endpoint path. Default /mcp. */
  path?: string;
  tokens: GatewayToken[];
  /** Actor for clients whose token names none (and for every client without auth). */
  defaultActor: string;
  version?: string;
  /** Most MCP sessions at once. Default 256. */
  maxSessions?: number;
  /** A session idle this long is closed. Default 30 minutes. */
  sessionIdleMs?: number;
  /** Largest request body accepted. Default 4 MiB. */
  maxBodyBytes?: number;
  log: (msg: string) => void;
}

export interface GatewayHttpServer {
  /** The port it listens on (useful with port 0). */
  port: number;
  sessions(): number;
  close(): Promise<void>;
}

/**
 * Checks the listener settings. Without tokens, the gateway may only listen
 * on a loopback address: it holds the engine key and every upstream's
 * credentials, and an open port would hand them to anyone who reaches it.
 */
export function gatewayListenError(host: string, tokens: readonly GatewayToken[]): string | undefined {
  if (tokens.length > 0 || isLoopbackHost(host)) return undefined;
  return `refusing to listen on ${host} without client authentication: set LELU_GATEWAY_TOKENS or auth.tokens in the config ` +
    `(each 16+ characters), or listen on 127.0.0.1`;
}

interface HttpSession {
  transport: StreamableHTTPServerTransport;
  server: Server;
  /** Digest of the token that opened it; only the same token may use it. */
  principal: string;
  lastSeen: number;
}

function sendJson(res: http.ServerResponse, status: number, body: unknown, headers: Record<string, string> = {}): void {
  res.writeHead(status, { "Content-Type": "application/json", ...headers });
  res.end(JSON.stringify(body));
}

function jsonRpcError(res: http.ServerResponse, status: number, code: number, message: string): void {
  sendJson(res, status, { jsonrpc: "2.0", error: { code, message }, id: null });
}

async function readBody(req: http.IncomingMessage, max: number): Promise<string> {
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const chunk of req) {
    size += (chunk as Buffer).length;
    if (size > max) throw Object.assign(new Error("request body too large"), { status: 413 });
    chunks.push(chunk as Buffer);
  }
  return Buffer.concat(chunks).toString("utf8");
}

/** Hostname of a Host header or Origin, lowercased, without port. */
function hostnameOf(value: string, isOrigin: boolean): string | undefined {
  try {
    return new URL(isOrigin ? value : `http://${value}`).hostname.toLowerCase();
  } catch {
    return undefined;
  }
}

/**
 * Serves the gateway over Streamable HTTP. Every request but GET /healthz
 * needs a bearer token when tokens are configured; without tokens (loopback
 * only) the Host header and Origin must be loopback too, so a web page can't
 * reach the gateway through DNS rebinding.
 */
export async function runGatewayHttp(gw: Gateway, o: GatewayHttpOptions): Promise<GatewayHttpServer> {
  const bad = gatewayListenError(o.host, o.tokens);
  if (bad) throw new Error(bad);
  const mcpPath = o.path ?? "/mcp";
  const maxSessions = o.maxSessions ?? 256;
  const idleMs = o.sessionIdleMs ?? 30 * 60_000;
  const maxBody = o.maxBodyBytes ?? 4 * 1024 * 1024;
  const sessions = new Map<string, HttpSession>();
  const open = o.tokens.length === 0;

  const handle = async (req: http.IncomingMessage, res: http.ServerResponse) => {
    const url = new URL(req.url ?? "/", "http://gateway");

    if (url.pathname === "/healthz" && req.method === "GET") {
      // Liveness, and how many upstreams are up; no names or errors.
      const st = gw.status();
      sendJson(res, 200, { status: "ok", service: "lelu-mcp-gateway", upstreams: { up: st.up, total: st.total } });
      return;
    }

    // The session owner is the token itself: names are labels, and two tokens
    // may share one.
    let principal = "local";
    let label = "local";
    let actor = o.defaultActor;
    if (open) {
      const host = hostnameOf(String(req.headers.host ?? ""), false);
      const origin = req.headers.origin;
      if (!host || !isLoopbackHost(host) || (origin !== undefined && !isLoopbackHost(hostnameOf(origin, true) ?? ""))) {
        sendJson(res, 403, { error: "forbidden: this gateway only answers loopback hosts and origins" });
        return;
      }
    } else {
      const who = authenticate(req.headers.authorization, o.tokens);
      if (!who) {
        sendJson(res, 401, { error: "unauthorized" }, { "WWW-Authenticate": 'Bearer realm="lelu-mcp-gateway"' });
        return;
      }
      principal = `token:${crypto.createHash("sha256").update(who.token, "utf8").digest("hex")}`;
      label = who.name;
      actor = who.actor ?? o.defaultActor;
    }

    if (url.pathname !== mcpPath) {
      sendJson(res, 404, { error: "not found" });
      return;
    }

    const sid = req.headers["mcp-session-id"];
    const sessionId = typeof sid === "string" ? sid : undefined;
    if (sessionId !== undefined) {
      const s = sessions.get(sessionId);
      // Another client's session id is answered like an unknown one.
      if (!s || !safeEqual(s.principal, principal)) {
        jsonRpcError(res, 404, -32001, "Session not found");
        return;
      }
      s.lastSeen = Date.now();
      let body: unknown;
      if (req.method === "POST") {
        try {
          body = JSON.parse(await readBody(req, maxBody));
        } catch (err) {
          const status = (err as { status?: number }).status ?? 400;
          jsonRpcError(res, status, -32700, status === 413 ? "Request body too large" : "Parse error");
          return;
        }
      }
      await s.transport.handleRequest(req, res, body);
      return;
    }

    if (req.method !== "POST") {
      jsonRpcError(res, 400, -32000, "Bad Request: no Mcp-Session-Id; start with an initialize request");
      return;
    }
    let body: unknown;
    try {
      body = JSON.parse(await readBody(req, maxBody));
    } catch (err) {
      const status = (err as { status?: number }).status ?? 400;
      jsonRpcError(res, status, -32700, status === 413 ? "Request body too large" : "Parse error");
      return;
    }
    if (!isInitializeRequest(body)) {
      jsonRpcError(res, 400, -32000, "Bad Request: no Mcp-Session-Id; start with an initialize request");
      return;
    }
    if (sessions.size >= maxSessions) {
      jsonRpcError(res, 503, -32000, "Too many sessions; try again later");
      return;
    }
    const { server } = gw.createServer({ actor, label }, o.version);
    const transport: StreamableHTTPServerTransport = new StreamableHTTPServerTransport({
      sessionIdGenerator: () => crypto.randomUUID(),
      onsessioninitialized: (id) => {
        sessions.set(id, { transport, server, principal, lastSeen: Date.now() });
      },
    });
    transport.onclose = () => {
      if (transport.sessionId) sessions.delete(transport.sessionId);
      void server.close().catch(() => {});
    };
    await server.connect(transport);
    await transport.handleRequest(req, res, body);
  };

  const httpServer = http.createServer((req, res) => {
    handle(req, res).catch((err) => {
      o.log(`HTTP request failed: ${errText(err)}`);
      if (!res.headersSent) jsonRpcError(res, 500, -32603, "Internal error");
      else res.end();
    });
  });

  const sweep = setInterval(() => {
    const cutoff = Date.now() - idleMs;
    for (const [id, s] of sessions) {
      if (s.lastSeen < cutoff) {
        sessions.delete(id);
        void s.transport.close().catch(() => {});
      }
    }
  }, Math.min(60_000, Math.max(1_000, Math.floor(idleMs / 2))));
  sweep.unref?.();

  await new Promise<void>((resolve, reject) => {
    httpServer.once("error", reject);
    httpServer.listen(o.port, o.host, () => {
      httpServer.off("error", reject);
      resolve();
    });
  });
  const addr = httpServer.address();
  const port = typeof addr === "object" && addr ? addr.port : o.port;
  o.log(`listening on http://${o.host.includes(":") ? `[${o.host}]` : o.host}:${port}${mcpPath} (Streamable HTTP)`);
  o.log(open
    ? `client auth: none (loopback only; Host and Origin must be loopback)`
    : `client auth: bearer token (${o.tokens.length} configured: ${o.tokens.map((t) => t.name).join(", ")})`);

  return {
    port,
    sessions: () => sessions.size,
    close: async () => {
      clearInterval(sweep);
      for (const s of sessions.values()) await s.transport.close().catch(() => {});
      sessions.clear();
      const closed = new Promise<void>((resolve) => httpServer.close(() => resolve()));
      httpServer.closeAllConnections?.();
      await closed;
    },
  };
}
