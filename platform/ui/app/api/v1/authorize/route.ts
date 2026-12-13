import { NextRequest, NextResponse } from "next/server";
import { createHash, randomBytes } from "crypto";
import { validateApiKey } from "@/lib/apikeys";
// Dashboard-editable custom policies (lib/policies.ts) aren't bridged to the
// real engine yet — cloud customers run on the engine's shared default policy
// for now. Left in place as the natural hook for per-tenant policy sync
// (engine/internal/sync polls a control-plane URL per tenant) once that's built.
import { logAuditEvent } from "@/lib/audit";
import {
  cleanConfidenceSignal,
  cloudReason,
  ENGINE_TIMEOUT_MS,
  engineRejection,
  namespacedSessionId,
} from "@/lib/engine-proxy";
import { detectInjection } from "@/lib/injection";
import { reserveQuota } from "@/lib/quota";

// Matches the ui service's actual env vars in docker-compose.production.yml —
// NOT the same names the (separately, pre-existingly, incorrectly) named
// ENGINE_URL in api/sandbox/authorize/route.ts uses.
const ENGINE_URL = (process.env.LELU_ENGINE_URL ?? "http://localhost:8080").replace(/\/$/, "");
const ENGINE_API_KEY = process.env.LELU_API_KEY;

function sha256(value: unknown): string {
  return createHash("sha256").update(JSON.stringify(value)).digest("hex");
}

type Decision = "allow" | "deny" | "human_review" | "compute";

interface PolicyRule {
  pattern: RegExp;
  decision: Decision;
  reason: string;
  rule: string;
  safeTool?: string;
  safeArgs?: Record<string, unknown>;
}

const RULES: PolicyRule[] = [
  {
    // snake_case tool names use _ as word separator — \b won't work, match substring instead
    pattern: /delete|drop|truncate|destroy|wipe|purge|erase|bulk_delete|remove_all/i,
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

const DEFAULT_RULE = {
  decision: "allow" as Decision,
  reason: "No matching deny or review rule found. Operation permitted by default.",
  rule: "allow:default-fallthrough",
};

function evaluateTool(tool: string): { decision: Decision; reason: string; rule: string; safeTool?: string; safeArgs?: Record<string, unknown> } {
  for (const r of RULES) {
    if (r.pattern.test(tool)) {
      return { decision: r.decision, reason: r.reason, rule: r.rule, safeTool: r.safeTool, safeArgs: r.safeArgs };
    }
  }
  return DEFAULT_RULE;
}

const SANDBOX_KEY_PREFIX = "lelu_sk_sandbox_";

export async function POST(req: NextRequest) {
  // --- Auth ---
  const authHeader = req.headers.get("authorization");
  if (!authHeader || !authHeader.startsWith("Bearer ")) {
    return NextResponse.json(
      { error: "Missing or invalid Authorization header. Use: Bearer <api_key>" },
      { status: 401 }
    );
  }

  const apiKey = authHeader.slice(7).trim();
  let keyId: string | null = null;
  let userId: string | null = null;
  const isSandbox = apiKey.startsWith(SANDBOX_KEY_PREFIX);

  if (!isSandbox) {
    const result = await validateApiKey(apiKey);
    if (!result) {
      return NextResponse.json({ error: "Invalid or revoked API key." }, { status: 401 });
    }
    keyId = result.keyId;
    userId = result.userId;
  }

  // --- Parse body ---
  let body: unknown;
  try {
    body = await req.json();
  } catch {
    return NextResponse.json({ error: "Invalid JSON body." }, { status: 400 });
  }

  const { tool, context, args } = (body as Record<string, unknown>) ?? {};

  if (typeof tool !== "string" || !tool.trim()) {
    return NextResponse.json({ error: "'tool' is required and must be a non-empty string." }, { status: 400 });
  }
  if (tool.length > 128) {
    return NextResponse.json({ error: "'tool' must be 128 characters or less." }, { status: 400 });
  }

  // confidence and confidence_signal are read from the top level, or from a
  // `context` object (the SDK's shape: context: { confidence: 0.85 }). Before,
  // a context object was silently ignored, so an out-of-range value there got
  // a 200 instead of the 400 the docs promise.
  const raw = (body as Record<string, unknown>) ?? {};
  const ctxObj =
    context && typeof context === "object" && !Array.isArray(context) ? (context as Record<string, unknown>) : undefined;
  const confidence = raw.confidence ?? ctxObj?.confidence;
  if (
    confidence !== undefined &&
    confidence !== null &&
    (typeof confidence !== "number" || !Number.isFinite(confidence) || confidence < 0 || confidence > 1)
  ) {
    return NextResponse.json({ error: "'confidence' must be a number between 0 and 1." }, { status: 400 });
  }
  // A verified signal from the model provider. The engine extracts the
  // confidence from it; a bare `confidence` number is ignored by an engine
  // that does not accept unverified confidence.
  // `signal` is the TypeScript SDK's name for the same object.
  const signalInput = raw.confidence_signal ?? raw.signal ?? ctxObj?.confidence_signal ?? ctxObj?.signal;
  // Optional agent name, shown in the audit log only (a label; the engine
  // evaluates every cloud call as cloud_customer, and the key is in key_id).
  const actorInput = raw.actor ?? ctxObj?.actor;
  const actorLabel = typeof actorInput === "string" ? actorInput.trim().slice(0, 128) : "";
  // Session id for the engine's session taint tracking: top-level session_id
  // (the engine's name) or context.sessionId (the SDK's). Namespaced by tenant
  // below, once the key's owner is known.
  const sessionInput = raw.session_id ?? ctxObj?.sessionId ?? ctxObj?.session_id;
  let confidenceSignal: Record<string, unknown> | undefined;
  if (signalInput !== undefined && signalInput !== null) {
    const cleaned = cleanConfidenceSignal(signalInput);
    if (!cleaned.ok) return NextResponse.json({ error: cleaned.error }, { status: 400 });
    confidenceSignal = cleaned.signal;
  }

  // --- Evaluate ---
  const start = Date.now();

  let result: { decision: Decision; reason: string; rule: string; safeTool?: string; safeArgs?: Record<string, unknown> };
  let confidenceUsed = 0;
  let providerSignalPresent: boolean | undefined;
  let riskScore: number | undefined;
  let quotaInfo: { plan: string; used: number; limit: number } | undefined;

  if (isSandbox) {
    // Sandbox keys never reach the real engine or count against any quota —
    // same local demo evaluation as always.
    const injection = detectInjection({ tool: tool.trim(), context, args });
    if (injection.detected) {
      result = {
        decision: "deny",
        reason: `prompt injection detected in ${injection.source}: "${injection.pattern}"`,
        rule: "deny:prompt-injection",
      };
    } else {
      result = evaluateTool(tool.trim());
    }
    confidenceUsed =
      result.decision === "allow" ? 0.95 :
      result.decision === "compute" ? 0.85 :
      result.decision === "human_review" ? 0.7 : 0.3;
  } else {
    // Real cloud API key — check quota, then run the actual engine pipeline.
    // Only Free stops at its limit; paid plans continue and are billed overage.
    const owner = userId as string; // set by the key check above for non-sandbox keys
    const session = namespacedSessionId(sessionInput, owner);
    if (!session.ok) return NextResponse.json({ error: session.error }, { status: 400 });

    // Reserves the call atomically on Free, so parallel bursts can't pass the
    // limit; released below if the engine doesn't answer.
    const quota = await reserveQuota(owner);
    quotaInfo = { plan: quota.plan, used: quota.used, limit: quota.limit };
    if (!quota.allowed) {
      return NextResponse.json(
        {
          error: `Monthly quota exceeded (${quota.used}/${quota.limit} on the ${quota.plan} plan). Starter ($20/month) includes 100,000 calls and never stops at its limit: see https://lelu-ai.com/pricing. Or self-host the engine for no limit.`,
          // Denial-shaped (#239): a client that only reads `allowed` fails closed.
          allowed: false,
          decision: "deny",
          reason: "monthly quota exceeded",
          plan: quota.plan,
          used: quota.used,
          limit: quota.limit,
        },
        { status: 429 }
      );
    }

    let engineRes: Response;
    try {
      engineRes = await fetch(`${ENGINE_URL}/v1/agent/authorize`, {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          ...(ENGINE_API_KEY ? { Authorization: `Bearer ${ENGINE_API_KEY}` } : {}),
        },
        // actor is fixed to the shared cloud_customer policy scope (see
        // config/auth.yaml) — per-tenant custom policy isn't wired up yet.
        // acting_for + tenant_id carry the real customer identity through for
        // the engine's own per-tenant audit/rate-limit/reliability tracking.
        body: JSON.stringify({
          actor: "cloud_customer",
          action: tool.trim(),
          acting_for: userId,
          tenant_id: userId,
          // Self-reported only — honored by the engine only when it's
          // configured with AllowUnverifiedConfidence (dev/demo mode, same as
          // the MCP zero-config path). Real deployments should eventually
          // accept a confidence_signal derived from provider logprobs instead.
          ...(typeof confidence === "number" ? { confidence } : {}),
          ...(confidenceSignal ? { confidence_signal: confidenceSignal } : {}),
          ...(typeof context === "string" && context ? { resource: { context } } : {}),
          ...(args && typeof args === "object" ? { args } : {}),
          ...(session.sessionId ? { session_id: session.sessionId } : {}),
        }),
        signal: AbortSignal.timeout(ENGINE_TIMEOUT_MS),
      });
    } catch (err) {
      await quota.release();
      console.error("[v1/authorize] engine unreachable:", err);
      return NextResponse.json(
        { error: "The authorization engine is temporarily unavailable. Please retry." },
        { status: 503 }
      );
    }

    const engineData = (await engineRes.json().catch(() => null)) as {
      error?: string;
      allowed?: boolean;
      reason?: string;
      requires_human_review?: boolean;
      // Current engines send redirect with allowed=false; older engines send
      // compute/safe_tool/safe_args with allowed=true.
      redirect?: { tool?: string; args?: Record<string, unknown> };
      compute?: boolean;
      safe_tool?: string;
      safe_args?: Record<string, unknown>;
      confidence_used?: number;
      provider_signal_present?: boolean;
      risk_score?: number;
    } | null;

    if (!engineRes.ok || !engineData) {
      await quota.release();
      // A malformed request (400) or a busy tenant (429) is the caller's to
      // see, as on /v1/agent/authorize. Before, both became a 502, so a rate
      // limit looked like an outage and clients could not back off.
      const rejected = engineRejection(engineRes.status, engineData, engineRes.headers.get("retry-after"));
      if (rejected) {
        return NextResponse.json(rejected.body, {
          status: rejected.status,
          ...(rejected.retryAfter ? { headers: { "Retry-After": rejected.retryAfter } } : {}),
        });
      }
      console.error("[v1/authorize] engine returned", engineRes.status);
      return NextResponse.json(
        { error: "The authorization engine returned an unexpected response." },
        { status: 502 }
      );
    }

    const isRedirect = !!engineData.redirect || !!engineData.compute;
    const decision: Decision = isRedirect
      ? "compute"
      : engineData.requires_human_review
      ? "human_review"
      : engineData.allowed
      ? "allow"
      : "deny";

    result = {
      decision,
      // Missing-signal advice rewritten for cloud customers; the decision is
      // the engine's. The audit row below stores this same reason.
      reason: cloudReason(engineData.reason),
      rule: "engine",
      safeTool: engineData.redirect ? engineData.redirect.tool : engineData.safe_tool,
      safeArgs: engineData.redirect ? engineData.redirect.args : engineData.safe_args,
    };
    confidenceUsed = engineData.confidence_used ?? 0;
    providerSignalPresent = engineData.provider_signal_present;
    riskScore = engineData.risk_score;
  }

  const latencyMs = Date.now() - start;
  const requestId = `req_${randomBytes(8).toString("hex")}`;
  const mode = isSandbox ? "sandbox" : "live";
  const inputHash = sha256({ tool: tool.trim(), context, args });

  const decisionMapped =
    result.decision === "allow" ? "allowed" :
    result.decision === "deny" ? "denied" :
    result.decision === "compute" ? "compute" : "human_review";

  const outputHash = sha256({ requestId, decision: decisionMapped, reason: result.reason });

  // Log async — don't await so response isn't delayed. The Free quota is
  // enforced by the counter reserved above, not by these rows.
  void logAuditEvent({
    traceId: requestId,
    userId,
    keyId,
    actor: isSandbox ? "sandbox" : actorLabel || (keyId ?? "unknown"),
    action: tool.trim(),
    decision: decisionMapped,
    reason: result.reason,
    rule: result.rule,
    confidence: confidenceUsed,
    latencyMs,
    mode,
    inputHash,
    outputHash,
    ...(providerSignalPresent !== undefined ? { providerSignalPresent } : {}),
  });

  const response = {
    requestId,
    tool: tool.trim(),
    ...(typeof context === "string" && context ? { context } : {}),
    ...(args && typeof args === "object" ? { args } : {}),
    decision: result.decision,
    reason: result.reason,
    rule: result.rule,
    ...(result.safeTool ? { safeTool: result.safeTool } : {}),
    ...(result.safeArgs ? { safeArgs: result.safeArgs } : {}),
    ...(providerSignalPresent !== undefined ? { providerSignalPresent } : {}),
    ...(riskScore !== undefined ? { riskScore } : {}),
    ...(quotaInfo ? { quota: quotaInfo } : {}),
    latencyMs,
    mode,
    ...(keyId ? { keyId } : {}),
    timestamp: new Date().toISOString(),
    inputHash,
    outputHash,
  };

  return NextResponse.json(response);
}
