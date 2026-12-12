import { afterEach, describe, expect, it } from "vitest";
import * as fs from "node:fs";
import * as http from "node:http";
import type { AddressInfo } from "node:net";
import * as path from "node:path";
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { InMemoryTransport } from "@modelcontextprotocol/sdk/inMemory.js";
import { createLeluMcpServer } from "./server.js";

interface ConformanceRedirect {
  tool: string;
  args?: Record<string, unknown>;
}

interface ConformanceExpected {
  http_status: number;
  decision: "allow" | "deny" | "human_review" | "compute" | "error";
  allowed?: boolean;
  requires_human_review?: boolean;
  computed?: boolean;
  downgraded_scope?: string;
  review_id_present?: boolean;
  provider_signal_present?: boolean;
  redirect?: ConformanceRedirect | null;
  reason_contains?: string;
  error_contains?: string;
}

interface ConformanceCase {
  id: string;
  description: string;
  policy: string;
  request?: Record<string, unknown>;
  raw_body?: string;
  expected: ConformanceExpected;
  engine_response: Record<string, unknown>;
}

interface ConformanceSuite {
  version: string;
  suite: string;
  cases: ConformanceCase[];
}

const DECISION_TO_MCP_STATUS: Record<string, string> = {
  allow: "ALLOWED",
  deny: "DENIED",
  human_review: "REQUIRES_HUMAN_REVIEW",
  compute: "COMPUTE",
};

function loadConformanceSuites(): ConformanceSuite[] {
  const dir = path.resolve(process.cwd(), "../../conformance/decisions");
  const files = fs
    .readdirSync(dir)
    .filter((f) => f.endsWith(".json") && f !== "schema.json")
    .sort();
  if (files.length === 0) {
    throw new Error(`No conformance suite files found in ${dir}`);
  }
  return files.map((file) => {
    const raw = fs.readFileSync(path.join(dir, file), "utf8");
    return JSON.parse(raw) as ConformanceSuite;
  });
}

function buildMcpToolArgs(req?: Record<string, unknown>): Record<string, unknown> {
  const actor =
    typeof req?.["actor"] === "string" && req["actor"].trim() !== ""
      ? req["actor"]
      : "conformance_bot";
  const action =
    typeof req?.["action"] === "string" && req["action"].trim() !== ""
      ? req["action"]
      : "conformance_action";

  const args: Record<string, unknown> = { actor, action };
  if (req) {
    if (typeof req["acting_for"] === "string") args["actingFor"] = req["acting_for"];
    if (typeof req["scope"] === "string") args["scope"] = req["scope"];
    if (typeof req["confidence"] === "number") args["confidence"] = req["confidence"];
    if (req["resource"] && typeof req["resource"] === "object" && !Array.isArray(req["resource"])) {
      const id = (req["resource"] as Record<string, unknown>)["id"];
      if (typeof id === "string") args["resource"] = id;
    }
  }
  return args;
}

const servers: http.Server[] = [];

afterEach(async () => {
  await Promise.all(
    servers.splice(0).map((s) => {
      s.closeAllConnections();
      return new Promise<void>((resolve) => s.close(() => resolve()));
    }),
  );
});

async function startTestEngine(status: number, responseBody: Record<string, unknown>): Promise<string> {
  const server = http.createServer((req, res) => {
    if (req.method !== "POST" || req.url !== "/v1/agent/authorize") {
      res.writeHead(404, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ error: "not found" }));
      return;
    }
    res.writeHead(status, { "Content-Type": "application/json" });
    res.end(JSON.stringify(responseBody));
  });
  servers.push(server);
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  return `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
}

async function connectMcp(engineUrl: string): Promise<Client> {
  const server = createLeluMcpServer({ engineUrl, apiKey: "conformance-key" });
  const [clientSide, serverSide] = InMemoryTransport.createLinkedPair();
  await server.connect(serverSide);
  const client = new Client({ name: "conformance-test", version: "0.0.0" });
  await client.connect(clientSide);
  return client;
}

const textOf = (r: unknown) => ((r as { content: Array<{ text: string }> }).content[0]!.text);

const suites = loadConformanceSuites();

describe("Decision Conformance Suite (MCP SDK)", () => {
  for (const suite of suites) {
    describe(suite.suite, () => {
      for (const tc of suite.cases) {
        it(tc.id, async () => {
          const engineUrl = await startTestEngine(tc.expected.http_status, tc.engine_response);
          const client = await connectMcp(engineUrl);
          const res = await client.callTool({
            name: "lelu_agent_authorize",
            arguments: buildMcpToolArgs(tc.request),
          });

          if (tc.expected.http_status >= 400) {
            expect(res.isError).toBe(true);
            if (tc.expected.error_contains) {
              expect(textOf(res)).toContain(tc.expected.error_contains);
            }
            return;
          }

          expect(res.isError).toBeFalsy();
          const out = JSON.parse(textOf(res)) as Record<string, unknown>;

          expect(out["status"]).toBe(DECISION_TO_MCP_STATUS[tc.expected.decision]);
          if (tc.expected.allowed !== undefined) {
            expect(out["allowed"]).toBe(tc.expected.allowed);
          }
          if (tc.expected.requires_human_review !== undefined) {
            expect(out["requires_human_review"]).toBe(tc.expected.requires_human_review);
          }
          if (tc.expected.computed !== undefined) {
            expect(Boolean(out["compute"])).toBe(tc.expected.computed);
          }
          if (tc.expected.downgraded_scope) {
            expect(out["downgraded_scope"]).toBe(tc.expected.downgraded_scope);
          } else {
            expect(out["downgraded_scope"]).toBeUndefined();
          }
          if (tc.expected.review_id_present !== undefined) {
            if (tc.expected.review_id_present) {
              expect(out["review_id"]).toBeTruthy();
            } else {
              expect(out["review_id"]).toBeUndefined();
            }
          }
          if (tc.expected.provider_signal_present !== undefined) {
            expect(out["provider_signal_present"]).toBe(tc.expected.provider_signal_present);
          }
          if (tc.expected.redirect) {
            expect(out["safe_tool"]).toBe(tc.expected.redirect.tool);
            if (tc.expected.redirect.args !== undefined) {
              expect(out["safe_args"]).toEqual(tc.expected.redirect.args);
            }
          } else {
            expect(out["safe_tool"]).toBeUndefined();
          }
          if (tc.expected.reason_contains) {
            expect(String(out["reason"] ?? "")).toContain(tc.expected.reason_contains);
          }
        });
      }
    });
  }
});
