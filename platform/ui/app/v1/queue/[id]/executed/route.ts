import type { NextRequest } from "next/server";
import { reportExecuted } from "@/lib/hosted-review-queue";
import { BAD_JSON, readJSON, serveQueue } from "@/lib/hosted-queue-routes";

export const dynamic = "force-dynamic";

type Ctx = { params: Promise<{ id: string }> };

// POST /v1/queue/{id}/executed on the hosted cloud (#427): the agent reports
// what happened after a successful redeem.
export async function POST(req: NextRequest, { params }: Ctx) {
  const { id } = await params;
  return serveQueue(req, "executed", [id, "executed"], id, async ({ engine, caller }) => {
    const body = await readJSON(req);
    if (!body.ok) return BAD_JSON;
    return reportExecuted(engine, id, caller.userId, body.value);
  });
}
