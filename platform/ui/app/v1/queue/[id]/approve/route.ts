import type { NextRequest } from "next/server";
import { parseResolveInput, resolveReview } from "@/lib/hosted-review-queue";
import { BAD_JSON, keepDecision, readJSON, serveQueue } from "@/lib/hosted-queue-routes";

export const dynamic = "force-dynamic";

type Ctx = { params: Promise<{ id: string }> };

// POST /v1/queue/{id}/approve on the hosted cloud (#427). Needs a reviewer key
// (X-Lelu-Reviewer-Key) created in the dashboard; the account's API key alone
// is refused. The reviewer is recorded in lelu_review_decisions and in the
// note the engine audits.
export async function POST(req: NextRequest, { params }: Ctx) {
  const { id } = await params;
  return serveQueue(req, "resolve", [id, "approve"], id, async ({ engine, caller }) => {
    const body = await readJSON(req);
    if (!body.ok) return BAD_JSON;
    const input = parseResolveInput(body.value);
    if ("status" in input) return input;
    const out = await resolveReview(engine, id, caller, true, input);
    await keepDecision(id, caller, out.recorded);
    return out.reply;
  });
}
