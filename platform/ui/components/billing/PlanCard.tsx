"use client";

import Link from "next/link";
import { useCallback, useEffect, useState } from "react";
import { classifyConfigResponse, type CheckoutConfig } from "@/lib/billing/checkout-state";
import { OVERAGE_BLOCK, OVERAGE_USD_PER_BLOCK } from "@/lib/billing/plans";
import { changePlan, waitForPlan } from "./paddle-client";
import { DECISION_COLOR, ui } from "@/lib/ui";

// Shows the user's plan and this month's usage. Free users get a link to the
// plans; Starter users can move up to Growth in place; every paying user can
// open Paddle's billing portal. Billing is optional: with no Paddle
// configuration the card still shows usage, just without the buttons.

interface Usage {
  plan: string;
  planName: string;
  authRequests: number;
  authQuota: number;
  overage: boolean;
  overageCalls: number;
  overageUsd: number;
  resetDate: string;
}

const BTN = ui.btnPrimary;
const BTN_QUIET = ui.btnSecondary;

export default function PlanCard() {
  const [usage, setUsage] = useState<Usage | null>(null);
  const [billing, setBilling] = useState<CheckoutConfig | null>(null);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState("");

  const loadUsage = useCallback(async (): Promise<Usage | null> => {
    const res = await fetch("/api/dashboard/usage");
    if (!res.ok) return null;
    const data = (await res.json()) as Usage;
    setUsage(data);
    return data;
  }, []);

  useEffect(() => {
    loadUsage().catch(() => {});
    fetch("/api/billing/paddle/config")
      .then(async (r) => classifyConfigResponse(r.status, await r.json().catch(() => null)))
      .then((state) => setBilling(state.status === "ready" ? state.config : null))
      .catch(() => {});
  }, [loadUsage]);

  async function upgradeToGrowth() {
    setBusy(true);
    setMessage("");
    const error = await changePlan("growth");
    if (error) {
      setMessage(error);
      setBusy(false);
      return;
    }
    setMessage("Switching to Growth…");
    const switched = await waitForPlan("growth");
    await loadUsage().catch(() => null);
    setMessage(switched ? "You're on Growth. Thank you!" : "Your plan will update shortly; refresh in a minute if it has not.");
    setBusy(false);
  }

  async function manage() {
    setBusy(true);
    setMessage("");
    try {
      const res = await fetch("/api/billing/paddle/portal", { method: "POST" });
      const data = (await res.json()) as { url?: string; error?: string };
      if (res.ok && data.url) window.location.href = data.url;
      else setMessage(data.error ?? "Could not open the billing portal.");
    } catch {
      setMessage("Could not open the billing portal.");
    } finally {
      setBusy(false);
    }
  }

  if (!usage) return null;

  const isPaid = usage.plan !== "free";
  const pct = Math.min(100, Math.round((usage.authRequests / Math.max(1, usage.authQuota)) * 100));
  const resets = new Date(usage.resetDate).toLocaleDateString(undefined, { month: "short", day: "numeric" });
  const canMoveToGrowth = usage.plan === "starter" && !!billing?.priceIds.growth && billing.hasSubscription;

  return (
    <div className={`${ui.card} mb-6 p-5`}>
      <div className="flex flex-col justify-between gap-4 sm:flex-row sm:items-center">
        <div className="flex-1">
          <div className="mb-2 flex items-center gap-2">
            <span className="text-[13px] text-zinc-600 dark:text-zinc-400">Plan</span>
            <span
              className={`rounded-full border px-2 py-0.5 font-mono text-[11px] font-medium ${
                isPaid
                  ? "border-zinc-950 text-zinc-950 dark:border-white dark:text-white"
                  : "border-zinc-300 text-zinc-600 dark:border-white/15 dark:text-zinc-400"
              }`}
            >
              {usage.planName}
            </span>
          </div>
          <p className="text-[14px] text-zinc-700 dark:text-zinc-300">
            <span className="font-medium tabular-nums text-zinc-950 dark:text-white">
              {usage.authRequests.toLocaleString()}
            </span>{" "}
            / <span className="tabular-nums">{usage.authQuota.toLocaleString()}</span> authorize calls included this month
            <span className="text-zinc-500"> · resets {resets}</span>
          </p>
          <div className="mt-3 h-1.5 w-full max-w-md overflow-hidden rounded-full bg-zinc-200 dark:bg-white/[0.08]">
            <div
              className="h-full rounded-full"
              style={{
                width: `${pct}%`,
                background:
                  usage.overageCalls > 0 ? DECISION_COLOR.compute : pct >= 90 ? DECISION_COLOR.human_review : DECISION_COLOR.allow,
              }}
            />
          </div>
          {usage.overage && usage.overageCalls > 0 && (
            <p className="mt-2 text-[12px] text-zinc-600 dark:text-zinc-400">
              {usage.overageCalls.toLocaleString()} extra calls so far: ${usage.overageUsd.toFixed(2)} at $
              {OVERAGE_USD_PER_BLOCK.toFixed(2)} per {OVERAGE_BLOCK.toLocaleString()}, added to your next invoice. Your agents keep running.
            </p>
          )}
          {!usage.overage && pct >= 90 && (
            <p className="mt-2 text-[12px]" style={{ color: DECISION_COLOR.human_review }}>
              Free stops at {usage.authQuota.toLocaleString()} calls. Starter never blocks your agents.
            </p>
          )}
        </div>
        {billing && (
          <div className="flex flex-wrap gap-2">
            {!isPaid && (
              <Link href="/pricing" className={BTN}>
                Choose a plan
              </Link>
            )}
            {canMoveToGrowth && (
              <button type="button" onClick={upgradeToGrowth} disabled={busy} className={BTN}>
                Upgrade to Growth
              </button>
            )}
            {isPaid && (
              <button type="button" onClick={manage} disabled={busy} className={BTN_QUIET}>
                Manage billing
              </button>
            )}
          </div>
        )}
      </div>
      {message && <p className="mt-3 text-[12px] text-zinc-600 dark:text-zinc-400">{message}</p>}
    </div>
  );
}
