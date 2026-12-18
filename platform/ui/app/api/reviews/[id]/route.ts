import { type NextRequest, NextResponse } from "next/server";
import { getAdminUser, getCurrentUser, type SessionPayload } from "@/lib/auth";
import {
  engineCaller,
  EngineUnavailable,
  getReview as getHostedReview,
  hostedQueueConfig,
  type QueueCaller,
  type QueueReply,
  resolveReview as resolveHostedReview,
} from "@/lib/hosted-review-queue";
import { keepDecision } from "@/lib/hosted-queue-routes";
import {
  getReview,
  parseResolveBody,
  resolveReview,
  ReviewQueueError,
  reviewQueueConfig,
} from "@/lib/review-queue";
import { isSameOriginJSON } from "@/lib/same-origin";

export const dynamic = "force-dynamic";

type Ctx = { params: Promise<{ id: string }> };

function failure(err: unknown) {
  const status = err instanceof ReviewQueueError ? err.status : err instanceof EngineUnavailable ? 503 : 502;
  return NextResponse.json({ error: err instanceof Error ? err.message : "Engine error" }, { status });
}

const send = (r: QueueReply) => new NextResponse(r.body, { status: r.status, headers: { "Content-Type": "application/json" } });

/** A signed-in account deciding its own reviews on the hosted cloud. */
const sessionCaller = (s: SessionPayload): QueueCaller => ({
  kind: "session",
  userId: s.userId,
  credentialId: s.userId,
  label: s.email,
});

// One review item (GET), and approve or deny it (POST), for the /reviews
// page. Hosted: the signed-in account's own reviews (#427). Self-hosted:
// admins, when LELU_DASHBOARD_REVIEW_QUEUE is on (#381).
export async function GET(_req: NextRequest, { params }: Ctx) {
  const { id } = await params;
  const hosted = hostedQueueConfig();
  if (hosted.enabled) {
    const session = await getCurrentUser();
    if (!session) return NextResponse.json({ error: "Unauthorized" }, { status: 401 });
    try {
      return send(await getHostedReview(engineCaller(hosted), id, session.userId));
    } catch (err) {
      return failure(err);
    }
  }

  const cfg = reviewQueueConfig();
  if (!cfg.enabled || !(await getAdminUser())) return NextResponse.json({ error: "Not found" }, { status: 404 });
  try {
    return NextResponse.json(await getReview(cfg, id));
  } catch (err) {
    return failure(err);
  }
}

export async function POST(req: NextRequest, { params }: Ctx) {
  const { id } = await params;
  const hosted = hostedQueueConfig();
  if (hosted.enabled) {
    const session = await getCurrentUser();
    if (!session) return NextResponse.json({ error: "Unauthorized" }, { status: 401 });
    if (!isSameOriginJSON(req)) return NextResponse.json({ error: "Forbidden" }, { status: 403 });
    const input = parseResolveBody(await req.json().catch(() => null));
    if (typeof input === "string") return NextResponse.json({ error: input }, { status: 400 });
    const caller = sessionCaller(session);
    try {
      const out = await resolveHostedReview(engineCaller(hosted), id, caller, input.decision === "approve", {
        note: input.note,
      });
      await keepDecision(id, caller, out.recorded);
      return send(out.reply);
    } catch (err) {
      return failure(err);
    }
  }

  const cfg = reviewQueueConfig();
  const admin = await getAdminUser();
  if (!cfg.enabled || !admin) return NextResponse.json({ error: "Not found" }, { status: 404 });
  if (!isSameOriginJSON(req)) return NextResponse.json({ error: "Forbidden" }, { status: 403 });

  const input = parseResolveBody(await req.json().catch(() => null));
  if (typeof input === "string") return NextResponse.json({ error: input }, { status: 400 });

  try {
    const result = await resolveReview(cfg, id, {
      ...input,
      // Who clicked, for the engine's audit record. The engine still names
      // the reviewer credential as the resolver.
      note: `${input.note}${input.note ? " " : ""}(via dashboard by ${admin.email})`.trim(),
    });
    return NextResponse.json(result);
  } catch (err) {
    return failure(err);
  }
}
