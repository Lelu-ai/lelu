import { db, ensureSchema } from "@/lib/db";
import type { PlanChange } from "./paddle";
import type { SelfServePlan } from "./plans";

export type SqlTag = <T extends Record<string, unknown> = Record<string, unknown>>(
  strings: TemplateStringsArray,
  ...values: unknown[]
) => PromiseLike<readonly T[]>;

async function resolveSql(sqlClient?: SqlTag): Promise<SqlTag> {
  if (sqlClient) return sqlClient;
  await ensureSchema();
  return db() as unknown as SqlTag;
}

// Records a server-created Paddle checkout transaction against the signed-in
// user so the webhook can match the resulting subscription without trusting
// browser-supplied custom_data.user_id.
export async function recordCheckoutTransaction(
  params: { transactionId: string; userId: string; plan: SelfServePlan },
  sqlClient?: SqlTag,
): Promise<void> {
  const sql = await resolveSql(sqlClient);
  await sql`
    INSERT INTO lelu_paddle_checkout_transactions (transaction_id, user_id, plan)
    VALUES (${params.transactionId}, ${params.userId}, ${params.plan})
    ON CONFLICT (transaction_id) DO NOTHING
  `;
}

// Applies a plan change from a billing webhook to lelu_users.
//
// Webhooks are retried and can arrive out of order, so the update only goes
// through when this event is not older than the last one applied
// (plan_event_at). Replaying the same event is idempotent and older events are
// ignored.
//
// User resolution NEVER trusts custom_data.user_id:
//   1. Initial checkout events (subscription.created) carry transaction_id,
//      which is looked up in lelu_paddle_checkout_transactions. Unknown
//      transaction IDs are ignored and never linked to any user.
//   2. Subsequent lifecycle events (activated, updated, past_due, paused,
//      resumed, canceled) match the already-linked billing_subscription_id.
//
// Returns the number of users updated (0 means unmatched, unknown transaction,
// or stale event).
export async function applyPlanChange(
  provider: "paddle",
  change: PlanChange,
  sqlClient?: SqlTag,
): Promise<number> {
  const sql = await resolveSql(sqlClient);

  if (change.transactionId) {
    const txRows = await sql<{ user_id: string; subscription_id: string | null }>`
      SELECT user_id, subscription_id
      FROM lelu_paddle_checkout_transactions
      WHERE transaction_id = ${change.transactionId}
    `;
    const tx = txRows[0];
    if (!tx) return 0;

    // A checkout transaction may only ever bind to one subscription.
    if (tx.subscription_id && change.subscriptionId && tx.subscription_id !== change.subscriptionId) {
      return 0;
    }

    const rows = await sql<{ id: string }>`
      UPDATE lelu_users
      SET plan = ${change.plan},
          plan_updated_at = NOW(),
          plan_event_at = ${change.occurredAt},
          billing_provider = ${provider},
          billing_customer_id = COALESCE(${change.customerId}, billing_customer_id),
          billing_subscription_id = COALESCE(${change.subscriptionId}, billing_subscription_id)
      WHERE id = ${tx.user_id}
        AND (plan_event_at IS NULL OR plan_event_at <= ${change.occurredAt})
      RETURNING id
    `;

    if (rows.length > 0 && change.subscriptionId) {
      await sql`
        UPDATE lelu_paddle_checkout_transactions
        SET subscription_id = COALESCE(subscription_id, ${change.subscriptionId}),
            completed_at = COALESCE(completed_at, NOW())
        WHERE transaction_id = ${change.transactionId}
      `;
    }

    return rows.length;
  }

  if (change.subscriptionId) {
    const rows = await sql<{ id: string }>`
      UPDATE lelu_users
      SET plan = ${change.plan},
          plan_updated_at = NOW(),
          plan_event_at = ${change.occurredAt},
          billing_customer_id = COALESCE(${change.customerId}, billing_customer_id)
      WHERE billing_provider = ${provider}
        AND billing_subscription_id = ${change.subscriptionId}
        AND (plan_event_at IS NULL OR plan_event_at <= ${change.occurredAt})
      RETURNING id
    `;
    return rows.length;
  }

  return 0;
}
