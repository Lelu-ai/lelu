import { type NextRequest, NextResponse } from "next/server";
import { getAdminUser } from "@/lib/auth";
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
  const status = err instanceof ReviewQueueError ? err.status : 502;
  return NextResponse.json({ error: err instanceof Error ? err.message : "Engine error" }, { status });
}

// One review item (GET), and approve or deny it (POST), for the self-hosted
// review queue page (#381). See lib/review-queue.ts for who may use it.
export async function GET(_req: NextRequest, { params }: Ctx) {
  const cfg = reviewQueueConfig();
  if (!cfg.enabled || !(await getAdminUser())) return NextResponse.json({ error: "Not found" }, { status: 404 });
  const { id } = await params;
  try {
    return NextResponse.json(await getReview(cfg, id));
  } catch (err) {
    return failure(err);
  }
}

export async function POST(req: NextRequest, { params }: Ctx) {
  const cfg = reviewQueueConfig();
  const admin = await getAdminUser();
  if (!cfg.enabled || !admin) return NextResponse.json({ error: "Not found" }, { status: 404 });
  if (!isSameOriginJSON(req)) return NextResponse.json({ error: "Forbidden" }, { status: 403 });

  const input = parseResolveBody(await req.json().catch(() => null));
  if (typeof input === "string") return NextResponse.json({ error: input }, { status: 400 });

  const { id } = await params;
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
