import type { NextRequest } from "next/server";
import { redeemReview } from "@/lib/hosted-review-queue";
import { BAD_JSON, logRedeem, readJSON, serveQueue } from "@/lib/hosted-queue-routes";

export const dynamic = "force-dynamic";

type Ctx = { params: Promise<{ id: string }> };

// POST /v1/queue/{id}/redeem on the hosted cloud (#427). The engine checks
// the call against the approved one and lets it run once, within 15 minutes.
export async function POST(req: NextRequest, { params }: Ctx) {
  const { id } = await params;
  return serveQueue(req, "redeem", [id, "redeem"], id, async ({ engine, caller }) => {
    const body = await readJSON(req);
    if (!body.ok) return BAD_JSON;
    const out = await redeemReview(engine, id, caller.userId, body.value);
    await logRedeem(id, caller, out.status, out.body);
    return out;
  });
}
