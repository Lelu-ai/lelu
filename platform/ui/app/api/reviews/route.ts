import { type NextRequest, NextResponse } from "next/server";
import { getAdminUser } from "@/lib/auth";
import { listPendingReviews, ReviewQueueError, reviewQueueConfig } from "@/lib/review-queue";

export const dynamic = "force-dynamic";

// Pending human reviews from the engine, for the self-hosted review queue
// page (#381). Admins only, and only when LELU_DASHBOARD_REVIEW_QUEUE is on:
// see lib/review-queue.ts.
export async function GET(req: NextRequest) {
  const cfg = reviewQueueConfig();
  const admin = await getAdminUser();
  // 404 rather than 403 so the endpoint's existence isn't advertised.
  if (!cfg.enabled || !admin) return NextResponse.json({ error: "Not found" }, { status: 404 });

  const params = req.nextUrl.searchParams;
  try {
    const page = await listPendingReviews(cfg, Number(params.get("limit") ?? 50), Number(params.get("offset") ?? 0));
    return NextResponse.json({ ...page, canResolve: cfg.reviewerKey !== "" });
  } catch (err) {
    const status = err instanceof ReviewQueueError ? err.status : 502;
    return NextResponse.json({ error: err instanceof Error ? err.message : "Engine error" }, { status });
  }
}
