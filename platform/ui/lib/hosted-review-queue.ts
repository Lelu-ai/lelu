// The human review queue on the hosted cloud (#427): /v1/queue/... for SDK
// callers, and the dashboard's /reviews page for signed-in accounts.
//
// The queue itself is the engine's. A hosted call that comes back
// human_review was enqueued by the engine with tenant_id set to the account
// that made it (lib/engine-proxy.ts sets tenant_id from the API key, never
// from the request), and the engine stores the call's fingerprint, enforces
// the approval's single redemption and its 15-minute window, and writes every
// step to its signed audit log. The cloud does not re-implement any of that.
// It reaches the engine with its own credentials, which see every account's
// reviews, so this module is where each account is kept to its own:
//
//   - every item is loaded first and its tenant_id compared with the caller's
//     account; an item of another account is answered exactly like a missing
//     one, so review IDs can't be probed across accounts;
//   - the pending list asks the engine for one tenant and is checked again
//     here before anything is returned;
//   - a redemption is shaped by buildEngineAuthorizeBody, the same function
//     the authorize route uses, so it is fingerprinted with the same actor,
//     tenant and acting_for the approval was bound to, whatever the caller
//     sends;
//   - approve and deny need a person: a signed-in dashboard session or a
//     reviewer key (lelu_rk_...) created in the dashboard. An agent's API key
//     can read its reviews and redeem them, never resolve them.
//
// Engine response bodies are passed on as the engine wrote them (text, not
// re-serialized JSON), so numbers in args keep every digit, as on a
// self-hosted engine.
//
// Kept free of Next.js and database imports so it can be unit tested
// (scripts/hosted-review-queue.test.mjs).

import { buildEngineAuthorizeBody } from "./engine-proxy";

export interface HostedQueueConfig {
  /** True when the hosted queue is served; otherwise /v1/queue/... answers 501. */
  enabled: boolean;
  engineUrl: string;
  /** The engine key the cloud already uses for authorize (LELU_API_KEY). */
  apiKey: string;
  /** A reviewer secret from the engine's LELU_REVIEWER_KEYS. */
  reviewerKey: string;
}

/**
 * The hosted queue is on when LELU_HOSTED_REVIEWER_KEY is set: without a
 * reviewer credential on the engine nobody could approve, and a queue where
 * calls can only wait would be the gap #427 is about.
 */
export function hostedQueueConfig(env: Record<string, string | undefined> = process.env): HostedQueueConfig {
  const apiKey = (env.LELU_API_KEY ?? "").trim();
  const reviewerKey = (env.LELU_HOSTED_REVIEWER_KEY ?? "").trim();
  return {
    enabled: apiKey !== "" && reviewerKey !== "",
    engineUrl: (env.LELU_ENGINE_URL ?? "http://localhost:8080").replace(/\/$/, ""),
    apiKey,
    reviewerKey,
  };
}

// ── Talking to the engine ───────────────────────────────────────────────────

/** Whether the hosted review queue is live: read per request, so flipping the secret needs no rebuild. */
export function hostedReviewQueueEnabled(env: Record<string, string | undefined> = process.env): boolean {
  return hostedQueueConfig(env).enabled;
}

export type EngineReply = { status: number; text: string };
export type EngineCall = (
  path: string,
  init: { method: "GET" | "POST"; body?: string; asReviewer?: boolean; timeoutMs?: number },
) => Promise<EngineReply>;

export class EngineUnavailable extends Error {}

/** How long the cloud waits for an ordinary queue call. */
export const QUEUE_TIMEOUT_MS = 8_000;
/** The longest single long-poll the cloud forwards (the engine caps at 60 s). */
export const MAX_WAIT_MS = 50_000;
export const DEFAULT_WAIT_MS = 30_000;

export function engineCaller(cfg: HostedQueueConfig): EngineCall {
  return async (path, init) => {
    const headers: Record<string, string> = { Authorization: `Bearer ${cfg.apiKey}` };
    if (init.body !== undefined) headers["Content-Type"] = "application/json";
    // On /approve and /deny the engine takes the reviewer from this header
    // even next to the Bearer key, and records that reviewer as the resolver.
    if (init.asReviewer) headers["X-Lelu-Reviewer-Key"] = cfg.reviewerKey;
    let res: Response;
    try {
      res = await fetch(`${cfg.engineUrl}${path}`, {
        method: init.method,
        headers,
        body: init.body,
        cache: "no-store",
        signal: AbortSignal.timeout(init.timeoutMs ?? QUEUE_TIMEOUT_MS),
      });
    } catch {
      throw new EngineUnavailable("The authorization engine is temporarily unavailable. Please retry.");
    }
    return { status: res.status, text: await res.text().catch(() => "") };
  };
}

// ── Responses ───────────────────────────────────────────────────────────────

/** A route's answer: the status and a JSON body as text. */
export type QueueReply = { status: number; body: string };

export const reply = (status: number, body: unknown): QueueReply => ({ status, body: JSON.stringify(body) });
const fail = (status: number, error: string, extra?: Record<string, unknown>) => reply(status, { error, ...extra });

/** The same answer for a review that doesn't exist and one of another account. */
export const notFound = (id: string) => fail(404, `review "${id}" not found`);
const upstream = () => fail(502, "The authorization engine returned an unexpected response.");

const isObject = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null && !Array.isArray(v);

function parseObject(text: string): Record<string, unknown> | null {
  try {
    const v = JSON.parse(text);
    return isObject(v) ? v : null;
  } catch {
    return null;
  }
}

/** Review IDs the engine issues. Anything else is not looked up. */
export const isReviewId = (id: string) => /^[A-Za-z0-9_-]{1,64}$/.test(id);

/**
 * True when the item belongs to account `userId`. A missing or empty
 * tenant_id never matches: on the hosted engine every item enqueued through
 * the cloud carries one, so an item without it isn't any customer's.
 */
export function ownedBy(item: Record<string, unknown> | null, userId: string): boolean {
  return !!item && typeof item.tenant_id === "string" && item.tenant_id !== "" && userId !== "" && item.tenant_id === userId;
}

type Owned = { ok: true; item: Record<string, unknown>; text: string } | { ok: false; reply: QueueReply };

/** Loads review `id` and checks that account `userId` owns it. */
export async function loadOwned(engine: EngineCall, id: string, userId: string): Promise<Owned> {
  if (!isReviewId(id) || !userId) return { ok: false, reply: notFound(id) };
  const res = await engine(`/v1/queue/${encodeURIComponent(id)}`, { method: "GET" });
  if (res.status === 404) return { ok: false, reply: notFound(id) };
  if (res.status !== 200) return { ok: false, reply: upstream() };
  const item = parseObject(res.text);
  if (!item) return { ok: false, reply: upstream() };
  if (!ownedBy(item, userId)) return { ok: false, reply: notFound(id) };
  return { ok: true, item, text: res.text };
}

// ── Who may call what ───────────────────────────────────────────────────────

export type CallerKind = "api_key" | "reviewer_key" | "session";

export interface QueueCaller {
  kind: CallerKind;
  userId: string;
  /** The API key's or reviewer key's id, or the user id for a session. */
  credentialId: string;
  /** Who to record as the reviewer: a key's name, or a signed-in email. */
  label: string;
}

export type QueueRoute = "list" | "get" | "wait" | "redeem" | "executed" | "resolve";

/**
 * Which credentials each route takes. Redeem and executed are the agent's
 * steps, so they need its API key. Resolving needs a person: a reviewer key
 * or a signed-in session, never the API key of the agent under review.
 */
export const ROUTE_CALLERS: Record<QueueRoute, readonly CallerKind[]> = {
  list: ["api_key", "reviewer_key", "session"],
  get: ["api_key", "reviewer_key", "session"],
  wait: ["api_key", "reviewer_key"],
  redeem: ["api_key"],
  executed: ["api_key"],
  resolve: ["reviewer_key", "session"],
};

export const REVIEWER_KEY_PREFIX = "lelu_rk_";
export const SANDBOX_KEY_PREFIX = "lelu_sk_sandbox_";

export interface KeyLookup {
  apiKey: (key: string) => Promise<{ userId: string; keyId: string; name?: string } | null>;
  reviewerKey: (key: string) => Promise<{ userId: string; keyId: string; name: string } | null>;
}

type Headers = { get(name: string): string | null };
export type CallerResult = { ok: true; caller: QueueCaller } | { ok: false; reply: QueueReply };

/**
 * Authenticates an SDK call to /v1/queue/... from its headers. The SDKs send
 * the account's API key as Bearer, and on approve and deny a reviewer key in
 * X-Lelu-Reviewer-Key (approveQueueItem(..., { reviewerKey })). A reviewer
 * key may also be sent alone as Bearer.
 */
export async function authenticateQueueCaller(headers: Headers, route: QueueRoute, keys: KeyLookup): Promise<CallerResult> {
  const allowed = ROUTE_CALLERS[route];
  const auth = headers.get("authorization") ?? "";
  const bearer = auth.startsWith("Bearer ") ? auth.slice(7).trim() : "";
  const headerReviewer = (headers.get("x-lelu-reviewer-key") ?? "").trim();
  const reviewerSecret = headerReviewer || (bearer.startsWith(REVIEWER_KEY_PREFIX) ? bearer : "");
  const apiSecret = bearer && !bearer.startsWith(REVIEWER_KEY_PREFIX) ? bearer : "";

  if (!bearer && !headerReviewer) {
    return { ok: false, reply: fail(401, "Missing or invalid Authorization header. Use: Bearer <api_key>") };
  }
  if (apiSecret.startsWith(SANDBOX_KEY_PREFIX)) {
    return { ok: false, reply: fail(403, "Sandbox keys can't use the review queue. Create an API key in the dashboard.") };
  }

  // A reviewer key is used where a route takes one; the agent routes ignore
  // an X-Lelu-Reviewer-Key next to the API key, as the engine does.
  if (reviewerSecret && allowed.includes("reviewer_key") && (route === "resolve" || !apiSecret)) {
    const rk = reviewerSecret.startsWith(REVIEWER_KEY_PREFIX) ? await keys.reviewerKey(reviewerSecret) : null;
    if (!rk) return { ok: false, reply: fail(401, "Invalid or revoked reviewer key.") };
    // The SDKs send the API key too. If it is a valid key, it must be the
    // same account's: a decision is never made across accounts.
    if (apiSecret) {
      const ak = await keys.apiKey(apiSecret);
      if (ak && ak.userId !== rk.userId) {
        return { ok: false, reply: fail(403, "The API key and the reviewer key belong to different accounts.") };
      }
    }
    return { ok: true, caller: { kind: "reviewer_key", userId: rk.userId, credentialId: rk.keyId, label: rk.name } };
  }

  if (route === "resolve") {
    return {
      ok: false,
      reply: fail(
        403,
        "Approving or denying a review needs a reviewer key (X-Lelu-Reviewer-Key) created in the dashboard, or the dashboard itself. An agent's API key can't resolve reviews.",
        { docs: "https://lelu-ai.com/docs/approvals#hosted-cloud" },
      ),
    };
  }
  if (!apiSecret) {
    return { ok: false, reply: fail(403, "This step needs the agent's API key (Bearer lelu_sk_...), not a reviewer key.") };
  }
  const ak = await keys.apiKey(apiSecret);
  if (!ak) return { ok: false, reply: fail(401, "Invalid or revoked API key.") };
  return { ok: true, caller: { kind: "api_key", userId: ak.userId, credentialId: ak.keyId, label: ak.name ?? ak.keyId } };
}

// ── The routes ──────────────────────────────────────────────────────────────

function pageParam(v: string | null, def: number, min: number, max: number): number {
  const n = v === null || v === "" ? def : Number(v);
  if (!Number.isFinite(n)) return def;
  return Math.min(Math.max(Math.trunc(n), min), max);
}

/** GET /v1/queue/pending: the account's pending reviews, newest page first. */
export async function listPending(engine: EngineCall, userId: string, query: URLSearchParams): Promise<QueueReply> {
  if (!userId || userId === "default") return upstream();
  const limit = pageParam(query.get("limit"), 50, 1, 500);
  const offset = pageParam(query.get("offset"), 0, 0, 1_000_000);
  const qs = new URLSearchParams({ tenant_id: userId, limit: String(limit), offset: String(offset) });
  const res = await engine(`/v1/queue/pending?${qs}`, { method: "GET" });
  if (res.status !== 200) return upstream();
  const page = parseObject(res.text);
  if (!page || !Array.isArray(page.items)) return upstream();
  // The engine filtered by tenant; check again before anything leaves.
  if (!page.items.every((it) => ownedBy(isObject(it) ? it : null, userId))) {
    console.error("[hosted queue] engine listed another tenant's review; refusing the page");
    return upstream();
  }
  return { status: 200, body: res.text };
}

/** GET /v1/queue/{id} */
export async function getReview(engine: EngineCall, id: string, userId: string): Promise<QueueReply> {
  const owned = await loadOwned(engine, id, userId);
  return owned.ok ? { status: 200, body: owned.text } : owned.reply;
}

/**
 * GET /v1/queue/{id}/wait: 200 with the item once it is resolved, 408 with
 * the pending item when the wait runs out, like the engine.
 */
export async function waitReview(engine: EngineCall, id: string, userId: string, timeoutMs: string | null): Promise<QueueReply> {
  const owned = await loadOwned(engine, id, userId);
  if (!owned.ok) return owned.reply;
  if (owned.item.status !== "pending") return { status: 200, body: owned.text };
  const wait = pageParam(timeoutMs, DEFAULT_WAIT_MS, 1, MAX_WAIT_MS);
  const res = await engine(`/v1/queue/${encodeURIComponent(id)}/wait?timeout_ms=${wait}`, {
    method: "GET",
    timeoutMs: wait + 5_000,
  });
  if (res.status !== 200 && res.status !== 408) return upstream();
  if (!ownedBy(parseObject(res.text), userId)) return upstream();
  return { status: res.status, body: res.text };
}

/**
 * POST /v1/queue/{id}/redeem: the engine compares the call about to run with
 * the approved one and consumes the approval once. The body is shaped exactly
 * like an authorize call so its fingerprint can match.
 */
export async function redeemReview(engine: EngineCall, id: string, userId: string, input: unknown): Promise<QueueReply> {
  const built = buildEngineAuthorizeBody(input, userId);
  if (!built.ok) return fail(400, built.error);
  const owned = await loadOwned(engine, id, userId);
  if (!owned.ok) return owned.reply;
  const res = await engine(`/v1/queue/${encodeURIComponent(id)}/redeem`, {
    method: "POST",
    body: JSON.stringify(built.body),
  });
  if (res.status === 404) return notFound(id);
  if (![200, 400, 403].includes(res.status) || !parseObject(res.text)) return upstream();
  return { status: res.status, body: res.text };
}

/** POST /v1/queue/{id}/executed: the agent's report of what ran. */
export async function reportExecuted(engine: EngineCall, id: string, userId: string, input: unknown): Promise<QueueReply> {
  if (!isObject(input)) return fail(400, "Request body must be a JSON object.");
  const body: Record<string, unknown> = { status: input.status };
  if (input.output_hash !== undefined) body.output_hash = input.output_hash;
  if (input.error !== undefined) body.error = input.error;
  const owned = await loadOwned(engine, id, userId);
  if (!owned.ok) return owned.reply;
  const res = await engine(`/v1/queue/${encodeURIComponent(id)}/executed`, { method: "POST", body: JSON.stringify(body) });
  if (res.status === 404) return notFound(id);
  if (![200, 400, 409].includes(res.status) || !parseObject(res.text)) return upstream();
  return { status: res.status, body: res.text };
}

export type ResolveInput = { note: string };

/**
 * Validates an approve or deny body. resolved_by is ignored: the reviewer is
 * whoever authenticated. Standing grants (scope same_call or action) are not
 * offered on the hosted cloud: every hosted agent runs as one engine actor,
 * so an "action" grant would cover all of an account's agents at once.
 */
export function parseResolveInput(input: unknown): ResolveInput | QueueReply {
  if (input === null || input === undefined) return { note: "" };
  if (!isObject(input)) return fail(400, "Request body must be a JSON object.");
  const note = typeof input.note === "string" ? input.note.trim() : "";
  if (input.note !== undefined && typeof input.note !== "string") return fail(400, "'note' must be a string.");
  if (note.length > 1000) return fail(400, "'note' must be at most 1000 characters.");
  const scope = typeof input.scope === "string" ? input.scope.trim() : input.scope;
  if (scope !== undefined && scope !== null && scope !== "" && scope !== "once") {
    return fail(400, "Standing grants are not available on the hosted cloud yet. Approve with scope \"once\" (the default).", {
      docs: "https://lelu-ai.com/docs/approvals#hosted-cloud",
    });
  }
  if (input.ttl_seconds !== undefined && input.ttl_seconds !== null && input.ttl_seconds !== 0) {
    return fail(400, "ttl_seconds applies only to standing grants, which the hosted cloud doesn't offer yet.");
  }
  return { note };
}

/** The note the engine stores and audits: the reviewer's own, then who decided. */
export function engineNote(note: string, caller: QueueCaller): string {
  const via = caller.kind === "session" ? "dashboard" : "reviewer key";
  const who = `[hosted reviewer: ${caller.label} (${via}, account ${caller.userId})]`;
  return note ? `${note} ${who}` : who;
}

export type ResolveOutcome = {
  reply: QueueReply;
  /** Set when the engine recorded the decision: what to keep in Postgres. */
  recorded?: { decision: "approved" | "denied" | "approval_vote"; note: string };
};

/** POST /v1/queue/{id}/approve and /deny, by an authenticated person. */
export async function resolveReview(
  engine: EngineCall,
  id: string,
  caller: QueueCaller,
  approve: boolean,
  input: ResolveInput,
): Promise<ResolveOutcome> {
  if (caller.kind !== "reviewer_key" && caller.kind !== "session") {
    return { reply: fail(403, "Only a reviewer can approve or deny a review.") };
  }
  const owned = await loadOwned(engine, id, caller.userId);
  if (!owned.ok) return { reply: owned.reply };
  const required = typeof owned.item.approvals_required === "number" ? owned.item.approvals_required : 1;
  if (approve && required > 1) {
    return {
      reply: fail(409, `This review needs approvals from ${required} different reviewers, which the hosted cloud doesn't support yet.`),
    };
  }
  const note = engineNote(input.note, caller);
  const res = await engine(`/v1/queue/${encodeURIComponent(id)}/${approve ? "approve" : "deny"}`, {
    method: "POST",
    asReviewer: true,
    // The engine names its reviewer credential as the resolver and ignores
    // resolved_by; who decided is in the note and in lelu_review_decisions.
    body: JSON.stringify({ resolved_by: caller.label, note, scope: "once" }),
  });
  const data = parseObject(res.text);
  if (res.status === 404) return { reply: notFound(id) };
  if ((res.status === 400 || res.status === 409) && data) return { reply: { status: res.status, body: res.text } };
  if (res.status === 401 || res.status === 403) {
    console.error("[hosted queue] the engine refused the cloud's reviewer key; check LELU_HOSTED_REVIEWER_KEY");
    return { reply: fail(503, "Review approvals are temporarily unavailable. Please retry.") };
  }
  if (res.status !== 200 || !data) return { reply: upstream() };

  const stillPending = data.status === "pending";
  const out = {
    ...data,
    // The person, not the cloud's engine credential.
    resolved_by: caller.label,
    reviewer: { kind: caller.kind, id: caller.credentialId, label: caller.label },
    reviewer_authenticated: true,
  };
  return {
    reply: reply(200, out),
    recorded: { decision: !approve ? "denied" : stillPending ? "approval_vote" : "approved", note: input.note },
  };
}

// ── Audit events ────────────────────────────────────────────────────────────

/** The audit mode of review events: in the account's chain, never counted as a call. */
export const REVIEW_AUDIT_MODE = "review";

/** The audit event for a review decision, in the account's chain. */
export function reviewAuditEvent(
  reviewId: string,
  caller: QueueCaller,
  decision: "approved" | "denied" | "approval_vote",
  note: string,
) {
  const via = caller.kind === "session" ? "dashboard" : "reviewer key";
  const verb = decision === "denied" ? "deny" : decision === "approved" ? "approve" : "approve-vote";
  return {
    traceId: `rev_${crypto.randomUUID().replace(/-/g, "").slice(0, 16)}`,
    userId: caller.userId,
    keyId: caller.kind === "reviewer_key" ? caller.credentialId : null,
    actor: `reviewer:${caller.label}`,
    action: `review:${verb}`,
    decision: decision === "denied" ? ("denied" as const) : ("allowed" as const),
    reason: `human_review ${reviewId} ${decision === "approval_vote" ? "approval recorded" : decision} by ${caller.label} (${via})${note ? `: ${note}` : ""}`,
    rule: `review:${verb}`,
    confidence: 0,
    latencyMs: 0,
    // Not "live": quota and overage billing count live rows as authorize calls.
    mode: REVIEW_AUDIT_MODE,
  };
}

/** The audit event for a redemption the engine answered (allowed or refused). */
export function redeemAuditEvent(reviewId: string, caller: QueueCaller, allowed: boolean, reason: string) {
  return {
    traceId: `rdm_${crypto.randomUUID().replace(/-/g, "").slice(0, 16)}`,
    userId: caller.userId,
    keyId: caller.credentialId,
    actor: caller.label,
    action: "review:redeem",
    decision: allowed ? ("allowed" as const) : ("denied" as const),
    reason: `redeem review ${reviewId}: ${reason}`,
    rule: "review:redeem",
    confidence: 0,
    latencyMs: 0,
    mode: REVIEW_AUDIT_MODE,
  };
}

// ── Shaping for the dashboard ───────────────────────────────────────────────

/** Parses a pending page the engine returned (already checked by listPending). */
export function parsePage(body: string): { items: Record<string, unknown>[]; total: number } {
  const page = parseObject(body) ?? {};
  const items = Array.isArray(page.items) ? (page.items.filter(isObject) as Record<string, unknown>[]) : [];
  return { items, total: typeof page.total === "number" ? page.total : items.length };
}
