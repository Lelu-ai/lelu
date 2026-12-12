import { afterEach, describe, expect, it } from "vitest";
import * as fs from "node:fs";
import * as http from "node:http";
import type { AddressInfo } from "node:net";
import * as path from "node:path";
import { LeluClient, AuthEngineError, type AuthorizeRequest } from "./index.js";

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

function buildAuthorizeRequest(req?: Record<string, unknown>): AuthorizeRequest {
  const action =
    typeof req?.["action"] === "string" && req["action"].trim() !== ""
      ? req["action"]
      : "conformance_action";

  const out: AuthorizeRequest = { tool: action };
  if (!req) return out;

  if (typeof req["actor"] === "string") {
    out.actor = req["actor"];
  }
  if (req["resource"] && typeof req["resource"] === "object" && !Array.isArray(req["resource"])) {
    out.resource = req["resource"] as Record<string, string>;
  }
  if (req["args"] && typeof req["args"] === "object" && !Array.isArray(req["args"])) {
    out.args = req["args"] as Record<string, unknown>;
  }

  const ctx: NonNullable<AuthorizeRequest["context"]> = {};
  let hasCtx = false;
  if (typeof req["confidence"] === "number") {
    ctx.confidence = req["confidence"];
    hasCtx = true;
  }
  if (typeof req["acting_for"] === "string") {
    ctx.actingFor = req["acting_for"];
    hasCtx = true;
  }
  if (typeof req["scope"] === "string") {
    ctx.scope = req["scope"];
    hasCtx = true;
  }
  if (typeof req["session_id"] === "string") {
    ctx.sessionId = req["session_id"];
    hasCtx = true;
  }
  if (req["confidence_signal"] && typeof req["confidence_signal"] === "object") {
    const sig = req["confidence_signal"] as Record<string, unknown>;
    ctx.signal = {
      provider: sig["provider"] as "openai" | "bedrock" | "local",
      ...(Array.isArray(sig["token_logprobs"]) ? { tokenLogProbs: sig["token_logprobs"] as number[] } : {}),
      ...(Array.isArray(sig["token_probabilities"]) ? { tokenProbabilities: sig["token_probabilities"] as number[] } : {}),
      ...(typeof sig["entropy"] === "number" ? { entropy: sig["entropy"] } : {}),
      ...(typeof sig["entropy_max"] === "number" ? { entropyMax: sig["entropy_max"] } : {}),
    };
    hasCtx = true;
  }
  if (hasCtx) {
    out.context = ctx;
  }
  return out;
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

const suites = loadConformanceSuites();

describe("Decision Conformance Suite (TypeScript SDK)", () => {
  for (const suite of suites) {
    describe(suite.suite, () => {
      for (const tc of suite.cases) {
        it(tc.id, async () => {
          const baseUrl = await startTestEngine(tc.expected.http_status, tc.engine_response);
          const client = new LeluClient({ baseUrl });
          const req = buildAuthorizeRequest(tc.request);

          if (tc.expected.http_status >= 400) {
            let caught: unknown;
            try {
              await client.authorize(req);
            } catch (err) {
              caught = err;
            }
            expect(caught).toBeInstanceOf(AuthEngineError);
            const err = caught as AuthEngineError;
            expect(err.status).toBe(tc.expected.http_status);
            if (tc.expected.error_contains) {
              expect(err.message).toContain(tc.expected.error_contains);
            }
            return;
          }

          const dec = await client.authorize(req);
          expect(dec.decision).toBe(tc.expected.decision);
          if (tc.expected.allowed !== undefined) {
            expect(dec.allowed).toBe(tc.expected.allowed);
          }
          if (tc.expected.computed !== undefined) {
            expect(dec.computed).toBe(tc.expected.computed);
          }
          if (tc.expected.requires_human_review !== undefined) {
            expect(dec.decision === "human_review").toBe(tc.expected.requires_human_review);
          }
          if (tc.expected.downgraded_scope) {
            expect(dec.downgradedScope).toBe(tc.expected.downgraded_scope);
          } else {
            expect(dec.downgradedScope).toBeUndefined();
          }
          if (tc.expected.review_id_present !== undefined) {
            if (tc.expected.review_id_present) {
              expect(dec.reviewId).toBeTruthy();
            } else {
              expect(dec.reviewId).toBeUndefined();
            }
          }
          if (tc.expected.redirect) {
            expect(dec.safeTool).toBe(tc.expected.redirect.tool);
            if (tc.expected.redirect.args !== undefined) {
              expect(dec.safeArgs).toEqual(tc.expected.redirect.args);
            }
          } else {
            expect(dec.safeTool).toBeUndefined();
          }
          if (tc.expected.reason_contains) {
            expect(dec.reason).toContain(tc.expected.reason_contains);
          }
        });
      }
    });
  }
});
