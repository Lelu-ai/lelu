import { db, ensureSchema } from "./db";
import type { QueueCaller } from "./hosted-review-queue";

// Who approved or denied each hosted review (#427): lelu_review_decisions.

export interface ReviewDecision {
  reviewId: string;
  decision: "approved" | "denied" | "approval_vote";
  via: "dashboard" | "reviewer_key";
  reviewerId: string;
  reviewerLabel: string;
  note: string;
  createdAt: string;
}

export async function recordReviewDecision(
  reviewId: string,
  caller: QueueCaller,
  decision: ReviewDecision["decision"],
  note: string,
): Promise<void> {
  await ensureSchema();
  await db()`
    INSERT INTO lelu_review_decisions (review_id, user_id, decision, via, reviewer_id, reviewer_label, note)
    VALUES (${reviewId}, ${caller.userId}, ${decision}, ${caller.kind === "session" ? "dashboard" : "reviewer_key"},
            ${caller.credentialId}, ${caller.label}, ${note})
  `;
}

export async function listReviewDecisions(userId: string, limit = 20): Promise<ReviewDecision[]> {
  await ensureSchema();
  const rows = await db()`
    SELECT review_id, decision, via, reviewer_id, reviewer_label, note, created_at
    FROM lelu_review_decisions WHERE user_id = ${userId}
    ORDER BY created_at DESC LIMIT ${Math.min(Math.max(limit, 1), 100)}
  `;
  return rows.map((r) => ({
    reviewId: r.review_id as string,
    decision: r.decision as ReviewDecision["decision"],
    via: r.via as ReviewDecision["via"],
    reviewerId: r.reviewer_id as string,
    reviewerLabel: r.reviewer_label as string,
    note: r.note as string,
    createdAt: r.created_at as string,
  }));
}
