import { db, ensureSchema } from "./db";

export interface AuditEventRow {
  id: number;
  trace_id: string;
  user_id: string | null;
  key_id: string | null;
  actor: string;
  action: string;
  decision: "allowed" | "denied" | "human_review" | "compute";
  reason: string;
  rule: string;
  policy_name: string | null;
  confidence: number;
  latency_ms: number;
  mode: string;
  input_hash: string | null;
  output_hash: string | null;
  policy_digest: string | null;
  trust_tier: string | null;
  /** Whether confidence came from a provider signal; null when not recorded. */
  provider_signal_present: boolean | null;
  created_at: string;
}

export interface LogAuditEventInput {
  traceId: string;
  userId: string | null;
  keyId: string | null;
  actor: string;
  action: string;
  decision: "allowed" | "denied" | "human_review" | "compute";
  reason: string;
  rule: string;
  policyName?: string;
  confidence: number;
  latencyMs: number;
  mode: string;
  inputHash?: string;
  outputHash?: string;
  policyDigest?: string;
  trustTier?: string;
  providerSignalPresent?: boolean;
}

export async function logAuditEvent(input: LogAuditEventInput): Promise<void> {
  try {
    await ensureSchema();
    const sql = db();
    const userId: string | null = input.userId;
    const keyId: string | null = input.keyId;
    const policyName: string | null = input.policyName ?? null;
    const inputHash: string | null = input.inputHash ?? null;
    const outputHash: string | null = input.outputHash ?? null;
    const policyDigest: string | null = input.policyDigest ?? null;
    const trustTier: string | null = input.trustTier ?? null;
    const providerSignalPresent: boolean | null = input.providerSignalPresent ?? null;
    await sql`
      INSERT INTO lelu_audit_events
        (trace_id, user_id, key_id, actor, action, decision, reason, rule, policy_name,
         confidence, latency_ms, mode, input_hash, output_hash, policy_digest, trust_tier,
         provider_signal_present)
      VALUES
        (${input.traceId}, ${userId}, ${keyId}, ${input.actor}, ${input.action},
         ${input.decision}, ${input.reason}, ${input.rule}, ${policyName},
         ${input.confidence}, ${input.latencyMs}, ${input.mode},
         ${inputHash}, ${outputHash}, ${policyDigest}, ${trustTier},
         ${providerSignalPresent})
    `;
  } catch {
    // Never fail the main request due to audit logging
  }
}

export type AuditQuery = {
  limit: number;
  cursor: number;
  actor?: string;
  action?: string;
  decision?: string;
  traceId?: string;
};

export const AUDIT_MAX_PAGE = 500;
const MAX_TRACE_ID_LEN = 128;

/**
 * Query parameters of GET /api/v1/audit. limit: 1-500 (larger values are
 * capped), default 20. cursor: the previous page's next_cursor (an event id);
 * 0 or absent starts from the newest event. trace_id: exact match.
 */
export function parseAuditQuery(params: URLSearchParams): { ok: true; query: AuditQuery } | { ok: false; error: string } {
  const limitParam = params.get("limit");
  const cursorParam = params.get("cursor");
  const limit = limitParam === null ? 20 : Number(limitParam);
  if (!Number.isInteger(limit) || limit < 1) return { ok: false, error: "'limit' must be a positive integer." };
  const cursor = cursorParam === null || cursorParam === "" ? 0 : Number(cursorParam);
  if (!Number.isSafeInteger(cursor) || cursor < 0) return { ok: false, error: "'cursor' must be a non-negative integer." };
  const traceId = params.get("trace_id") || undefined;
  if (traceId !== undefined && traceId.length > MAX_TRACE_ID_LEN) {
    return { ok: false, error: `'trace_id' must be ${MAX_TRACE_ID_LEN} characters or less.` };
  }
  return {
    ok: true,
    query: {
      limit: Math.min(limit, AUDIT_MAX_PAGE),
      cursor,
      actor: params.get("actor") ?? undefined,
      action: params.get("action") ?? undefined,
      decision: params.get("decision") ?? undefined,
      traceId,
    },
  };
}

/**
 * The cursor for the next page: the last event's id when the page is full,
 * 0 when there is nothing more. ids are BIGSERIAL, which the Postgres driver
 * returns as strings; the SDKs' types (and docs) say this is a number.
 */
export function auditNextCursor(events: ReadonlyArray<{ id: number | string }>, pageSize: number): number {
  return events.length === pageSize && events.length > 0 ? Number(events[events.length - 1].id) : 0;
}

// Whose events a query may return. Exactly one owner, always: a user's own
// events, or the shared sandbox's (user_id NULL, mode 'sandbox'). There is no
// "everyone" scope, so a missing user can never widen a query to all tenants.
export type AuditScope = { userId: string } | { sandbox: true };

function scopeOf(opts: { userId?: string | null; sandbox?: boolean }): AuditScope | null {
  if (opts.sandbox) return { sandbox: true };
  if (opts.userId) return { userId: opts.userId };
  return null;
}

// Oldest event a plan may see, or null for unlimited history.
function retentionCutoff(sinceDays: number | null | undefined): Date | null {
  if (!sinceDays || sinceDays <= 0) return null;
  return new Date(Date.now() - sinceDays * 86_400_000);
}

export async function listAuditEvents(opts: {
  userId?: string | null;
  /** Read the shared sandbox's events instead of a user's. */
  sandbox?: boolean;
  /** Only events from the last N days (the plan's audit history); null = all. */
  sinceDays?: number | null;
  actor?: string;
  action?: string;
  decision?: string;
  /** Exact trace id (the requestId / trace_id an authorize call returned). */
  traceId?: string;
  limit?: number;
  /** Only events with an id below this (the previous page's next_cursor). */
  beforeId?: number | null;
}): Promise<AuditEventRow[]> {
  const scope = scopeOf(opts);
  if (!scope) return [];
  await ensureSchema();
  const sql = db();
  const limit = Math.min(opts.limit ?? 100, 500);
  const scopeUser = "userId" in scope ? scope.userId : null;
  const since = retentionCutoff(opts.sinceDays);
  const beforeId = opts.beforeId && opts.beforeId > 0 ? opts.beforeId : null;

  // Build filters dynamically
  const rows = await sql`
    SELECT id, trace_id, user_id, key_id, actor, action, decision, reason, rule,
           policy_name, confidence, latency_ms, mode, input_hash, output_hash, policy_digest, trust_tier,
           provider_signal_present, created_at
    FROM lelu_audit_events
    WHERE
      (
        (${scopeUser}::text IS NOT NULL AND user_id = ${scopeUser})
        OR (${scopeUser}::text IS NULL AND user_id IS NULL AND mode = 'sandbox')
      )
      AND (${since}::timestamptz IS NULL OR created_at >= ${since})
      AND (${opts.actor ?? null}::text IS NULL OR actor ILIKE ${'%' + (opts.actor ?? '') + '%'})
      AND (${opts.action ?? null}::text IS NULL OR action ILIKE ${'%' + (opts.action ?? '') + '%'})
      AND (${opts.decision ?? null}::text IS NULL OR decision = ${opts.decision ?? null})
      AND (${opts.traceId ?? null}::text IS NULL OR trace_id = ${opts.traceId ?? null})
      AND (${beforeId}::bigint IS NULL OR id < ${beforeId})
    ORDER BY created_at DESC, id DESC
    LIMIT ${limit}
  `;

  return rows.map((r: Record<string, unknown>) => ({
    id: r.id as number,
    trace_id: r.trace_id as string,
    user_id: r.user_id as string | null,
    key_id: r.key_id as string | null,
    actor: r.actor as string,
    action: r.action as string,
    decision: r.decision as "allowed" | "denied" | "human_review" | "compute",
    reason: r.reason as string,
    rule: r.rule as string,
    policy_name: r.policy_name as string | null,
    confidence: Number(r.confidence),
    latency_ms: r.latency_ms as number,
    mode: r.mode as string,
    input_hash: (r.input_hash as string | null) ?? null,
    output_hash: (r.output_hash as string | null) ?? null,
    policy_digest: (r.policy_digest as string | null) ?? null,
    trust_tier: (r.trust_tier as string | null) ?? null,
    provider_signal_present: (r.provider_signal_present as boolean | null) ?? null,
    created_at: r.created_at as string,
  }));
}

// Decision counts for one user's events (within their plan's audit history
// when sinceDays is set). No user means no rows, never every user's.
export async function getAuditStats(userId?: string | null, sinceDays?: number | null): Promise<{
  total: number;
  allowed: number;
  denied: number;
  human_review: number;
  compute: number;
}> {
  const stats = { total: 0, allowed: 0, denied: 0, human_review: 0, compute: 0 };
  if (!userId) return stats;
  await ensureSchema();
  const sql = db();
  const since = retentionCutoff(sinceDays);
  const rows = await sql`
    SELECT decision, COUNT(*)::int AS cnt
    FROM lelu_audit_events
    WHERE user_id = ${userId}
      AND (${since}::timestamptz IS NULL OR created_at >= ${since})
    GROUP BY decision
  `;
  for (const r of rows) {
    const cnt = r.cnt as number;
    stats.total += cnt;
    if (r.decision === "allowed") stats.allowed = cnt;
    else if (r.decision === "denied") stats.denied = cnt;
    else if (r.decision === "human_review") stats.human_review = cnt;
    else if (r.decision === "compute") stats.compute = cnt;
  }
  return stats;
}
