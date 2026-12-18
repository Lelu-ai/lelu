import type { NextRequest } from "next/server";
import { listPending } from "@/lib/hosted-review-queue";
import { serveQueue } from "@/lib/hosted-queue-routes";

export const dynamic = "force-dynamic";

// GET /v1/queue/pending on the hosted cloud: the calling account's pending
// reviews only (#427). See lib/hosted-review-queue.ts.
export async function GET(req: NextRequest) {
  return serveQueue(req, "list", ["pending"], "", ({ engine, caller }) =>
    listPending(engine, caller.userId, req.nextUrl.searchParams),
  );
}
