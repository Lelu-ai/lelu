import { afterEach, describe, expect, it } from "vitest";
import * as fs from "node:fs";
import * as http from "node:http";
import type { AddressInfo } from "node:net";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { InMemoryTransport } from "@modelcontextprotocol/sdk/inMemory.js";
import { PassThrough } from "node:stream";
import { createLeluMcpServer, LELU_MCP_VERSION, resolveTokenIdArg, reviewNextStep, runStdio } from "./server.js";

// A stand-in engine that records the requests the MCP tools make.
const servers: http.Server[] = [];
afterEach(async () => {
  await Promise.all(servers.splice(0).map((s) => {
    s.closeAllConnections();
    return new Promise((r) => s.close(r));
  }));
});

async function fakeEngine(): Promise<{ url: string; requests: Array<{ method?: string; url?: string }> }> {
  const requests: Array<{ method?: string; url?: string }> = [];
  const server = http.createServer((req, res) => {
    requests.push({ method: req.method, url: req.url });
    res.writeHead(200, { "Content-Type": "application/json" });
    if (req.method === "POST" && req.url === "/v1/tokens/mint") {
      res.end(JSON.stringify({ token: "jwt", token_id: "tok-123", expires_at: 1_900_000_000 }));
    } else if (req.method === "GET" && req.url === "/v1/queue/rv-1") {
      res.end(JSON.stringify({
        id: "rv-1", actor: "mailer", action: "send_customer_email", status: "pending", reason: "emails need a person",
        resource: { id: "/app/.env" },
        args: { to: "entire-customer-list@example.com" }, scope: "outbound", args_truncated: true,
      }));
    } else {
      res.end(JSON.stringify({ success: true }));
    }
  });
  servers.push(server);
  await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
  return { url: `http://127.0.0.1:${(server.address() as AddressInfo).port}`, requests };
}

async function connect(engineUrl: string): Promise<Client> {
  const server = createLeluMcpServer({ engineUrl, apiKey: "k" });
  const [clientSide, serverSide] = InMemoryTransport.createLinkedPair();
  await server.connect(serverSide);
  const client = new Client({ name: "test", version: "0.0.0" });
  await client.connect(clientSide);
  return client;
}

const text = (r: unknown) => ((r as { content: Array<{ text: string }> }).content[0]!.text);

describe("lelu_revoke_token", () => {
  it("accepts the token_id that lelu_mint_token returns", async () => {
    const engine = await fakeEngine();
    const client = await connect(engine.url);

    const minted = JSON.parse(text(await client.callTool({ name: "lelu_mint_token", arguments: { scope: "read:x" } })));
    expect(minted.token_id).toBe("tok-123");

    const revoked = await client.callTool({ name: "lelu_revoke_token", arguments: { token_id: minted.token_id } });
    expect(revoked.isError).toBeFalsy();
    expect(JSON.parse(text(revoked))).toEqual({ success: true });
    expect(engine.requests.at(-1)).toEqual({ method: "DELETE", url: "/v1/tokens/tok-123" });
  });

  it("still accepts tokenId", async () => {
    const engine = await fakeEngine();
    const client = await connect(engine.url);
    const revoked = await client.callTool({ name: "lelu_revoke_token", arguments: { tokenId: "tok-9" } });
    expect(revoked.isError).toBeFalsy();
    expect(engine.requests.at(-1)).toEqual({ method: "DELETE", url: "/v1/tokens/tok-9" });
  });

  it("reports an error and calls nothing when no token ID is given", async () => {
    const engine = await fakeEngine();
    const client = await connect(engine.url);
    const res = await client.callTool({ name: "lelu_revoke_token", arguments: {} });
    expect(res.isError).toBe(true);
    expect(text(res)).toMatch(/token_id is required/);
    expect(engine.requests).toHaveLength(0);
  });
});

describe("lelu_get_review", () => {
  it("returns the args and scope the approval binds", async () => {
    const engine = await fakeEngine();
    const client = await connect(engine.url);
    const res = await client.callTool({ name: "lelu_get_review", arguments: { review_id: "rv-1" } });
    expect(res.isError).toBeFalsy();
    const item = JSON.parse(text(res));
    expect(item.args).toEqual({ to: "entire-customer-list@example.com" });
    expect(item.scope).toBe("outbound");
    expect(item.args_truncated).toBe(true);
    expect(item.args_redacted).toBeUndefined();
  });

  it("says which resource is under review and what to do next", async () => {
    const engine = await fakeEngine();
    const client = await connect(engine.url);
    const item = JSON.parse(text(await client.callTool({ name: "lelu_get_review", arguments: { review_id: "rv-1" } })));
    expect(item.resource).toEqual({ id: "/app/.env" });
    expect(item.next_step).toMatch(/Do not run the action yet/);
  });

  it("tells the agent to run an approved action once, without asking again", () => {
    expect(reviewNextStep("approved")).toMatch(/once.*Do not call lelu_agent_authorize/);
    expect(reviewNextStep("denied")).toMatch(/Do not run/);
    expect(reviewNextStep("expired")).toMatch(/Do not run/);
    expect(reviewNextStep("something-new")).toBeUndefined();
  });
});

describe("the server", () => {
  it("reports the package's version", async () => {
    const pkg = JSON.parse(fs.readFileSync(new URL("../package.json", import.meta.url), "utf8")) as { version: string };
    expect(LELU_MCP_VERSION).toBe(pkg.version);
    const client = await connect("http://127.0.0.1:9");
    expect(client.getServerVersion()?.version).toBe(pkg.version);
  });

  it("explains an unreachable engine, and says it is not an allow", async () => {
    const client = await connect("http://127.0.0.1:9");
    const res = await client.callTool({ name: "lelu_agent_authorize", arguments: { actor: "a", action: "read_x" } });
    expect(res.isError).toBe(true);
    expect(text(res)).toMatch(/Could not reach the Lelu engine at http:\/\/127\.0\.0\.1:9 \(.+\)\. No decision was made/);
    expect(text(res)).not.toContain("ALLOWED");
  });
});

describe("resolveTokenIdArg", () => {
  it("prefers token_id, falls back to tokenId, and rejects conflicting values", () => {
    expect(resolveTokenIdArg({ token_id: "a" })).toBe("a");
    expect(resolveTokenIdArg({ tokenId: "b" })).toBe("b");
    expect(resolveTokenIdArg({ token_id: "a", tokenId: "a" })).toBe("a");
    expect(() => resolveTokenIdArg({ token_id: "a", tokenId: "b" })).toThrow(/different values/);
    expect(() => resolveTokenIdArg({})).toThrow(/token_id is required/);
  });
});

describe("runStdio", () => {
  it("serves requests and resolves once the client closes stdin", async () => {
    const stdin = new PassThrough();
    const stdout = new PassThrough();
    const out: string[] = [];
    stdout.on("data", (c: Buffer) => out.push(c.toString()));

    let resolved = false;
    const done = runStdio({ engineUrl: "http://127.0.0.1:9" }, { stdin, stdout }).then(() => { resolved = true; });

    stdin.write(JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/list", params: {} }) + "\n");
    await new Promise((r) => setTimeout(r, 100));
    expect(resolved).toBe(false);
    expect(out.join("")).toContain("lelu_revoke_token");

    stdin.end();
    await done;
    expect(resolved).toBe(true);
  });

  it("answers a request that was still in flight when stdin closed", async () => {
    const engine = await fakeEngine();
    const stdin = new PassThrough();
    const stdout = new PassThrough();
    const out: string[] = [];
    stdout.on("data", (c: Buffer) => out.push(c.toString()));

    // Request and end of input arrive together; the tool call has to reach
    // the engine before the response can be written.
    stdin.end(JSON.stringify({
      jsonrpc: "2.0", id: 7, method: "tools/call",
      params: { name: "lelu_revoke_token", arguments: { token_id: "tok-1" } },
    }) + "\n");
    await runStdio({ engineUrl: engine.url }, { stdin, stdout });

    const response = out.join("").split("\n").filter(Boolean).map((l) => JSON.parse(l)).find((m) => m.id === 7);
    expect(response?.result?.isError).toBeFalsy();
    expect(engine.requests.at(-1)).toEqual({ method: "DELETE", url: "/v1/tokens/tok-1" });
  });

  it("resolves at once when stdin has already ended", async () => {
    const stdin = new PassThrough();
    stdin.end();
    stdin.resume();
    await new Promise((r) => setImmediate(r));
    await runStdio({ engineUrl: "http://127.0.0.1:9" }, { stdin, stdout: new PassThrough() });
  });
});

describe("against the hosted cloud", () => {
  it("offers only the tools the cloud serves, and says which signal it needs", async () => {
    const client = await connect("https://lelu-ai.com");
    const { tools } = await client.listTools();
    expect(tools.map((t) => t.name).sort()).toEqual(["lelu_agent_authorize", "lelu_get_review", "lelu_health"]);
    expect(tools.find((t) => t.name === "lelu_agent_authorize")!.description).toMatch(/send `consistency`/);
  });

  it("keeps every tool for other engines", async () => {
    const client = await connect((await fakeEngine()).url);
    expect((await client.listTools()).tools).toHaveLength(6);
  });
});

describe("a consistency signal on an engine that predates it", () => {
  async function oldEngine(error: string) {
    const server = http.createServer((_req, res) => {
      res.writeHead(400, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ error }));
    });
    servers.push(server);
    await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
    return connect(`http://127.0.0.1:${(server.address() as AddressInfo).port}`);
  }
  const args = { actor: "a", action: "read_file", consistency: { samples: 5, agreeing: 5 } };

  it("names the engine version instead of an empty provider", async () => {
    const client = await oldEngine('confidence: unsupported confidence provider ""');
    const r = await client.callTool({ name: "lelu_agent_authorize", arguments: args });
    expect(r.isError).toBe(true);
    expect(text(r)).toMatch(/added in engine 0\.4\.10.*No decision was made/);
  });

  it("leaves other errors alone", async () => {
    const client = await oldEngine("bad action");
    expect(text(await client.callTool({ name: "lelu_agent_authorize", arguments: args }))).toMatch(/error 400: bad action/);
  });
});

describe("lelu_health", () => {
  // /healthz is open, so only another route can tell whether the key works.
  for (const [name, status, body, want] of [
    ["a working key", 404, '{"error":"not found"}', { authenticated: true }],
    ["a rejected key", 401, '{"error":"unauthorized"}', { authenticated: false }],
    ["a server without the queue", 404, "not found", {}],
    ["an engine that can't tell", 503, '{"error":"queue not configured"}', {}],
  ] as const) {
    it(`reports ${name}`, async () => {
      const server = http.createServer((req, res) => {
        const health = req.url === "/healthz";
        res.writeHead(health ? 200 : status, { "Content-Type": body.startsWith("{") ? "application/json" : "text/plain" });
        res.end(health ? '{"status":"ok"}' : body);
      });
      servers.push(server);
      await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
      const client = await connect(`http://127.0.0.1:${(server.address() as AddressInfo).port}`);
      const got = JSON.parse(text(await client.callTool({ name: "lelu_health", arguments: {} })));
      expect(got.healthy).toBe(true);
      expect(got.authenticated).toBe((want as { authenticated?: boolean }).authenticated);
      expect("problem" in got).toBe(status === 401);
    });
  }
});
