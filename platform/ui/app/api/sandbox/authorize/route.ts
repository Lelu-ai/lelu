import { NextRequest, NextResponse } from "next/server";
import { randomBytes } from "crypto";
import { detectInjection } from "@/lib/injection";
import { clientIp, rateLimitedResponse, sandboxByIp } from "@/lib/rate-limit";
import { evaluateSandbox, type SandboxDecision } from "@/lib/sandbox-policy";

type Decision = SandboxDecision;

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
  if (injection.decision === "deny") {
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

  // Fallback: local rule evaluator (engine not running). A review-band
  // injection hit asks for a human; a policy deny still wins.
  let result = evaluateSandbox(toolName, argsObj);
  if (injection.decision === "review" && result.decision !== "deny") {
    result = {
      decision: "human_review",
      reason: `possible prompt injection in ${injection.source} (${injection.method}, score ${injection.score.toFixed(2)}): "${injection.pattern}"; human review required`,
      rule: "review:prompt-injection",
    };
  }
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
