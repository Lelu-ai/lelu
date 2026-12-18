// Review queue for self-hosted dashboards (#381).
//
// The dashboard reads the engine's human-review queue and resolves items. It
// is off unless LELU_DASHBOARD_REVIEW_QUEUE is on, and only for dashboard
// admins: the engine key the dashboard uses (LELU_API_KEY) is the static
// admin key, which sees every tenant's reviews. Leave it off on a multi-tenant
// deployment such as the hosted cloud, where the engine's queue routes are
// not served (lib/engine-proxy.ts).
//
// Approvals and denials are sent with LELU_DASHBOARD_REVIEWER_KEY, a reviewer
// credential from the engine's LELU_REVIEWER_KEYS. The engine attributes the
// decision to that credential's name, never to a name in the request body,
// so every decision made from the dashboard is recorded under that reviewer.

export interface ReviewCheck {
  check: string;
  outcome: string;
  reason: string;
}

export interface ReviewWhy {
  checks: ReviewCheck[];
  confidence: number;
  provider_signal_present: boolean;
  /** "logprobs", "consistency" (lower assurance), "self_reported" or "none". Absent from older engines. */
  confidence_source?: string;
  confidence_missing?: boolean;
  risk_score?: number;
  risk_criticality?: number;
  recent_denials?: number;
}

/** A pending review item as the engine returns it (GET /v1/queue/...). */
export interface ReviewItem {
  id: string;
  tenant_id?: string;
  actor: string;
  action: string;
  resource?: Record<string, string>;
  acting_for?: string;
  scope?: string;
  args?: Record<string, unknown>;
  /** args as JSON text, sent when args holds a number JavaScript would round. */
  args_exact?: string;
  args_truncated?: boolean;
  args_redacted?: boolean;
  confidence_score: number;
  reason: string;
  enqueued_at: string;
  status: string;
  approvals_required?: number;
  approvals?: { by: string; at: string }[];
  due_at?: string;
  sla_breached?: boolean;
  why?: ReviewWhy;
}

export interface ReviewQueueConfig {
  enabled: boolean;
  engineUrl: string;
  apiKey: string;
  reviewerKey: string;
}

export function reviewQueueConfig(env: Record<string, string | undefined> = process.env): ReviewQueueConfig {
  const flag = (env.LELU_DASHBOARD_REVIEW_QUEUE ?? "").trim().toLowerCase();
  return {
    enabled: ["on", "true", "1", "yes"].includes(flag),
    engineUrl: (env.LELU_ENGINE_URL ?? "http://localhost:8082").replace(/\/$/, ""),
    apiKey: env.LELU_API_KEY ?? "",
    reviewerKey: env.LELU_DASHBOARD_REVIEWER_KEY ?? "",
  };
}

export class ReviewQueueError extends Error {
  constructor(message: string, readonly status: number) {
    super(message);
  }
}

async function engineJSON(cfg: ReviewQueueConfig, path: string, init: RequestInit): Promise<Record<string, unknown>> {
  let res: Response;
  try {
    res = await fetch(`${cfg.engineUrl}${path}`, { ...init, cache: "no-store" });
  } catch {
    throw new ReviewQueueError("The engine could not be reached.", 502);
  }
  const body = (await res.json().catch(() => null)) as Record<string, unknown> | null;
  if (!res.ok) {
    const msg = body && typeof body.error === "string" ? body.error : `The engine answered ${res.status}.`;
    // 404 and 409 (already resolved) are the caller's to see; the rest is an upstream fault.
    throw new ReviewQueueError(msg, res.status === 404 || res.status === 409 ? res.status : 502);
  }
  return body ?? {};
}

const isID = (id: string) => /^[A-Za-z0-9-]{1,64}$/.test(id);

export async function listPendingReviews(
  cfg: ReviewQueueConfig,
  limit = 50,
  offset = 0,
): Promise<{ items: ReviewItem[]; total: number }> {
  const l = Math.min(Math.max(Math.trunc(limit) || 50, 1), 200);
  const o = Math.max(Math.trunc(offset) || 0, 0);
  const body = await engineJSON(cfg, `/v1/queue/pending?limit=${l}&offset=${o}`, {
    headers: { Authorization: `Bearer ${cfg.apiKey}` },
  });
  return {
    items: Array.isArray(body.items) ? (body.items as ReviewItem[]) : [],
    total: typeof body.total === "number" ? body.total : 0,
  };
}

export async function getReview(cfg: ReviewQueueConfig, id: string): Promise<ReviewItem> {
  if (!isID(id)) throw new ReviewQueueError("Not found", 404);
  return (await engineJSON(cfg, `/v1/queue/${id}`, {
    headers: { Authorization: `Bearer ${cfg.apiKey}` },
  })) as unknown as ReviewItem;
}

export type ResolveInput = { decision: "approve" | "deny"; note: string };

/** Validates a resolve request body; returns an error message when invalid. */
export function parseResolveBody(body: unknown): ResolveInput | string {
  if (!body || typeof body !== "object") return "Send a JSON body.";
  const b = body as Record<string, unknown>;
  if (b.decision !== "approve" && b.decision !== "deny") return 'decision must be "approve" or "deny".';
  const note = typeof b.note === "string" ? b.note.trim() : "";
  if (note.length > 1000) return "note must be at most 1000 characters.";
  if (b.decision === "deny" && !note) return "Say why you are denying it.";
  return { decision: b.decision, note };
}

export async function resolveReview(cfg: ReviewQueueConfig, id: string, input: ResolveInput): Promise<Record<string, unknown>> {
  if (!isID(id)) throw new ReviewQueueError("Not found", 404);
  if (!cfg.reviewerKey) {
    throw new ReviewQueueError("LELU_DASHBOARD_REVIEWER_KEY is not set, so the dashboard cannot approve or deny.", 503);
  }
  return engineJSON(cfg, `/v1/queue/${id}/${input.decision}`, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-Lelu-Reviewer-Key": cfg.reviewerKey },
    // The engine takes the reviewer's name from the credential, not from here.
    body: JSON.stringify({ resolved_by: "dashboard", note: input.note }),
  });
}
