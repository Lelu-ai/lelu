// What the marketing pages say about human review (#427). The hosted review
// queue is only live once the operator sets LELU_HOSTED_REVIEWER_KEY
// (hostedReviewQueueEnabled in lib/hosted-review-queue.ts); until then the
// pages keep saying review is self-hosted only, so a deploy without the
// secret never advertises a queue that answers 501. Pure, so the client
// views can import it; the server pages decide `hosted` per request.

export const HOSTED_REVIEW_PRICING_LINE = "Human review queue: approve in the dashboard or from code";
export const HOSTED_REVIEW_COMPARE_LABEL = "Human review queue, dashboard and API";

export interface ReviewClaims {
  homeOutcome: string;
  homeFeature: string;
  registerBenefit: string;
  /** Whether pricing lists the hosted queue (Free line and comparison row). */
  pricingListsQueue: boolean;
}

export function reviewClaims(hosted: boolean): ReviewClaims {
  if (hosted) {
    return {
      homeOutcome: "Risky or uncertain. Paused until someone approves it in the dashboard.",
      homeFeature: "Risky calls pause and wait for a person, in the dashboard or from code. Slack approvals need a self-hosted engine.",
      registerBenefit: "Risky calls wait until someone approves them in the dashboard.",
      pricingListsQueue: true,
    };
  }
  return {
    homeOutcome: "Risky or uncertain. Paused until someone approves it. Self-hosted today.",
    homeFeature: "Risky calls pause and wait for a person, in Slack or the dashboard. On self-hosted engines today; coming to the hosted cloud.",
    registerBenefit: "Risky calls wait for approval, with a self-hosted engine. Coming to the hosted cloud.",
    pricingListsQueue: false,
  };
}

/** Drops the hosted-queue pricing line and comparison row while the queue is off. */
export function pricingFeatures(features: readonly string[], hosted: boolean): string[] {
  return hosted ? [...features] : features.filter((f) => f !== HOSTED_REVIEW_PRICING_LINE);
}
export function pricingRows<T extends { label: string }>(rows: readonly T[], hosted: boolean): T[] {
  return hosted ? [...rows] : rows.filter((r) => r.label !== HOSTED_REVIEW_COMPARE_LABEL);
}
