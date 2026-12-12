import { NextRequest, NextResponse } from "next/server";
import { getCurrentUser } from "@/lib/auth";
import { checkoutTransactionRequest, paddleApiBase } from "@/lib/billing/paddle";
import { recordCheckoutTransaction } from "@/lib/billing/plan";
import {
  normalizePlan,
  priceIdForPlan,
  priceIdsFromEnv,
  SELF_SERVE_PLANS,
  type SelfServePlan,
} from "@/lib/billing/plans";
import { db, ensureSchema } from "@/lib/db";

// Creates a Paddle checkout transaction on the server for the signed-in user
// and stores the resulting transaction_id against that user in the database.
// The browser then opens Paddle.Checkout.open({ transactionId }) without
// passing items or custom_data, and the webhook matches the resulting
// subscription strictly by that stored transaction_id.
export async function POST(req: NextRequest) {
  const session = await getCurrentUser();
  if (!session) return NextResponse.json({ error: "Unauthorized" }, { status: 401 });

  const apiKey = process.env.PADDLE_API_KEY;
  const prices = priceIdsFromEnv();
  if (!apiKey || !prices) return NextResponse.json({ error: "Billing is not configured" }, { status: 503 });

  const body = (await req.json().catch(() => null)) as { plan?: unknown } | null;
  const target = body?.plan;
  if (typeof target !== "string" || !(SELF_SERVE_PLANS as readonly string[]).includes(target)) {
    return NextResponse.json({ error: `plan must be one of: ${SELF_SERVE_PLANS.join(", ")}` }, { status: 400 });
  }
  const plan = target as SelfServePlan;
  const priceId = priceIdForPlan(plan, prices);
  if (!priceId) return NextResponse.json({ error: `The ${plan} plan is not available yet` }, { status: 503 });

  await ensureSchema();
  const sql = db();
  const rows = await sql`
    SELECT plan, billing_provider, billing_customer_id, billing_subscription_id
    FROM lelu_users
    WHERE id = ${session.userId}
  `;
  const user = rows[0];
  if (!user) return NextResponse.json({ error: "Unauthorized" }, { status: 401 });

  const currentPlan = normalizePlan(user.plan as string | undefined);
  if (currentPlan === "enterprise") {
    return NextResponse.json({ error: "Enterprise plans are managed by our team" }, { status: 409 });
  }
  if (user.billing_provider === "paddle" && user.billing_subscription_id && currentPlan !== "free") {
    return NextResponse.json(
      { error: "Already subscribed; switch plans instead", code: "already_subscribed" },
      { status: 409 },
    );
  }

  const existingCustomerId =
    user.billing_provider === "paddle" ? ((user.billing_customer_id as string | null) ?? null) : null;

  let transactionId: string | undefined;
  try {
    const res = await fetch(`${paddleApiBase()}/transactions`, {
      method: "POST",
      headers: { Authorization: `Bearer ${apiKey}`, "Content-Type": "application/json" },
      body: JSON.stringify(checkoutTransactionRequest(priceId, session.userId, existingCustomerId)),
    });
    if (!res.ok) {
      console.error("[billing/paddle/checkout] Paddle answered", res.status);
      return NextResponse.json({ error: "Could not start checkout. Please try again." }, { status: 502 });
    }
    const json = (await res.json()) as { data?: { id?: unknown } };
    if (typeof json.data?.id === "string" && json.data.id.startsWith("txn_")) {
      transactionId = json.data.id;
    }
  } catch (err) {
    console.error("[billing/paddle/checkout]", err);
    return NextResponse.json({ error: "Could not start checkout. Please try again." }, { status: 502 });
  }

  if (!transactionId) {
    console.error("[billing/paddle/checkout] Paddle returned no transaction id");
    return NextResponse.json({ error: "Could not start checkout. Please try again." }, { status: 502 });
  }

  try {
    await recordCheckoutTransaction({ transactionId, userId: session.userId, plan });
  } catch (err) {
    console.error("[billing/paddle/checkout] failed to store transaction", err);
    return NextResponse.json({ error: "Could not start checkout. Please try again." }, { status: 500 });
  }

  return NextResponse.json({ transactionId });
}
