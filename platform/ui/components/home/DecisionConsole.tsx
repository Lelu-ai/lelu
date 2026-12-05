"use client";

import { useEffect, useState } from "react";
import { AnimatePresence, motion, useReducedMotion } from "framer-motion";

/* The hero visual: a live-looking authorize call that cycles through the
   four decisions Lelu can return. Values mirror examples/quickstart/policy.yaml. */

import { DECISION_COLOR } from "@/lib/ui";

export { DECISION_COLOR };

type Decision = keyof typeof DECISION_COLOR;

const REQUESTS: {
  actor: string;
  action: string;
  confidence: number;
  decision: Decision;
  reason: string;
  trace: string;
}[] = [
  {
    actor: "invoice_bot",
    action: "read_invoices",
    confidence: 0.97,
    decision: "allow",
    reason: "Allowed by role refunds_agent",
    trace: "tr_7f3a9c",
  },
  {
    actor: "invoice_bot",
    action: "approve_refunds",
    confidence: 0.82,
    decision: "human_review",
    reason: "Confidence below 0.90 — sent to a reviewer",
    trace: "tr_2b81e0",
  },
  {
    actor: "invoice_bot",
    action: "delete_invoices",
    confidence: 0.95,
    decision: "deny",
    reason: "Denied by policy: delete_invoices",
    trace: "tr_c40d17",
  },
  {
    actor: "invoice_bot",
    action: "deploy_app",
    confidence: 0.93,
    decision: "compute",
    reason: "Rerouted to deploy → staging sandbox",
    trace: "tr_91ef5a",
  },
];

const INTERVAL = 3400;

export function DecisionPill({ decision, size = "md" }: { decision: Decision; size?: "sm" | "md" }) {
  const color = DECISION_COLOR[decision];
  return (
    <span
      className={`inline-flex items-center gap-1.5 rounded-full font-mono font-medium ${
        size === "sm" ? "px-2 py-0.5 text-[11px]" : "px-2.5 py-1 text-[12px]"
      }`}
      style={{ color, background: `${color}1A`, boxShadow: `inset 0 0 0 1px ${color}33` }}
    >
      <span className="h-1.5 w-1.5 rounded-full" style={{ background: color }} />
      {decision}
    </span>
  );
}

export default function DecisionConsole() {
  const reduce = useReducedMotion();
  const [i, setI] = useState(0);

  useEffect(() => {
    if (reduce) return;
    const t = setInterval(() => setI((n) => (n + 1) % REQUESTS.length), INTERVAL);
    return () => clearInterval(t);
  }, [reduce]);

  const r = REQUESTS[i];
  const history = Array.from({ length: REQUESTS.length }, (_, k) => REQUESTS[(i - k + REQUESTS.length) % REQUESTS.length]);

  return (
    <div className="relative">
      {/* soft halo behind the card */}
      <div
        aria-hidden
        className="pointer-events-none absolute -inset-10 rounded-[40px] opacity-60 blur-3xl dark:opacity-40"
        style={{ background: `radial-gradient(50% 50% at 50% 50%, ${DECISION_COLOR[r.decision]}22, transparent 70%)`, transition: "background 600ms" }}
      />

      <div className="relative overflow-hidden rounded-2xl border border-zinc-200 bg-white shadow-[0_24px_60px_-20px_rgba(0,0,0,0.18)] dark:border-white/[0.08] dark:bg-[#0E0F14] dark:shadow-[0_24px_80px_-20px_rgba(0,0,0,0.8)]">
        {/* title bar */}
        <div className="flex items-center justify-between border-b border-zinc-200 px-4 py-3 dark:border-white/[0.06]">
          <div className="flex items-center gap-2 font-mono text-[12px] text-zinc-500">
            <span className="rounded bg-zinc-100 px-1.5 py-0.5 text-[11px] font-semibold text-zinc-700 dark:bg-white/[0.06] dark:text-zinc-300">POST</span>
            /v1/agent/authorize
          </div>
          <div className="flex items-center gap-1.5 text-[11px] text-zinc-500">
            <span className="relative flex h-1.5 w-1.5">
              <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-emerald-400 opacity-60 motion-reduce:hidden" />
              <span className="relative inline-flex h-1.5 w-1.5 rounded-full bg-emerald-400" />
            </span>
            live
          </div>
        </div>

        {/* progress */}
        <div className="h-px w-full bg-zinc-100 dark:bg-white/[0.04]">
          {!reduce && (
            <motion.div
              key={i}
              className="h-px"
              style={{ background: DECISION_COLOR[r.decision] }}
              initial={{ width: "0%" }}
              animate={{ width: "100%" }}
              transition={{ duration: INTERVAL / 1000, ease: "linear" }}
            />
          )}
        </div>

        <div className="grid gap-0 sm:grid-cols-2">
          {/* request */}
          <div className="border-b border-zinc-200 p-5 sm:border-b-0 sm:border-r dark:border-white/[0.06]">
            <p className="mb-3 text-[11px] font-medium uppercase tracking-[0.12em] text-zinc-400 dark:text-zinc-500">Request</p>
            <AnimatePresence mode="wait">
              <motion.pre
                key={`req-${i}`}
                initial={{ opacity: 0, y: 6 }}
                animate={{ opacity: 1, y: 0 }}
                exit={{ opacity: 0, y: -6 }}
                transition={{ duration: 0.25 }}
                className="font-mono text-[12.5px] leading-[1.75] text-zinc-700 dark:text-zinc-300"
              >
                <span className="text-zinc-400">{"{"}</span>
                {"\n  "}<span className="text-zinc-500">actor</span>: <span className="text-zinc-950 dark:text-white">&quot;{r.actor}&quot;</span>,
                {"\n  "}<span className="text-zinc-500">action</span>: <span className="text-zinc-950 dark:text-white">&quot;{r.action}&quot;</span>,
                {"\n  "}<span className="text-zinc-500">confidence</span>: <span className="text-zinc-950 dark:text-white">{r.confidence.toFixed(2)}</span>
                {"\n"}<span className="text-zinc-400">{"}"}</span>
              </motion.pre>
            </AnimatePresence>
          </div>

          {/* response */}
          <div className="p-5">
            <p className="mb-3 text-[11px] font-medium uppercase tracking-[0.12em] text-zinc-400 dark:text-zinc-500">Decision</p>
            <AnimatePresence mode="wait">
              <motion.div
                key={`res-${i}`}
                initial={{ opacity: 0, scale: 0.97 }}
                animate={{ opacity: 1, scale: 1 }}
                exit={{ opacity: 0, scale: 0.97 }}
                transition={{ duration: 0.25, delay: 0.1 }}
              >
                <DecisionPill decision={r.decision} />
                <p className="mt-3 text-[13px] leading-snug text-zinc-700 dark:text-zinc-300">{r.reason}</p>
                <p className="mt-3 font-mono text-[11.5px] text-zinc-400 dark:text-zinc-500">trace_id: {r.trace}</p>
              </motion.div>
            </AnimatePresence>
          </div>
        </div>

        {/* audit trail */}
        <div className="border-t border-zinc-200 bg-zinc-50/70 px-5 py-4 dark:border-white/[0.06] dark:bg-white/[0.015]">
          <p className="mb-2.5 text-[11px] font-medium uppercase tracking-[0.12em] text-zinc-400 dark:text-zinc-500">Audit log</p>
          <ul className="space-y-1.5">
            {history.map((h, k) => (
              <li
                key={`${h.trace}-${k}`}
                className="flex items-center gap-3 font-mono text-[12px] transition-opacity duration-500"
                style={{ opacity: 1 - k * 0.22 }}
              >
                <span className="h-1.5 w-1.5 shrink-0 rounded-full" style={{ background: DECISION_COLOR[h.decision] }} />
                <span className="w-[120px] shrink-0 truncate text-zinc-700 dark:text-zinc-300">{h.action}</span>
                <span className="hidden truncate text-zinc-400 sm:inline dark:text-zinc-500">{h.actor}</span>
                <span className="ml-auto" style={{ color: DECISION_COLOR[h.decision] }}>{h.decision}</span>
              </li>
            ))}
          </ul>
        </div>
      </div>
    </div>
  );
}
