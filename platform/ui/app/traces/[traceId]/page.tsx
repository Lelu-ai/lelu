import { ArrowLeft } from "lucide-react";
import { notFound, redirect } from "next/navigation";
import { getTrace } from "@/lib/api";
import { getCurrentUser } from "@/lib/auth";
import { AuditTable } from "@/components/AuditTable";
import { Badge } from "@/components/Badge";
import { ui } from "@/lib/ui";

export const dynamic = "force-dynamic";

// Trace ids are generated ids (UUIDs, req_<hex>); anything else is not one.
const TRACE_ID_RE = /^[A-Za-z0-9_.:-]{1,128}$/;

export default async function TracePage({
  params,
}: {
  params: Promise<{ traceId: string }>;
}) {
  const { traceId } = await params;

  // The middleware only checks that a session cookie is present; this checks
  // the session itself (signature, expiry, not logged out).
  const user = await getCurrentUser();
  if (!user) redirect(`/login?next=${encodeURIComponent(`/traces/${traceId}`)}`);

  if (!TRACE_ID_RE.test(traceId)) notFound();
  // Only this user's tenant: another tenant's trace looks the same as a
  // missing one. In the cloud the tenant is the user's id. A single-tenant
  // self-hosted install, whose engine logs under one tenant ("default"), sets
  // LELU_DASHBOARD_TENANT so every signed-in user sees that tenant.
  const tenantId = process.env.LELU_DASHBOARD_TENANT?.trim() || user.userId;
  const trace = await getTrace(traceId, tenantId);
  if (!trace) notFound();

  const avgConf =
    trace.events.length > 0
      ? trace.events.reduce((s, e) => s + e.confidence_score, 0) / trace.events.length
      : 0;

  const decisions = Array.from(new Set(trace.events.map((e) => e.decision)));

  return (
    <div className="mx-auto max-w-6xl px-5 py-10">
      <a
        href="/audit"
        className="mb-6 inline-flex items-center gap-1.5 text-[13px] text-zinc-600 transition-colors hover:text-zinc-950 dark:text-zinc-400 dark:hover:text-white"
      >
        <ArrowLeft className="h-3.5 w-3.5" />
        Audit log
      </a>

      <header className="mb-8">
        <h1 className="text-[28px] font-semibold tracking-tight text-zinc-950 dark:text-white">Trace</h1>
        <p className="mt-1 break-all font-mono text-[13px] text-zinc-500">{traceId}</p>
      </header>

      <div className="mb-8 grid grid-cols-1 gap-4 md:grid-cols-3">
        <div className={`${ui.card} p-5`}>
          <p className="text-[13px] text-zinc-600 dark:text-zinc-400">Events</p>
          <p className="mt-2 text-[30px] font-semibold tabular-nums tracking-tight text-zinc-950 dark:text-white">
            {trace.events.length}
          </p>
        </div>
        <div className={`${ui.card} p-5`}>
          <p className="text-[13px] text-zinc-600 dark:text-zinc-400">Avg confidence</p>
          <p className="mt-2 text-[30px] font-semibold tabular-nums tracking-tight text-zinc-950 dark:text-white">
            {(avgConf * 100).toFixed(0)}%
          </p>
        </div>
        <div className={`${ui.card} p-5`}>
          <p className="text-[13px] text-zinc-600 dark:text-zinc-400">Decisions</p>
          <div className="mt-3 flex flex-wrap gap-2">
            {decisions.length === 0 ? (
              <span className="text-[14px] text-zinc-500">None</span>
            ) : (
              decisions.map((d) => <Badge key={d} decision={d} size="md" />)
            )}
          </div>
        </div>
      </div>

      {trace.events.length > 0 && (
        <div className={`${ui.card} mb-8 p-5`}>
          <p className="text-[13px] text-zinc-600 dark:text-zinc-400">Actors involved</p>
          <p className="mt-2 font-mono text-[14px] text-zinc-950 dark:text-white">
            {Array.from(new Set(trace.events.map((e) => e.actor))).join(", ")}
          </p>
        </div>
      )}

      <h2 className="mb-3 text-[15px] font-semibold text-zinc-950 dark:text-white">Events</h2>
      <div className={`${ui.card} overflow-hidden`}>
        <AuditTable events={trace.events} />
      </div>
    </div>
  );
}
