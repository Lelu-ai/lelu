// Shared decision conformance cases (conformance/cases, #150). The engine runs
// each case for real (engine/internal/server/conformance_test.go) and checks
// that `engine_response` is what it sends; here that response is fed through
// the SDK's mapping, so both ends agree on what each decision means.
import { readdirSync, readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, describe, expect, it, vi } from "vitest";
import { LeluClient } from "../src/index.js";

const CASES_DIR = join(dirname(fileURLToPath(import.meta.url)), "..", "..", "..", "conformance", "cases");

interface ConformanceCase {
  description: string;
  request: { actor?: string; action: string; confidence?: number };
  expect: {
    decision: "allow" | "deny" | "human_review" | "compute";
    allowed: boolean;
    reason_contains: string;
    downgraded_scope?: string;
    redirect?: { tool: string; args?: Record<string, unknown> };
  };
  engine_response: Record<string, unknown>;
}

const cases = readdirSync(CASES_DIR, { withFileTypes: true })
  .filter((e) => e.isDirectory())
  .map((e) => [e.name, JSON.parse(readFileSync(join(CASES_DIR, e.name, "case.json"), "utf8")) as ConformanceCase] as const)
  .sort(([a], [b]) => a.localeCompare(b));

describe("conformance cases", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("finds the cases", () => expect(cases.length).toBeGreaterThan(0));

  it.each(cases)("%s", async (_name, c) => {
    const fetchMock = vi.fn(async () => new Response(JSON.stringify(c.engine_response), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    }));
    vi.stubGlobal("fetch", fetchMock);

    const client = new LeluClient({ baseUrl: "http://engine.test" });
    const dec = await client.authorize({
      tool: c.request.action,
      ...(c.request.actor ? { actor: c.request.actor } : {}),
      ...(c.request.confidence !== undefined ? { context: { confidence: c.request.confidence } } : {}),
    });

    // The SDK sends the case's request.
    const [url, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe("http://engine.test/v1/agent/authorize");
    expect(JSON.parse(init.body as string)).toEqual(c.request);

    expect(dec.decision).toBe(c.expect.decision);
    expect(dec.allowed).toBe(c.expect.allowed);
    expect(dec.reason).toContain(c.expect.reason_contains);
    expect(dec.downgradedScope).toBe(c.expect.downgraded_scope);
    if (c.expect.redirect) {
      expect(dec.computed).toBe(true);
      expect(dec.safeTool).toBe(c.expect.redirect.tool);
      expect(dec.safeArgs).toEqual(c.expect.redirect.args);
    } else {
      expect(dec.computed).toBe(false);
      expect(dec.safeTool).toBeUndefined();
    }
  });
});
