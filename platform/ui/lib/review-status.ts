// Whether this deployment serves a review queue to the signed-in user, and how
// many calls wait in it. The same rules as GET /api/reviews: hosted accounts
// see their own queue, a self-hosted dashboard shows it to admins.
import { getAdminUser } from "./auth";
import { engineCaller, hostedQueueConfig, listPending, parsePage } from "./hosted-review-queue";
import { listPendingReviews, reviewQueueConfig } from "./review-queue";

export interface ReviewQueueStatus {
  enabled: boolean;
  /** Calls waiting for a person; null when the queue couldn't be read. */
  pending: number | null;
}

export async function reviewQueueStatus(userId: string): Promise<ReviewQueueStatus> {
  const hosted = hostedQueueConfig();
  if (hosted.enabled) {
    try {
      const res = await listPending(engineCaller(hosted), userId, new URLSearchParams({ limit: "1" }));
      return { enabled: true, pending: res.status === 200 ? parsePage(res.body).total : null };
    } catch {
      return { enabled: true, pending: null };
    }
  }
  const cfg = reviewQueueConfig();
  if (!cfg.enabled || !(await getAdminUser())) return { enabled: false, pending: null };
  try {
    return { enabled: true, pending: (await listPendingReviews(cfg, 1)).total };
  } catch {
    return { enabled: true, pending: null };
  }
}
