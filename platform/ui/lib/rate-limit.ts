// Fixed-window rate limiter backed by Postgres when DATABASE_URL / POSTGRES_URL
// is configured, with an in-memory fallback for single-instance / unit-test runs.
//
// Kept free of top-level Next.js / postgres imports so it can be unit tested
// directly (scripts/security.test.mjs).

export interface RateLimitResult {
  allowed: boolean;
  /** Requests left in the current window after this one. */
  remaining: number;
  /** Seconds until the window resets; for the Retry-After header. */
  retryAfter: number;
}

export interface SharedRateLimitStore {
  increment(scopedKey: string, windowMs: number, nowMs: number): Promise<{ count: number; resetAtMs: number }>;
}

interface Window {
  count: number;
  resetAt: number;
}

// Above this many tracked keys, expired windows are swept before adding more,
// so a flood of distinct keys cannot grow memory without bound.
const SWEEP_THRESHOLD = 10_000;

let checkCounter = 0;

async function postgresIncrement(scopedKey: string, windowMs: number, nowMs: number): Promise<{ count: number; resetAtMs: number }> {
  const { db, ensureSchema } = await import("./db");
  await ensureSchema();
  const sql = db();
  const nowDate = new Date(nowMs);
  const resetDate = new Date(nowMs + windowMs);

  const rows = await sql<{ count: number; reset_at: Date }[]>`
    INSERT INTO lelu_rate_limits (key, count, reset_at)
    VALUES (${scopedKey}, 1, ${resetDate})
    ON CONFLICT (key) DO UPDATE SET
      count = CASE
        WHEN lelu_rate_limits.reset_at <= ${nowDate} THEN 1
        ELSE lelu_rate_limits.count + 1
      END,
      reset_at = CASE
        WHEN lelu_rate_limits.reset_at <= ${nowDate} THEN ${resetDate}
        ELSE lelu_rate_limits.reset_at
      END
    RETURNING count, reset_at
  `;

  if (++checkCounter % 1000 === 0) {
    void sql`DELETE FROM lelu_rate_limits WHERE reset_at < ${nowDate}`.catch(() => {});
  }

  const row = rows[0]!;
  return { count: Number(row.count), resetAtMs: new Date(row.reset_at).getTime() };
}

export function createRateLimiter(opts: { limit: number; windowMs: number; prefix?: string; store?: SharedRateLimitStore }) {
  const windows = new Map<string, Window>();
  const prefix = opts.prefix ?? "rl";

  function sweep(now: number) {
    for (const [k, w] of windows) if (w.resetAt <= now) windows.delete(k);
    // Still full of live windows: drop the oldest entries (Map keeps insertion order).
    if (windows.size >= SWEEP_THRESHOLD) {
      let excess = windows.size - SWEEP_THRESHOLD + 1;
      for (const k of windows.keys()) {
        if (excess-- <= 0) break;
        windows.delete(k);
      }
    }
  }

  function checkLocal(key: string, now: number = Date.now()): RateLimitResult {
    let w = windows.get(key);
    if (!w || w.resetAt <= now) {
      if (!w && windows.size >= SWEEP_THRESHOLD) sweep(now);
      w = { count: 0, resetAt: now + opts.windowMs };
      windows.set(key, w);
    }
    w.count++;
    const retryAfter = Math.max(1, Math.ceil((w.resetAt - now) / 1000));
    if (w.count > opts.limit) return { allowed: false, remaining: 0, retryAfter };
    return { allowed: true, remaining: opts.limit - w.count, retryAfter };
  }

  return {
    check: checkLocal,
    async checkShared(key: string, now: number = Date.now()): Promise<RateLimitResult> {
      const store = opts.store ?? (process.env["DATABASE_URL"] || process.env["POSTGRES_URL"]
        ? { increment: postgresIncrement }
        : undefined);
      if (!store) {
        return checkLocal(key, now);
      }
      try {
        const { count, resetAtMs } = await store.increment(`${prefix}:${key}`, opts.windowMs, now);
        const retryAfter = Math.max(1, Math.ceil((resetAtMs - now) / 1000));
        if (count > opts.limit) return { allowed: false, remaining: 0, retryAfter };
        return { allowed: true, remaining: opts.limit - count, retryAfter };
      } catch (err) {
        console.warn("[rate-limit] shared store unavailable, falling back to memory:", err instanceof Error ? err.message : err);
        return checkLocal(key, now);
      }
    },
    /** Number of keys tracked in memory; for tests. */
    size(): number {
      return windows.size;
    },
  };
}

/** Parses TRUSTED_PROXY_DEPTH (default 1). 0 disables proxy header trust. */
export function parseTrustedProxyDepth(raw: string | undefined = process.env["TRUSTED_PROXY_DEPTH"]): number {
  if (raw === undefined || raw.trim() === "") return 1;
  const n = Number.parseInt(raw.trim(), 10);
  if (!Number.isFinite(n) || n < 0) return 1;
  return n;
}

/**
 * The client's IP address as seen by the proxy chain in front of the app.
 * Proxies append the address they received the request from to
 * X-Forwarded-For, so counting `trustedProxyDepth` entries from the right
 * picks the first untrusted hop. Defaults to 1 (single reverse proxy);
 * set TRUSTED_PROXY_DEPTH=0 when exposed directly without a trusted proxy.
 */
export function clientIp(
  headers: { get(name: string): string | null },
  trustedProxyDepth: number = parseTrustedProxyDepth(),
): string {
  if (trustedProxyDepth <= 0) return "unknown";
  const xff = headers.get("x-forwarded-for");
  if (xff) {
    const parts = xff.split(",").map((p) => p.trim()).filter(Boolean);
    if (parts.length > 0) {
      const idx = Math.max(0, parts.length - trustedProxyDepth);
      return parts[idx]!;
    }
  }
  return headers.get("x-real-ip")?.trim() || "unknown";
}

/** The 429 a route returns when a limiter refuses a request. */
export function rateLimitedResponse(r: RateLimitResult): Response {
  return new Response(JSON.stringify({ error: "Too many requests. Please wait and try again." }), {
    status: 429,
    headers: { "Content-Type": "application/json", "Retry-After": String(r.retryAfter) },
  });
}

// ── Shared limiters ──────────────────────────────────────────────────────────

const MINUTE = 60_000;

/** Sign-in attempts: per IP, and per email so one account can't be guessed from many IPs. */
export const loginByIp = createRateLimiter({ limit: 20, windowMs: 10 * MINUTE, prefix: "login:ip" });
export const loginByEmail = createRateLimiter({ limit: 10, windowMs: 10 * MINUTE, prefix: "login:email" });
/** Account creation, per IP. */
export const registerByIp = createRateLimiter({ limit: 5, windowMs: 60 * MINUTE, prefix: "register:ip" });
/** Emails sent on request (password reset, verification resend), per IP and per address. */
export const emailByIp = createRateLimiter({ limit: 10, windowMs: 60 * MINUTE, prefix: "email:ip" });
export const emailByAddress = createRateLimiter({ limit: 3, windowMs: 60 * MINUTE, prefix: "email:addr" });
/** Password-reset token redemption, per IP. */
export const resetByIp = createRateLimiter({ limit: 20, windowMs: 60 * MINUTE, prefix: "reset:ip" });
/** The public sandbox, which drives the real engine, per IP. */
export const sandboxByIp = createRateLimiter({ limit: 30, windowMs: MINUTE, prefix: "sandbox:ip" });
/** The unauthenticated policy simulator, per IP. */
export const simulatorByIp = createRateLimiter({ limit: 30, windowMs: MINUTE, prefix: "simulator:ip" });
