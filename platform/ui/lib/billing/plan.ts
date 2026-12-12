import { db, ensureSchema } from "@/lib/db";
import type { PlanChange } from "./paddle";

// Applies a plan change from a billing webhook to lelu_users.
//
// Webhooks are retried and can arrive out of order, so the update only goes
// through when this event is not older than the last one applied
// (plan_event_at). Replaying the same event is therefore a no-op.
//
// The user is found by the subscription's transaction id, which must be a
// checkout our server created for that user (lelu_paddle_checkouts, written by
// createCheckout in ./checkout), or, for a later event, by the Paddle customer
// id stored the first time. The checkout's custom_data is ignored: the browser
// could set it. Returns the number of users updated (0 means unmatched or
// stale).
export async function applyPlanChange(provider: "paddle", change: PlanChange): Promise<number> {
  await ensureSchema();
  const sql = db();

  if (change.transactionId) {
    const owners = await sql`
      SELECT user_id FROM lelu_paddle_checkouts WHERE transaction_id = ${change.transactionId}
    `;
    const userId = owners[0]?.user_id as string | undefined;
    if (userId) {
      // The checkout was created for this user, so the subscription is theirs.
      // It still does not replace a different subscription the user is paying
      // for (they would lose the portal and plan changes on it), unless that
      // one has ended and the user is back on Free. The checkout route refuses
      // a second checkout to a paying subscriber; this guards the race.
      const isPaid = change.plan !== "free";
      const rows = await sql`
        UPDATE lelu_users
        SET plan = ${change.plan},
            plan_updated_at = NOW(),
            plan_event_at = ${change.occurredAt},
            billing_provider = ${provider},
            billing_customer_id = COALESCE(${change.customerId}, billing_customer_id),
            billing_subscription_id = COALESCE(${change.subscriptionId}, billing_subscription_id)
        WHERE id = ${userId}
          AND (plan_event_at IS NULL OR plan_event_at <= ${change.occurredAt})
          AND (
            billing_subscription_id IS NULL
            OR billing_subscription_id = ${change.subscriptionId}
            OR (${isPaid} AND plan = 'free')
          )
        RETURNING id
      `;
      return rows.length;
    }
    // Not one of our checkouts (for example one opened in the browser before
    // checkouts moved to the server): only an account that already has this
    // Paddle customer can match, below.
  }

  if (change.customerId) {
    const rows = await sql`
      UPDATE lelu_users
      SET plan = ${change.plan},
          plan_updated_at = NOW(),
          plan_event_at = ${change.occurredAt},
          billing_subscription_id = COALESCE(${change.subscriptionId}, billing_subscription_id)
      WHERE billing_provider = ${provider}
        AND billing_customer_id = ${change.customerId}
        AND (plan_event_at IS NULL OR plan_event_at <= ${change.occurredAt})
      RETURNING id
    `;
    return rows.length;
  }

  return 0;
}
