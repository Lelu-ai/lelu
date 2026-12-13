import { NextRequest, NextResponse } from "next/server";
import { getCurrentUser } from "@/lib/auth";
import { createCheckout } from "@/lib/billing/checkout";
import { paddleApiBase } from "@/lib/billing/paddle";
import { priceIdForPlan, priceIdsFromEnv, SELF_SERVE_PLANS, type SelfServePlan } from "@/lib/billing/plans";

// Creates the Paddle checkout for the signed-in user (POST /transactions with
// the plan's price) and records the transaction id against the user. The
// browser opens it with Paddle.Checkout.open({ transactionId }); the webhook
// matches the subscription to the user by that id. A subscriber switching
// plans uses change-plan instead.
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

  const result = await createCheckout({ userId: session.userId, plan, priceId, apiKey, apiBase: paddleApiBase() });
  if (!result.ok) {
    return NextResponse.json({ error: result.error, ...(result.code ? { code: result.code } : {}) }, { status: result.status });
  }
  return NextResponse.json({ transactionId: result.transactionId, hasCustomer: result.customerId !== null });
}
