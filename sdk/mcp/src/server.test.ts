import { describe, it, expect } from "vitest";
import { agentDecisionStatus, consistencySignal, formatAgentDecision, type EngineAgentDecision } from "./server.js";

const base: EngineAgentDecision = {
  allowed: false,
  reason: "r",
  trace_id: "t-1",
  requires_human_review: false,
  confidence_used: 0.9,
  provider_signal_present: false,
};

describe("agentDecisionStatus", () => {
  it("distinguishes compute from a plain allow", () => {
    expect(agentDecisionStatus({ ...base, allowed: true })).toBe("ALLOWED");
    expect(agentDecisionStatus({ ...base, allowed: true, compute: true })).toBe("COMPUTE");
  });

  it("reports review and deny", () => {
    expect(agentDecisionStatus({ ...base, requires_human_review: true })).toBe("REQUIRES_HUMAN_REVIEW");
    expect(agentDecisionStatus(base)).toBe("DENIED");
  });

  it("allows only on the boolean true", () => {
    for (const v of ["true", "false", 1, {}, null, undefined]) {
      expect(agentDecisionStatus({ ...base, allowed: v as unknown as boolean }), String(v)).toBe("DENIED");
    }
  });
});

describe("formatAgentDecision", () => {
  it("passes review_id through on human review", () => {
    const out = formatAgentDecision({ ...base, requires_human_review: true, review_id: "rev-1" });
    expect(out["review_id"]).toBe("rev-1");
    expect(out["trace_id"]).toBe("t-1");
  });

  it("passes compute, safe_tool and safe_args through", () => {
    const safe_args = { path: "/tmp/lelu-sandbox/{original}", sandboxed: true };
    const out = formatAgentDecision({ ...base, allowed: true, compute: true, safe_tool: "write_file", safe_args });
    expect(out).toMatchObject({ status: "COMPUTE", allowed: false, compute: true, safe_tool: "write_file", safe_args });
  });

  it("derives allowed from status across all decision states", () => {
    const safe_args = { env: "staging" };
    expect(formatAgentDecision({ ...base, allowed: true })).toMatchObject({
      status: "ALLOWED",
      allowed: true,
    });
    expect(formatAgentDecision({ ...base, allowed: false })).toMatchObject({
      status: "DENIED",
      allowed: false,
    });
    expect(formatAgentDecision({ ...base, allowed: true, requires_human_review: true, review_id: "rev-2" })).toMatchObject({
      status: "REQUIRES_HUMAN_REVIEW",
      allowed: false,
      review_id: "rev-2",
    });
    expect(formatAgentDecision({
      ...base,
      allowed: true,
      compute: true,
      safe_tool: "view_staging_report",
      safe_args,
    })).toMatchObject({
      status: "COMPUTE",
      allowed: false,
      compute: true,
      safe_tool: "view_staging_report",
      safe_args,
    });
  });

  it("reads a redirect sent with allowed: false (#115)", () => {
    const d = { ...base, redirect: { tool: "refund_sandbox", args: { amount: 0 } } };
    expect(agentDecisionStatus(d)).toBe("COMPUTE");
    expect(formatAgentDecision(d)).toMatchObject({
      status: "COMPUTE", allowed: false, compute: true, safe_tool: "refund_sandbox", safe_args: { amount: 0 },
    });
  });

  it("always reports provider_signal_present", () => {
    expect(formatAgentDecision({ ...base, provider_signal_present: undefined })["provider_signal_present"]).toBe(false);
    expect(formatAgentDecision({ ...base, provider_signal_present: true })["provider_signal_present"]).toBe(true);
  });

  it("omits review and compute fields when absent", () => {
    const out = formatAgentDecision({ ...base, allowed: true });
    expect(out).not.toHaveProperty("review_id");
    expect(out).not.toHaveProperty("compute");
    expect(out).not.toHaveProperty("safe_tool");
  });
});

describe("consistency signal (#378)", () => {
  it("builds a self-consistency or verifier confidence_signal", () => {
    expect(consistencySignal({ samples: 5, agreeing: 4 })).toEqual({
      consistency: { method: "self_consistency", samples: 5, agreeing: 4 },
    });
    expect(consistencySignal({ verifier_score: 0.9 })).toEqual({
      consistency: { method: "verifier", score: 0.9 },
    });
  });

  it("passes confidence_source through when the engine sends it", () => {
    expect(formatAgentDecision({ ...base, confidence_source: "consistency" })["confidence_source"]).toBe("consistency");
    expect(formatAgentDecision(base)).not.toHaveProperty("confidence_source");
  });

  it("forwards guidance and next_step when the engine denies with guidance (#477)", () => {
    const out = formatAgentDecision({
      ...base,
      allowed: false,
      reason: "Force push is blocked.",
      guidance: "Push to a new branch and open a pull request instead.",
    });
    expect(out["guidance"]).toBe("Push to a new branch and open a pull request instead.");
    expect(out["next_step"]).toBe("Do this instead: Push to a new branch and open a pull request instead.");

    const plain = formatAgentDecision(base);
    expect(plain).not.toHaveProperty("guidance");
    expect(plain).not.toHaveProperty("next_step");
  });
});
