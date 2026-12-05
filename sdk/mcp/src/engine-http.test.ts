import { afterEach, describe, expect, it } from "vitest";
import * as http from "node:http";
import type { AddressInfo } from "node:net";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { InMemoryTransport } from "@modelcontextprotocol/sdk/inMemory.js";
import { createLeluMcpServer } from "./server.js";
import { httpEngine, type ProxyAuthorizeBody } from "./proxy.js";
import { EngineHttpError, MISSING_ENDPOINT_HINT } from "./engine-http.js";

// What a server that doesn't serve an endpoint sends back (lelu-ai.com's 404 page).
const HTML = `<!DOCTYPE html><html><head><title>404</title></head><body>${"x".repeat(500)}</body></html>`;

const servers: http.Server[] = [];
afterEach(async () => {
  await Promise.all(servers.splice(0).map((s) => {
    s.closeAllConnections();
    return new Promise((r) => s.close(r));
  }));
});

async function serve(status: number, contentType: string, body: string): Promise<string> {
  const server = http.createServer((req, res) => {
    req.resume();
    req.on("end", () => {
      res.writeHead(status, { "Content-Type": contentType });
      res.end(body);
    });
  });
  servers.push(server);
  await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
  return `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
}

async function connect(engineUrl: string): Promise<Client> {
  const server = createLeluMcpServer({ engineUrl, apiKey: "k" });
  const [clientSide, serverSide] = InMemoryTransport.createLinkedPair();
  await server.connect(serverSide);
  const client = new Client({ name: "test", version: "0.0.0" });
  await client.connect(clientSide);
  return client;
}

const BODY = { actor: "a", action: "t", args: {} } as unknown as ProxyAuthorizeBody;

const text = (r: unknown) => ((r as { content: Array<{ text: string }> }).content[0]!.text);

describe("MCP tools against a server that answers with HTML", () => {
  it("lelu_get_review names the request and status instead of a JSON parse error", async () => {
    const client = await connect(await serve(404, "text/html; charset=utf-8", HTML));
    const res = await client.callTool({ name: "lelu_get_review", arguments: { review_id: "rv-1" } });
    expect(res.isError).toBe(true);
    expect(text(res)).toContain(
      `GET /v1/queue/rv-1 returned HTTP 404 with a non-JSON body (text/html; charset=utf-8). ${MISSING_ENDPOINT_HINT}`,
    );
    expect(text(res)).not.toMatch(/DOCTYPE|Unexpected token/);
  });

  it("lelu_authorize does the same", async () => {
    const client = await connect(await serve(404, "text/html", HTML));
    const res = await client.callTool({ name: "lelu_authorize", arguments: { userId: "u", action: "read" } });
    expect(res.isError).toBe(true);
    expect(text(res)).toContain("POST /v1/authorize returned HTTP 404 with a non-JSON body (text/html).");
  });

  it("a JSON 404 surfaces the engine's error message", async () => {
    const client = await connect(await serve(404, "application/json", JSON.stringify({ error: "review item not found" })));
    const res = await client.callTool({ name: "lelu_get_review", arguments: { review_id: "rv-2" } });
    expect(res.isError).toBe(true);
    expect(text(res)).toContain("GET /v1/queue/rv-2 returned HTTP 404: review item not found");
  });

  it("other JSON errors keep their existing message", async () => {
    const client = await connect(await serve(401, "application/json", JSON.stringify({ error: "invalid API key" })));
    const res = await client.callTool({ name: "lelu_get_review", arguments: { review_id: "rv-3" } });
    expect(text(res)).toContain("Lelu Engine error 401: invalid API key");
  });
});

describe("httpEngine (proxy) against a server that answers with HTML", () => {
  it("throws an EngineHttpError with the status and at most 100 characters of the body", async () => {
    const engine = httpEngine(await serve(404, "text/html", HTML), "k", 5000);
    const err = await engine.authorize(BODY).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(EngineHttpError);
    const e = err as EngineHttpError;
    expect(e.message).toBe(
      `POST /v1/agent/authorize returned HTTP 404 with a non-JSON body (text/html). ${MISSING_ENDPOINT_HINT}`,
    );
    expect(e.status).toBe(404);
    expect(e.contentType).toBe("text/html");
    expect(e.bodyPreview).toHaveLength(100);
  });

  it("treats an HTML 200 as an error, not an empty decision", async () => {
    const engine = httpEngine(await serve(200, "text/html", HTML), "k", 5000);
    await expect(engine.authorize(BODY)).rejects.toThrow(
      /POST \/v1\/agent\/authorize returned HTTP 200 with a non-JSON body/,
    );
  });

  it("names the review wait path without its query string", async () => {
    const engine = httpEngine(await serve(404, "text/html", HTML), "k", 5000);
    await expect(engine.waitReview("rv-1", 10)).rejects.toThrow(
      /^GET \/v1\/queue\/rv-1\/wait returned HTTP 404 with a non-JSON body/,
    );
  });

  it("keeps the existing message for other JSON errors", async () => {
    const engine = httpEngine(await serve(500, "application/json", JSON.stringify({ error: "boom" })), "k", 5000);
    await expect(engine.authorize(BODY)).rejects.toThrow(/^engine returned 500: boom$/);
  });
});
