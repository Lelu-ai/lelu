import { db, ensureSchema } from "./db";
import {
  auditSigner,
  canonicalReceipt,
  chainHash,
  chainIdFor,
  receiptEventFor,
  signCanonical,
  storedConfidence,
  storedText,
  storedTime,
  type HostedEventContent,
  type ReceiptEvent,
} from "./audit-chain";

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
  /**
   * Where the confidence came from: "logprobs", "consistency" (a
   * lower-assurance signal, #378), "self_reported" or "none"; null when not
   * recorded.
   */
  confidence_source: string | null;
  created_at: string;
  /**
   * The account's hash chain (lib/audit-chain.ts). seq is this account's own
   * gapless sequence number. All six are null on legacy events written
   * before the chain existed. signature and kid are null when the
   * deployment had no signing key when the event was written.
   */
  chain_id: string | null;
  seq: number | null;
  prev_hash: string | null;
  hash: string | null;
  signature: string | null;
  kid: string | null;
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
  confidenceSource?: string;
}

// The subset of the postgres.js client appendAuditEvent uses: a tagged
// template and begin(). Tests pass a PGlite-backed one.
type SqlTag = (strings: TemplateStringsArray, ...values: unknown[]) => Promise<Record<string, unknown>[]>;
export type AuditSql = SqlTag & { begin<T>(fn: (tx: SqlTag) => Promise<T>): Promise<T> };

/**
 * Appends one event to its account's chain, in one transaction:
 *
 *   1. make sure the chain has a head row, and lock it (SELECT ... FOR UPDATE);
 *   2. number the event head.seq + 1, link it to head.hash, hash and sign it;
 *   3. insert it and move the head.
 *
 * The row lock is what makes this correct with parallel inserts (several
 * serverless instances writing one account's events at once): a second
 * append for the same account waits for the first to commit, then reads the
 * head the first one wrote. Appends for different accounts lock different
 * rows and do not wait on each other. If anything fails the transaction
 * rolls back, so no number is used and the chain is unchanged. The unique
 * (chain_id, seq) index is a second guard against a fork.
 *
 * lock_timeout bounds how long an append waits; idle_in_transaction_session_
 * timeout makes Postgres end a session that stops mid-append (a serverless
 * instance frozen after its response), so it cannot hold an account's chain
 * locked.
 */
export async function appendAuditEvent(sql: AuditSql, input: LogAuditEventInput): Promise<{ seq: number; hash: string }> {
  const signer = auditSigner();
  const content: Omit<HostedEventContent, "createdAt"> = {
    chainId: chainIdFor(input.userId, input.mode),
    traceId: storedText(input.traceId),
    actor: storedText(input.actor),
    action: storedText(input.action),
    keyId: input.keyId === null ? null : storedText(input.keyId),
    rule: storedText(input.rule),
    policyName: input.policyName === undefined ? null : storedText(input.policyName),
    mode: storedText(input.mode),
    confidence: storedConfidence(input.confidence),
    trustTier: input.trustTier === undefined ? null : storedText(input.trustTier),
    providerSignalPresent: input.providerSignalPresent ?? null,
    confidenceSource: input.confidenceSource === undefined ? null : storedText(input.confidenceSource),
    decision: input.decision,
    reason: storedText(input.reason),
    latencyMs: Number.isFinite(input.latencyMs) ? Math.max(0, Math.round(input.latencyMs)) : 0,
    inputHash: input.inputHash === undefined ? null : storedText(input.inputHash),
    outputHash: input.outputHash === undefined ? null : storedText(input.outputHash),
    policyDigest: input.policyDigest === undefined ? null : storedText(input.policyDigest),
  };
  return sql.begin(async (tx) => {
    await tx`SET LOCAL lock_timeout = '5s'`;
    await tx`SET LOCAL idle_in_transaction_session_timeout = '15s'`;
    await tx`
      INSERT INTO lelu_audit_chain_heads (chain_id) VALUES (${content.chainId})
      ON CONFLICT (chain_id) DO NOTHING
    `;
    const [head] = await tx`
      SELECT seq, hash FROM lelu_audit_chain_heads WHERE chain_id = ${content.chainId} FOR UPDATE
    `;
    const seq = Number(head.seq) + 1;
    const prevHash = String(head.hash ?? "");
    // The database's clock, read after the lock, so a chain's timestamps
    // follow its order whichever instance writes the event. Milliseconds, so
    // the signed timestamp is exactly what the column returns.
    const [clock] = await tx`SELECT date_trunc('milliseconds', clock_timestamp()) AS now`;
    const c: HostedEventContent = { ...content, createdAt: storedTime(new Date(clock.now as Date | string)) };
    const canonical = canonicalReceipt(receiptEventFor(c, { seq, prevHash }));
    const hash = chainHash(canonical);
    const signature = signer ? signCanonical(canonical, signer.privateKey) : null;
    const kid = signer ? signer.kid : null;
    await tx`
      INSERT INTO lelu_audit_events
        (trace_id, user_id, key_id, actor, action, decision, reason, rule, policy_name,
         confidence, latency_ms, mode, input_hash, output_hash, policy_digest, trust_tier,
         provider_signal_present, confidence_source, created_at, chain_id, seq, prev_hash, hash, signature, kid)
      VALUES
        (${c.traceId}, ${input.userId}, ${c.keyId}, ${c.actor}, ${c.action},
         ${c.decision}, ${c.reason}, ${c.rule}, ${c.policyName},
         ${c.confidence}, ${c.latencyMs}, ${c.mode},
         ${c.inputHash}, ${c.outputHash}, ${c.policyDigest}, ${c.trustTier},
         ${c.providerSignalPresent}, ${c.confidenceSource}, ${c.createdAt}, ${c.chainId}, ${seq}, ${prevHash}, ${hash},
         ${signature}, ${kid})
    `;
    await tx`
      UPDATE lelu_audit_chain_heads SET seq = ${seq}, hash = ${hash}, updated_at = NOW()
      WHERE chain_id = ${content.chainId}
    `;
    return { seq, hash };
  });
}

export async function logAuditEvent(input: LogAuditEventInput): Promise<void> {
  try {
    await ensureSchema();
    await appendAuditEvent(db() as unknown as AuditSql, input);
  } catch (err) {
    // Never fail the main request due to audit logging
    console.error("[audit] could not record an event:", err instanceof Error ? err.message : err);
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
export const AUDIT_DECISIONS: readonly string[] = ["allowed", "denied", "human_review", "compute"];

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
  const decision = params.get("decision") || undefined;
  if (decision !== undefined && !AUDIT_DECISIONS.includes(decision)) {
    return { ok: false, error: `'decision' must be one of: ${AUDIT_DECISIONS.join(", ")}.` };
  }
  return {
    ok: true,
    query: {
      limit: Math.min(limit, AUDIT_MAX_PAGE),
      cursor,
      actor: params.get("actor") ?? undefined,
      action: params.get("action") ?? undefined,
      decision,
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
           provider_signal_present, confidence_source, created_at, chain_id, seq, prev_hash, hash, signature, kid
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

  return rows.map(toAuditEventRow);
}

function toAuditEventRow(r: Record<string, unknown>): AuditEventRow {
  return {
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
    confidence_source: (r.confidence_source as string | null) ?? null,
    created_at: r.created_at as string,
    chain_id: (r.chain_id as string | null) ?? null,
    seq: r.seq === null || r.seq === undefined ? null : Number(r.seq),
    prev_hash: (r.prev_hash as string | null) ?? null,
    hash: (r.hash as string | null) ?? null,
    signature: (r.signature as string | null) ?? null,
    kid: (r.kid as string | null) ?? null,
  };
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
      -- Review decisions (mode 'review', #427) are in the chain but are not calls.
      AND mode <> 'review'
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

/** The head of an account's chain: how many chained events it has, and since when. */
export async function getAuditChainHead(chainId: string): Promise<{ seq: number; hash: string; started_at: string } | null> {
  await ensureSchema();
  const sql = db();
  const [row] = await sql`
    SELECT seq, hash, started_at FROM lelu_audit_chain_heads WHERE chain_id = ${chainId}
  `;
  if (!row) return null;
  return { seq: Number(row.seq), hash: String(row.hash), started_at: String(row.started_at instanceof Date ? row.started_at.toISOString() : row.started_at) };
}

/**
 * One account's chained events in chain order (seq ascending), seq greater
 * than afterSeq and at most upToSeq, within the plan's audit history. Legacy
 * events (no seq) are not part of the chain and are never returned.
 */
export async function listChainEvents(opts: {
  chainId: string;
  afterSeq: number;
  upToSeq: number;
  sinceDays?: number | null;
  limit: number;
}): Promise<AuditEventRow[]> {
  await ensureSchema();
  const sql = db();
  const since = retentionCutoff(opts.sinceDays);
  const rows = await sql`
    SELECT id, trace_id, user_id, key_id, actor, action, decision, reason, rule,
           policy_name, confidence, latency_ms, mode, input_hash, output_hash, policy_digest, trust_tier,
           provider_signal_present, confidence_source, created_at, chain_id, seq, prev_hash, hash, signature, kid
    FROM lelu_audit_events
    WHERE chain_id = ${opts.chainId}
      AND seq > ${opts.afterSeq} AND seq <= ${opts.upToSeq}
      AND (${since}::timestamptz IS NULL OR created_at >= ${since})
    ORDER BY seq ASC
    LIMIT ${Math.min(Math.max(opts.limit, 1), 5000)}
  `;
  return rows.map(toAuditEventRow);
}

/** A chained event as one line of an export: the engine's receipt format, which `lelu-cli audit verify` reads. */
export function toReceiptEvent(r: AuditEventRow): ReceiptEvent {
  if (r.seq === null || r.chain_id === null) throw new Error("audit: a legacy event has no receipt");
  const createdAt = r.created_at as unknown;
  return receiptEventFor(
    {
      chainId: r.chain_id,
      traceId: r.trace_id,
      createdAt: createdAt instanceof Date ? createdAt : new Date(String(createdAt)),
      actor: r.actor,
      action: r.action,
      keyId: r.key_id,
      rule: r.rule,
      policyName: r.policy_name,
      mode: r.mode,
      confidence: r.confidence,
      trustTier: r.trust_tier,
      providerSignalPresent: r.provider_signal_present,
      confidenceSource: r.confidence_source,
      decision: r.decision,
      reason: r.reason,
      latencyMs: r.latency_ms,
      inputHash: r.input_hash,
      outputHash: r.output_hash,
      policyDigest: r.policy_digest,
    },
    { seq: r.seq, prevHash: r.prev_hash ?? "", signature: r.signature, kid: r.kid },
  );
}
