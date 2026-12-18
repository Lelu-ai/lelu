/**
 * The gateway's config file (lelu-mcp gateway --config gateway.json).
 *
 * JSON, shaped like the mcpServers block MCP clients already use:
 *
 *   {
 *     "actor": "mcp_gateway",
 *     "shadowing": "warn",
 *     "listen": { "host": "127.0.0.1", "port": 3002, "path": "/mcp" },
 *     "auth": { "tokens": [{ "name": "ci", "token": "${CI_GATEWAY_TOKEN}", "actor": "ci-agent" }] },
 *     "servers": {
 *       "github": {
 *         "url": "https://api.githubcopilot.com/mcp/",
 *         "headers": { "Authorization": "Bearer ${GITHUB_TOKEN}" },
 *         "labels": { "env": "prod" }
 *       },
 *       "fs": { "command": "npx", "args": ["-y", "@modelcontextprotocol/server-filesystem", "/srv"] }
 *     }
 *   }
 *
 * Unknown keys are errors, so a typo never silently drops a setting. Error
 * messages name settings, never their values (a value may be a secret).
 */

import { readFileSync } from "node:fs";
import { expandEnvRefs, parseHeaders, parseUpstreamUrl, type UpstreamSpec } from "./upstream.js";

/** Separates the server name from the tool name in what the client sees. */
export const NAMESPACE_SEPARATOR = "__";

/**
 * Server names: letters and digits, with single - or _ between them. No "__"
 * (the separator) and no leading or trailing - or _, so "server__tool" always
 * splits back at its first "__" into the right server.
 */
const SERVER_NAME = /^[A-Za-z0-9]+(?:[-_][A-Za-z0-9]+)*$/;
const SERVER_NAME_MAX = 32;
const LABEL_KEY = /^[a-z][a-z0-9_]{0,31}$/;
const LABEL_VALUE_MAX = 256;
/** Auth tokens must be at least this long. */
export const MIN_TOKEN_LENGTH = 16;
const ACTOR = /^[\w.:@-]{1,128}$/;

export type ShadowingMode = "warn" | "block";

export interface GatewayServerConfig {
  /** The name in server__tool and in resource.mcp_server. */
  name: string;
  /** How to reach it; env refs already expanded. */
  spec: UpstreamSpec;
  /** Name the engine pins its tool definitions under (mcp_tool.server). Default: name. */
  pinName: string;
  labels: Record<string, string>;
  /** Extra variables a stdio server takes from the gateway's environment, by name. */
  inheritEnv: string[];
}

export interface GatewayToken {
  /** Shown in logs instead of the token. */
  name: string;
  token: string;
  /** Actor the engine sees for this client's calls. Default: the gateway's actor. */
  actor?: string;
}

export interface GatewayConfig {
  servers: GatewayServerConfig[];
  actor?: string;
  shadowing: ShadowingMode;
  listen: { host?: string; port?: number; path?: string };
  tokens: GatewayToken[];
}

type Json = Record<string, unknown>;

function isObject(v: unknown): v is Json {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function checkKeys(obj: Json, allowed: readonly string[], where: string): void {
  for (const k of Object.keys(obj)) {
    if (!allowed.includes(k)) {
      throw new Error(`${where}: unknown setting "${k}" (allowed: ${allowed.join(", ")})`);
    }
  }
}

function str(obj: Json, key: string, where: string): string | undefined {
  const v = obj[key];
  if (v === undefined) return undefined;
  if (typeof v !== "string" || v.trim() === "") throw new Error(`${where}.${key} must be a non-empty string`);
  return v;
}

function stringMap(obj: Json, key: string, where: string): Record<string, string> | undefined {
  const v = obj[key];
  if (v === undefined) return undefined;
  if (!isObject(v)) throw new Error(`${where}.${key} must be an object of strings`);
  const out: Record<string, string> = {};
  for (const [k, val] of Object.entries(v)) {
    if (typeof val !== "string") throw new Error(`${where}.${key}.${k} must be a string`);
    out[k] = val;
  }
  return out;
}

const ENV_REF = /\$\{([^}]*)\}/g;
const ENV_NAME = /^[A-Za-z_][A-Za-z0-9_]*$/;

/**
 * Expands ${VAR} in a client token. Unlike values sent upstream, any variable
 * may be used here (LELU_GATEWAY_TOKEN_* included): the token stays in the
 * gateway.
 */
function expandTokenRefs(value: string, env: NodeJS.ProcessEnv, what: string): string {
  return value.replace(ENV_REF, (_m, name: string) => {
    if (!ENV_NAME.test(name)) throw new Error(`${what} has an invalid variable reference \${${name}}`);
    const v = env[name];
    if (v === undefined || v === "") throw new Error(`${what} references \${${name}}, which is not set`);
    return v;
  });
}

export function validServerName(name: string): boolean {
  return name.length <= SERVER_NAME_MAX && SERVER_NAME.test(name);
}

function parseServer(name: string, raw: unknown, env: NodeJS.ProcessEnv): GatewayServerConfig {
  const where = `servers.${name}`;
  if (!validServerName(name)) {
    throw new Error(
      `${where}: a server name must be 1-${SERVER_NAME_MAX} letters and digits, with single "-" or "_" between them ` +
      `(no "${NAMESPACE_SEPARATOR}", which separates the server from the tool name)`,
    );
  }
  if (!isObject(raw)) throw new Error(`${where} must be an object`);
  checkKeys(raw, ["command", "args", "env", "inheritEnv", "url", "headers", "allowInsecureHttp", "labels", "pinName"], where);

  const command = str(raw, "command", where);
  const url = str(raw, "url", where);
  if ((command === undefined) === (url === undefined)) {
    throw new Error(`${where}: give exactly one of "command" (a server to start) and "url" (a remote server)`);
  }

  let spec: UpstreamSpec;
  const inheritEnv: string[] = [];
  if (command !== undefined) {
    const inherit = raw["inheritEnv"];
    if (inherit !== undefined) {
      if (!Array.isArray(inherit) || inherit.some((n) => typeof n !== "string")) {
        throw new Error(`${where}.inheritEnv must be an array of variable names`);
      }
      for (const n of inherit as string[]) {
        if (!ENV_NAME.test(n) || /^LELU_/i.test(n) || n.toUpperCase() === "MCP_AUTH_TOKEN") {
          throw new Error(`${where}.inheritEnv: "${n}" is not a valid variable name, or is one of Lelu's own settings`);
        }
        inheritEnv.push(n);
      }
    }
    for (const k of ["headers", "allowInsecureHttp"]) {
      if (raw[k] !== undefined) throw new Error(`${where}.${k} only applies to a "url" server`);
    }
    const args = raw["args"];
    if (args !== undefined && (!Array.isArray(args) || args.some((a) => typeof a !== "string"))) {
      throw new Error(`${where}.args must be an array of strings`);
    }
    const envRaw = stringMap(raw, "env", where);
    let childEnv: Record<string, string> | undefined;
    if (envRaw) {
      childEnv = {};
      for (const [k, v] of Object.entries(envRaw)) {
        if (!ENV_NAME.test(k) || /^LELU_/.test(k) || k === "MCP_AUTH_TOKEN") {
          throw new Error(`${where}.env.${k}: not a valid variable name, or one of Lelu's own settings`);
        }
        childEnv[k] = expandEnvRefs(v, env, `${where}.env.${k}`);
      }
    }
    spec = { kind: "stdio", command, args: (args as string[] | undefined) ?? [], ...(childEnv ? { env: childEnv } : {}) };
  } else {
    for (const k of ["args", "env", "inheritEnv"]) {
      if (raw[k] !== undefined) throw new Error(`${where}.${k} only applies to a "command" server`);
    }
    const insecure = raw["allowInsecureHttp"];
    if (insecure !== undefined && typeof insecure !== "boolean") throw new Error(`${where}.allowInsecureHttp must be true or false`);
    let parsed: URL;
    try {
      parsed = parseUpstreamUrl(url!, insecure === true);
    } catch (err) {
      throw new Error(`${where}.url: ${(err as Error).message.replace(/^--url /, "")}`.replace("--allow-insecure-http", '"allowInsecureHttp": true'));
    }
    const headerMap = stringMap(raw, "headers", where) ?? {};
    let headers: Record<string, string>;
    try {
      headers = parseHeaders(Object.entries(headerMap).map(([k, v]) => `${k}: ${v}`), env);
    } catch (err) {
      throw new Error(`${where}.headers: ${(err as Error).message}`);
    }
    spec = { kind: "http", url: parsed.href, headers };
  }

  const labels = stringMap(raw, "labels", where) ?? {};
  for (const [k, v] of Object.entries(labels)) {
    if (!LABEL_KEY.test(k)) throw new Error(`${where}.labels.${k}: a label name must be lowercase letters, digits and _ (up to 32, starting with a letter)`);
    if (v.length > LABEL_VALUE_MAX || /[\x00-\x1f\x7f]/.test(v)) throw new Error(`${where}.labels.${k}: a label value must be up to ${LABEL_VALUE_MAX} characters with no control characters`);
  }
  const pinName = str(raw, "pinName", where) ?? name;
  return { name, spec, pinName, labels, inheritEnv };
}

function parseTokens(raw: unknown, env: NodeJS.ProcessEnv): GatewayToken[] {
  if (raw === undefined) return [];
  if (!isObject(raw)) throw new Error(`auth must be an object`);
  checkKeys(raw, ["tokens"], "auth");
  const list = raw["tokens"];
  if (list === undefined) return [];
  if (!Array.isArray(list)) throw new Error(`auth.tokens must be an array`);
  return list.map((t, i) => {
    const where = `auth.tokens[${i}]`;
    if (!isObject(t)) throw new Error(`${where} must be an object`);
    checkKeys(t, ["name", "token", "actor"], where);
    const token = str(t, "token", where);
    if (token === undefined) throw new Error(`${where}.token is required (use "\${VAR}" to read it from the environment)`);
    const actor = str(t, "actor", where);
    if (actor !== undefined && !ACTOR.test(actor)) throw new Error(`${where}.actor must be 1-128 letters, digits or . _ : @ -`);
    return {
      name: str(t, "name", where) ?? (actor ?? `token-${i + 1}`),
      token: expandTokenRefs(token, env, `${where}.token`),
      ...(actor ? { actor } : {}),
    };
  });
}

/**
 * Tokens from LELU_GATEWAY_TOKENS: comma-separated, each either a token or
 * "actor:token" (the actor the engine sees for that client).
 */
export function parseEnvTokens(value: string | undefined): GatewayToken[] {
  if (!value || value.trim() === "") return [];
  return value.split(",").map((s) => s.trim()).filter(Boolean).map((entry, i) => {
    const colon = entry.indexOf(":");
    const actor = colon > 0 ? entry.slice(0, colon) : undefined;
    if (actor !== undefined && !ACTOR.test(actor)) {
      throw new Error(`LELU_GATEWAY_TOKENS entry ${i + 1}: the actor before ":" must be 1-128 letters, digits or . _ @ -`);
    }
    const token = colon > 0 ? entry.slice(colon + 1) : entry;
    return { name: actor ?? `env-token-${i + 1}`, token, ...(actor ? { actor } : {}) };
  });
}

/** Checks the tokens are long enough and distinct, naming them but never showing them. */
export function checkTokens(tokens: GatewayToken[]): void {
  const seen = new Set<string>();
  for (const t of tokens) {
    if (t.token.length < MIN_TOKEN_LENGTH) throw new Error(`token "${t.name}" is shorter than ${MIN_TOKEN_LENGTH} characters`);
    if (/[\s,]/.test(t.token)) throw new Error(`token "${t.name}" contains whitespace or a comma`);
    if (seen.has(t.token)) throw new Error(`token "${t.name}" is the same as another token; give each client its own`);
    seen.add(t.token);
  }
}

/** Parses and checks a gateway config already read as JSON. */
export function parseGatewayConfig(raw: unknown, env: NodeJS.ProcessEnv = process.env): GatewayConfig {
  if (!isObject(raw)) throw new Error("the gateway config must be a JSON object");
  checkKeys(raw, ["$schema", "actor", "shadowing", "listen", "auth", "servers"], "config");

  const actor = str(raw, "actor", "config");
  if (actor !== undefined && !ACTOR.test(actor)) throw new Error(`config.actor must be 1-128 letters, digits or . _ : @ -`);

  const shadowing = raw["shadowing"] ?? "warn";
  if (shadowing !== "warn" && shadowing !== "block") throw new Error(`config.shadowing must be "warn" or "block"`);

  const listenRaw = raw["listen"] ?? {};
  if (!isObject(listenRaw)) throw new Error("listen must be an object");
  checkKeys(listenRaw, ["host", "port", "path"], "listen");
  const port = listenRaw["port"];
  if (port !== undefined && !(typeof port === "number" && Number.isInteger(port) && port >= 0 && port <= 65_535)) {
    throw new Error("listen.port must be a whole number from 0 to 65535");
  }
  const path = str(listenRaw, "path", "listen");
  if (path !== undefined && (!path.startsWith("/") || path === "/healthz" || /[?#\s]/.test(path))) {
    throw new Error(`listen.path must start with "/", have no query, and not be /healthz`);
  }
  const listen = {
    ...(str(listenRaw, "host", "listen") ? { host: listenRaw["host"] as string } : {}),
    ...(port !== undefined ? { port: port as number } : {}),
    ...(path ? { path } : {}),
  };

  const serversRaw = raw["servers"];
  if (!isObject(serversRaw) || Object.keys(serversRaw).length === 0) {
    throw new Error(`servers must be an object with at least one server, e.g. { "fs": { "command": "npx", "args": [...] } }`);
  }
  const servers = Object.entries(serversRaw).map(([name, s]) => parseServer(name, s, env));
  const lower = new Map<string, string>();
  for (const s of servers) {
    const prev = lower.get(s.name.toLowerCase());
    if (prev) throw new Error(`servers.${s.name} and servers.${prev} differ only in case; tool names would be confusable`);
    lower.set(s.name.toLowerCase(), s.name);
  }

  const tokens = parseTokens(raw["auth"], env);
  checkTokens(tokens);
  return { servers, ...(actor ? { actor } : {}), shadowing, listen, tokens };
}

/** Reads and parses a gateway config file. */
export function loadGatewayConfig(file: string, env: NodeJS.ProcessEnv = process.env): GatewayConfig {
  let text: string;
  try {
    text = readFileSync(file, "utf8");
  } catch (err) {
    throw new Error(`could not read the gateway config ${file}: ${(err as NodeJS.ErrnoException).code ?? (err as Error).message}`);
  }
  let json: unknown;
  try {
    json = JSON.parse(text);
  } catch (err) {
    throw new Error(`the gateway config ${file} is not valid JSON: ${(err as Error).message}`);
  }
  try {
    return parseGatewayConfig(json, env);
  } catch (err) {
    throw new Error(`gateway config ${file}: ${(err as Error).message}`);
  }
}

/** What policy sees as context.resource for a call through this server. */
export function serverResourceFields(s: Pick<GatewayServerConfig, "name" | "labels">): Record<string, string> {
  const out: Record<string, string> = { mcp_server: s.name };
  for (const [k, v] of Object.entries(s.labels)) out[`mcp_label_${k}`] = v;
  return out;
}

// ─── Namespacing ──────────────────────────────────────────────────────────────

export function namespacedName(server: string, tool: string): string {
  return `${server}${NAMESPACE_SEPARATOR}${tool}`;
}

/** Splits "server__tool" at the first "__"; undefined if there is none. */
export function splitNamespaced(name: string): { server: string; tool: string } | undefined {
  const i = name.indexOf(NAMESPACE_SEPARATOR);
  if (i <= 0) return undefined;
  const tool = name.slice(i + NAMESPACE_SEPARATOR.length);
  if (tool === "") return undefined;
  return { server: name.slice(0, i), tool };
}

export interface ServerToolList<T extends { name: string } = { name: string }> {
  server: string;
  tools: T[];
}

export interface ToolAnalysis<T extends { name: string }> {
  /** Tools to show, in server order then the server's order, with their namespaced name. */
  exposed: Array<{ server: string; tool: T; name: string }>;
  /** "server\0tool" → why calls to it are refused and it is left out of the list. */
  blocked: Map<string, string>;
  /** Underlying tool name → the servers that offer it, for names offered by two or more. */
  shadowed: Map<string, string[]>;
}

export function blockKey(server: string, tool: string): string {
  return `${server}\0${tool}`;
}

/** Clients disagree on case: Search and search are treated as one name here. */
function foldName(name: string): string {
  return name.toLowerCase();
}

/**
 * Merges the tool lists of several servers into what the client sees:
 *
 * - Every tool is renamed server__tool.
 * - Names that collide after namespacing (a server listing the same name
 *   twice, or names that differ only in case) are left out, all of them: which
 *   one a call would reach is ambiguous, so none is offered or called.
 * - A tool name offered by two or more servers (shadowing: a server can offer
 *   "send_email" hoping the model mistakes it for the real one) is reported.
 *   With shadowing "block" only the first server in config order keeps it.
 */
export function analyzeTools<T extends { name: string }>(lists: ServerToolList<T>[], shadowing: ShadowingMode): ToolAnalysis<T> {
  const blocked = new Map<string, string>();
  const byFolded = new Map<string, Array<{ server: string; tool: T }>>();
  for (const { server, tools } of lists) {
    for (const tool of tools) {
      const key = foldName(namespacedName(server, tool.name));
      const arr = byFolded.get(key) ?? [];
      arr.push({ server, tool });
      byFolded.set(key, arr);
    }
  }
  for (const group of byFolded.values()) {
    if (group.length < 2) continue;
    const names = [...new Set(group.map((g) => g.tool.name))];
    const why = names.length === 1
      ? `server "${group[0]!.server}" lists the tool "${names[0]}" more than once`
      : `tool names ${names.map((n) => `"${n}"`).join(", ")} on server "${group[0]!.server}" collide after namespacing (they differ only in case)`;
    for (const g of group) blocked.set(blockKey(g.server, g.tool.name), why);
  }

  const offeredBy = new Map<string, string[]>();
  for (const { server, tools } of lists) {
    for (const name of new Set(tools.map((t) => foldName(t.name)))) {
      const arr = offeredBy.get(name) ?? [];
      arr.push(server);
      offeredBy.set(name, arr);
    }
  }
  const shadowed = new Map<string, string[]>();
  for (const [name, servers] of offeredBy) {
    if (servers.length < 2) continue;
    shadowed.set(name, servers);
    if (shadowing === "block") {
      for (const s of servers.slice(1)) {
        for (const t of lists.find((l) => l.server === s)!.tools) {
          if (foldName(t.name) === name && !blocked.has(blockKey(s, t.name))) {
            blocked.set(blockKey(s, t.name), `tool "${t.name}" is also offered by server "${servers[0]}" (shadowing is set to block)`);
          }
        }
      }
    }
  }

  const exposed: ToolAnalysis<T>["exposed"] = [];
  for (const { server, tools } of lists) {
    for (const tool of tools) {
      if (blocked.has(blockKey(server, tool.name))) continue;
      exposed.push({ server, tool, name: namespacedName(server, tool.name) });
    }
  }
  return { exposed, blocked, shadowed };
}
