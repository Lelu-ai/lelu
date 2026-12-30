import Link from "next/link";
import { ArrowLeft } from "lucide-react";
import { notFound, redirect } from "next/navigation";
import { getNearbyEvents, getTraceEvents, type DashboardEvent } from "@/lib/activity";
import { getTrace, type AuditEvent } from "@/lib/api";
import { getCurrentUser } from "@/lib/auth";
import { TraceView } from "@/components/app/TraceView";
import { ErrorState, Page, PageHeader } from "@/components/app/kit";

export const dynamic = "force-dynamic";

// Trace ids are generated ids (UUIDs, req_<hex>); anything else is not one.
const TRACE_ID_RE = /^[A-Za-z0-9_.:-]{1,128}$/;

function fromPlatform(e: AuditEvent): DashboardEvent {
  return {
    id: String(e.id), traceId: e.trace_id, actor: e.actor, action: e.action, decision: e.decision,
    reason: e.reason ?? "", rule: "", policyName: null, confidence: e.confidence_score, latencyMs: e.latency_ms,
    keyId: null, keyName: null, inputHash: null, outputHash: null, policyDigest: null,
    trustTier: e.trust_tier ?? null, confidenceSource: e.confidence_source ?? null,
    providerSignalPresent: e.provider_signal_present ?? null, decisionPath: e.decision_path ?? null,
    seq: null, kid: null, isCall: true,
    createdAt: new Date(e.created_at || e.timestamp).toISOString(),
  };
}

export default async function TracePage({ params }: { params: Promise<{ traceId: string }> }) {
  const { traceId } = await params;

  // The middleware only checks that a session cookie is present; this checks
  // the session itself (signature, expiry, not logged out).
  const user = await getCurrentUser();
  if (!user) redirect(`/login?next=${encodeURIComponent(`/traces/${traceId}`)}`);
  if (!TRACE_ID_RE.test(traceId)) notFound();

  // Calls made with an API key are logged in this app's own database, which is
  // what Activity lists. A self-hosted engine logs to the platform service
  // instead, under its tenant: LELU_DASHBOARD_TENANT for a single-tenant
  // install, otherwise the user's id. Either way only this user's tenant is
  // read, and another tenant's trace looks the same as a missing one.
  let events: DashboardEvent[] = [];
  let failed = false;
  try {
    events = await getTraceEvents(user.userId, traceId);
  } catch (err) {
    console.error("[traces]", err);
    failed = true;
  }
  if (events.length === 0 && process.env.PLATFORM_URL) {
    try {
      const trace = await getTrace(traceId, process.env.LELU_DASHBOARD_TENANT?.trim() || user.userId);
      if (trace) events = trace.events.map(fromPlatform);
    } catch (err) {
      console.error("[traces] platform", err);
      failed = true;
    }
  }
  if (events.length === 0 && !failed) notFound();

  const local = events.length > 0 && events[0].inputHash !== null;
  const nearby = local ? await getNearbyEvents(user.userId, events[0]).catch(() => []) : [];

  return (
    <Page>
      <Link href="/audit" className="mb-4 inline-flex items-center gap-1.5 text-[13px] text-zinc-600 transition-colors hover:text-zinc-950 dark:text-zinc-400 dark:hover:text-white">
        <ArrowLeft className="h-3.5 w-3.5" /> Activity
      </Link>
      <PageHeader title="Trace" sub={<span className="break-all font-mono text-[13px]">{traceId}</span>} />
      {events.length === 0
        ? <ErrorState message="This trace couldn't be loaded. Reload the page to try again." />
        : <TraceView events={events} nearby={nearby} />}
    </Page>
  );
}
