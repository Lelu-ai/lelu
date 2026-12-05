// Small fixed-window rate limiter kept in process memory.
//
// It is per instance: each server process (or serverless instance) counts on
// its own, so the real limit across N instances is up to N times the number
// given here, and a restart clears it. It is a brake on brute force and
// abuse from a single source, not an exact quota. Move it to a shared store
// (Redis, Postgres) if the dashboard runs on many instances.
//
// Kept free of Next.js imports so it can be unit tested
// (scripts/rate-limit.test.mjs).

export interface RateLimitResult {
  allowed: boolean;
  /** Requests left in the current window after this one. */
  remaining: number;
  /** Seconds until the window resets; for the Retry-After header. */
  retryAfter: number;
}

interface Window {
  count: number;
  resetAt: number;
}

// Above this many tracked keys, expired windows are swept before adding more,
// so a flood of distinct keys cannot grow memory without bound.
const SWEEP_THRESHOLD = 10_000;

export function createRateLimiter(opts: { limit: number; windowMs: number }) {
  const windows = new Map<string, Window>();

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

  return {
    check(key: string, now: number = Date.now()): RateLimitResult {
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
    },
    /** Number of keys tracked; for tests. */
    size(): number {
      return windows.size;
    },
  };
}

/**
 * The client's IP address as seen by the proxy in front of the app.
 * Proxies append the address they received the request from to
 * X-Forwarded-For, so the last entry is the one a client cannot forge when
 * one proxy (Vercel, Caddy, nginx) sits in front. Falls back to X-Real-IP.
 * When the app is exposed with no proxy at all, both headers are under the
 * client's control and no header-based limit is reliable.
 */
export function clientIp(headers: { get(name: string): string | null }): string {
  const xff = headers.get("x-forwarded-for");
  if (xff) {
    const parts = xff.split(",").map((p) => p.trim()).filter(Boolean);
    if (parts.length > 0) return parts[parts.length - 1];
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
export const loginByIp = createRateLimiter({ limit: 20, windowMs: 10 * MINUTE });
export const loginByEmail = createRateLimiter({ limit: 10, windowMs: 10 * MINUTE });
/** Account creation, per IP. */
export const registerByIp = createRateLimiter({ limit: 5, windowMs: 60 * MINUTE });
/** Emails sent on request (password reset, verification resend), per IP and per address. */
export const emailByIp = createRateLimiter({ limit: 10, windowMs: 60 * MINUTE });
export const emailByAddress = createRateLimiter({ limit: 3, windowMs: 60 * MINUTE });
/** Password-reset token redemption, per IP. */
export const resetByIp = createRateLimiter({ limit: 20, windowMs: 60 * MINUTE });
/** The public sandbox, which drives the real engine, per IP. */
export const sandboxByIp = createRateLimiter({ limit: 30, windowMs: MINUTE });
/** The unauthenticated policy simulator, per IP. */
export const simulatorByIp = createRateLimiter({ limit: 30, windowMs: MINUTE });
