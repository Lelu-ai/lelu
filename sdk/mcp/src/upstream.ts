/**
 * The upstream MCP server the proxy forwards to, and how to connect to it.
 *
 * Two kinds are supported:
 *
 *   stdio  lelu-mcp proxy -- <command> [args...]
 *          the proxy starts the server as a child process
 *   http   lelu-mcp proxy --url https://host/mcp [--header 'Name: value' ...]
 *          the proxy connects to a remote server over Streamable HTTP, and
 *          falls back to the older HTTP+SSE transport if the server only
 *          speaks that
 *
 * Everything after the connection (tool-list screening, call gating, output
 * scanning) only sees an MCP Client, so it works the same for both.
 */

import { AsyncLocalStorage } from "node:async_hooks";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { StdioClientTransport } from "@modelcontextprotocol/sdk/client/stdio.js";
import { SSEClientTransport } from "@modelcontextprotocol/sdk/client/sse.js";
import { StreamableHTTPClientTransport, StreamableHTTPError } from "@modelcontextprotocol/sdk/client/streamableHttp.js";
import type { Transport } from "@modelcontextprotocol/sdk/shared/transport.js";

export type UpstreamSpec =
  | { kind: "stdio"; command: string; args: string[]; env?: Record<string, string> }
  | { kind: "http"; url: string; headers?: Record<string, string> };

// ─── Remote server settings ───────────────────────────────────────────────────

const LOOPBACK_HOSTS = new Set(["localhost", "127.0.0.1", "[::1]"]);

/**
 * Parses and checks a remote server URL. https is required, except for
 * loopback hosts; plain http to anything else needs allowInsecureHttp, since
 * the headers (often a bearer token) and every tool call and result would
 * cross the network in clear text.
 */
export function parseUpstreamUrl(raw: string, allowInsecureHttp = false): URL {
  let url: URL;
  try {
    url = new URL(raw);
  } catch {
    throw new Error(`--url is not a valid URL: ${JSON.stringify(raw)}`);
  }
  if (url.protocol !== "https:" && url.protocol !== "http:") {
    throw new Error(`--url must be an https:// URL, got ${url.protocol}//`);
  }
  if (url.username || url.password) {
    throw new Error("--url must not contain a user name or password; pass credentials with --header instead");
  }
  if (url.protocol === "http:" && !LOOPBACK_HOSTS.has(url.hostname) && !allowInsecureHttp) {
    throw new Error(
      `--url must use https:// (plain http is allowed only for localhost, 127.0.0.1 and ::1). ` +
      `To send headers and tool calls to ${url.host} unencrypted anyway, add --allow-insecure-http.`,
    );
  }
  return url;
}

/**
 * The identity of a remote server: its origin and path, without query,
 * fragment or trailing slash. Tool definitions are pinned under it (unless
 * --server-name is given), so two servers never share pins, and it is what
 * the proxy logs, since a query string can carry a key.
 */
export function normalizeServerUrl(url: URL): string {
  const path = url.pathname.replace(/\/+$/, "");
  return `${url.origin}${path}`;
}

const ENV_REF = /\$\{([^}]*)\}/g;
const ENV_NAME = /^[A-Za-z_][A-Za-z0-9_]*$/;

/**
 * Expands ${NAME} references to environment variables, so secrets can stay
 * out of the command line and the MCP client's config. A reference to an
 * unset or empty variable is an error rather than an empty string. Lelu's
 * own variables (LELU_*, MCP_AUTH_TOKEN) can't be referenced, so a config
 * can't send the engine key to the remote server.
 */
export function expandEnvRefs(value: string, env: NodeJS.ProcessEnv = process.env, what = "value"): string {
  return value.replace(ENV_REF, (_m, name: string) => {
    if (!ENV_NAME.test(name)) throw new Error(`${what} has an invalid variable reference \${${name}}`);
    if (/^LELU_/.test(name) || name === "MCP_AUTH_TOKEN") {
      throw new Error(`${what} references \${${name}}; Lelu's own settings can't be sent to the upstream server`);
    }
    const v = env[name];
    if (v === undefined || v === "") throw new Error(`${what} references \${${name}}, which is not set`);
    return v;
  });
}

const HEADER_NAME = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/;
/** Set by the transport itself; a user value would break the connection. */
const RESERVED_HEADERS = new Set(["host", "content-length", "content-type", "accept", "mcp-session-id", "mcp-protocol-version", "last-event-id"]);

/**
 * Parses --header values ("Name: value"), expanding ${VAR} references in the
 * value. Error messages name the header, never its value.
 */
export function parseHeaders(raw: string[], env: NodeJS.ProcessEnv = process.env): Record<string, string> {
  const out: Record<string, string> = {};
  for (const h of raw) {
    // Without a ':' the whole argument may be a secret, so it is not echoed.
    const colon = h.indexOf(":");
    if (colon < 0) throw new Error("--header must look like 'Name: value'");
    const name = h.slice(0, colon).trim();
    if (!HEADER_NAME.test(name)) throw new Error("--header must look like 'Name: value' (the name is not a valid header name)");
    if (RESERVED_HEADERS.has(name.toLowerCase())) throw new Error(`--header ${name} can't be set; the proxy sets it`);
    const value = expandEnvRefs(h.slice(colon + 1).trim(), env, `--header ${name}`);
    if (value === "") throw new Error(`--header ${name} has an empty value`);
    if (/[\r\n\0]/.test(value)) throw new Error(`--header ${name} has a line break or NUL in its value`);
    out[name] = value;
  }
  return out;
}

export interface RemoteUpstreamOptions {
  url: string;
  headers?: string[];
  allowInsecureHttp?: boolean;
  env?: NodeJS.ProcessEnv;
}

/** Checks the --url / --header settings; throws with a message for the user. */
export function resolveRemoteUpstream(o: RemoteUpstreamOptions): { spec: UpstreamSpec & { kind: "http" }; identity: string } {
  const url = parseUpstreamUrl(o.url, o.allowInsecureHttp);
  const headers = parseHeaders(o.headers ?? [], o.env ?? process.env);
  return { spec: { kind: "http", url: url.href, headers }, identity: normalizeServerUrl(url) };
}

// ─── Connecting ───────────────────────────────────────────────────────────────

export interface ConnectedUpstream {
  client: Client;
  transport: Transport;
  /** "stdio", "streamable-http" or "sse". */
  transportName: string;
  /** Shuts the connection down (and ends the remote session, if any). */
  close(): Promise<void>;
}

/** HTTP statuses that mean "this endpoint doesn't speak Streamable HTTP". */
const SSE_FALLBACK_STATUSES = new Set([400, 404, 405]);

function newClient(): Client {
  return new Client({ name: "lelu-mcp-proxy", version: "1" }, { capabilities: {} });
}

const injectedHeadersStore = new AsyncLocalStorage<Record<string, string>>();

/** Runs `fn` with per-call HTTP headers merged into outbound upstream requests. */
export function withInjectedHeaders<T>(headers: Record<string, string> | undefined, fn: () => Promise<T>): Promise<T> {
  if (!headers || Object.keys(headers).length === 0) return fn();
  return injectedHeadersStore.run(headers, fn);
}

/**
 * Connects an MCP client to the upstream server. For a remote server it tries
 * Streamable HTTP first and, if the endpoint answers the initialize POST with
 * 400, 404 or 405 (the backwards-compatibility rule in the MCP spec), retries
 * with the HTTP+SSE transport. Auth failures (401/403) are not retried.
 */
export async function connectUpstream(spec: UpstreamSpec, log: (m: string) => void = () => {}): Promise<ConnectedUpstream> {
  if (spec.kind === "stdio") {
    const client = newClient();
    const transport = new StdioClientTransport({
      command: spec.command,
      args: spec.args,
      ...(spec.env ? { env: spec.env } : {}),
      stderr: "inherit",
    });
    await client.connect(transport);
    return { client, transport, transportName: "stdio", close: () => client.close() };
  }

  const url = new URL(spec.url);
  const requestInit: RequestInit = { headers: { ...(spec.headers ?? {}) } };
  const customFetch: typeof fetch = (input, init) => {
    const dyn = injectedHeadersStore.getStore();
    if (!dyn) return fetch(input, init);
    const merged = new Headers(init?.headers);
    for (const [k, v] of Object.entries(dyn)) {
      merged.set(k, v);
    }
    return fetch(input, { ...init, headers: merged });
  };
  const streamable = new StreamableHTTPClientTransport(url, { requestInit, fetch: customFetch });
  const client = newClient();
  try {
    await client.connect(streamable);
    return {
      client,
      transport: streamable,
      transportName: "streamable-http",
      close: async () => {
        // End the server-side session; servers that don't keep one answer 405.
        await streamable.terminateSession().catch(() => {});
        await client.close();
      },
    };
  } catch (err) {
    await client.close().catch(() => {});
    if (!(err instanceof StreamableHTTPError) || err.code === undefined || !SSE_FALLBACK_STATUSES.has(err.code)) throw err;
    log(`upstream answered ${err.code} to Streamable HTTP; trying the HTTP+SSE transport`);
  }

  const sse = new SSEClientTransport(url, { requestInit, fetch: customFetch } as never);
  const sseClient = newClient();
  await sseClient.connect(sse);
  return { client: sseClient, transport: sse, transportName: "sse", close: () => sseClient.close() };
}
