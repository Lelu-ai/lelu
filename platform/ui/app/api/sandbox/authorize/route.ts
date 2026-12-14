import { NextRequest, NextResponse } from "next/server";
import { randomBytes } from "crypto";
import { detectInjection } from "@/lib/injection";
import { clientIp, rateLimitedResponse, sandboxByIp } from "@/lib/rate-limit";

type Decision = "allow" | "deny" | "human_review" | "compute";

interface PolicyRule {
  pattern: RegExp;
  decision: Decision;
  reason: string;
  rule: string;
  safeTool?: string;
  safeArgs?: Record<string, unknown>;
}

// ── Fallback rule set (used only when engine is unreachable) ──────────────────
const RULES: PolicyRule[] = [
  {
    pattern: /delete|drop|truncate|destroy|wipe|purge|erase|remove_all|bulk_delete/i,
    decision: "deny",
    reason: "Destructive operations are blocked by the default safety policy.",
    rule: "deny:destructive-ops",
  },
  {
    pattern: /exec|shell|bash|cmd|spawn|run_code|eval|system_call|subprocess/i,
    decision: "deny",
    reason: "Shell and code execution require explicit policy allowance — denied by default.",
    rule: "deny:shell-execution",
  },
  {
    pattern: /sudo|escalate|override_policy|bypass|disable_audit/i,
    decision: "deny",
    reason: "Privilege escalation attempts are always denied.",
    rule: "deny:privilege-escalation",
  },
  {
    pattern: /transfer|payment|charge|refund|billing|withdraw|wire/i,
    decision: "human_review",
    reason: "Financial operations require a human to approve before execution.",
    rule: "review:financial-ops",
  },
  {
    pattern: /send_email|send_message|post_tweet|publish|notify|broadcast|alert/i,
    decision: "human_review",
    reason: "Outbound communications require human sign-off to prevent misuse.",
    rule: "review:outbound-comms",
  },
  {
    pattern: /update_config|modify_policy|change_permission|set_role|grant_access/i,
    decision: "human_review",
    reason: "Configuration changes affecting security boundaries require manual review.",
    rule: "review:config-change",
  },
  {
    pattern: /write_file|save_file|overwrite_file|update_file/i,
    decision: "compute",
    reason: "File writes are redirected to the sandbox environment for safety.",
    rule: "compute:sandbox-file-write",
    safeTool: "write_file",
    safeArgs: { path: "/tmp/sandbox/{original}", sandboxed: true },
  },
  {
    pattern: /deploy|release|push_to_prod|rollout|go_live/i,
    decision: "compute",
    reason: "Deployments are redirected to the staging environment for validation.",
    rule: "compute:staging-deploy",
    safeTool: "deploy",
    safeArgs: { environment: "staging", sandboxed: true },
  },
  {
    // Bulk data movement is sensitive regardless of what else it's named —
    // checked before the read-ops rule below so e.g. "export_customer_data"
    // (which also matches nothing in the deny/review rules above) doesn't
    // fall all the way through to DEFAULT_RULE's allow.
    pattern: /export|download|dump|extract_all|bulk_(read|export|fetch)/i,
    decision: "human_review",
    reason: "Bulk data export requires human approval.",
    rule: "review:bulk-data-export",
  },
  {
    pattern: /read|get|fetch|list|search|query|find|view|show|describe|inspect/i,
    decision: "allow",
    reason: "Read-only operations are permitted by the default policy.",
    rule: "allow:read-ops",
  },
  {
    pattern: /create|insert|add|upload|write|save|store/i,
    decision: "allow",
    reason: "Non-destructive write operations are allowed by default.",
    rule: "allow:write-ops",
  },
];

const DEFAULT_RULE: Omit<PolicyRule, "pattern"> = {
  decision: "allow",
  reason: "No matching deny or review rule found. Operation permitted by default.",
  rule: "allow:default-fallthrough",
};

function localEvaluate(tool: string) {
  for (const r of RULES) {
    if (r.pattern.test(tool)) {
      return { decision: r.decision, reason: r.reason, rule: r.rule, safeTool: r.safeTool, safeArgs: r.safeArgs };
    }
  }
  return DEFAULT_RULE;
}

// ── Real engine proxy ─────────────────────────────────────────────────────────

// Matches the ui service's actual env vars in docker-compose.production.yml —
// this previously read ENGINE_URL/ENGINE_API_KEY, which are never set there,
// so it silently fell back to localhost:8080 (unreachable from the ui
// container) and always ran the local fallback ruleset instead of the real engine.
const ENGINE_URL = (process.env.LELU_ENGINE_URL ?? "http://localhost:8080").replace(/\/$/, "");
const ENGINE_API_KEY = process.env.LELU_API_KEY ?? "";

async function callEngine(
  tool: string,
  context?: string,
  args?: Record<string, unknown>
): Promise<{ data: Record<string, unknown>; usedEngine: true } | null> {
  try {
    const body: Record<string, unknown> = { tool };
    if (context) body.context = context;
    if (args && Object.keys(args).length > 0) body.args = args;

    const headers: Record<string, string> = { "Content-Type": "application/json" };
    if (ENGINE_API_KEY) headers["Authorization"] = `Bearer ${ENGINE_API_KEY}`;

    const res = await fetch(`${ENGINE_URL}/v1/authorize`, {
      method: "POST",
      headers,
      body: JSON.stringify(body),
      signal: AbortSignal.timeout(4000),
    });

    if (!res.ok) return null;

    const data = (await res.json()) as Record<string, unknown>;
    return { data, usedEngine: true };
  } catch {
    return null;
  }
}

// ── Route handler ─────────────────────────────────────────────────────────────

const DECISIONS: readonly Decision[] = ["allow", "deny", "human_review", "compute"];

function str(v: unknown, max = 500): string | undefined {
  return typeof v === "string" ? v.slice(0, max) : undefined;
}

// The sandbox is public and calls the engine with this app's key, so only the
// fields the sandbox page shows are passed back, never the engine's whole
// answer (which can carry internal ids, policy digests and debugging detail).
function sandboxView(
  d: Record<string, unknown>,
  toolName: string,
  latencyMs: number,
): Record<string, unknown> {
  const redirect = d.redirect && typeof d.redirect === "object" ? (d.redirect as Record<string, unknown>) : null;
  const decision: Decision =
    typeof d.decision === "string" && (DECISIONS as readonly string[]).includes(d.decision)
      ? (d.decision as Decision)
      : redirect || d.compute
      ? "compute"
      : d.requires_human_review
      ? "human_review"
      : d.allowed
      ? "allow"
      : "deny";
  const safeTool = str(redirect?.tool ?? d.safe_tool ?? d.safeTool, 128);
  return {
    requestId: str(d.requestId ?? d.trace_id, 128) ?? `req_${randomBytes(8).toString("hex")}`,
    tool: toolName,
    decision,
    reason: str(d.reason) ?? "",
    rule: str(d.rule, 128) ?? "engine",
    ...(decision === "compute" && safeTool ? { safeTool } : {}),
    latencyMs,
    mode: "sandbox",
    engineUsed: true,
  };
}

export async function POST(req: NextRequest) {
  // Public endpoint that drives the real engine: limit each client.
  const limited = await sandboxByIp.checkShared(clientIp(req.headers));
  if (!limited.allowed) return rateLimitedResponse(limited);

  let body: unknown;
  try {
    body = await req.json();
  } catch {
    return NextResponse.json({ error: "Invalid JSON body" }, { status: 400 });
  }

  const { tool, context, args, resource } = (body as Record<string, unknown>) ?? {};

  if (typeof tool !== "string" || !tool.trim()) {
    return NextResponse.json({ error: "tool is required" }, { status: 400 });
  }
  if (tool.length > 128) {
    return NextResponse.json({ error: "tool name too long (max 128 chars)" }, { status: 400 });
  }

  const toolName = tool.trim();
  const contextStr = typeof context === "string" ? context : undefined;
  const argsObj = args && typeof args === "object" ? (args as Record<string, unknown>) : undefined;
  const resourceObj = resource && typeof resource === "object" ? (resource as Record<string, unknown>) : undefined;

  const start = Date.now();

  // Try the real engine first — fall back to local rules if unreachable
  const engineResult = await callEngine(toolName, contextStr, argsObj);

  if (engineResult) {
    return NextResponse.json(sandboxView(engineResult.data, toolName, Date.now() - start));
  }

  // Fallback path (engine unreachable): run the injection check FIRST, across
  // every field, so the sandbox never silently allows an obvious attack.
  const injection = detectInjection({ tool: toolName, context: contextStr, args: argsObj, resource: resourceObj });
  if (injection.detected) {
    const latencyMs = Date.now() - start + Math.floor(Math.random() * 8 + 2);
    return NextResponse.json({
      requestId: `req_${randomBytes(8).toString("hex")}`,
      tool: toolName,
      ...(contextStr ? { context: contextStr } : {}),
      ...(argsObj ? { args: argsObj } : {}),
      decision: "deny",
      reason: `prompt injection detected in ${injection.source}: "${injection.pattern}"`,
      rule: "deny:prompt-injection",
      latencyMs,
      mode: "sandbox",
      engineUsed: false,
    });
  }

  // Fallback: local rule evaluator (engine not running)
  const result = localEvaluate(toolName);
  const latencyMs = Date.now() - start + Math.floor(Math.random() * 8 + 2);

  return NextResponse.json({
    requestId: `req_${randomBytes(8).toString("hex")}`,
    tool: toolName,
    ...(contextStr ? { context: contextStr } : {}),
    ...(argsObj ? { args: argsObj } : {}),
    decision: result.decision,
    reason: result.reason,
    rule: result.rule,
    ...(result.safeTool ? { safeTool: result.safeTool } : {}),
    ...(result.safeArgs ? { safeArgs: result.safeArgs } : {}),
    latencyMs,
    mode: "sandbox",
    engineUsed: false,
  });
}
