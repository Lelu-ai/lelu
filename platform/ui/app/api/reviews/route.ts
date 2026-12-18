import { type NextRequest, NextResponse } from "next/server";
import { getAdminUser, getCurrentUser } from "@/lib/auth";
import { engineCaller, EngineUnavailable, hostedQueueConfig, listPending, parsePage } from "@/lib/hosted-review-queue";
import { listReviewDecisions } from "@/lib/review-decisions";
import { listPendingReviews, ReviewQueueError, reviewQueueConfig } from "@/lib/review-queue";

export const dynamic = "force-dynamic";

// Pending human reviews for the /reviews page.
//
// Hosted cloud (#427, LELU_HOSTED_REVIEWER_KEY set): every signed-in account
// sees its own reviews only, and decides them as itself. See
// lib/hosted-review-queue.ts.
//
// Self-hosted (#381): admins only, and only when LELU_DASHBOARD_REVIEW_QUEUE
// is on. See lib/review-queue.ts. The hosted mode wins when both are set,
// since it is the one that keeps accounts apart.
export async function GET(req: NextRequest) {
  const params = req.nextUrl.searchParams;
  const hosted = hostedQueueConfig();
  if (hosted.enabled) {
    const session = await getCurrentUser();
    if (!session) return NextResponse.json({ error: "Unauthorized" }, { status: 401 });
    try {
      const res = await listPending(engineCaller(hosted), session.userId, params);
      if (res.status !== 200) return new NextResponse(res.body, { status: res.status, headers: { "Content-Type": "application/json" } });
      const decisions = await listReviewDecisions(session.userId, 20).catch(() => []);
      return NextResponse.json({ ...parsePage(res.body), canResolve: true, mode: "hosted", decisions });
    } catch (err) {
      const status = err instanceof EngineUnavailable ? 503 : 502;
      return NextResponse.json({ error: err instanceof Error ? err.message : "Engine error" }, { status });
    }
  }

  const cfg = reviewQueueConfig();
  const admin = await getAdminUser();
  // 404 rather than 403 so the endpoint's existence isn't advertised.
  if (!cfg.enabled || !admin) return NextResponse.json({ error: "Not found" }, { status: 404 });
  try {
    const page = await listPendingReviews(cfg, Number(params.get("limit") ?? 50), Number(params.get("offset") ?? 0));
    return NextResponse.json({ ...page, canResolve: cfg.reviewerKey !== "", mode: "self-hosted" });
  } catch (err) {
    const status = err instanceof ReviewQueueError ? err.status : 502;
    return NextResponse.json({ error: err instanceof Error ? err.message : "Engine error" }, { status });
  }
}
