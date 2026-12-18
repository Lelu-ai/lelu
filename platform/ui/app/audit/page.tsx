import { listAuditEvents, getAuditStats, getAuditChainHead, type AuditEventRow } from "@/lib/audit";
import { signingStatus } from "@/lib/audit-chain";
import { getCurrentUser } from "@/lib/auth";
import { PLANS } from "@/lib/billing/plans";
import { getUserPlan } from "@/lib/quota";
import { AuditTable } from "@/components/AuditTable";
import { Badge } from "@/components/Badge";
import { DECISION_COLOR, ui } from "@/lib/ui";

export const dynamic = "force-dynamic";

function buildSparklinePoints(events: AuditEventRow[]): string {
  // Group events into 12 buckets by time (last hour)
  const now = Date.now();
  const bucketMs = 5 * 60 * 1000; // 5-min buckets
  const bucketCount = 12;
  const counts = new Array(bucketCount).fill(0);
  for (const e of events) {
    const age = now - new Date(e.created_at).getTime();
    const bucket = Math.floor(age / bucketMs);
    if (bucket >= 0 && bucket < bucketCount) counts[bucketCount - 1 - bucket]++;
  }
  const max = Math.max(...counts, 1);
  const width = 240;
  const height = 48;
  return counts
    .map((v, i) => {
      const x = (i / (bucketCount - 1)) * width;
      const y = height - (v / max) * height;
      return `${x.toFixed(1)},${y.toFixed(1)}`;
    })
    .join(" ");
}

function formatAgo(ts: string): string {
  const then = new Date(ts).getTime();
  const now = Date.now();
  const delta = Math.max(0, Math.floor((now - then) / 1000));
  if (delta < 60) return `${delta}s ago`;
  if (delta < 3600) return `${Math.floor(delta / 60)}m ago`;
  if (delta < 86400) return `${Math.floor(delta / 3600)}h ago`;
  return `${Math.floor(delta / 86400)}d ago`;
}

export default async function AuditPage({
  searchParams,
}: {
  searchParams: Promise<{ actor?: string; action?: string; decision?: string }>;
}) {
  const params = await searchParams;
  const user = await getCurrentUser();
  // Free shows its last 30 days of history; paid plans show all of it.
  const sinceDays = user ? PLANS[await getUserPlan(user.userId).catch(() => "free" as const)].auditRetentionDays : null;

  const [events, stats] = await Promise.all([
    listAuditEvents({
      userId: user?.userId,
      sinceDays,
      actor: params.actor,
      action: params.action,
      decision: params.decision,
      limit: 100,
    }).catch(() => []),
    getAuditStats(user?.userId, sinceDays).catch(() => ({ total: 0, allowed: 0, denied: 0, human_review: 0, compute: 0 })),
  ]);
  const chainHead = user ? await getAuditChainHead(user.userId).catch(() => null) : null;
  const signing = signingStatus();
  const chainStart = chainHead ? new Date(chainHead.started_at).toISOString().slice(0, 10) : null;

  const safeEvents = Array.isArray(events) ? events : [];
  const sparklinePoints = buildSparklinePoints(safeEvents);
  const total = stats.total;
  const allowed = stats.allowed;
  const denied = stats.denied;
  const review = stats.human_review;
  const compute = stats.compute ?? 0;
  const highRiskIncidents = safeEvents
    .filter((event) => event.decision === "denied" || event.decision === "human_review" || event.decision === "compute")
    .slice(0, 8);

  const pct = (n: number) => (total > 0 ? `${Math.round((n / total) * 100)}% of total` : "No events yet");
  const tiles = [
    { label: "Total events", value: total, sub: sinceDays ? `Last ${sinceDays} days` : "All time", color: null },
    { label: "Allowed", value: allowed, sub: pct(allowed), color: DECISION_COLOR.allow },
    { label: "Denied", value: denied, sub: pct(denied), color: DECISION_COLOR.deny },
    { label: "Human review", value: review, sub: pct(review), color: DECISION_COLOR.human_review },
  ];
  const searchIcon = (
    <svg
      width="15"
      height="15"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden
    >
      <circle cx="11" cy="11" r="8"></circle>
      <line x1="21" y1="21" x2="16.65" y2="16.65"></line>
    </svg>
  );

  return (
    <main className="mx-auto max-w-6xl px-5 py-10">
      <header className="mb-8 flex flex-col justify-between gap-4 sm:flex-row sm:items-end">
        <div>
          <h1 className="text-[28px] font-semibold tracking-tight text-zinc-950 dark:text-white">Audit log</h1>
          <p className="mt-1 max-w-3xl text-[14px] text-zinc-600 dark:text-zinc-400">
            Every authorization decision. Each event gets your account&apos;s next sequence number and the hash of the
            event before it, so a removed or reordered event shows as a gap or a broken link.{" "}
            {signing.signing === "enabled" ? (
              <>
                Each one is also signed (key <span className="font-mono">{signing.kid}</span>), so an edited event
                fails its signature. Export the log and check it yourself with{" "}
                <a href="/docs/audit-trail#hosted" className="underline underline-offset-2 hover:text-zinc-950 dark:hover:text-white">
                  lelu-cli audit verify
                </a>
                .
              </>
            ) : (
              <>
                Events are not signed: this deployment has no usable audit signing key, so the chain cannot show an event
                edited by someone who can rewrite the database.
              </>
            )}{" "}
            {chainStart
              ? `Your chain started on ${chainStart}; events from before then were recorded without one and are not in the export.`
              : "Events recorded before the chain existed have no sequence number and are not in the export."}
          </p>
        </div>
        <div className="flex items-center gap-2">
          <a href="/api/v1/audit/export" className={ui.btnSecondary} download>
            <svg
              width="15"
              height="15"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              strokeWidth="2"
              strokeLinecap="round"
              strokeLinejoin="round"
              aria-hidden
            >
              <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"></path>
              <polyline points="17 8 12 3 7 8"></polyline>
              <line x1="12" y1="3" x2="12" y2="15"></line>
            </svg>
            Export log (JSONL)
          </a>
        </div>
      </header>

      <div className="mb-6 grid grid-cols-2 gap-4 lg:grid-cols-4">
        {tiles.map((t) => (
          <div key={t.label} className={`${ui.card} p-5`}>
            <p className="flex items-center gap-2 text-[13px] text-zinc-600 dark:text-zinc-400">
              {t.color && <span className="h-1.5 w-1.5 rounded-full" style={{ background: t.color }} />}
              {t.label}
            </p>
            <p className="mt-2 text-[30px] font-semibold tabular-nums tracking-tight text-zinc-950 dark:text-white">
              {t.value.toLocaleString()}
            </p>
            <p className="mt-1 text-[12px] text-zinc-500">{t.sub}</p>
          </div>
        ))}
      </div>

      <div className="mb-6 grid grid-cols-1 gap-4 lg:grid-cols-5">
        <section className={`${ui.card} p-5 lg:col-span-2`}>
          <div className="flex items-center justify-between">
            <h2 className="text-[14px] font-semibold text-zinc-950 dark:text-white">Activity</h2>
            <span className="font-mono text-[11px] text-zinc-500">last 60m · 5-min buckets</span>
          </div>
          <div className="mt-4 rounded-xl border border-zinc-200 bg-zinc-50 px-2 py-3 dark:border-white/[0.06] dark:bg-black/30">
            <svg viewBox="0 0 240 48" className="h-14 w-full" role="img" aria-label="Decision activity sparkline">
              <polyline
                fill="none"
                stroke="currentColor"
                className="text-zinc-950 dark:text-white"
                strokeWidth="1.5"
                strokeLinejoin="round"
                points={sparklinePoints}
              />
            </svg>
          </div>
          <div className="mt-4 flex flex-wrap items-center gap-x-4 gap-y-1 font-mono text-[12px] text-zinc-600 dark:text-zinc-400">
            <span className="flex items-center gap-1.5">
              <span className="h-1.5 w-1.5 rounded-full" style={{ background: DECISION_COLOR.allow }} />
              allow <span className="tabular-nums text-zinc-950 dark:text-white">{allowed}</span>
            </span>
            <span className="flex items-center gap-1.5">
              <span className="h-1.5 w-1.5 rounded-full" style={{ background: DECISION_COLOR.human_review }} />
              review <span className="tabular-nums text-zinc-950 dark:text-white">{review}</span>
            </span>
            <span className="flex items-center gap-1.5">
              <span className="h-1.5 w-1.5 rounded-full" style={{ background: DECISION_COLOR.deny }} />
              deny <span className="tabular-nums text-zinc-950 dark:text-white">{denied}</span>
            </span>
            <span className="flex items-center gap-1.5">
              <span className="h-1.5 w-1.5 rounded-full" style={{ background: DECISION_COLOR.compute }} />
              compute <span className="tabular-nums text-zinc-950 dark:text-white">{compute}</span>
            </span>
          </div>
        </section>

        <section className={`${ui.card} overflow-hidden lg:col-span-3`}>
          <div className="flex items-center justify-between border-b border-zinc-200 px-5 py-3.5 dark:border-white/[0.06]">
            <h2 className="text-[14px] font-semibold text-zinc-950 dark:text-white">Recent high-risk decisions</h2>
            <div className="flex items-center gap-3 text-[12px]">
              <a
                href="/audit?decision=denied"
                className="text-zinc-600 transition-colors hover:text-zinc-950 dark:text-zinc-400 dark:hover:text-white"
              >
                Denied
              </a>
              <a
                href="/audit?decision=human_review"
                className="text-zinc-600 transition-colors hover:text-zinc-950 dark:text-zinc-400 dark:hover:text-white"
              >
                Human review
              </a>
            </div>
          </div>
          {highRiskIncidents.length === 0 ? (
            <p className="px-5 py-10 text-center text-[14px] text-zinc-600 dark:text-zinc-400">
              No denied, reviewed or rerouted calls in this view.
            </p>
          ) : (
            <ul className={`divide-y ${ui.divide}`}>
              {highRiskIncidents.map((event, index) => (
                <li
                  key={`${event.id}-${event.trace_id}-${index}`}
                  className="flex flex-col gap-2 px-5 py-3 md:flex-row md:items-center md:justify-between"
                >
                  <div className="min-w-0">
                    <p className="truncate text-[14px] text-zinc-950 dark:text-white">
                      <span className="font-medium">{event.actor}</span>
                      <span className="text-zinc-400"> · </span>
                      <span className="font-mono text-[13px] text-zinc-700 dark:text-zinc-300">{event.action}</span>
                    </p>
                    <p className="truncate text-[12px] text-zinc-500">
                      {event.reason || "Policy-triggered escalation"} ·{" "}
                      <span className="font-mono">{event.trace_id}</span>
                    </p>
                  </div>
                  <div className="flex shrink-0 items-center gap-3">
                    <Badge decision={event.decision} />
                    <span className="w-14 text-right font-mono text-[12px] text-zinc-500">
                      {formatAgo(event.created_at)}
                    </span>
                  </div>
                </li>
              ))}
            </ul>
          )}
        </section>
      </div>

      <form method="GET" className="mb-4 flex flex-col gap-2 md:flex-row">
        <div className="relative flex-1">
          <div className="pointer-events-none absolute inset-y-0 left-3 flex items-center text-zinc-500">
            {searchIcon}
          </div>
          <input
            name="actor"
            defaultValue={params.actor}
            placeholder="Filter by actor…"
            className={`${ui.input} pl-9`}
          />
        </div>
        <div className="relative flex-1">
          <div className="pointer-events-none absolute inset-y-0 left-3 flex items-center text-zinc-500">
            {searchIcon}
          </div>
          <input
            name="action"
            defaultValue={params.action}
            placeholder="Filter by action…"
            className={`${ui.input} pl-9`}
          />
        </div>
        <select name="decision" defaultValue={params.decision ?? ""} className="h-10 w-full rounded-lg border border-zinc-300 bg-white px-3 text-[14px] text-zinc-950 outline-none transition focus:border-zinc-950 focus:ring-2 focus:ring-zinc-950/10 md:w-48 dark:border-white/[0.12] dark:bg-[#0E0F14] dark:text-white dark:focus:border-white/40 dark:focus:ring-white/10">
          <option value="">All decisions</option>
          <option value="allowed">Allowed</option>
          <option value="denied">Denied</option>
          <option value="human_review">Human review</option>
          <option value="compute">Compute</option>
        </select>
        <button type="submit" className={ui.btnPrimary}>
          Filter
        </button>
      </form>

      <div className={`${ui.card} overflow-hidden`}>
        {safeEvents.length === 0 && !params.actor && !params.action && !params.decision ? (
          <div className="px-6 py-16 text-center">
            <p className="text-[15px] font-medium text-zinc-950 dark:text-white">No decisions yet</p>
            <p className="mx-auto mt-1 max-w-sm text-[14px] text-zinc-600 dark:text-zinc-400">
              Every call your agents make to authorize shows up here. Send your first one to get started.
            </p>
            <a href="/docs/quickstart" className={`${ui.btnPrimary} mt-5`}>
              Read the quickstart
            </a>
          </div>
        ) : (
          <AuditTable
            events={safeEvents.map((e) => ({
              id: e.id,
              trace_id: e.trace_id,
              timestamp: e.created_at,
              actor: e.actor,
              action: e.action,
              decision: e.decision,
              reason: e.reason,
              confidence_score: e.confidence,
              trust_tier: e.trust_tier ?? undefined,
              provider_signal_present: e.provider_signal_present,
              confidence_source: e.confidence_source,
              latency_ms: e.latency_ms,
              created_at: e.created_at,
            }))}
          />
        )}
      </div>
    </main>
  );
}
