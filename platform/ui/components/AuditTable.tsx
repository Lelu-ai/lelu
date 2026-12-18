import { AuditEvent } from "@/lib/api";
import { Badge } from "@/components/Badge";

const TH = "sticky top-0 bg-zinc-50 px-4 py-2.5 text-[12px] font-medium text-zinc-500 dark:bg-[#0D0E13]";

export function AuditTable({ events }: { events: AuditEvent[] }) {
  if (!events.length)
    return (
      <div className="px-6 py-14 text-center text-[14px] text-zinc-600 dark:text-zinc-400">
        No audit events match this view.
      </div>
    );
  return (
    <div className="w-full overflow-x-auto">
      <table className="w-full whitespace-nowrap text-left text-[14px]">
        <thead className="border-b border-zinc-200 dark:border-white/[0.06]">
          <tr>
            <th className={TH}>ID</th>
            <th className={TH}>Trace</th>
            <th className={TH}>Actor</th>
            <th className={TH}>Action</th>
            <th className={TH}>Decision</th>
            <th className={TH}>Confidence</th>
            <th className={TH}>Time</th>
          </tr>
        </thead>
        <tbody className="divide-y divide-zinc-200 dark:divide-white/[0.06]">
          {events.map((e) => (
            <tr key={e.id} className="transition-colors hover:bg-zinc-50 dark:hover:bg-white/[0.02]">
              <td className="px-4 py-3 font-mono text-[13px] text-zinc-500">{e.id}</td>
              <td className="px-4 py-3 font-mono text-[13px]">
                <a
                  href={`/traces/${e.trace_id}`}
                  className="text-zinc-950 underline decoration-zinc-300 underline-offset-4 transition-colors hover:decoration-zinc-950 dark:text-white dark:decoration-white/20 dark:hover:decoration-white"
                >
                  {e.trace_id.slice(0, 8)}&hellip;
                </a>
              </td>
              <td className="px-4 py-3 font-medium text-zinc-950 dark:text-white">{e.actor}</td>
              <td className="px-4 py-3 font-mono text-[13px] text-zinc-700 dark:text-zinc-300">{e.action}</td>
              <td className="px-4 py-3">
                <div className="flex flex-col gap-1">
                  <Badge decision={e.decision} />
                  {e.justification && (
                    <span className="max-w-[240px] truncate text-[12px] text-zinc-500" title={e.justification}>
                      {e.justification}
                    </span>
                  )}
                </div>
              </td>
              <td className="px-4 py-3">
                <div className="flex items-center gap-3">
                  <div className="h-1 w-20 overflow-hidden rounded-full bg-zinc-200 dark:bg-white/[0.08]">
                    <div
                      className="h-full rounded-full bg-zinc-950 dark:bg-white"
                      style={{ width: `${Math.round(e.confidence_score * 100)}%` }}
                    />
                  </div>
                  <span className="min-w-[32px] font-mono text-[12px] tabular-nums text-zinc-500">
                    {(e.confidence_score * 100).toFixed(0)}%
                  </span>
                  {e.provider_signal_present === true && (
                    <span
                      title="Confidence came from the provider's log-probs (a confidence_signal). Lelu checks its shape, not that the provider produced it."
                      className="rounded bg-emerald-50 px-1.5 py-0.5 text-[11px] text-emerald-700 dark:bg-emerald-500/10 dark:text-emerald-300"
                    >
                      provider signal
                    </span>
                  )}
                  {e.provider_signal_present === false && e.confidence_source === "consistency" && (
                    <span
                      title="Lower assurance: agreement across samples or a verifier model's score, for a provider without log-probs. Gated against stricter thresholds. Policy can tell it apart: context.confidence_source == &quot;consistency&quot;."
                      className="rounded bg-sky-50 px-1.5 py-0.5 text-[11px] text-sky-700 dark:bg-sky-500/10 dark:text-sky-300"
                    >
                      consistency (lower assurance)
                    </span>
                  )}
                  {e.provider_signal_present === false && e.confidence_source !== "consistency" && (
                    <span
                      title="The agent reported this confidence itself. Policy can require a provider signal: context.provider_signal_present."
                      className="rounded bg-amber-50 px-1.5 py-0.5 text-[11px] text-amber-700 dark:bg-amber-500/10 dark:text-amber-300"
                    >
                      self-reported
                    </span>
                  )}
                  {e.trust_tier && (
                    <span className="rounded bg-zinc-100 px-1.5 py-0.5 font-mono text-[11px] text-zinc-600 dark:bg-white/[0.06] dark:text-zinc-300">
                      {e.trust_tier}
                    </span>
                  )}
                </div>
              </td>
              <td className="px-4 py-3 text-[13px] text-zinc-500">{new Date(e.created_at).toLocaleString()}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
