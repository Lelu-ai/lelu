"use client";

import { useState } from "react";
import Link from "next/link";
import { ArrowRight, Check, Plus } from "lucide-react";
import PlanCard from "@/components/billing/PlanCard";
import { Badge } from "@/components/Badge";
import { ALERT_COLOR } from "@/components/app/AppShell";
import { DecisionTimeline, fmt, Mix, percent, SERIES } from "@/components/app/charts";
import { EventDetail } from "@/components/app/EventDetail";
import { cardCls, Drawer, EmptyState, ErrorState, linkCls, Page, PageHeader, Panel, Segmented, Skeleton, SkeletonRows, TimeAgo, useApi } from "@/components/app/kit";
import type { ActivityResponse, DashboardEvent } from "@/lib/activity";
import type { RangeId } from "@/lib/activity-query";
import { type Alert, KIND_INFO } from "@/lib/decision-explain";
import { ui } from "@/lib/ui";
import { cn } from "@/lib/utils";

const RANGE_OPTIONS = [
  { value: "1h", label: "1h" },
  { value: "24h", label: "24h" },
  { value: "7d", label: "7d" },
  { value: "30d", label: "30d" },
] as const;

function Change({ now, prev, unit = "" }: { now: number; prev: number | null; unit?: string }) {
  if (prev === null) return null;
  const diff = now - prev;
  return <span className="text-[12px] tabular-nums text-zinc-500">{diff === 0 ? "No change" : `${diff > 0 ? "+" : "−"}${fmt(Math.abs(diff))}${unit} vs previous`}</span>;
}

function Stat({ label, value, note, href, color }: { label: string; value: string; note: React.ReactNode; href?: string; color?: string }) {
  const body = (
    <>
      <p className="flex items-center gap-2 text-[13px] text-zinc-600 dark:text-zinc-400">
        {color && <span aria-hidden className="h-2 w-2 rounded-[2px]" style={{ background: color }} />}
        {label}
      </p>
      <p className="mt-1.5 text-[26px] font-semibold leading-none tracking-[-0.02em] tabular-nums text-zinc-950 dark:text-white">{value}</p>
      <div className="mt-2 min-h-[18px] text-[12px] text-zinc-500">{note}</div>
    </>
  );
  const cls = "block px-4 py-4 sm:px-5";
  return href ? <Link href={href} className={cn(cls, "transition-colors hover:bg-zinc-50 dark:hover:bg-white/[0.02]")}>{body}</Link> : <div className={cls}>{body}</div>;
}

/** Shown until the account has made its first call. Each step ticks itself off. */
function GettingStarted({ hasKey }: { hasKey: boolean }) {
  const steps = [
    { done: hasKey, title: "Create an API key", body: "Your agents use it to call Lelu.", href: "/api-key?new=1", cta: "Create key" },
    { done: false, title: "Connect an agent", body: "Add one call before each tool runs, in TypeScript, Python or plain HTTP.", href: "/connect", cta: "Connect" },
    { done: false, title: "See the first decision", body: "It shows up here seconds after your agent makes it.", href: "/audit", cta: "Open activity" },
  ];
  const current = steps.findIndex((s) => !s.done);
  return (
    <Panel title="Get your first decision" className="mb-4">
      <ol className="space-y-1">
        {steps.map((s, i) => (
          <li key={s.title} className={cn("flex items-center gap-3.5 rounded-lg px-3 py-3", i === current && "bg-zinc-100 dark:bg-white/[0.04]")}>
            <span className={cn("flex h-6 w-6 shrink-0 items-center justify-center rounded-full border text-[12px]", s.done ? "border-transparent bg-[#30A46C] text-white" : "border-zinc-300 text-zinc-500 dark:border-white/[0.16]")}>
              {s.done ? <Check className="h-3.5 w-3.5" aria-label="Done" /> : i + 1}
            </span>
            <div className="min-w-0 flex-1">
              <p className={cn("text-[14px] font-medium", s.done ? "text-zinc-500" : "text-zinc-950 dark:text-white")}>{s.title}</p>
              <p className="text-[13px] text-zinc-600 dark:text-zinc-400">{s.body}</p>
            </div>
            {!s.done && <Link href={s.href} className={cn(i === current ? ui.btnPrimary : ui.btnSecondary, "h-8 shrink-0 px-3 text-[13px]")}>{s.cta}</Link>}
          </li>
        ))}
      </ol>
    </Panel>
  );
}

export default function DashboardPage() {
  const [range, setRange] = useState<RangeId>("7d");
  const [selected, setSelected] = useState<DashboardEvent | null>(null);
  const activity = useApi<ActivityResponse>(`/api/dashboard/activity?range=${range}`, 30_000);
  const live = useApi<{ events: DashboardEvent[] }>("/api/dashboard/events?calls=1&limit=8", 5_000);
  const alerts = useApi<{ alerts: Alert[] }>("/api/dashboard/alerts", 60_000);
  const keys = useApi<{ keys: { revoked: boolean }[] }>("/api/dashboard/keys");

  const a = activity.data;
  const t = a?.totals;
  const prev = a?.previous ?? null;
  const neverCalled = live.data?.events.length === 0;
  const urgent = (alerts.data?.alerts ?? []).filter((x) => x.severity !== "info");
  const topKind = Math.max(1, ...(a?.kinds.map((k) => k.count) ?? []));

  return (
    <Page>
      <PageHeader title="Overview" sub="What your agents asked to do, and what Lelu decided.">
        <Segmented label="Time range" value={range} options={RANGE_OPTIONS} onChange={setRange} />
        <Link href="/api-key?new=1" className={cn(ui.btnPrimary, "h-8 px-3 text-[13px]")}><Plus className="h-3.5 w-3.5" /> New API key</Link>
      </PageHeader>

      {neverCalled && keys.data && <GettingStarted hasKey={keys.data.keys.some((k) => !k.revoked)} />}

      {urgent.length > 0 && (
        <ul className={cn(cardCls, "mb-4 divide-y overflow-hidden", ui.divide)}>
          {urgent.map((x) => (
            <li key={x.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-3 sm:px-5">
              <span aria-hidden className="h-2 w-2 shrink-0 rounded-full" style={{ background: ALERT_COLOR[x.severity] }} />
              <p className="min-w-0 flex-1 text-[13.5px] text-zinc-600 dark:text-zinc-400"><span className="font-medium text-zinc-950 dark:text-white">{x.title}.</span> {x.body}</p>
              <Link href={x.href} className={cn(linkCls, "inline-flex items-center gap-1 font-medium")}>{x.action} <ArrowRight className="h-3 w-3" /></Link>
            </li>
          ))}
        </ul>
      )}

      {activity.error && !a ? (
        <Panel className="mb-4"><ErrorState message={activity.error} onRetry={activity.reload} /></Panel>
      ) : (
        <div className={cn("transition-opacity", activity.stale && "opacity-60")} aria-busy={activity.stale || activity.loading}>
          <section aria-label="Summary" className={cn(cardCls, "mb-4 overflow-hidden")}>
            {t && a ? (
              <div className="-mb-px -mr-px grid grid-cols-2 lg:grid-cols-5 [&>*]:border-b [&>*]:border-r [&>*]:border-zinc-200 dark:[&>*]:border-white/[0.06] [&>*:last-child]:col-span-2 lg:[&>*:last-child]:col-span-1">
                <Stat label="Decisions" value={fmt(t.total)} href={`/audit?range=${range}`} note={<Change now={t.total} prev={prev && prev.total} />} />
                {[SERIES[0], SERIES[3], SERIES[2]].map((s) => (
                  <Stat key={s.key} label={s.label} color={s.color} value={percent(t[s.key], t.total)} href={`/audit?range=${range}&decision=${s.filter}`} note={`${fmt(t[s.key])} ${t[s.key] === 1 ? "call" : "calls"}`} />
                ))}
                <Stat label="Decision time" value={a.latency.p50 === null ? "No data" : `${Math.round(a.latency.p50)} ms`} note={a.latency.p95 === null ? "Median" : `Median. 95% within ${Math.round(a.latency.p95)} ms`} />
              </div>
            ) : (
              <div className="grid grid-cols-2 gap-6 p-5 lg:grid-cols-5">{Array.from({ length: 5 }, (_, i) => <Skeleton key={i} className="h-[72px]" />)}</div>
            )}
          </section>

          <div className="mb-4 grid gap-4 lg:grid-cols-3">
            <Panel title="Decisions over time" className="lg:col-span-2" right={activity.error ? <span className="text-[12px] text-zinc-500">Update failed, showing older data</span> : null}>
              {a && t ? (
                <>
                  <DecisionTimeline buckets={a.buckets} bucketMs={a.bucketMs} />
                  <ul className="mt-4 flex flex-wrap gap-x-5 gap-y-1.5 text-[12.5px] text-zinc-600 dark:text-zinc-400">
                    {SERIES.map((s) => (
                      <li key={s.key} className="flex items-center gap-2"><span aria-hidden className="h-2 w-2 rounded-[2px]" style={{ background: s.color }} />{s.label} <span className="tabular-nums text-zinc-950 dark:text-white">{fmt(t[s.key])}</span></li>
                    ))}
                  </ul>
                </>
              ) : <Skeleton className="h-[240px]" />}
            </Panel>
            <Panel title="Why calls were stopped">
              {!a ? <Skeleton className="h-[240px]" /> : a.kinds.length === 0 ? (
                <p className="py-10 text-center text-[13px] text-zinc-600 dark:text-zinc-400">{t?.total ? "Every call in this period was allowed." : "No calls in this period."}</p>
              ) : (
                <ul className="space-y-3.5">
                  {a.kinds.slice(0, 7).map((k) => (
                    <li key={k.kind}>
                      <div className="mb-1 flex justify-between gap-3 text-[13px]"><span className="text-zinc-700 dark:text-zinc-300">{KIND_INFO[k.kind].label}</span><span className="tabular-nums text-zinc-950 dark:text-white">{fmt(k.count)}</span></div>
                      <div className="h-1.5 rounded-full bg-zinc-100 dark:bg-white/[0.05]"><div className="h-full rounded-full bg-zinc-500 dark:bg-zinc-400" style={{ width: `${(k.count / topKind) * 100}%` }} /></div>
                    </li>
                  ))}
                </ul>
              )}
            </Panel>
          </div>
        </div>
      )}

      <div className="mb-4 grid gap-4 lg:grid-cols-3">
        <Panel
          flush
          className="lg:col-span-2"
          title="Latest decisions"
          right={<Link href="/audit" className={linkCls}>View all</Link>}
        >
          {live.loading ? <SkeletonRows /> : live.error && !live.data ? <ErrorState message={live.error} onRetry={live.reload} /> : neverCalled ? (
            <EmptyState title="No calls yet" body="Decisions appear here as your agents make calls." />
          ) : (
            <ul className={cn("divide-y", ui.divide)}>
              {live.data?.events.map((e) => (
                <li key={e.id}>
                  <button type="button" onClick={() => setSelected(e)} className="flex w-full items-center gap-3 px-4 py-2.5 text-left transition-colors hover:bg-zinc-50 sm:px-5 dark:hover:bg-white/[0.02]">
                    <span className="min-w-0 flex-1">
                      <span className="block truncate font-mono text-[13px] text-zinc-950 dark:text-white">{e.action}</span>
                      <span className="block truncate text-[12px] text-zinc-500">{e.actor}</span>
                    </span>
                    <Badge decision={e.decision} />
                    <TimeAgo at={e.createdAt} className="w-14 text-right text-[12px] text-zinc-500" />
                  </button>
                </li>
              ))}
            </ul>
          )}
        </Panel>
        <Panel title="Busiest tools" flush>
          {!a ? <SkeletonRows /> : a.actions.length === 0 ? <EmptyState title="No tools yet" /> : (
            <ul className={cn("divide-y", ui.divide)}>
              {a.actions.slice(0, 7).map((x) => (
                <li key={x.action}>
                  <Link href={`/audit?action=${encodeURIComponent(x.action)}&range=${range}`} className="block px-4 py-2.5 transition-colors hover:bg-zinc-50 sm:px-5 dark:hover:bg-white/[0.02]">
                    <span className="mb-2 flex justify-between gap-3 text-[13px]"><span className="truncate font-mono text-zinc-800 dark:text-zinc-200">{x.action}</span><span className="tabular-nums text-zinc-500">{fmt(x.total)}</span></span>
                    <Mix counts={x} />
                  </Link>
                </li>
              ))}
            </ul>
          )}
        </Panel>
      </div>

      <PlanCard />

      <Drawer open={!!selected} onClose={() => setSelected(null)} title="Decision">{selected && <EventDetail event={selected} />}</Drawer>
    </Page>
  );
}
