// Shared decision conformance cases (conformance/cases, #150). The engine runs
// each case for real (engine/internal/server/conformance_test.go) and checks
// that `engine_response` is what it sends; here that response goes through
// the lelu_authorize tool's mapping, so the MCP server reports each decision
// the way the engine and the other SDKs mean it.
import { readdirSync, readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import { formatAgentDecision, type AgentDecisionStatus, type EngineAgentDecision } from "./server.js";

const CASES_DIR = join(dirname(fileURLToPath(import.meta.url)), "..", "..", "..", "conformance", "cases");

interface ConformanceCase {
  expect: {
    decision: "allow" | "deny" | "human_review" | "compute";
    allowed: boolean;
    reason_contains: string;
    downgraded_scope?: string;
    redirect?: { tool: string; args?: Record<string, unknown> };
  };
  engine_response: EngineAgentDecision;
}

const STATUS: Record<ConformanceCase["expect"]["decision"], AgentDecisionStatus> = {
  allow: "ALLOWED",
  deny: "DENIED",
  human_review: "REQUIRES_HUMAN_REVIEW",
  compute: "COMPUTE",
};

const cases = readdirSync(CASES_DIR, { withFileTypes: true })
  .filter((e) => e.isDirectory())
  .map((e) => [e.name, JSON.parse(readFileSync(join(CASES_DIR, e.name, "case.json"), "utf8")) as ConformanceCase] as const)
  .sort(([a], [b]) => a.localeCompare(b));

describe("conformance cases", () => {
  it("finds the cases", () => expect(cases.length).toBeGreaterThan(0));

  it.each(cases)("%s", (_name, c) => {
    const out = formatAgentDecision(c.engine_response);
    expect(out.status).toBe(STATUS[c.expect.decision]);
    expect(out.allowed).toBe(c.expect.allowed);
    expect(out.requires_human_review).toBe(c.expect.decision === "human_review");
    expect(out.reason).toContain(c.expect.reason_contains);
    expect(out.downgraded_scope).toBe(c.expect.downgraded_scope);
    if (c.expect.redirect) {
      expect(out.safe_tool).toBe(c.expect.redirect.tool);
      expect(out.safe_args).toEqual(c.expect.redirect.args ?? {});
    } else {
      expect(out.safe_tool).toBeUndefined();
    }
  });
});
