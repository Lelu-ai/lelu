"use client";

import Link from "next/link";
import { useState } from "react";
import { Badge } from "@/components/Badge";
import { confidenceText, EventFacts, Explanation } from "@/components/app/EventDetail";
import { cardCls, Panel, TimeAgo } from "@/components/app/kit";
import type { DashboardEvent } from "@/lib/activity";
import { toDecision } from "@/components/Badge";
import { DECISION_COLOR, ui } from "@/lib/ui";
import { cn } from "@/lib/utils";

/** The steps one call went through. Every value shown was recorded with the event. */
function Steps({ event }: { event: DashboardEvent }) {
  const color = DECISION_COLOR[toDecision(event.decision) ?? "deny"];
  const steps: { title: string; body: React.ReactNode; color?: string }[] = !event.isCall ? [{ title: "Recorded", body: event.reason, color }] : [
    { title: "Agent asked", body: <><span className="text-zinc-950 dark:text-white">{event.actor}</span> asked to run <code className="font-mono text-zinc-950 dark:text-white">{event.action}</code>{event.keyName && <> with the key {event.keyName}</>}.</> },
    { title: "Lelu checked", body: <>Answered in {event.latencyMs} ms. Model confidence: {confidenceText(event.confidence).toLowerCase()}.</> },
    { title: "Decision", body: event.reason || "No reason was recorded.", color },
  ];
  return (
    <ol>
      {steps.map((s, i) => (
        <li key={s.title} className="relative flex gap-3.5 pb-5 last:pb-0">
          {i < steps.length - 1 && <span aria-hidden className="absolute bottom-0 left-[5px] top-4 w-px bg-zinc-200 dark:bg-white/[0.1]" />}
          <span aria-hidden className={cn("relative mt-1 h-[11px] w-[11px] shrink-0 rounded-full", !s.color && "border-2 border-zinc-400 bg-white dark:border-zinc-500 dark:bg-[#0D0E13]")} style={s.color ? { background: s.color } : undefined} />
          <div className="min-w-0">
            <p className="text-[13.5px] font-medium text-zinc-950 dark:text-white">{s.title}</p>
            <p className="mt-0.5 break-words text-[13px] leading-relaxed text-zinc-600 dark:text-zinc-400">{s.body}</p>
          </div>
        </li>
      ))}
    </ol>
  );
}

export function TraceView({ events, nearby }: { events: DashboardEvent[]; nearby: DashboardEvent[] }) {
  const [at, setAt] = useState(events.length - 1);
  const event = events[at];
  return (
    <>
      {events.length > 1 && (
        <div role="group" aria-label="Decisions in this trace" className="mb-4 flex flex-wrap gap-2">
          {events.map((e, i) => (
            <button key={e.id} type="button" aria-pressed={i === at} onClick={() => setAt(i)} className={cn(cardCls, "flex items-center gap-2.5 px-3 py-2 text-[13px]", i === at && "border-zinc-950 dark:border-white/50")}>
              <span className="font-mono text-zinc-950 dark:text-white">{e.action}</span><Badge decision={e.decision} />
            </button>
          ))}
        </div>
      )}
      <div className="grid items-start gap-4 lg:grid-cols-5">
        <div className="space-y-4 lg:col-span-3">
          <Panel><Explanation event={event} /></Panel>
          <Panel title="What happened"><Steps event={event} /></Panel>
          {nearby.length > 0 && (
            <Panel flush title="Same agent, within five minutes">
              <ul className={cn("divide-y", ui.divide)}>
                {nearby.map((e) => (
                  <li key={e.id}>
                    <Link href={`/traces/${encodeURIComponent(e.traceId)}`} className="flex items-center gap-3 px-5 py-2.5 text-[13px] transition-colors hover:bg-zinc-50 dark:hover:bg-white/[0.02]">
                      <span className="min-w-0 flex-1 truncate font-mono text-zinc-800 dark:text-zinc-200">{e.action}</span><Badge decision={e.decision} /><TimeAgo at={e.createdAt} className="w-14 text-right text-[12px] text-zinc-500" />
                    </Link>
                  </li>
                ))}
              </ul>
            </Panel>
          )}
        </div>
        <Panel title="Record" className="lg:col-span-2"><EventFacts event={event} /></Panel>
      </div>
    </>
  );
}
