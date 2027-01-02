"use client";

import { useState } from "react";
import { DECISION_COLOR } from "@/lib/ui";

/* Small dependency-free charts for the admin dashboard. */

// Order keeps red and green apart: side by side they are hard to tell apart when colour-blind.
export const SERIES = [
  { key: "allowed", label: "Allowed", color: DECISION_COLOR.allow },
  { key: "compute", label: "Redirected", color: DECISION_COLOR.compute },
  { key: "humanReview", label: "Human review", color: DECISION_COLOR.human_review },
  { key: "denied", label: "Denied", color: DECISION_COLOR.deny },
] as const;

export type DecisionDay = { day: string; allowed: number; denied: number; humanReview: number; compute: number };

export const fmt = (n: number) => n.toLocaleString();

export function compact(n: number) {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(n >= 10_000_000 ? 0 : 1)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(n >= 10_000 ? 0 : 1)}k`;
  return String(n);
}

export function shortDay(day: string) {
  const d = new Date(`${day}T00:00:00`);
  return d.toLocaleDateString(undefined, { month: "short", day: "numeric" });
}

function Tooltip({ children }: { children: React.ReactNode }) {
  return (
    <div className="pointer-events-none absolute bottom-full left-1/2 z-20 mb-2 -translate-x-1/2 whitespace-nowrap rounded-lg border border-zinc-200 bg-white px-3 py-2 text-[12px] shadow-xl dark:border-white/[0.1] dark:bg-[#16171D]">
      {children}
    </div>
  );
}

/* Stacked daily bars by decision. */
export function StackedDecisionBars({ data, height = 200 }: { data: DecisionDay[]; height?: number }) {
  const [hover, setHover] = useState<number | null>(null);
  const totals = data.map((d) => d.allowed + d.denied + d.humanReview + d.compute);
  const max = Math.max(1, ...totals);
  const labelEvery = Math.ceil(data.length / 7);

  return (
    <div>
      <div className="relative flex items-end gap-[3px]" style={{ height }} onMouseLeave={() => setHover(null)}>
        {/* gridlines */}
        {[0.25, 0.5, 0.75, 1].map((g) => (
          <div
            key={g}
            aria-hidden
            className="pointer-events-none absolute inset-x-0 border-t border-dashed border-zinc-200 dark:border-white/[0.05]"
            style={{ bottom: `${g * 100}%` }}
          />
        ))}
        {data.map((d, i) => (
          <div
            key={d.day}
            className="relative flex h-full flex-1 cursor-default flex-col justify-end"
            onMouseEnter={() => setHover(i)}
          >
            {hover === i && (
              <Tooltip>
                <p className="mb-1 font-medium text-zinc-950 dark:text-white">
                  {shortDay(d.day)} · {fmt(totals[i])} calls
                </p>
                {SERIES.map((s) => (
                  <p key={s.key} className="flex items-center gap-2 text-zinc-600 dark:text-zinc-400">
                    <span className="h-1.5 w-1.5 rounded-full" style={{ background: s.color }} />
                    {s.label}
                    <span className="ml-auto pl-4 font-mono tabular-nums text-zinc-950 dark:text-white">{fmt(d[s.key])}</span>
                  </p>
                ))}
              </Tooltip>
            )}
            <div
              className={`flex w-full flex-col-reverse overflow-hidden rounded-[3px] transition-opacity ${hover !== null && hover !== i ? "opacity-40" : ""}`}
              style={{ height: `${(totals[i] / max) * 100}%`, minHeight: totals[i] ? 2 : 0 }}
            >
              {SERIES.map((s) => (
                <div key={s.key} style={{ height: totals[i] ? `${(d[s.key] / totals[i]) * 100}%` : 0, background: s.color }} />
              ))}
            </div>
            {!totals[i] && <div className="h-[2px] w-full rounded-full bg-zinc-200 dark:bg-white/[0.06]" />}
          </div>
        ))}
      </div>
      <div className="mt-2 flex gap-[3px] text-[11px] text-zinc-500">
        {data.map((d, i) => (
          <span key={d.day} className="flex flex-1 justify-center overflow-visible whitespace-nowrap">
            {i % labelEvery === 0 ? shortDay(d.day) : ""}
          </span>
        ))}
      </div>
    </div>
  );
}

/* Single-series daily bars (signups). */
export function DailyBars({ data, height = 140, color = "currentColor", unit = "" }: { data: { day: string; count: number }[]; height?: number; color?: string; unit?: string }) {
  const [hover, setHover] = useState<number | null>(null);
  const max = Math.max(1, ...data.map((d) => d.count));
  const labelEvery = Math.ceil(data.length / 7);
  return (
    <div>
      <div className="relative flex items-end gap-[3px] text-zinc-950 dark:text-white" style={{ height }} onMouseLeave={() => setHover(null)}>
        {data.map((d, i) => (
          <div key={d.day} className="relative flex h-full flex-1 flex-col justify-end" onMouseEnter={() => setHover(i)}>
            {hover === i && (
              <Tooltip>
                <span className="text-zinc-600 dark:text-zinc-400">{shortDay(d.day)}</span>{" "}
                <span className="font-mono font-medium text-zinc-950 dark:text-white">
                  {fmt(d.count)} {unit}
                </span>
              </Tooltip>
            )}
            <div
              className={`w-full rounded-[3px] transition-opacity ${hover !== null && hover !== i ? "opacity-30" : "opacity-80"}`}
              style={{ height: `${(d.count / max) * 100}%`, minHeight: 2, background: d.count ? color : undefined }}
            >
              {!d.count && <div className="h-[2px] rounded-full bg-zinc-200 dark:bg-white/[0.06]" />}
            </div>
          </div>
        ))}
      </div>
      <div className="mt-2 flex gap-[3px] text-[11px] text-zinc-500">
        {data.map((d, i) => (
          <span key={d.day} className="flex flex-1 justify-center overflow-visible whitespace-nowrap">
            {i % labelEvery === 0 ? shortDay(d.day) : ""}
          </span>
        ))}
      </div>
    </div>
  );
}

/* Donut of decision mix. */
export function DecisionDonut({ values, size = 168 }: { values: Record<(typeof SERIES)[number]["key"], number>; size?: number }) {
  const total = SERIES.reduce((a, s) => a + values[s.key], 0);
  const r = 15.915; // circumference = 100
  let offset = 25;
  return (
    <div className="relative" style={{ width: size, height: size }}>
      <svg viewBox="0 0 42 42" className="h-full w-full -rotate-0">
        <circle cx="21" cy="21" r={r} fill="none" strokeWidth="5" className="stroke-zinc-200 dark:stroke-white/[0.06]" />
        {total > 0 &&
          SERIES.map((s) => {
            const pct = (values[s.key] / total) * 100;
            const el = (
              <circle
                key={s.key}
                cx="21"
                cy="21"
                r={r}
                fill="none"
                stroke={s.color}
                strokeWidth="5"
                strokeDasharray={`${pct} ${100 - pct}`}
                strokeDashoffset={offset}
              />
            );
            offset -= pct;
            return el;
          })}
      </svg>
      <div className="absolute inset-0 flex flex-col items-center justify-center">
        <span className="text-[22px] font-semibold tabular-nums tracking-tight text-zinc-950 dark:text-white">{compact(total)}</span>
        <span className="text-[11px] text-zinc-500">live decisions</span>
      </div>
    </div>
  );
}

/* Horizontal proportion bar for one row (e.g. a single action). */
export function MixBar({ allowed, denied, review, compute }: { allowed: number; denied: number; review: number; compute: number }) {
  const total = allowed + denied + review + compute || 1;
  const parts = [
    [allowed, DECISION_COLOR.allow],
    [compute, DECISION_COLOR.compute],
    [review, DECISION_COLOR.human_review],
    [denied, DECISION_COLOR.deny],
  ] as const;
  return (
    <div className="flex h-1.5 w-full overflow-hidden rounded-full bg-zinc-200 dark:bg-white/[0.06]">
      {parts.map(([v, c]) => (v ? <div key={c} style={{ width: `${(v / total) * 100}%`, background: c }} /> : null))}
    </div>
  );
}

/* Activation funnel with step conversion. */
export function Funnel({ steps }: { steps: { label: string; value: number; hint: string }[] }) {
  const top = Math.max(1, steps[0]?.value ?? 1);
  return (
    <div className="space-y-4">
      {steps.map((s, i) => {
        const prev = i > 0 ? steps[i - 1].value : null;
        const conv = prev ? s.value / prev : null;
        return (
          <div key={s.label}>
            <div className="mb-1.5 flex items-baseline justify-between gap-3 text-[13px]">
              <span className="text-zinc-700 dark:text-zinc-300">
                {s.label}
                <span className="ml-2 hidden text-[12px] text-zinc-500 sm:inline">{s.hint}</span>
              </span>
              <span className="shrink-0 font-mono tabular-nums">
                <span className="font-medium text-zinc-950 dark:text-white">{fmt(s.value)}</span>
                {conv !== null && <span className="ml-2 text-zinc-500">{Math.round(conv * 100)}%</span>}
              </span>
            </div>
            <div className="h-2 w-full overflow-hidden rounded-full bg-zinc-200 dark:bg-white/[0.06]">
              <div
                className="h-full rounded-full bg-zinc-950 dark:bg-white"
                style={{ width: `${(s.value / top) * 100}%`, opacity: 1 - i * 0.15 }}
              />
            </div>
          </div>
        );
      })}
    </div>
  );
}

/* Change vs previous window, e.g. "+12%". */
export function Delta({ now, prev }: { now: number; prev: number }) {
  if (!prev && !now) return null;
  if (!prev) return <span className="text-[12px] font-medium text-[#30A46C]">new</span>;
  const pct = ((now - prev) / prev) * 100;
  const up = pct >= 0;
  return (
    <span className={`text-[12px] font-medium tabular-nums ${up ? "text-[#30A46C]" : "text-[#E5484D]"}`}>
      {up ? "↑" : "↓"} {Math.abs(pct).toFixed(pct !== 0 && Math.abs(pct) < 10 ? 1 : 0)}%
    </span>
  );
}
