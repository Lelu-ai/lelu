import type { NextRequest } from "next/server";
import { waitReview } from "@/lib/hosted-review-queue";
import { serveQueue } from "@/lib/hosted-queue-routes";

export const dynamic = "force-dynamic";
// A long-poll: up to 50 s of waiting plus the engine round trip.
export const maxDuration = 60;

type Ctx = { params: Promise<{ id: string }> };

// GET /v1/queue/{id}/wait on the hosted cloud (#427): 200 once the review is
// decided, 408 with the pending item when the wait runs out.
export async function GET(req: NextRequest, { params }: Ctx) {
  const { id } = await params;
  return serveQueue(req, "wait", [id, "wait"], id, ({ engine, caller }) =>
    waitReview(engine, id, caller.userId, req.nextUrl.searchParams.get("timeout_ms")),
  );
}
