import { NextRequest, NextResponse } from "next/server";
import { clientIp, rateLimitedResponse, simulatorByIp } from "@/lib/rate-limit";

// Public demo endpoint: bounded so one request can't tie up the server.
const MAX_BODY_BYTES = 256 * 1024;
const MAX_TRACES = 500;
const MAX_POLICY_YAML_LEN = 64 * 1024;
const MAX_ACTION_LEN = 128;
const MAX_LOGPROBS = 4096;

interface Trace {
  id: string;
  kind: "human" | "agent";
  user_id?: string;
  actor?: string;
  action: string;
  confidence_signal?: {
    provider: string;
    token_logprobs: number[];
  };
}

interface SimulatorRequest {
  proposed_policy_yaml: string;
  traces: Trace[];
}

interface SimulatorItem {
  id: string;
  kind: string;
  changed: boolean;
  before: { outcome: string; reason: string };
  after: { outcome: string; reason: string };
}

interface SimulatorResult {
  summary: {
    total: number;
    changed: number;
    unchanged: number;
    allow_to_deny: number;
    allow_to_review: number;
    deny_to_allow: number;
    review_to_allow: number;
    review_to_deny: number;
    deny_to_review: number;
  };
  items: SimulatorItem[];
}

/**
 * Policy Simulator API
 *
 * This endpoint simulates a proposed policy change against historical traces
 * to show the "blast radius" - what decisions would change.
 */
function badRequest(error: string) {
  return NextResponse.json({ error }, { status: 400 });
}

// Checks every trace's shape and size; returns an error message or null.
function invalidTrace(t: unknown, i: number): string | null {
  if (!t || typeof t !== "object" || Array.isArray(t)) return `traces[${i}] must be an object`;
  const tr = t as Record<string, unknown>;
  if (typeof tr.id !== "string" || tr.id.length > 128) return `traces[${i}].id must be a string`;
  if (tr.kind !== "human" && tr.kind !== "agent") return `traces[${i}].kind must be "human" or "agent"`;
  if (typeof tr.action !== "string" || tr.action.length > MAX_ACTION_LEN) {
    return `traces[${i}].action must be a string of ${MAX_ACTION_LEN} characters or less`;
  }
  const sig = tr.confidence_signal as Record<string, unknown> | undefined;
  if (sig !== undefined) {
    const lp = sig && typeof sig === "object" ? sig.token_logprobs : undefined;
    if (
      lp !== undefined &&
      (!Array.isArray(lp) || lp.length > MAX_LOGPROBS || !lp.every((n) => typeof n === "number" && Number.isFinite(n)))
    ) {
      return `traces[${i}].confidence_signal.token_logprobs must be at most ${MAX_LOGPROBS} numbers`;
    }
  }
  return null;
}

export async function POST(request: NextRequest) {
  const limited = await simulatorByIp.checkShared(clientIp(request.headers));
  if (!limited.allowed) return rateLimitedResponse(limited);

  try {
    const raw = await request.text();
    if (Buffer.byteLength(raw, "utf8") > MAX_BODY_BYTES) {
      return NextResponse.json({ error: "Request body too large (max 256 KB)" }, { status: 413 });
    }
    let body: SimulatorRequest;
    try {
      body = JSON.parse(raw) as SimulatorRequest;
    } catch {
      return badRequest("Invalid JSON body");
    }

    if (!body || typeof body.proposed_policy_yaml !== "string" || !body.proposed_policy_yaml || !Array.isArray(body.traces)) {
      return badRequest("Missing required fields: proposed_policy_yaml and traces");
    }
    if (body.proposed_policy_yaml.length > MAX_POLICY_YAML_LEN) {
      return badRequest("proposed_policy_yaml is too long (max 64 KB)");
    }
    if (body.traces.length > MAX_TRACES) {
      return badRequest(`At most ${MAX_TRACES} traces per request`);
    }
    for (let i = 0; i < body.traces.length; i++) {
      const err = invalidTrace(body.traces[i], i);
      if (err) return badRequest(err);
    }

    // Simulate the policy change
    const result = simulatePolicyChange(body.proposed_policy_yaml, body.traces);

    return NextResponse.json(result);
  } catch (error) {
    console.error("Simulator error:", error);
    return NextResponse.json({ error: "Simulation failed" }, { status: 500 });
  }
}

/**
 * Simulates a policy change against historical traces
 *
 * This is a simplified implementation that demonstrates the concept.
 * In production, this would:
 * 1. Parse the YAML policy
 * 2. Evaluate each trace against the current policy (before)
 * 3. Evaluate each trace against the proposed policy (after)
 * 4. Compare the results and compute the blast radius
 */
function simulatePolicyChange(policyYaml: string, traces: Trace[]): SimulatorResult {
  const items: SimulatorItem[] = [];

  const summary = {
    total: traces.length,
    changed: 0,
    unchanged: 0,
    allow_to_deny: 0,
    allow_to_review: 0,
    deny_to_allow: 0,
    review_to_allow: 0,
    review_to_deny: 0,
    deny_to_review: 0,
  };

  // Parse the proposed policy to understand the rules
  const policy = parsePolicyYaml(policyYaml);

  for (const trace of traces) {
    // Evaluate with current policy (before)
    const before = evaluateTrace(trace, "current");

    // Evaluate with proposed policy (after)
    const after = evaluateTrace(trace, "proposed", policy);

    const changed = before.outcome !== after.outcome;

    items.push({
      id: trace.id,
      kind: trace.kind,
      changed,
      before,
      after,
    });

    if (changed) {
      summary.changed++;

      // Track specific transitions
      const transition = `${before.outcome}_to_${after.outcome}`;
      if (transition === "allow_to_deny") summary.allow_to_deny++;
      else if (transition === "allow_to_review") summary.allow_to_review++;
      else if (transition === "deny_to_allow") summary.deny_to_allow++;
      else if (transition === "review_to_allow") summary.review_to_allow++;
      else if (transition === "review_to_deny") summary.review_to_deny++;
      else if (transition === "deny_to_review") summary.deny_to_review++;
    } else {
      summary.unchanged++;
    }
  }

  return { summary, items };
}

/**
 * Parse YAML policy to extract rules
 * This is a simplified parser - in production, use a proper YAML parser
 */
function parsePolicyYaml(yaml: string): any {
  const policy: any = {
    roles: {},
    agent_scopes: {},
  };

  try {
    // Extract agent_scopes section
    const agentScopesMatch = yaml.match(/agent_scopes:\s*([\s\S]*?)(?=\n\w|$)/);
    if (agentScopesMatch) {
      const agentScopesText = agentScopesMatch[1];

      // Extract confidence thresholds
      const humanApprovalMatch = agentScopesText.match(
        /require_human_approval_if_confidence_below:\s*([\d.]+)/,
      );
      const readOnlyMatch = agentScopesText.match(
        /downgrade_to_read_only_if_confidence_below:\s*([\d.]+)/,
      );
      const hardDenyMatch = agentScopesText.match(/hard_deny_if_confidence_below:\s*([\d.]+)/);

      policy.humanApprovalThreshold = humanApprovalMatch ? parseFloat(humanApprovalMatch[1]) : 0.9;
      policy.readOnlyThreshold = readOnlyMatch ? parseFloat(readOnlyMatch[1]) : 0.7;
      policy.hardDenyThreshold = hardDenyMatch ? parseFloat(hardDenyMatch[1]) : 0.5;

      // Extract deny list
      const denyMatch = agentScopesText.match(/deny:\s*\[(.*?)\]/);
      if (denyMatch) {
        policy.denyActions = denyMatch[1].split(",").map((a) => a.trim().replace(/['"]/g, ""));
      } else {
        policy.denyActions = [];
      }

      // Extract allow list
      const allowMatch = agentScopesText.match(/allow:\s*\[(.*?)\]/);
      if (allowMatch) {
        policy.allowActions = allowMatch[1].split(",").map((a) => a.trim().replace(/['"]/g, ""));
      } else {
        policy.allowActions = [];
      }
    }
  } catch (error) {
    console.error("Error parsing policy YAML:", error);
  }

  return policy;
}

/**
 * Evaluate a trace against a policy
 */
function evaluateTrace(
  trace: Trace,
  policyType: "current" | "proposed",
  proposedPolicy?: any,
): { outcome: string; reason: string } {
  // For human traces, always allow
  if (trace.kind === "human") {
    return {
      outcome: "allow",
      reason: "Human action - always allowed",
    };
  }

  // For agent traces, evaluate based on policy
  const action = trace.action;

  // Current policy (baseline)
  if (policyType === "current") {
    // Simulate current policy: deny delete actions, require review for refunds
    if (action === "delete_invoices") {
      return {
        outcome: "deny",
        reason: "Delete actions are denied by current policy",
      };
    }
    if (action === "approve_refunds") {
      return {
        outcome: "review",
        reason: "Refunds require human approval in current policy",
      };
    }
    return {
      outcome: "allow",
      reason: "Action allowed by current policy",
    };
  }

  // Proposed policy
  if (proposedPolicy) {
    // Check if action is in deny list
    if (proposedPolicy.denyActions.includes(action)) {
      return {
        outcome: "deny",
        reason: "Action is in deny list",
      };
    }

    // Calculate confidence from trace
    let confidence = 1.0;
    if (trace.confidence_signal?.token_logprobs) {
      // Convert log probs to confidence (simplified)
      const avgLogProb =
        trace.confidence_signal.token_logprobs.reduce((a, b) => a + b, 0) /
        trace.confidence_signal.token_logprobs.length;
      confidence = Math.exp(avgLogProb);
    }

    // Apply confidence-based rules
    if (confidence < proposedPolicy.hardDenyThreshold) {
      return {
        outcome: "deny",
        reason: `Confidence ${confidence.toFixed(2)} below hard deny threshold ${proposedPolicy.hardDenyThreshold}`,
      };
    }

    if (confidence < proposedPolicy.readOnlyThreshold) {
      return {
        outcome: "deny",
        reason: `Confidence ${confidence.toFixed(2)} below read-only threshold ${proposedPolicy.readOnlyThreshold}`,
      };
    }

    if (confidence < proposedPolicy.humanApprovalThreshold) {
      return {
        outcome: "review",
        reason: `Confidence ${confidence.toFixed(2)} below human approval threshold ${proposedPolicy.humanApprovalThreshold}`,
      };
    }

    // Check if action is explicitly allowed
    if (proposedPolicy.allowActions.length > 0 && proposedPolicy.allowActions.includes(action)) {
      return {
        outcome: "allow",
        reason: "Action is in allow list and confidence is sufficient",
      };
    }

    // Default allow if confidence is high enough
    return {
      outcome: "allow",
      reason: `Confidence ${confidence.toFixed(2)} meets threshold`,
    };
  }

  return {
    outcome: "allow",
    reason: "Default allow",
  };
}
