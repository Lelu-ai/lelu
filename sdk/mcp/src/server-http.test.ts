import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Server } from "node:http";
import type { AddressInfo } from "node:net";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { SSEClientTransport } from "@modelcontextprotocol/sdk/client/sse.js";
import { SSEServerTransport } from "@modelcontextprotocol/sdk/server/sse.js";

// runHttp never returns its server, so keep the one it creates.
const created = vi.hoisted(() => [] as unknown[]);
vi.mock("http", async (original) => {
  const http = await original<typeof import("http")>();
  return {
    ...http,
    createServer: (...args: Parameters<typeof http.createServer>) => {
      const s = http.createServer(...args);
      created.push(s);
      return s;
    },
  };
});
import { runHttp } from "./server.js";

const TOKEN = "0123456789abcdef0123";
const auth = { Authorization: `Bearer ${TOKEN}` };
let server: Server;
let url: string;

beforeEach(async () => {
  vi.stubEnv("MCP_AUTH_TOKEN", TOKEN);
  vi.stubEnv("MCP_BIND_ADDR", "127.0.0.1");
  vi.spyOn(console, "error").mockImplementation(() => {});
  void runHttp({ engineUrl: "http://127.0.0.1:1" }, 0);
  server = created.pop() as Server;
  await vi.waitFor(() => expect(server.listening).toBe(true));
  url = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
});
afterEach(async () => {
  server.closeAllConnections();
  await new Promise((r) => server.close(r));
  vi.restoreAllMocks();
  vi.unstubAllEnvs();
});

const post = (sessionId: string, headers: Record<string, string> = auth) =>
  fetch(`${url}/messages?sessionId=${sessionId}`, { method: "POST", headers, body: "{}", signal: AbortSignal.timeout(2000) });

async function connect() {
  const client = new Client({ name: "test", version: "1" });
  await client.connect(new SSEClientTransport(new URL(`${url}/sse`), { requestInit: { headers: auth } }));
  return client;
}

describe("the HTTP/SSE server", () => {
  it.each(["nope", "constructor", "__proto__", "toString", "hasOwnProperty"])("answers 404 for the session id %s", async (id) => {
    expect((await post(id)).status).toBe(404);
    expect((await post(id, {})).status).toBe(401);
  });

  it("serves a real session", async () => {
    const client = await connect();
    expect((await client.listTools()).tools.length).toBeGreaterThan(0);
    await client.close();
  });

  it("answers 500 when a handler throws, and keeps serving", async () => {
    const client = await connect();
    const fail = vi.spyOn(SSEServerTransport.prototype, "handlePostMessage").mockRejectedValueOnce(new Error("boom"));
    await expect(client.listTools()).rejects.toThrow(/500/);
    fail.mockRestore();
    expect((await client.listTools()).tools.length).toBeGreaterThan(0);
    await client.close();
  });
});
