"use client";

import { useState } from "react";
import { DECISION_COLOR } from "@/lib/ui";
import { cn } from "@/lib/utils";
import type { ActivityBucket, Counts } from "@/lib/activity";

/* Stack order matters: with red beside green, red-green colour-blind readers
   can't tell allowed from denied. Compute and review sit between them. */
export const SERIES = [
  { key: "allowed", label: "Allowed", filter: "allowed", color: DECISION_COLOR.allow },
  { key: "compute", label: "Redirected", filter: "compute", color: DECISION_COLOR.compute },
  { key: "humanReview", label: "Needs review", filter: "human_review", color: DECISION_COLOR.human_review },
  { key: "denied", label: "Denied", filter: "denied", color: DECISION_COLOR.deny },
] as const;

export const sum = (c: Counts) => c.allowed + c.denied + c.humanReview + c.compute;
export const fmt = (n: number) => n.toLocaleString();
export const percent = (n: number, of: number) => (of ? `${Math.round((n / of) * 100)}%` : "0%");

/** A round axis maximum at or above n. */
function niceMax(n: number) {
  if (n <= 4) return 4;
  const p = 10 ** Math.floor(Math.log10(n));
  return ([1, 2, 4, 5, 8, 10].find((m) => m * p >= n) ?? 10) * p;
}

function bucketLabel(t: number, ms: number, long = false) {
  const d = new Date(t);
  if (ms >= 86_400_000) return d.toLocaleDateString(undefined, { month: "short", day: "numeric", timeZone: "UTC" });
  const time = d.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
  if (ms < 21_600_000 && !long) return time;
  const day = d.toLocaleDateString(undefined, { month: "short", day: "numeric" });
  return long ? `${day}, ${time}` : day;
}

export function DecisionTimeline({ buckets, bucketMs, height = 236 }: { buckets: ActivityBucket[]; bucketMs: number; height?: number }) {
  const [at, setAt] = useState<number | null>(null);
  const max = niceMax(Math.max(...buckets.map(sum), 0));
  // Six-hour buckets are labelled once a day, so the dates never skip.
  const every = bucketMs === 21_600_000 ? 4 : Math.max(1, Math.ceil(buckets.length / 6));
  const cur = at === null ? null : buckets[at];

  return (
    <div>
      <div className="flex gap-3">
        <div aria-hidden className="flex w-7 shrink-0 flex-col justify-between text-right text-[11px] tabular-nums leading-none text-zinc-500" style={{ height }}>
          <span>{fmt(max)}</span><span>{fmt(max / 2)}</span><span>0</span>
        </div>
        <div
          tabIndex={0}
          role="group"
          aria-label="Decisions over time. Use the left and right arrow keys to read each period."
          onMouseLeave={() => setAt(null)}
          onBlur={() => setAt(null)}
          onKeyDown={(e) => {
            const step = e.key === "ArrowRight" ? 1 : e.key === "ArrowLeft" ? -1 : 0;
            if (!step) return;
            e.preventDefault();
            setAt((n) => Math.min(buckets.length - 1, Math.max(0, n === null ? buckets.length - 1 : n + step)));
          }}
          className="relative flex min-w-0 flex-1 items-end gap-[2px] rounded outline-none focus-visible:ring-2 focus-visible:ring-zinc-400"
          style={{ height }}
        >
          {[0, 50, 100].map((g) => <div key={g} aria-hidden className="absolute inset-x-0 border-t border-zinc-200 dark:border-white/[0.06]" style={{ bottom: `${g}%` }} />)}
          {buckets.map((b, i) => {
            const total = sum(b);
            return (
              <div key={b.t} onMouseEnter={() => setAt(i)} className="relative flex h-full flex-1 items-end justify-center">
                {at === i && <div aria-hidden className="absolute inset-0 rounded-sm bg-zinc-950/[0.05] dark:bg-white/[0.05]" />}
                <div className="relative flex w-full max-w-[22px] flex-col-reverse gap-[2px] overflow-hidden rounded-t-[4px]" style={{ height: `${(total / max) * 100}%` }}>
                  {SERIES.map((s) => b[s.key] > 0 && <div key={s.key} className="min-h-[2px]" style={{ flexGrow: b[s.key], flexBasis: 0, background: s.color }} />)}
                </div>
              </div>
            );
          })}
          {cur && at !== null && (
            <div
              role="status"
              className="pointer-events-none absolute top-1 z-10 w-44 rounded-lg border border-zinc-200 bg-white px-3 py-2 text-[12px] shadow-xl dark:border-white/[0.1] dark:bg-[#16171D]"
              style={at < buckets.length / 2 ? { left: `calc(${((at + 1) / buckets.length) * 100}% + 6px)` } : { right: `calc(${(1 - at / buckets.length) * 100}% + 6px)` }}
            >
              <p className="mb-1 font-medium text-zinc-950 dark:text-white">{bucketLabel(cur.t, bucketMs, bucketMs < 86_400_000)}</p>
              {SERIES.map((s) => (
                <p key={s.key} className="flex items-center gap-2 text-zinc-600 dark:text-zinc-400">
                  <span className="h-2 w-2 rounded-[2px]" style={{ background: s.color }} />{s.label}
                  <span className="ml-auto tabular-nums text-zinc-950 dark:text-white">{fmt(cur[s.key])}</span>
                </p>
              ))}
            </div>
          )}
        </div>
      </div>
      <div aria-hidden className="ml-10 mt-2 flex text-[11px] text-zinc-500">
        {buckets.map((b, i) => <span key={b.t} className="flex w-0 flex-1 justify-center whitespace-nowrap">{i % every === 0 && i < buckets.length - 1 && <span className={cn((i / every) % 2 === 1 && "hidden sm:inline")}>{bucketLabel(b.t, bucketMs)}</span>}</span>)}
      </div>
    </div>
  );
}

/** One row's decision mix as a proportion bar. The numbers sit in its tooltip and label. */
export function Mix({ counts, className }: { counts: Counts; className?: string }) {
  const text = SERIES.filter((s) => counts[s.key]).map((s) => `${s.label} ${fmt(counts[s.key])}`).join(", ") || "No calls";
  return (
    <div role="img" aria-label={text} title={text} className={cn("flex h-1.5 w-full gap-[2px] overflow-hidden rounded-full", !sum(counts) && "bg-zinc-200 dark:bg-white/[0.06]", className)}>
      {SERIES.map((s) => counts[s.key] > 0 && <div key={s.key} style={{ flexGrow: counts[s.key], flexBasis: 0, background: s.color }} />)}
    </div>
  );
}
