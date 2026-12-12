import { db, ensureSchema } from "@/lib/db";
import { createTransactionRequest, transactionIdFromResponse } from "./paddle";
import { normalizePlan, type SelfServePlan } from "./plans";

// Creates a Paddle checkout for the signed-in user on the server and records
// whose it is. The browser only gets the transaction id to open
// (Paddle.Checkout.open({ transactionId })), so it can neither pick the price
// nor claim the payment for another account. The webhook finds the user by
// that transaction id (applyPlanChange in ./plan).

export interface CreateCheckoutInput {
  userId: string;
  plan: SelfServePlan;
  priceId: string;
  apiKey: string;
  /** paddleApiBase() */
  apiBase: string;
  /** Injected in tests; the global fetch otherwise. */
  fetchImpl?: typeof fetch;
}

export type CreateCheckoutResult =
  | { ok: true; transactionId: string; customerId: string | null }
  | { ok: false; status: number; error: string; code?: string };

export async function createCheckout(input: CreateCheckoutInput): Promise<CreateCheckoutResult> {
  const fetchImpl = input.fetchImpl ?? fetch;
  await ensureSchema();
  const sql = db();

  const rows = await sql`
    SELECT plan, billing_provider, billing_customer_id, billing_subscription_id
    FROM lelu_users
    WHERE id = ${input.userId}
  `;
  if (rows.length === 0) return { ok: false, status: 404, error: "Account not found" };
  const user = rows[0]!;
  const current = normalizePlan(user.plan as string | undefined);
  if (current === "enterprise") {
    return { ok: false, status: 409, error: "Your plan is custom; email us to change it", code: "custom_plan" };
  }
  // A paying subscriber switches plans in place (change-plan), so they never
  // end up with two subscriptions.
  if (current !== "free" && user.billing_subscription_id) {
    return { ok: false, status: 409, error: "You already have a subscription; change the plan instead", code: "has_subscription" };
  }
  const customerId = user.billing_provider === "paddle" ? ((user.billing_customer_id as string | null) ?? null) : null;

  let transactionId: string | null = null;
  try {
    const res = await fetchImpl(`${input.apiBase}/transactions`, {
      method: "POST",
      headers: { Authorization: `Bearer ${input.apiKey}`, "Content-Type": "application/json" },
      body: JSON.stringify(createTransactionRequest(input.priceId, customerId)),
    });
    if (!res.ok) {
      console.error("[billing/paddle/checkout] Paddle answered", res.status, await res.text().catch(() => ""));
      return { ok: false, status: 502, error: "Could not open the checkout. Please try again." };
    }
    transactionId = transactionIdFromResponse(await res.json().catch(() => null));
  } catch (err) {
    console.error("[billing/paddle/checkout]", err);
    return { ok: false, status: 502, error: "Could not open the checkout. Please try again." };
  }
  if (!transactionId) {
    console.error("[billing/paddle/checkout] Paddle's answer carried no transaction id");
    return { ok: false, status: 502, error: "Could not open the checkout. Please try again." };
  }

  await sql`
    INSERT INTO lelu_paddle_checkouts (transaction_id, user_id, plan, price_id)
    VALUES (${transactionId}, ${input.userId}, ${input.plan}, ${input.priceId})
  `;
  return { ok: true, transactionId, customerId };
}
