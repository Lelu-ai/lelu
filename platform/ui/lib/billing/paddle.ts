import { createHmac, timingSafeEqual } from "node:crypto";
import type { PriceIds, SelfServePlan } from "./plans";

// Paddle Billing helpers. Everything in this file is pure (no network, no
// database) so it can be unit tested; the routes under app/api/billing/paddle
// do the I/O.
//
// Paddle is a merchant of record: it sells to the customer, collects tax and
// handles chargebacks. Lelu only needs to know "which plan is this user paying
// for right now": `isPayingStatus` answers whether, and the subscription's
// price answers which.

export type Plan = "free" | SelfServePlan;

// How far a webhook's signed timestamp may be from our clock. Paddle's SDK
// helpers default to 5 seconds; serverless clocks and retries make that too
// tight for a hand-rolled check, so we allow five minutes. A replayed event is
// harmless anyway: applyPlanChange ignores anything older than what is stored.
export const SIGNATURE_TOLERANCE_SECONDS = 300;

export interface PaddleConfig {
  environment: "sandbox" | "production";
  /** Public client-side token (Paddle.js). Safe to send to the browser. */
  clientToken: string;
  /** Price ids (pri_...) of each plan, and of overage. */
  prices: PriceIds;
}

// Returns null when billing is not configured, so callers can answer 503 and
// the dashboard can simply hide the upgrade button. `prices` comes from
// priceIdsFromEnv in ./plans (passed in to keep this file import-free).
export function paddleConfig(prices: PriceIds | null, env: NodeJS.ProcessEnv = process.env): PaddleConfig | null {
  const clientToken = env.NEXT_PUBLIC_PADDLE_CLIENT_TOKEN;
  if (!clientToken || !prices) return null;
  const environment = env.PADDLE_ENVIRONMENT === "production" ? "production" : "sandbox";
  return { environment, clientToken, prices };
}

export function paddleApiBase(env: NodeJS.ProcessEnv = process.env): string {
  return env.PADDLE_ENVIRONMENT === "production" ? "https://api.paddle.com" : "https://sandbox-api.paddle.com";
}

// ── Webhook signature ────────────────────────────────────────────────────────
// Header: `Paddle-Signature: ts=<unix seconds>;h1=<hex hmac>`.
// Signed payload: `${ts}:${rawBody}`, HMAC-SHA256 with the notification
// destination's secret (pdl_ntfset_...). The body must be the raw text exactly
// as received, so callers read `await req.text()` before any JSON parsing.
export function verifyPaddleSignature(
  rawBody: string,
  header: string | null | undefined,
  secret: string,
  nowSeconds: number = Math.floor(Date.now() / 1000),
  toleranceSeconds: number = SIGNATURE_TOLERANCE_SECONDS,
): boolean {
  if (!header || !secret) return false;

  let ts = "";
  const signatures: string[] = [];
  for (const part of header.split(";")) {
    const eq = part.indexOf("=");
    if (eq < 0) continue;
    const key = part.slice(0, eq).trim();
    const value = part.slice(eq + 1).trim();
    if (key === "ts") ts = value;
    else if (key === "h1") signatures.push(value);
  }
  if (!ts || signatures.length === 0) return false;

  const tsNum = Number(ts);
  if (!Number.isFinite(tsNum) || Math.abs(nowSeconds - tsNum) > toleranceSeconds) return false;

  const expected = createHmac("sha256", secret).update(`${ts}:${rawBody}`).digest();
  // Paddle may send several h1 values while a secret is being rotated; any
  // one matching is enough. Compare in constant time.
  return signatures.some((sig) => {
    if (!/^[0-9a-f]+$/i.test(sig) || sig.length !== expected.length * 2) return false;
    return timingSafeEqual(Buffer.from(sig, "hex"), expected);
  });
}

// ── Events → plan ────────────────────────────────────────────────────────────

// Subscription statuses Paddle reports: active, trialing, past_due, paused,
// canceled. `past_due` stays paid on purpose: Paddle retries the card for a
// while, and dropping a customer to the free tier on the first failed charge
// is both harsh and noisy. When retries run out Paddle moves the subscription
// to canceled (or paused), and that event flips the user to free.
export function isPayingStatus(status: string | undefined | null): boolean {
  return status === "active" || status === "trialing" || status === "past_due";
}

// The price ids on a subscription payload's items, in order.
function itemPriceIds(sub: Record<string, unknown>): string[] {
  if (!Array.isArray(sub.items)) return [];
  const ids: string[] = [];
  for (const item of sub.items) {
    if (!item || typeof item !== "object") continue;
    const price = (item as Record<string, unknown>).price;
    const id = price && typeof price === "object" ? (price as Record<string, unknown>).id : null;
    if (typeof id === "string" && id) ids.push(id);
  }
  return ids;
}

export interface PlanChange {
  /**
   * The transaction that created the subscription (txn_...). Matched against
   * the checkouts our server created (lelu_paddle_checkouts) to find the user.
   * The checkout's custom_data is never used: the browser could set it.
   */
  transactionId: string | null;
  /** Paddle customer id (ctm_...). Fallback match once a user has paid before. */
  customerId: string | null;
  subscriptionId: string | null;
  plan: Plan;
  /** When Paddle says the event happened; used to ignore stale or reordered events. */
  occurredAt: Date;
  eventType: string;
}

const SUBSCRIPTION_EVENTS = new Set([
  "subscription.created",
  "subscription.activated",
  "subscription.trialing",
  "subscription.updated",
  "subscription.past_due",
  "subscription.paused",
  "subscription.resumed",
  "subscription.canceled",
]);

function str(v: unknown): string | null {
  return typeof v === "string" && v.length > 0 ? v : null;
}

// Turns a webhook body into a plan change, or null for events we do not act on
// (transactions, customers, malformed payloads, and paying subscriptions to a
// price that is not one of our plans). Never throws on bad input.
// `planForPrice` maps a price id to a plan (planForPriceId in ./plans).
export function planChangeFromEvent(
  body: unknown,
  planForPrice: (priceId: string) => SelfServePlan | null,
): PlanChange | null {
  if (!body || typeof body !== "object") return null;
  const event = body as Record<string, unknown>;
  const eventType = str(event.event_type);
  if (!eventType || !SUBSCRIPTION_EVENTS.has(eventType)) return null;

  const data = event.data;
  if (!data || typeof data !== "object") return null;
  const sub = data as Record<string, unknown>;

  const occurredRaw = str(event.occurred_at);
  const occurredAt = occurredRaw ? new Date(occurredRaw) : new Date(NaN);
  if (Number.isNaN(occurredAt.getTime())) return null;

  // `canceled` and `paused` events always mean "not paying", whatever the
  // status field says; otherwise the status decides whether, and the price
  // decides which plan. A paying subscription with no known price grants
  // nothing: it is ignored rather than guessed.
  let plan: Plan = "free";
  const stopped = eventType === "subscription.canceled" || eventType === "subscription.paused";
  if (!stopped && isPayingStatus(str(sub.status))) {
    const known = itemPriceIds(sub)
      .map((id) => planForPrice(id))
      .find((p): p is SelfServePlan => p !== null);
    if (!known) return null;
    plan = known;
  }

  return {
    transactionId: str(sub.transaction_id),
    customerId: str(sub.customer_id),
    subscriptionId: str(sub.id),
    plan,
    occurredAt,
    eventType,
  };
}

// ── API request bodies ───────────────────────────────────────────────────────

// Body for POST /transactions, the checkout our server creates for a plan.
// The browser opens it by id (Paddle.Checkout.open({ transactionId })), so it
// cannot change the price or say whose account the payment is for. A user who
// has paid before is attached to their Paddle customer so Paddle does not make
// a second one.
export function createTransactionRequest(priceId: string, customerId: string | null) {
  return {
    items: [{ price_id: priceId, quantity: 1 }],
    ...(customerId ? { customer_id: customerId } : {}),
  };
}

// The transaction id (txn_...) from Paddle's answer to POST /transactions, or
// null when the answer is not a transaction.
export function transactionIdFromResponse(body: unknown): string | null {
  if (!body || typeof body !== "object") return null;
  const data = (body as Record<string, unknown>).data;
  if (!data || typeof data !== "object") return null;
  const id = str((data as Record<string, unknown>).id);
  return id && id.startsWith("txn_") ? id : null;
}

// Body for PATCH /subscriptions/{id} when a subscriber switches plans.
// Upgrades take effect now and charge the prorated difference straight away;
// downgrades also switch now, and the unused part of the higher price is
// credited on the next bill instead of being refunded. The plan in our
// database follows from the subscription.updated webhook, not from this call.
export function changePlanRequest(priceId: string, upgrade: boolean) {
  return {
    items: [{ price_id: priceId, quantity: 1 }],
    proration_billing_mode: upgrade ? "prorated_immediately" : "prorated_next_billing_period",
  };
}

// Body for POST /subscriptions/{id}/charge: one-time overage charge added to
// the subscriber's next renewal invoice. `blocks` is the number of overage
// blocks (see overageBlocks in ./plans), the quantity of the overage price.
export function overageChargeRequest(priceId: string, blocks: number) {
  return {
    effective_from: "next_billing_period",
    items: [{ price_id: priceId, quantity: blocks }],
  };
}
