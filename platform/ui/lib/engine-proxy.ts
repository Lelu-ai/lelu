// Request shaping for the cloud's engine-compatible endpoint,
// POST /v1/agent/authorize (app/v1/agent/authorize/route.ts).
//
// The SDKs (TypeScript, Python, Go) call the engine's own API shape at
// {baseUrl}/v1/agent/authorize. The cloud proxies that path to the real
// engine so `lelu({ baseUrl: "https://lelu-ai.com", apiKey })` works. The
// caller's body is untrusted: only the fields below are forwarded, and the
// identity fields (actor, tenant_id, acting_for) are always set by the cloud
// from the API key, never taken from the request.
//
// Kept free of Next.js and database imports so it can be unit tested
// (scripts/engine-proxy.test.mjs).

/** Policy scope every cloud customer runs under (see config/auth.yaml). */
export const CLOUD_ACTOR = "cloud_customer";

const MAX_ACTION_LEN = 128;
const MAX_SCOPE_LEN = 128;
const MAX_SESSION_ID_LEN = 128;

export type EngineAuthorizeBody = {
  actor: string;
  action: string;
  tenant_id: string;
  acting_for: string;
  confidence?: number;
  confidence_signal?: Record<string, unknown>;
  scope?: string;
  args?: Record<string, unknown>;
  resource?: Record<string, string>;
  session_id?: string;
};

export type BuildResult = { ok: true; body: EngineAuthorizeBody } | { ok: false; error: string };

function isPlainObject(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function isFiniteNumber(v: unknown): v is number {
  return typeof v === "number" && Number.isFinite(v);
}

function numberArray(v: unknown): number[] | null {
  if (!Array.isArray(v) || v.length === 0) return null;
  return v.every(isFiniteNumber) ? (v as number[]) : null;
}

/** The token of an Authorization header, or "". The scheme is case-insensitive (RFC 9110). */
export function bearerToken(header: string | null | undefined): string {
  return /^bearer +(.*)$/i.exec(header ?? "")?.[1].trim() ?? "";
}

/** The engine's default limit on a request body (LELU_MAX_BODY_BYTES). */
export const MAX_ENGINE_BODY_BYTES = 256 * 1024;

export const TOO_LARGE_ERROR = `The request is too large: at most ${MAX_ENGINE_BODY_BYTES / 1024} KB, including 'args'. Nothing was authorized.`;

/**
 * The body to send to the engine, or null when the engine would refuse its
 * size. Checked before the quota, so an oversized call costs nothing.
 */
export function engineRequestBody(body: unknown): string | null {
  const json = JSON.stringify(body);
  return Buffer.byteLength(json, "utf8") > MAX_ENGINE_BODY_BYTES ? null : json;
}

/** Keys of a `context` object the authorize route reads itself. */
const CONTEXT_SETTINGS = new Set(["confidence", "confidence_signal", "signal", "actor", "sessionId", "session_id"]);

/**
 * The text of a `context` object that is not a setting, for the injection
 * screen. It used to be dropped, so an injection was caught in a string
 * context and not in an object.
 */
export function contextText(context: unknown): string {
  if (!isPlainObject(context)) return "";
  const rest = Object.entries(context).filter(([k]) => !CONTEXT_SETTINGS.has(k));
  return rest.length ? JSON.stringify(Object.fromEntries(rest)) : "";
}

/**
 * How long the cloud waits for the engine. It answers in well under a second
 * when healthy; keeping this below the SDKs' 5-second default means an
 * unreachable engine reaches SDK users as a clear 503, not as their own
 * client timeout.
 */
export const ENGINE_TIMEOUT_MS = 4_000;

// Copies only the fields of confidence.Signal (engine/internal/confidence/
// extract.go and consistency.go). The engine does the real validation and scoring; this only
// stops unexpected keys and types from being forwarded.
export function cleanConfidenceSignal(
  v: unknown,
): { ok: true; signal: Record<string, unknown> } | { ok: false; error: string } {
  if (!isPlainObject(v)) return { ok: false, error: "'confidence_signal' must be an object." };
  const hasConsistency = v.consistency !== undefined && v.consistency !== null;
  // A consistency signal (#378) may leave the provider out; a token-level
  // one names it.
  if (v.provider !== undefined && v.provider !== null && typeof v.provider !== "string") {
    return { ok: false, error: "'confidence_signal.provider' must be a string." };
  }
  if (!hasConsistency && !v.provider) {
    return { ok: false, error: "'confidence_signal.provider' is required." };
  }
  const signal: Record<string, unknown> = v.provider ? { provider: v.provider } : {};
  if (hasConsistency) {
    const c = v.consistency;
    if (!isPlainObject(c)) return { ok: false, error: "'confidence_signal.consistency' must be an object." };
    const consistency: Record<string, unknown> = {};
    if (c.method !== undefined && c.method !== null) {
      if (typeof c.method !== "string") return { ok: false, error: "'confidence_signal.consistency.method' must be a string." };
      consistency.method = c.method;
    }
    for (const key of ["samples", "agreeing"] as const) {
      if (c[key] === undefined || c[key] === null) continue;
      if (!Number.isInteger(c[key])) return { ok: false, error: `'confidence_signal.consistency.${key}' must be an integer.` };
      consistency[key] = c[key];
    }
    if (c.score !== undefined && c.score !== null) {
      if (!isFiniteNumber(c.score)) return { ok: false, error: "'confidence_signal.consistency.score' must be a number." };
      consistency.score = c.score;
    }
    signal.consistency = consistency;
  }
  for (const key of ["token_logprobs", "token_probabilities"] as const) {
    if (v[key] === undefined || v[key] === null) continue;
    const arr = numberArray(v[key]);
    if (!arr) return { ok: false, error: `'confidence_signal.${key}' must be a non-empty array of numbers.` };
    signal[key] = arr;
  }
  for (const key of ["entropy", "entropy_max"] as const) {
    if (v[key] === undefined || v[key] === null) continue;
    if (!isFiniteNumber(v[key])) return { ok: false, error: `'confidence_signal.${key}' must be a number.` };
    signal[key] = v[key];
  }
  return { ok: true, signal };
}

/**
 * The session id forwarded to the engine for session taint tracking. The
 * caller picks its own session ids, so the cloud prefixes them with the
 * tenant: two customers using the same id (say "default") never share a
 * session. Returns undefined when there is none, or an error for a bad value.
 */
export function namespacedSessionId(
  v: unknown,
  userId: string,
): { ok: true; sessionId?: string } | { ok: false; error: string } {
  if (v === undefined || v === null || v === "") return { ok: true };
  if (typeof v !== "string" || v.length > MAX_SESSION_ID_LEN) {
    return { ok: false, error: `'session_id' must be a string of ${MAX_SESSION_ID_LEN} characters or less.` };
  }
  return { ok: true, sessionId: `${userId}:${v}` };
}

/**
 * Validates an engine-shaped authorize request from a cloud customer and
 * builds the body forwarded to the engine. `userId` is the owner of the API
 * key that authenticated the request.
 */
export function buildEngineAuthorizeBody(input: unknown, userId: string): BuildResult {
  if (!isPlainObject(input)) return { ok: false, error: "Request body must be a JSON object." };

  const action = typeof input.action === "string" ? input.action.trim() : "";
  if (!action) return { ok: false, error: "'action' is required and must be a non-empty string." };
  if (action.length > MAX_ACTION_LEN) {
    return { ok: false, error: `'action' must be ${MAX_ACTION_LEN} characters or less.` };
  }

  const body: EngineAuthorizeBody = {
    actor: CLOUD_ACTOR,
    action,
    tenant_id: userId,
    acting_for: userId,
  };

  if (input.confidence !== undefined && input.confidence !== null) {
    const c = input.confidence;
    if (!isFiniteNumber(c) || c < 0 || c > 1) {
      return { ok: false, error: "'confidence' must be a number between 0 and 1." };
    }
    body.confidence = c;
  }

  if (input.confidence_signal !== undefined && input.confidence_signal !== null) {
    const sig = cleanConfidenceSignal(input.confidence_signal);
    if (!sig.ok) return sig;
    body.confidence_signal = sig.signal;
  }

  if (input.scope !== undefined && input.scope !== null && input.scope !== "") {
    if (typeof input.scope !== "string" || input.scope.length > MAX_SCOPE_LEN) {
      return { ok: false, error: `'scope' must be a string of ${MAX_SCOPE_LEN} characters or less.` };
    }
    body.scope = input.scope;
  }

  if (input.args !== undefined && input.args !== null) {
    if (!isPlainObject(input.args)) return { ok: false, error: "'args' must be an object." };
    body.args = input.args;
  }

  if (input.resource !== undefined && input.resource !== null) {
    const r = input.resource;
    if (!isPlainObject(r)) {
      return { ok: false, error: "'resource' must be an object of string, number or boolean values." };
    }
    // Sent on as strings, the form the engine turns numbers and booleans into.
    const resource: [string, string][] = [];
    for (const [k, v] of Object.entries(r)) {
      if (typeof v !== "string" && typeof v !== "boolean" && !(typeof v === "number" && Number.isFinite(v))) {
        return { ok: false, error: `'resource.${k}' must be a string, number or boolean.` };
      }
      resource.push([k, String(v)]);
    }
    body.resource = Object.fromEntries(resource);
  }

  // The SDKs send context.sessionId as top-level session_id.
  const session = namespacedSessionId(input.session_id, userId);
  if (!session.ok) return session;
  if (session.sessionId) body.session_id = session.sessionId;

  return { ok: true, body };
}

/**
 * The call's arguments on POST /api/v1/authorize. Anything but an object is
 * refused, as on /v1/agent/authorize: the engine's SQL, shell and injection
 * checks only read an object, and a string used to be dropped, so the call was
 * decided as if it had no arguments.
 */
export function parseArgs(
  v: unknown,
): { ok: true; args?: Record<string, unknown> } | { ok: false; error: string } {
  if (v === undefined || v === null) return { ok: true };
  if (isPlainObject(v)) return { ok: true, args: v };
  return {
    ok: false,
    error: "'args' must be an object." + (typeof v === "string" ? " Parse a JSON string of arguments before sending it." : ""),
  };
}

export type EngineDecision = "allow" | "deny" | "human_review" | "compute";

/** Same precedence the SDKs use: compute, then human review, then allow. */
export function engineDecision(data: {
  allowed?: boolean;
  requires_human_review?: boolean;
  compute?: boolean;
}): EngineDecision {
  if (data.compute) return "compute";
  if (data.requires_human_review) return "human_review";
  if (data.allowed) return "allow";
  return "deny";
}

// ── Responses the cloud shapes for its customers ────────────────────────────

/** Where the docs explain how to send a confidence signal. */
export const CONFIDENCE_DOCS_URL = "https://lelu-ai.com/docs/confidence#providing-confidence";

/** Stable start of every engine reason for a call without a confidence signal. */
export const MISSING_CONFIDENCE_PREFIX = "no confidence signal detected";

/**
 * The engine's reason, as a cloud customer should read it. For a call without
 * a confidence signal the engine appends advice for whoever runs it ("set
 * CONFIDENCE_MISSING_MODE=review on the engine"), which a cloud customer
 * cannot follow. That advice is replaced with how to send a signal from the
 * SDKs. The outcome ("request denied") is kept as the engine wrote it; the
 * decision itself is never changed here. Every other reason passes through.
 */
export function cloudReason(reason: string | undefined | null): string {
  if (typeof reason !== "string") return "";
  if (!reason.toLowerCase().startsWith(MISSING_CONFIDENCE_PREFIX)) return reason;
  // "no confidence signal detected; request denied — pass a ..." -> the part
  // before the engine's hint.
  const outcome = /^no confidence signal detected(?:;[^—,.]*[^—,.\s])?/i.exec(reason)?.[0] ?? MISSING_CONFIDENCE_PREFIX;
  return (
    `${outcome}. The hosted engine requires a confidence signal derived from your LLM provider's response: ` +
    "with the TypeScript SDK pass context: { signal: LeluClient.signalFrom.openai(completion) }, " +
    "with the Python SDK AgentContext(confidence_signal=LeluClient.signal_from.openai(completion)), " +
    `or send confidence_signal in the request body. See ${CONFIDENCE_DOCS_URL}`
  );
}

/** Added to a human_review reason while the hosted review queue is off. */
export const REVIEW_UNAVAILABLE =
  "The review queue is not available on the hosted cloud yet, so nobody can approve this call: treat it as not allowed.";

/**
 * While the hosted queue is off, a human_review answer must not hand out a
 * review_id: every /v1/queue route answers 501, so a caller would wait on a
 * review nobody can resolve. The decision itself is unchanged.
 */
export function withoutReviewQueue<T extends { requires_human_review?: boolean; review_id?: unknown; reason?: string }>(
  data: T,
  queueEnabled: boolean,
): T {
  if (queueEnabled || !data.requires_human_review) return data;
  const out = { ...data, reason: data.reason ? `${data.reason}. ${REVIEW_UNAVAILABLE}` : REVIEW_UNAVAILABLE };
  delete out.review_id;
  return out;
}

export type EngineRejection = { status: 400 | 413 | 429; body: Record<string, unknown>; retryAfter?: string };

/**
 * The engine answers a malformed request with 400, an oversized one with 413
 * and a busy tenant with 429. All are the caller's to see, so the cloud passes them through with the
 * engine's JSON body (and Retry-After, if the engine sent one). Returns null
 * for anything else, which the routes report as a 502: a real upstream fault.
 */
export function engineRejection(status: number, data: unknown, retryAfter?: string | null): EngineRejection | null {
  if (status === 413) return { status, body: { error: TOO_LARGE_ERROR } };
  if (status !== 400 && status !== 429) return null;
  if (!isPlainObject(data)) return null;
  const error =
    typeof data.error === "string" && data.error ? data.error : "The authorization engine rejected the request.";
  return { status, body: { ...data, error }, ...(retryAfter ? { retryAfter } : {}) };
}

// ── Engine routes the cloud does not serve ──────────────────────────────────

export const HUMAN_REVIEW_DOCS_URL = "https://lelu-ai.com/docs/approvals#hosted-cloud";

/**
 * The JSON 501 for an engine path under /v1/ that the hosted cloud does not
 * serve (app/v1/[...path]/route.ts). Without it these paths got the site's
 * HTML 404 page, and the SDKs failed with "Unexpected token '<'".
 */
export function unsupportedEngineRoute(path: readonly string[]): { status: 501; body: { error: string; docs: string; path: string } } {
  const p = `/v1/${path.map((s) => encodeURIComponent(s)).join("/")}`;
  if (path[0] === "grants") {
    return {
      status: 501,
      body: {
        error:
          "standing grants are not available on the hosted cloud yet: approve each review with scope \"once\" (the default) through /v1/queue/{id}/approve or the dashboard.",
        docs: HUMAN_REVIEW_DOCS_URL,
        path: p,
      },
    };
  }
  // Only while the hosted queue is off (LELU_HOSTED_REVIEWER_KEY unset):
  // otherwise app/v1/queue serves these paths (lib/hosted-review-queue.ts).
  if (path[0] === "queue") {
    return {
      status: 501,
      body: {
        error:
          "human review queue is not available on the hosted cloud yet: a human_review decision cannot be looked up, approved or redeemed here. Treat it as not allowed, or self-host the engine for review flows.",
        docs: HUMAN_REVIEW_DOCS_URL,
        path: p,
      },
    };
  }
  return {
    status: 501,
    body: {
      error: `${p} is not available on the hosted cloud yet. The cloud serves POST /v1/agent/authorize; other engine endpoints need a self-hosted engine.`,
      docs: "https://lelu-ai.com/docs/installation",
      path: p,
    },
  };
}
