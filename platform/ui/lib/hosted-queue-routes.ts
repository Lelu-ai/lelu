import { type NextRequest, NextResponse } from "next/server";
import { logAuditEvent } from "./audit";
import { ensureSchema } from "./db";
import { validateApiKey } from "./apikeys";
import { unsupportedEngineRoute } from "./engine-proxy";
import {
  authenticateQueueCaller,
  engineCaller,
  EngineUnavailable,
  hostedQueueConfig,
  reply,
  type EngineCall,
  type QueueCaller,
  type QueueReply,
  type QueueRoute,
  redeemAuditEvent,
  reviewAuditEvent,
} from "./hosted-review-queue";
import { recordReviewDecision } from "./review-decisions";
import { validateReviewerKey } from "./reviewer-keys";

// Shared plumbing for the hosted /v1/queue/... routes (app/v1/queue). The
// rules live in lib/hosted-review-queue.ts.

export type QueueHandler = (ctx: {
  req: NextRequest;
  engine: EngineCall;
  caller: QueueCaller;
  id: string;
}) => Promise<QueueReply>;

export function toResponse(r: QueueReply): NextResponse {
  return new NextResponse(r.body, { status: r.status, headers: { "Content-Type": "application/json" } });
}

/** Reads a JSON body, or answers 400. */
export async function readJSON(req: NextRequest): Promise<{ ok: true; value: unknown } | { ok: false }> {
  const text = await req.text().catch(() => null);
  if (text === null) return { ok: false };
  if (text.trim() === "") return { ok: true, value: undefined };
  try {
    return { ok: true, value: JSON.parse(text) };
  } catch {
    return { ok: false };
  }
}

export const BAD_JSON: QueueReply = reply(400, { error: "Invalid JSON body." });

/**
 * Serves one /v1/queue route: 501 while the hosted queue is off, then the
 * caller's credentials, then `handler` with an engine client.
 */
export async function serveQueue(req: NextRequest, route: QueueRoute, path: string[], id: string, handler: QueueHandler) {
  const cfg = hostedQueueConfig();
  if (!cfg.enabled) {
    const { status, body } = unsupportedEngineRoute(["queue", ...path]);
    return NextResponse.json(body, { status });
  }
  try {
    await ensureSchema();
    const auth = await authenticateQueueCaller(req.headers, route, {
      apiKey: validateApiKey,
      reviewerKey: validateReviewerKey,
    });
    if (!auth.ok) return toResponse(auth.reply);
    return toResponse(await handler({ req, engine: engineCaller(cfg), caller: auth.caller, id }));
  } catch (err) {
    if (err instanceof EngineUnavailable) return NextResponse.json({ error: err.message }, { status: 503 });
    console.error(`[v1/queue ${route}]`, err);
    return NextResponse.json({ error: "Internal error." }, { status: 500 });
  }
}

/**
 * Records a decision the engine accepted: who made it in
 * lelu_review_decisions, and the decision itself in the account's signed
 * audit chain (lib/audit.ts). A failure here is logged, not returned: the
 * decision stands, and the engine's own audit log has it with the reviewer in
 * its note.
 */
export async function keepDecision(
  reviewId: string,
  caller: QueueCaller,
  recorded: { decision: "approved" | "denied" | "approval_vote"; note: string } | undefined,
) {
  if (!recorded) return;
  try {
    await recordReviewDecision(reviewId, caller, recorded.decision, recorded.note);
  } catch (err) {
    console.error(`[hosted queue] could not record the reviewer of ${reviewId}:`, err);
  }
  await logAuditEvent(reviewAuditEvent(reviewId, caller, recorded.decision, recorded.note));
}

/** Records a redemption's outcome in the account's audit chain. */
export async function logRedeem(reviewId: string, caller: QueueCaller, status: number, body: string) {
  if (status !== 200 && status !== 403) return;
  let reason = "";
  try {
    const parsed = JSON.parse(body) as { reason?: unknown };
    reason = typeof parsed.reason === "string" ? parsed.reason : "";
  } catch {
    // The engine's body was checked to be JSON before it got here.
  }
  await logAuditEvent(redeemAuditEvent(reviewId, caller, status === 200, reason));
}
