import type { NextRequest } from "next/server";
import { getReview } from "@/lib/hosted-review-queue";
import { serveQueue } from "@/lib/hosted-queue-routes";

export const dynamic = "force-dynamic";

type Ctx = { params: Promise<{ id: string }> };

// GET /v1/queue/{id} on the hosted cloud (#427). Another account's review
// answers 404, like a missing one.
export async function GET(req: NextRequest, { params }: Ctx) {
  const { id } = await params;
  return serveQueue(req, "get", [id], id, ({ engine, caller }) => getReview(engine, id, caller.userId));
}
