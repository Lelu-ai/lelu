"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { usePathname, useRouter, useSearchParams } from "next/navigation";
import Link from "next/link";
import { Download, FileCheck2, Pause, Play, Search, X } from "lucide-react";
import { Badge } from "@/components/Badge";
import { SERIES } from "@/components/app/charts";
import { actorName, confidenceText, EventDetail } from "@/components/app/EventDetail";
import { api, btnSm, cardCls, Drawer, EmptyState, ErrorState, errorMessage, Page, PageHeader, Segmented, SkeletonRows, TimeAgo, useToast } from "@/components/app/kit";
import type { DashboardEvent } from "@/lib/activity";
import { classifyDecision, KIND_INFO } from "@/lib/decision-explain";
import { DECISION_COLOR, ui } from "@/lib/ui";
import { cn } from "@/lib/utils";

type EventPage = { events: DashboardEvent[]; nextCursor: string | null };
const FILTERS = ["q", "decision", "range", "actor", "action", "key"] as const;
type Filter = (typeof FILTERS)[number];
const LIVE_MS = 4_000;

/** What the server knows about this account's hash-chained log. */
export interface LogIntegrity {
  /** Signing key ID; null when this deployment doesn't sign events. */
  kid: string | null;
  /** First day of the account's chain; null before its first chained event. */
  startedAt: string | null;
}

export function ActivityView({ log }: { log: LogIntegrity }) {
  const params = useSearchParams();
  const router = useRouter();
  const pathname = usePathname();
  const toast = useToast();

  // The URL holds the filters, so a view can be shared and survives a reload.
  const query = useMemo(() => {
    const p = new URLSearchParams();
    for (const f of FILTERS) { const v = params.get(f); if (v) p.set(f, v); }
    return p.toString();
  }, [params]);
  const get = (f: Filter) => params.get(f) ?? "";
  function set(f: Filter, value: string) {
    const p = new URLSearchParams(query);
    if (value) p.set(f, value); else p.delete(f);
    router.replace(p.size ? `${pathname}?${p}` : pathname, { scroll: false });
  }

  const [text, setText] = useState(get("q"));
  const urlQ = get("q");
  useEffect(() => setText(urlQ), [urlQ]);
  useEffect(() => {
    if (text.trim() === urlQ) return;
    const t = setTimeout(() => set("q", text.trim()), 300);
    return () => clearTimeout(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [text]);

  const [events, setEvents] = useState<DashboardEvent[] | null>(null);
  const [cursor, setCursor] = useState<string | null>(null);
  const [error, setError] = useState("");
  const [live, setLive] = useState(true);
  const [liveError, setLiveError] = useState(false);
  const [busy, setBusy] = useState<"more" | "export" | null>(null);
  const [fresh, setFresh] = useState<ReadonlySet<string>>(new Set());
  const [selected, setSelected] = useState<DashboardEvent | null>(null);
  const [attempt, setAttempt] = useState(0);
  const known = useRef<Set<string>>(new Set());
  const activeQuery = useRef(query);
  activeQuery.current = query;

  useEffect(() => {
    let on = true;
    setEvents(null);
    setError("");
    setFresh(new Set());
    api<EventPage>(`/api/dashboard/events?${query}`)
      .then((d) => {
        if (!on) return;
        known.current = new Set(d.events.map((e) => e.id));
        setEvents(d.events);
        setCursor(d.nextCursor);
      })
      .catch((err) => on && setError(errorMessage(err)));
    return () => { on = false; };
  }, [query, attempt]);

  // Live tail: fetch the first page again and put unseen events on top.
  const ready = events !== null;
  useEffect(() => {
    if (!live || !ready) return;
    let on = true;
    const t = setInterval(async () => {
      if (document.hidden) return;
      try {
        const d = await api<EventPage>(`/api/dashboard/events?${query}`);
        if (!on) return;
        setLiveError(false);
        const added = d.events.filter((e) => !known.current.has(e.id));
        if (!added.length) return;
        // More arrived than one page holds: start over from the newest rather than hide a gap.
        const gap = added.length === d.events.length && d.nextCursor !== null;
        if (gap) known.current = new Set();
        for (const e of added) known.current.add(e.id);
        setFresh(new Set(added.map((e) => e.id)));
        setEvents((old) => (gap ? d.events : [...added, ...(old ?? [])]));
        if (gap) setCursor(d.nextCursor);
      } catch {
        if (on) setLiveError(true);
      }
    }, LIVE_MS);
    return () => { on = false; clearInterval(t); };
  }, [live, ready, query]);

  async function loadMore() {
    if (!cursor) return;
    setBusy("more");
    try {
      const p = new URLSearchParams(query);
      p.set("cursor", cursor);
      const d = await api<EventPage>(`/api/dashboard/events?${p}`);
      if (activeQuery.current !== query) return;
      const added = d.events.filter((e) => !known.current.has(e.id));
      for (const e of added) known.current.add(e.id);
      setEvents((old) => [...(old ?? []), ...added]);
      setCursor(d.nextCursor);
    } catch (err) {
      toast(errorMessage(err), "error");
    } finally {
      setBusy(null);
    }
  }

  async function exportCsv() {
    setBusy("export");
    try {
      const res = await fetch(`/api/dashboard/events/export?${query}`);
      if (!res.ok) throw new Error(((await res.json().catch(() => null)) as { error?: string } | null)?.error || "Export failed.");
      const url = URL.createObjectURL(await res.blob());
      const a = Object.assign(document.createElement("a"), { href: url, download: `lelu-activity-${new Date().toISOString().slice(0, 10)}.csv` });
      a.click();
      URL.revokeObjectURL(url);
      const n = Number(res.headers.get("X-Row-Count")).toLocaleString();
      toast(res.headers.get("X-Truncated") === "true" ? `Exported the newest ${n} events. Narrow the filters to get older ones.` : `Exported ${n} events`);
    } catch (err) {
      toast(errorMessage(err), "error");
    } finally {
      setBusy(null);
    }
  }

  const chips = (["actor", "action", "key"] as const).filter((f) => get(f));
  const filtered = query !== "";

  return (
    <Page>
      <PageHeader title="Activity" sub="Every authorization decision, newest first. Select one to see why it was made.">
        <button type="button" onClick={() => setLive((v) => !v)} aria-pressed={live} className={cn(ui.btnSecondary, btnSm)}>
          {live ? <><span className="relative flex h-2 w-2"><span className="absolute h-full w-full animate-ping rounded-full opacity-60 motion-reduce:hidden" style={{ background: liveError ? DECISION_COLOR.human_review : DECISION_COLOR.allow }} /><span className="h-2 w-2 rounded-full" style={{ background: liveError ? DECISION_COLOR.human_review : DECISION_COLOR.allow }} /></span>{liveError ? "Reconnecting" : "Live"} <Pause className="h-3 w-3" /></> : <><Play className="h-3 w-3" /> Resume</>}
        </button>
        <button type="button" onClick={exportCsv} disabled={busy === "export" || !events?.length} className={cn(ui.btnSecondary, btnSm)}><Download className="h-3.5 w-3.5" />{busy === "export" ? "Exporting…" : "Export CSV"}</button>
        <a href="/api/v1/audit/export" download className={cn(ui.btnSecondary, btnSm)} title="The full hash-chained log as JSON lines, for lelu-cli audit verify"><FileCheck2 className="h-3.5 w-3.5" />Export log (JSONL)</a>
      </PageHeader>

      <div className="mb-3 flex flex-col gap-2 xl:flex-row xl:items-center">
        <div className="relative flex-1">
          <Search aria-hidden className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-zinc-500" />
          <input type="search" value={text} maxLength={128} onChange={(e) => setText(e.target.value)} aria-label="Search activity" placeholder="Search by tool, agent, reason or trace ID" className={cn(ui.input, "h-9 pl-9 text-[13px]")} />
        </div>
        <div className="no-scrollbar -mx-4 flex gap-2 overflow-x-auto px-4 sm:mx-0 sm:px-0">
          <Segmented label="Decision" value={get("decision")} onChange={(v) => set("decision", v)} options={[{ value: "", label: "All" }, ...SERIES.map((s) => ({ value: s.filter as string, label: s.label }))]} />
          <Segmented label="Time range" value={get("range")} onChange={(v) => set("range", v)} options={[{ value: "1h", label: "1h" }, { value: "24h", label: "24h" }, { value: "7d", label: "7d" }, { value: "30d", label: "30d" }, { value: "", label: "Any time" }]} />
        </div>
      </div>

      {chips.length > 0 && (
        <div className="mb-3 flex flex-wrap gap-2">
          {chips.map((f) => (
            <button key={f} type="button" onClick={() => set(f, "")} aria-label={`Remove ${f} filter`} className="inline-flex h-7 max-w-full items-center gap-1.5 rounded-full border border-zinc-300 px-3 text-[12.5px] text-zinc-700 hover:bg-zinc-100 dark:border-white/[0.14] dark:text-zinc-300 dark:hover:bg-white/[0.06]">
              <span className="truncate">{f === "actor" ? "Agent" : f === "action" ? "Tool" : "API key"}: {f === "key" ? events?.[0]?.keyName ?? get(f) : get(f)}</span><X className="h-3 w-3 shrink-0" />
            </button>
          ))}
        </div>
      )}

      <div className={cn(cardCls, "overflow-hidden")}>
        {error ? <ErrorState message={error} onRetry={() => setAttempt((n) => n + 1)} /> : events === null ? <SkeletonRows rows={10} /> : events.length === 0 ? (
          filtered ? (
            <EmptyState title="Nothing matches these filters" body="Try a wider time range or a shorter search."><button type="button" onClick={() => router.replace(pathname, { scroll: false })} className={cn(ui.btnSecondary, btnSm)}>Clear filters</button></EmptyState>
          ) : (
            <EmptyState title="No decisions yet" body="Connect an agent and every call it makes will show up here."><Link href="/connect" className={cn(ui.btnPrimary, btnSm)}>Connect an agent</Link></EmptyState>
          )
        ) : (
          <table className="w-full table-fixed text-left text-[13px]">
            <thead className="border-b border-zinc-200 bg-zinc-50 text-[12px] text-zinc-500 dark:border-white/[0.06] dark:bg-white/[0.02]">
              <tr>
                <th className="px-4 py-2.5 font-medium sm:px-5">Tool and agent</th>
                <th className="w-[124px] px-2 py-2.5 font-medium sm:w-[136px]">Decision</th>
                <th className="hidden px-3 py-2.5 font-medium md:table-cell">Why</th>
                <th className="hidden w-[100px] px-3 py-2.5 font-medium lg:table-cell">Confidence</th>
                <th className="hidden w-[80px] px-3 py-2.5 text-right font-medium lg:table-cell">Latency</th>
                <th className="w-[76px] py-2.5 pl-2 pr-4 text-right font-medium sm:w-[96px] sm:pr-5">When</th>
              </tr>
            </thead>
            <tbody className={cn("divide-y", ui.divide)}>
              {events.map((e) => (
                <tr key={e.id} onClick={() => setSelected(e)} className={cn("cursor-pointer transition-colors hover:bg-zinc-50 dark:hover:bg-white/[0.03]", fresh.has(e.id) && "bg-zinc-100 animate-in fade-in-0 duration-700 motion-reduce:animate-none dark:bg-white/[0.04]")}>
                  <td className="px-4 py-2.5 sm:px-5">
                    <button type="button" onClick={(ev) => { ev.stopPropagation(); setSelected(e); }} className="block max-w-full truncate rounded text-left font-mono text-zinc-950 dark:text-white">{e.action}</button>
                    <span className="block truncate text-[12px] text-zinc-500">{actorName(e)}</span>
                  </td>
                  <td className="px-2 py-2.5"><Badge decision={e.decision} /></td>
                  <td className="hidden px-3 py-2.5 md:table-cell"><span className="block truncate text-zinc-600 dark:text-zinc-400" title={e.reason}>{KIND_INFO[classifyDecision(e.decision, e.reason)].label}</span></td>
                  <td className="hidden px-3 py-2.5 tabular-nums text-zinc-600 lg:table-cell dark:text-zinc-400">{e.isCall ? confidenceText(e.confidence) : ""}</td>
                  <td className="hidden px-3 py-2.5 text-right tabular-nums text-zinc-600 lg:table-cell dark:text-zinc-400">{e.isCall ? `${e.latencyMs} ms` : ""}</td>
                  <td className="py-2.5 pl-2 pr-4 text-right text-zinc-500 sm:pr-5"><TimeAgo at={e.createdAt} /></td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
        {events && cursor && !error && (
          <div className="border-t border-zinc-200 p-3 text-center dark:border-white/[0.06]"><button type="button" onClick={loadMore} disabled={busy === "more"} className={cn(ui.btnSecondary, btnSm)}>{busy === "more" ? "Loading…" : "Load older"}</button></div>
        )}
      </div>

      <details className="group mt-4 text-[13px] leading-relaxed text-zinc-600 dark:text-zinc-400">
        <summary className="w-fit cursor-pointer rounded text-zinc-700 dark:text-zinc-300">Can I prove this log wasn&apos;t changed?</summary>
        <div className="mt-2 max-w-[75ch] space-y-2">
          <p>Each event gets your account&apos;s next sequence number and the hash of the event before it, so a removed or reordered event shows as a gap or a broken link.</p>
          <p>{log.kid ? <>Each event is also signed (key <code className="break-all font-mono text-[12px]">{log.kid}</code>), so an edited event fails its signature. Export the log as JSONL and check it with <Link href="/docs/audit-trail#hosted" className="underline underline-offset-4 hover:text-zinc-950 dark:hover:text-white">lelu-cli audit verify</Link>.</> : "Events are not signed: this deployment has no usable audit signing key, so the chain can't show an event edited by someone who can rewrite the database."}</p>
          <p>{log.startedAt ? `Your chain started on ${log.startedAt}. Events from before then were recorded without one and are not in the JSONL export.` : "Events recorded before the chain existed have no sequence number and are not in the JSONL export."}</p>
        </div>
      </details>

      <Drawer open={!!selected} onClose={() => setSelected(null)} title="Decision">{selected && <EventDetail event={selected} />}</Drawer>
    </Page>
  );
}
