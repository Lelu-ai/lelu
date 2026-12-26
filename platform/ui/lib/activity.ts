// Dashboard activity: the numbers and event lists behind Overview, Activity,
// Agents, API keys and Security. Everything is read from lelu_audit_events for
// one signed-in user, within their plan's audit history.
//
// lib/audit.ts keeps serving the public /api/v1/audit API; its query and
// cursor are part of that contract, so the dashboard's needs live here.

import { db, ensureSchema } from "./db";
import { PLANS } from "./billing/plans";
import { checkQuota, getUserPlan } from "./quota";
import { listApiKeys } from "./apikeys";
import { REVIEW_AUDIT_MODE } from "./hosted-review-queue";
import { reviewQueueStatus } from "./review-status";
import { encodeCursor, likePattern, RANGES, type EventQuery, type RangeId } from "./activity-query";
import { buildAlerts, classifyDecision, type Alert, type DecisionKind, type StoredDecision } from "./decision-explain";
import type { DecisionPath } from "./api";
import type { ActionHistory } from "./policy-match";

const DAY = 86_400_000;

export interface Counts {
  allowed: number;
  denied: number;
  humanReview: number;
  compute: number;
}
export interface ActivityBucket extends Counts {
  /** Bucket start, ms since epoch. */
  t: number;
}
export interface ActorActivity extends Counts {
  name: string;
  total: number;
  lastSeen: string;
}
export interface ActivityResponse {
  range: RangeId;
  from: number;
  to: number;
  bucketMs: number;
  buckets: ActivityBucket[];
  totals: Counts & { total: number };
  /** The window before this one, or null when the plan's history doesn't reach it. */
  previous: (Counts & { total: number }) | null;
  latency: { p50: number | null; p95: number | null };
  actions: (ActionHistory & { total: number })[];
  actors: ActorActivity[];
  keys: { id: string; total: number; denied: number }[];
  /** Calls that did not simply run, grouped by why. */
  kinds: { kind: DecisionKind; count: number; lastSeen: string }[];
}

export interface DashboardEvent {
  id: string;
  traceId: string;
  actor: string;
  action: string;
  decision: StoredDecision;
  reason: string;
  rule: string;
  policyName: string | null;
  confidence: number;
  latencyMs: number;
  keyId: string | null;
  keyName: string | null;
  inputHash: string | null;
  outputHash: string | null;
  policyDigest: string | null;
  trustTier: string | null;
  /** Where the confidence came from: "logprobs", "consistency", "self_reported" or "none"; null when not recorded. */
  confidenceSource: string | null;
  providerSignalPresent: boolean | null;
  /** Structured decision path (#250); absent on older records. */
  decisionPath?: DecisionPath | null;
  /** Position in the account's hash chain; null for events from before it existed. */
  seq: number | null;
  /** Key the event was signed with; null when it was stored unsigned. */
  kid: string | null;
  /** False for reviewer decisions and redemptions, which are logged but aren't calls. */
  isCall: boolean;
  createdAt: string;
}

/** Oldest event this user's plan may see, or null when history is unlimited. */
async function historyStart(userId: string): Promise<Date | null> {
  const days = PLANS[await getUserPlan(userId)].auditRetentionDays;
  return days ? new Date(Date.now() - days * DAY) : null;
}

const later = (a: Date, b: Date | null) => (b && b > a ? b : a);
const iso = (v: unknown) => new Date(v as string | Date).toISOString();

export async function getActivity(userId: string, range: RangeId): Promise<ActivityResponse> {
  await ensureSchema();
  const sql = db();
  const { ms, bucketSec } = RANGES[range];
  const now = Date.now();
  const history = await historyStart(userId);
  const from = later(new Date(now - ms), history);
  const prevFrom = new Date(now - 2 * ms);
  // Compare only with a window the plan can see in full.
  const hasPrevious = !history || prevFrom >= history;

  const counts = sql`
    COUNT(*)::int AS total,
    COUNT(*) FILTER (WHERE decision = 'allowed')::int      AS allowed,
    COUNT(*) FILTER (WHERE decision = 'denied')::int       AS denied,
    COUNT(*) FILTER (WHERE decision = 'human_review')::int AS "humanReview",
    COUNT(*) FILTER (WHERE decision = 'compute')::int      AS compute`;
  // Reviewer decisions share the table (they are in the audit chain) but are not calls.
  const inWindow = sql`user_id = ${userId} AND mode <> ${REVIEW_AUDIT_MODE} AND created_at >= ${from}`;

  const [bucketRows, [summary], previousRows, actions, actors, keys, reasons] = await Promise.all([
    sql`SELECT (floor(extract(epoch FROM created_at) / ${bucketSec}::int) * ${bucketSec}::int)::float8 AS t, ${counts}
        FROM lelu_audit_events WHERE ${inWindow} GROUP BY 1 ORDER BY 1`,
    sql`SELECT ${counts},
          percentile_cont(0.5)  WITHIN GROUP (ORDER BY latency_ms)::float8 AS p50,
          percentile_cont(0.95) WITHIN GROUP (ORDER BY latency_ms)::float8 AS p95
        FROM lelu_audit_events WHERE ${inWindow}`,
    hasPrevious
      ? sql`SELECT ${counts} FROM lelu_audit_events
            WHERE user_id = ${userId} AND mode <> ${REVIEW_AUDIT_MODE} AND created_at >= ${prevFrom} AND created_at < ${from}`
      : Promise.resolve([]),
    sql`SELECT action, ${counts} FROM lelu_audit_events WHERE ${inWindow}
        GROUP BY action ORDER BY total DESC, action LIMIT 200`,
    sql`SELECT actor AS name, ${counts}, MAX(created_at) AS "lastSeen" FROM lelu_audit_events WHERE ${inWindow}
        GROUP BY actor ORDER BY total DESC, actor LIMIT 200`,
    sql`SELECT key_id AS id, ${counts} FROM lelu_audit_events
        WHERE ${inWindow} AND key_id IS NOT NULL GROUP BY key_id`,
    sql`SELECT decision, reason, COUNT(*)::int AS count, MAX(created_at) AS "lastSeen" FROM lelu_audit_events
        WHERE ${inWindow} AND decision <> 'allowed' GROUP BY decision, reason`,
  ]);

  const pick = (r: Record<string, unknown>): Counts => ({
    allowed: Number(r.allowed),
    denied: Number(r.denied),
    humanReview: Number(r.humanReview),
    compute: Number(r.compute),
  });

  // Fill the gaps so quiet periods show as quiet, not as missing.
  const bucketMs = bucketSec * 1000;
  const byStart = new Map(bucketRows.map((r) => [Number(r.t) * 1000, pick(r)]));
  const buckets: ActivityBucket[] = [];
  for (let t = Math.floor(from.getTime() / bucketMs) * bucketMs; t <= now; t += bucketMs) {
    buckets.push({ t, ...(byStart.get(t) ?? { allowed: 0, denied: 0, humanReview: 0, compute: 0 }) });
  }

  const kinds = new Map<DecisionKind, { count: number; lastSeen: string }>();
  for (const r of reasons) {
    const kind = classifyDecision(r.decision as string, r.reason as string);
    const seen = iso(r.lastSeen);
    const k = kinds.get(kind);
    if (!k) kinds.set(kind, { count: Number(r.count), lastSeen: seen });
    else {
      k.count += Number(r.count);
      if (seen > k.lastSeen) k.lastSeen = seen;
    }
  }

  return {
    range,
    from: from.getTime(),
    to: now,
    bucketMs,
    buckets,
    totals: { ...pick(summary), total: Number(summary.total) },
    previous: previousRows[0] ? { ...pick(previousRows[0]), total: Number(previousRows[0].total) } : null,
    latency: { p50: summary.p50 as number | null, p95: summary.p95 as number | null },
    actions: actions.map((r) => ({ action: r.action as string, total: Number(r.total), ...pick(r) })),
    actors: actors.map((r) => ({ name: r.name as string, total: Number(r.total), ...pick(r), lastSeen: iso(r.lastSeen) })),
    keys: keys.map((r) => ({ id: r.id as string, total: Number(r.total), denied: Number(r.denied) })),
    kinds: [...kinds].map(([kind, v]) => ({ kind, ...v })).sort((a, b) => b.count - a.count),
  };
}

function toEvent(r: Record<string, unknown>): DashboardEvent {
  return {
    id: String(r.id),
    traceId: r.trace_id as string,
    actor: r.actor as string,
    action: r.action as string,
    decision: r.decision as StoredDecision,
    reason: r.reason as string,
    rule: r.rule as string,
    policyName: (r.policy_name as string | null) ?? null,
    confidence: Number(r.confidence),
    latencyMs: Number(r.latency_ms),
    keyId: (r.key_id as string | null) ?? null,
    keyName: (r.key_name as string | null) ?? null,
    inputHash: (r.input_hash as string | null) ?? null,
    outputHash: (r.output_hash as string | null) ?? null,
    policyDigest: (r.policy_digest as string | null) ?? null,
    trustTier: (r.trust_tier as string | null) ?? null,
    confidenceSource: (r.confidence_source as string | null) ?? null,
    providerSignalPresent: (r.provider_signal_present as boolean | null) ?? null,
    seq: r.seq === null || r.seq === undefined ? null : Number(r.seq),
    kid: (r.kid as string | null) ?? null,
    isCall: r.mode !== REVIEW_AUDIT_MODE,
    createdAt: iso(r.created_at),
  };
}

export async function searchEvents(
  userId: string,
  query: EventQuery,
): Promise<{ events: DashboardEvent[]; nextCursor: string | null }> {
  await ensureSchema();
  const sql = db();
  const history = await historyStart(userId);
  const from = query.range ? later(new Date(Date.now() - RANGES[query.range].ms), history) : history;
  const like = query.q ? likePattern(query.q) : null;

  // One extra row says whether there is a next page.
  const rows = await sql`
    SELECT e.*, e.created_at::text AS cursor_ts, k.name AS key_name
    FROM lelu_audit_events e
    LEFT JOIN lelu_api_keys k ON k.id = e.key_id AND k.user_id = e.user_id
    WHERE e.user_id = ${userId}
      ${from ? sql`AND e.created_at >= ${from}` : sql``}
      ${query.callsOnly ? sql`AND e.mode <> ${REVIEW_AUDIT_MODE}` : sql``}
      ${query.decision ? sql`AND e.decision = ${query.decision}` : sql``}
      ${query.actor ? sql`AND e.actor = ${query.actor}` : sql``}
      ${query.action ? sql`AND e.action = ${query.action}` : sql``}
      ${query.keyId ? sql`AND e.key_id = ${query.keyId}` : sql``}
      ${like ? sql`AND (e.actor ILIKE ${like} OR e.action ILIKE ${like} OR e.reason ILIKE ${like} OR e.trace_id ILIKE ${like})` : sql``}
      ${query.cursor ? sql`AND (e.created_at, e.id) < (${query.cursor.ts}::text::timestamptz, ${query.cursor.id}::text::bigint)` : sql``}
    ORDER BY e.created_at DESC, e.id DESC
    LIMIT ${query.limit + 1}
  `;
  const page = rows.slice(0, query.limit);
  const last = page[page.length - 1];
  return {
    events: page.map(toEvent),
    nextCursor: rows.length > query.limit && last ? encodeCursor({ ts: last.cursor_ts as string, id: String(last.id) }) : null,
  };
}

/** Every event of one trace, oldest first. Empty when it isn't this user's. */
export async function getTraceEvents(userId: string, traceId: string): Promise<DashboardEvent[]> {
  await ensureSchema();
  const sql = db();
  const history = await historyStart(userId);
  const rows = await sql`
    SELECT e.*, k.name AS key_name
    FROM lelu_audit_events e
    LEFT JOIN lelu_api_keys k ON k.id = e.key_id AND k.user_id = e.user_id
    WHERE e.user_id = ${userId} AND e.trace_id = ${traceId}
      ${history ? sql`AND e.created_at >= ${history}` : sql``}
    ORDER BY e.created_at, e.id
    LIMIT 200
  `;
  return rows.map(toEvent);
}

/** What the same agent did in the five minutes either side of an event. */
export async function getNearbyEvents(userId: string, event: Pick<DashboardEvent, "id" | "actor" | "createdAt">): Promise<DashboardEvent[]> {
  const sql = db();
  const at = new Date(event.createdAt).getTime();
  const history = await historyStart(userId);
  const rows = await sql`
    SELECT * FROM (
      SELECT * FROM lelu_audit_events
      WHERE user_id = ${userId} AND actor = ${event.actor} AND id <> ${event.id}::text::bigint
        AND created_at >= ${later(new Date(at - 300_000), history)}
        AND created_at <= ${new Date(at + 300_000)}
      ORDER BY abs(extract(epoch FROM created_at - ${new Date(at)}::timestamptz))
      LIMIT 10
    ) near ORDER BY created_at DESC
  `;
  return rows.map(toEvent);
}

export async function getAlerts(userId: string): Promise<Alert[]> {
  await ensureSchema();
  const sql = db();
  const [reasons, quota, keys, reviews] = await Promise.all([
    sql`SELECT decision, reason, COUNT(*)::int AS count FROM lelu_audit_events
        WHERE user_id = ${userId} AND mode <> ${REVIEW_AUDIT_MODE} AND created_at >= ${new Date(Date.now() - DAY)} AND decision <> 'allowed'
        GROUP BY decision, reason`,
    checkQuota(userId),
    listApiKeys(userId),
    // The queue lives in the engine; alerts still load when it is down.
    reviewQueueStatus(userId).catch(() => null),
  ]);
  const kinds: Partial<Record<DecisionKind, number>> = {};
  for (const r of reasons) {
    const kind = classifyDecision(r.decision as string, r.reason as string);
    kinds[kind] = (kinds[kind] ?? 0) + Number(r.count);
  }
  return buildAlerts({
    kinds,
    reviewsWaiting: reviews?.pending ?? 0,
    quota: { used: quota.used, limit: quota.limit, overage: PLANS[quota.plan].overage },
    keys: keys.map((k) => ({ name: k.name, revoked: k.revoked, expiresAt: k.expiresAt ? iso(k.expiresAt) : null })),
  });
}
