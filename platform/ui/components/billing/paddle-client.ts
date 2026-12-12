import type { CheckoutConfig } from "@/lib/billing/checkout-state";
import type { SelfServePlan } from "@/lib/billing/plans";

// Browser-side Paddle.js (v2) loading, checkout and plan switching, shared by
// the pricing page and the dashboard plan card.

interface PaddleEvent {
  name?: string;
}

// The small slice of Paddle.js used here.
interface PaddleGlobal {
  Environment: { set: (env: "sandbox") => void };
  Initialize: (opts: { token: string; pwCustomer?: { id: string }; eventCallback?: (e: PaddleEvent) => void }) => void;
  Checkout: {
    open: (opts: { transactionId: string; customer?: { email: string } }) => void;
  };
}

declare global {
  interface Window {
    Paddle?: PaddleGlobal;
  }
}

const PADDLE_JS = "https://cdn.paddle.com/paddle/v2/paddle.js";

export function loadPaddleJs(): Promise<PaddleGlobal> {
  return new Promise((resolve, reject) => {
    if (window.Paddle) return resolve(window.Paddle);
    const existing = document.querySelector<HTMLScriptElement>(`script[src="${PADDLE_JS}"]`);
    const script = existing ?? document.createElement("script");
    const onLoad = () => (window.Paddle ? resolve(window.Paddle) : reject(new Error("Paddle.js did not load")));
    script.addEventListener("load", onLoad, { once: true });
    script.addEventListener("error", () => reject(new Error("Could not load Paddle.js")), { once: true });
    if (!existing) {
      script.src = PADDLE_JS;
      script.async = true;
      document.head.appendChild(script);
    }
  });
}

// Asks our server to create the checkout for `plan` (it records whose it is),
// then opens Paddle's overlay on that transaction. `onCompleted` runs when the
// payment goes through; the plan itself only changes once Paddle's webhook
// reaches the server, so callers should poll for it (see waitForPlan).
// Throws with a message to show when the checkout cannot be created.
export async function openCheckout(config: CheckoutConfig, plan: SelfServePlan, onCompleted: () => void): Promise<void> {
  if (!config.priceIds[plan]) throw new Error(`No price configured for ${plan}`);
  const res = await fetch("/api/billing/paddle/checkout", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ plan }),
  });
  const data = (await res.json().catch(() => ({}))) as { transactionId?: string; hasCustomer?: boolean; error?: string };
  if (!res.ok || typeof data.transactionId !== "string" || !data.transactionId) {
    throw new Error(data.error ?? "Could not open the checkout. Please try again.");
  }
  const paddle = await loadPaddleJs();
  if (config.environment === "sandbox") paddle.Environment.set("sandbox");
  paddle.Initialize({
    token: config.clientToken,
    // Paddle Retain matches the visitor by their Paddle customer id (never our id or email).
    ...(config.paddleCustomerId ? { pwCustomer: { id: config.paddleCustomerId } } : {}),
    eventCallback: (e) => {
      if (e.name === "checkout.completed") onCompleted();
    },
  });
  paddle.Checkout.open({
    // The price and the account are fixed by the server-created transaction.
    transactionId: data.transactionId,
    // A returning customer is already on the transaction; prefill the rest.
    ...(data.hasCustomer ? {} : { customer: { email: config.email } }),
  });
}

// Switches an existing subscription to `plan`. Resolves with an error message,
// or null when Paddle accepted the change.
export async function changePlan(plan: SelfServePlan): Promise<string | null> {
  try {
    const res = await fetch("/api/billing/paddle/change-plan", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ plan }),
    });
    if (res.ok) return null;
    const data = (await res.json().catch(() => ({}))) as { error?: string };
    return data.error ?? "Could not change the plan. Please try again.";
  } catch {
    return "Could not change the plan. Please try again.";
  }
}

// Polls the usage endpoint until the account is on `plan` (the webhook is a
// few seconds behind the payment). Resolves true if it switched, false if it
// did not within ~30 seconds.
export async function waitForPlan(plan: SelfServePlan, intervalMs = 2000, tries = 15): Promise<boolean> {
  for (let i = 0; i < tries; i++) {
    await new Promise((r) => setTimeout(r, intervalMs));
    try {
      const res = await fetch("/api/dashboard/usage");
      if (res.ok && ((await res.json()) as { plan?: string }).plan === plan) return true;
    } catch {
      // keep trying
    }
  }
  return false;
}
