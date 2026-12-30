"use client";

import Link from "next/link";
import { ArrowRight } from "lucide-react";
import { Badge } from "@/components/Badge";
import { CopyButton, linkCls, Skeleton } from "@/components/app/kit";
import type { DashboardEvent } from "@/lib/activity";
import { useReviewQueue } from "@/components/app/review-queue";
import { classifyDecision, confidenceThreshold, KIND_INFO } from "@/lib/decision-explain";
import { DECISION_COLOR, ui } from "@/lib/ui";
import { cn } from "@/lib/utils";

/** The engine records 0 when it stopped a call before scoring its confidence. */
export const confidenceText = (c: number) => (c > 0 ? `${Math.round(c * 100)}%` : "Not scored");

/** A redemption is logged under the API key's ID, so show the key's name when there is one. */
export const actorName = (e: DashboardEvent) => (!e.isCall && e.actor === e.keyId && e.keyName ? e.keyName : e.actor);

function Confidence({ event }: { event: DashboardEvent }) {
  const threshold = confidenceThreshold(event.reason);
  if (!(event.confidence > 0)) return <span className="text-zinc-500">Not scored</span>;
  return (
    <div>
      <div className="relative h-1.5 w-full rounded-full bg-zinc-200 dark:bg-white/[0.08]">
        <div className="h-full rounded-full bg-zinc-950 dark:bg-white" style={{ width: `${event.confidence * 100}%` }} />
        {threshold !== null && <span aria-hidden className="absolute -top-1 h-3.5 w-0.5 rounded" style={{ left: `${threshold * 100}%`, background: DECISION_COLOR.human_review }} />}
      </div>
      <p className="mt-1.5 tabular-nums">{confidenceText(event.confidence)}{threshold !== null && <span className="text-zinc-500">, needed {Math.round(threshold * 100)}%</span>}</p>
    </div>
  );
}

function Row({ label, children, copy }: { label: string; children: React.ReactNode; copy?: string }) {
  return (
    <div className="grid grid-cols-[104px_1fr] items-start gap-3 py-2 text-[13px]">
      <dt className="text-zinc-500">{label}</dt>
      <dd className="flex min-w-0 items-start justify-between gap-1 text-zinc-800 dark:text-zinc-200">
        <span className="min-w-0 flex-1 break-words">{children}</span>
        {copy && <CopyButton text={copy} label={`Copy ${label.toLowerCase()}`} className="-my-1" />}
      </dd>
    </div>
  );
}

/** Why the call got this decision, and what to do about it. */
export function Explanation({ event }: { event: DashboardEvent }) {
  const kind = classifyDecision(event.decision, event.reason);
  const info = KIND_INFO[kind];
  const queue = useReviewQueue();
  return (
    <div>
      <div className="flex flex-wrap items-center gap-2.5">
        <Badge decision={event.decision} size="md" />
        <h3 className="text-[15px] font-semibold text-zinc-950 dark:text-white">{info.label}</h3>
      </div>
      <p className="mt-3 text-[14px] leading-relaxed text-zinc-700 dark:text-zinc-300">{info.what}</p>
      <div className={cn(ui.inset, "mt-4 px-4 py-3")}>
        <p className="text-[13px] font-medium text-zinc-950 dark:text-white">What to do</p>
        <p className="mt-1 text-[13px] leading-relaxed text-zinc-600 dark:text-zinc-400">{info.next}{event.decision === "human_review" && queue?.enabled === false && " The review queue is not turned on here."}</p>
        <p className="mt-2 flex flex-wrap gap-x-4">
          {event.decision === "human_review" && queue?.enabled && <Link href="/reviews" className={cn(linkCls, "inline-flex items-center gap-1")}>Open the review queue <ArrowRight className="h-3 w-3" /></Link>}
          <Link href={info.docs} className={cn(linkCls, "inline-flex items-center gap-1")}>Read the docs <ArrowRight className="h-3 w-3" /></Link>
        </p>
      </div>
    </div>
  );
}

/** Who vouches for the confidence number. Same wording as the audit docs. */
function confidenceSource(e: DashboardEvent): string | null {
  if (e.providerSignalPresent) return "Provider log-probs. Lelu checks the signal's shape, not that the provider produced it.";
  if (e.confidenceSource === "consistency") return "Consistency across samples or a verifier. Lower assurance, so it is held to stricter thresholds.";
  if (e.confidenceSource === "none" || e.decisionPath?.confidence_source === "missing") return "None was sent.";
  if (e.decisionPath?.confidence_source === "provider_signal") return "Provider log-probs. Lelu checks the signal's shape, not that the provider produced it.";
  if (e.decisionPath?.confidence_source === "self_reported") return "Reported by the agent itself.";
  return e.providerSignalPresent === false ? "Reported by the agent itself." : null;
}

export function EventFacts({ event }: { event: DashboardEvent }) {
  const dp = event.decisionPath;
  return (
    <dl className={cn("divide-y", ui.divide)}>
      <Row label={event.isCall ? "Agent" : "By"}>{actorName(event)}</Row>
      <Row label="Action" copy={event.action}><code className="font-mono">{event.action}</code></Row>
      <Row label="Engine reason">{event.reason || "None given"}</Row>
      {dp?.matched_rule && <Row label="Matched rule"><code className="font-mono text-[12px]">{dp.matched_rule}</code></Row>}
      {dp?.missing_signal_mode && <Row label="Missing-signal"><code className="font-mono text-[12px]">{dp.missing_signal_mode}</code></Row>}
      {dp?.checks && dp.checks.length > 0 && (
        <Row label="Checks">
          <span className="flex flex-wrap gap-1.5">
            {dp.checks.map((c) => (
              <code key={c} className="rounded bg-zinc-100 px-1.5 py-0.5 font-mono text-[11.5px] text-zinc-700 dark:bg-white/[0.08] dark:text-zinc-300">{c}</code>
            ))}
          </span>
        </Row>
      )}
      {event.isCall && <Row label="Confidence"><Confidence event={event} /></Row>}
      {event.isCall && confidenceSource(event) && <Row label="Source">{confidenceSource(event)}</Row>}
      {event.trustTier && <Row label="Trust tier"><code className="font-mono text-[12px]">{event.trustTier}</code></Row>}
      {event.isCall && <Row label="Latency"><span className="tabular-nums">{event.latencyMs} ms</span></Row>}
      {(event.isCall || event.keyId) && <Row label={event.isCall ? "API key" : "Key"}>{event.keyName ?? event.keyId ?? "Unknown"}</Row>}
      <Row label="Time">{new Date(event.createdAt).toLocaleString()}</Row>
      <Row label="Trace ID" copy={event.traceId}><code className="break-all font-mono text-[12px]">{event.traceId}</code></Row>
      {event.inputHash !== null || event.seq !== null ? <Row label="Log record">{event.seq === null ? "Recorded before the hash chain existed" : <>No. {event.seq.toLocaleString()} in your chain, {event.kid ? "signed" : "not signed"}</>}</Row> : null}
      {event.inputHash && <Row label="Input hash" copy={event.inputHash}><code className="break-all font-mono text-[12px] text-zinc-500">{event.inputHash}</code></Row>}
      {event.outputHash && <Row label="Output hash" copy={event.outputHash}><code className="break-all font-mono text-[12px] text-zinc-500">{event.outputHash}</code></Row>}
      {event.policyDigest && <Row label="Policy digest" copy={event.policyDigest}><code className="break-all font-mono text-[12px] text-zinc-500">{event.policyDigest}</code></Row>}
    </dl>
  );
}

export function EventDetail({ event }: { event: DashboardEvent }) {
  return (
    <div className="space-y-6 p-5">
      <Explanation event={event} />
      <EventFacts event={event} />
      <div className="flex flex-wrap gap-2">
        <Link href={`/traces/${encodeURIComponent(event.traceId)}`} className={cn(ui.btnPrimary, "h-9 text-[13px]")}>Open trace</Link>
        {event.isCall && <Link href={`/policies?tool=${encodeURIComponent(event.action)}`} className={cn(ui.btnSecondary, "h-9 text-[13px]")}>Write a rule for this</Link>}
        <Link href={`/audit?actor=${encodeURIComponent(event.actor)}`} className={cn(ui.btnGhost, "text-[13px]")}>{event.isCall ? "All calls by this agent" : "Everything by them"}</Link>
      </div>
    </div>
  );
}

export const EventDetailSkeleton = () => <div className="space-y-4 p-5"><Skeleton className="h-6 w-40" /><Skeleton className="h-24" /><Skeleton className="h-64" /></div>;
