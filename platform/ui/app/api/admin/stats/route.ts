import { NextResponse } from "next/server";
import { getAdminUser } from "@/lib/auth";
import { db, ensureSchema } from "@/lib/db";

export const dynamic = "force-dynamic";
export const maxDuration = 30;

// Internal analytics — owner/admin only. Aggregates platform-wide metrics
// (users, activity, credentials, authorization decisions) from Postgres.
//
// Each section is loaded on its own. A section that fails comes back as null
// with its error message in `errors`, so one bad query no longer blanks the
// whole page behind "Failed to load analytics", and the admin can see what
// actually went wrong.
//
// `?days=7|14|30|90` sets the window for the trend sections (signups,
// decisions over time, engine health, top actions, most active). Totals are
// all-time.

const num = (v: unknown) => Number(v ?? 0);
const iso = (v: unknown) => (v instanceof Date ? v.toISOString() : v ? String(v) : null);

const USER_LIST_LIMIT = 500;
const RECENT_EVENTS_LIMIT = 40;
const ALLOWED_DAYS = [7, 14, 30, 90] as const;

export async function GET(req: Request) {
  const admin = await getAdminUser();
  if (!admin) {
    // 404 rather than 403 so the endpoint's existence isn't advertised.
    return NextResponse.json({ error: "Not found" }, { status: 404 });
  }

  const requested = Number(new URL(req.url).searchParams.get("days"));
  const days = (ALLOWED_DAYS as readonly number[]).includes(requested) ? requested : 30;
  // Passed to SQL as an interval string built only from the allow-listed number.
  const windowInterval = `${days} days`;

  const errors: Record<string, string> = {};

  // Tables normally exist already; if the setup step fails, still try the
  // queries and report the setup error alongside whatever they return.
  try {
    await ensureSchema();
  } catch (err) {
    console.error("[admin/stats] schema", err);
    errors.schema = err instanceof Error ? err.message : String(err);
  }

  let sql: ReturnType<typeof db>;
  try {
    sql = db();
  } catch (err) {
    console.error("[admin/stats] db", err);
    return NextResponse.json(
      { error: err instanceof Error ? err.message : "Database is not configured" },
      { status: 500 },
    );
  }

  async function section<T>(name: string, run: () => Promise<T>): Promise<T | null> {
    try {
      return await run();
    } catch (err) {
      console.error(`[admin/stats] ${name}`, err);
      errors[name] = err instanceof Error ? err.message : String(err);
      return null;
    }
  }

  const [
    users,
    active,
    resources,
    decisions,
    signupTrend,
    decisionTrend,
    health,
    funnel,
    plans,
    topActions,
    recentEvents,
    userList,
    topActive,
  ] = await Promise.all([
    section("users", async () => {
      const [u] = await sql`
        SELECT
          COUNT(*)                                                          AS total,
          COUNT(*) FILTER (WHERE email_verified)                            AS verified,
          COUNT(*) FILTER (WHERE created_at > NOW() - INTERVAL '24 hours')  AS new_24h,
          COUNT(*) FILTER (WHERE created_at > NOW() - INTERVAL '7 days')    AS new_7d,
          COUNT(*) FILTER (WHERE created_at > NOW() - INTERVAL '30 days')   AS new_30d,
          COUNT(*) FILTER (WHERE created_at > NOW() - ${windowInterval}::interval) AS new_window,
          COUNT(*) FILTER (WHERE created_at <= NOW() - ${windowInterval}::interval
                             AND created_at > NOW() - 2 * ${windowInterval}::interval) AS new_prev_window
        FROM lelu_users
      `;
      return {
        total: num(u.total),
        verified: num(u.verified),
        unverified: num(u.total) - num(u.verified),
        new24h: num(u.new_24h),
        new7d: num(u.new_7d),
        new30d: num(u.new_30d),
        newWindow: num(u.new_window),
        newPrevWindow: num(u.new_prev_window),
      };
    }),

    // Distinct users who logged in, made a live authorization call, or used
    // an API key within the window.
    section("active", async () => {
      const [a] = await sql`
        SELECT
          COUNT(*) FILTER (WHERE last_active > NOW() - INTERVAL '24 hours') AS active_24h,
          COUNT(*) FILTER (WHERE last_active > NOW() - INTERVAL '7 days')   AS active_7d,
          COUNT(*) FILTER (WHERE last_active > NOW() - INTERVAL '30 days')  AS active_30d
        FROM (
          SELECT user_id, MAX(ts) AS last_active FROM (
            SELECT id AS user_id, last_login_at AS ts FROM lelu_users WHERE last_login_at IS NOT NULL
            UNION ALL
            SELECT user_id, created_at AS ts FROM lelu_audit_events
              WHERE user_id IS NOT NULL AND created_at > NOW() - INTERVAL '30 days'
            UNION ALL
            SELECT user_id, last_used_at AS ts FROM lelu_api_keys WHERE last_used_at IS NOT NULL
          ) evt
          GROUP BY user_id
        ) per_user
      `;
      return { d1: num(a.active_24h), d7: num(a.active_7d), d30: num(a.active_30d) };
    }),

    section("resources", async () => {
      const [c] = await sql`
        SELECT
          (SELECT COUNT(*) FROM lelu_api_keys WHERE NOT revoked)      AS active_keys,
          (SELECT COUNT(*) FROM lelu_api_keys)                        AS total_keys,
          (SELECT COUNT(*) FROM lelu_agents WHERE status = 'active')  AS active_agents,
          (SELECT COUNT(*) FROM lelu_agents)                          AS total_agents,
          (SELECT COUNT(*) FROM lelu_policies WHERE is_active)        AS active_policies
      `;
      return {
        activeKeys: num(c.active_keys),
        totalKeys: num(c.total_keys),
        activeAgents: num(c.active_agents),
        totalAgents: num(c.total_agents),
        activePolicies: num(c.active_policies),
      };
    }),

    // Real customer calls only (mode 'live'). Calls made with the public
    // sandbox key are counted separately so demo traffic can't inflate them.
    section("decisions", async () => {
      const [d] = await sql`
        SELECT
          COUNT(*) FILTER (WHERE mode = 'live')                                                     AS total,
          COUNT(*) FILTER (WHERE mode = 'live' AND created_at > NOW() - INTERVAL '24 hours')         AS total_24h,
          COUNT(*) FILTER (WHERE mode = 'live' AND created_at > NOW() - ${windowInterval}::interval) AS total_window,
          COUNT(*) FILTER (WHERE mode = 'live' AND created_at <= NOW() - ${windowInterval}::interval
                             AND created_at > NOW() - 2 * ${windowInterval}::interval)               AS total_prev_window,
          COUNT(*) FILTER (WHERE mode = 'live' AND decision = 'allowed')                             AS allowed,
          COUNT(*) FILTER (WHERE mode = 'live' AND decision = 'denied')                              AS denied,
          COUNT(*) FILTER (WHERE mode = 'live' AND decision = 'human_review')                        AS human_review,
          COUNT(*) FILTER (WHERE mode = 'live' AND decision = 'compute')                             AS compute,
          COUNT(*) FILTER (WHERE mode <> 'live')                                                     AS sandbox
        FROM lelu_audit_events
      `;
      return {
        total: num(d.total),
        total24h: num(d.total_24h),
        totalWindow: num(d.total_window),
        totalPrevWindow: num(d.total_prev_window),
        allowed: num(d.allowed),
        denied: num(d.denied),
        humanReview: num(d.human_review),
        compute: num(d.compute),
        sandbox: num(d.sandbox),
      };
    }),

    // One row per day in the window, including days with no signups.
    section("signupTrend", async () => {
      const rows = await sql`
        SELECT to_char(d.day, 'YYYY-MM-DD') AS day, COUNT(u.id) AS count
        FROM generate_series(
               (NOW() - ${windowInterval}::interval)::date + 1,
               NOW()::date,
               INTERVAL '1 day'
             ) AS d(day)
        LEFT JOIN lelu_users u ON u.created_at::date = d.day
        GROUP BY d.day
        ORDER BY d.day
      `;
      return rows.map((r) => ({ day: String(r.day), count: num(r.count) }));
    }),

    // Live decisions per day, split by outcome, including empty days.
    section("decisionTrend", async () => {
      const rows = await sql`
        SELECT
          to_char(d.day, 'YYYY-MM-DD')                         AS day,
          COUNT(e.id) FILTER (WHERE e.decision = 'allowed')      AS allowed,
          COUNT(e.id) FILTER (WHERE e.decision = 'denied')       AS denied,
          COUNT(e.id) FILTER (WHERE e.decision = 'human_review') AS human_review,
          COUNT(e.id) FILTER (WHERE e.decision = 'compute')      AS compute
        FROM generate_series(
               (NOW() - ${windowInterval}::interval)::date + 1,
               NOW()::date,
               INTERVAL '1 day'
             ) AS d(day)
        LEFT JOIN lelu_audit_events e
          ON e.created_at::date = d.day AND e.mode = 'live'
        GROUP BY d.day
        ORDER BY d.day
      `;
      return rows.map((r) => ({
        day: String(r.day),
        allowed: num(r.allowed),
        denied: num(r.denied),
        humanReview: num(r.human_review),
        compute: num(r.compute),
      }));
    }),

    // Engine health over live calls in the window.
    section("health", async () => {
      const [h] = await sql`
        SELECT
          COUNT(*)                                                      AS calls,
          percentile_cont(0.5)  WITHIN GROUP (ORDER BY latency_ms)      AS p50,
          percentile_cont(0.95) WITHIN GROUP (ORDER BY latency_ms)      AS p95,
          AVG(confidence)                                               AS avg_confidence,
          COUNT(*) FILTER (WHERE decision = 'denied')                   AS denied,
          COUNT(*) FILTER (WHERE decision = 'human_review')             AS review,
          COUNT(DISTINCT actor)                                         AS actors,
          COUNT(DISTINCT user_id)                                       AS accounts
        FROM lelu_audit_events
        WHERE mode = 'live' AND created_at > NOW() - ${windowInterval}::interval
      `;
      const calls = num(h.calls);
      return {
        calls,
        p50: h.p50 == null ? null : Math.round(num(h.p50)),
        p95: h.p95 == null ? null : Math.round(num(h.p95)),
        avgConfidence: h.avg_confidence == null ? null : num(h.avg_confidence),
        denyRate: calls ? num(h.denied) / calls : null,
        reviewRate: calls ? num(h.review) / calls : null,
        actors: num(h.actors),
        accounts: num(h.accounts),
      };
    }),

    // Activation funnel: how far accounts get, all-time.
    section("funnel", async () => {
      const [f] = await sql`
        SELECT
          (SELECT COUNT(*) FROM lelu_users)                                               AS signed_up,
          (SELECT COUNT(*) FROM lelu_users WHERE email_verified)                          AS verified,
          (SELECT COUNT(DISTINCT user_id) FROM lelu_api_keys)                             AS created_key,
          (SELECT COUNT(DISTINCT user_id) FROM lelu_audit_events
             WHERE mode = 'live' AND user_id IS NOT NULL)                                 AS live_call,
          (SELECT COUNT(*) FROM (
             SELECT user_id FROM lelu_audit_events
             WHERE mode = 'live' AND user_id IS NOT NULL
             GROUP BY user_id
             HAVING COUNT(DISTINCT created_at::date) >= 3
           ) r)                                                                           AS retained
      `;
      return {
        signedUp: num(f.signed_up),
        verified: num(f.verified),
        createdKey: num(f.created_key),
        liveCall: num(f.live_call),
        retained: num(f.retained),
      };
    }),

    section("plans", async () => {
      const rows = await sql`
        SELECT COALESCE(plan, 'free') AS plan, COUNT(*) AS count
        FROM lelu_users
        GROUP BY COALESCE(plan, 'free')
        ORDER BY count DESC
      `;
      return rows.map((r) => ({ plan: String(r.plan), count: num(r.count) }));
    }),

    // Most-requested actions in the window and how often they're stopped.
    section("topActions", async () => {
      const rows = await sql`
        SELECT
          action,
          COUNT(*)                                          AS total,
          COUNT(*) FILTER (WHERE decision = 'allowed')      AS allowed,
          COUNT(*) FILTER (WHERE decision = 'denied')       AS denied,
          COUNT(*) FILTER (WHERE decision = 'human_review') AS review,
          COUNT(*) FILTER (WHERE decision = 'compute')      AS compute
        FROM lelu_audit_events
        WHERE mode = 'live' AND created_at > NOW() - ${windowInterval}::interval
        GROUP BY action
        ORDER BY total DESC
        LIMIT 10
      `;
      return rows.map((r) => ({
        action: String(r.action),
        total: num(r.total),
        allowed: num(r.allowed),
        denied: num(r.denied),
        review: num(r.review),
        compute: num(r.compute),
      }));
    }),

    // Latest live decisions across all accounts.
    section("recentEvents", async () => {
      const rows = await sql`
        SELECT e.trace_id, e.actor, e.action, e.decision, e.reason, e.confidence,
               e.latency_ms, e.created_at, u.email
        FROM lelu_audit_events e
        LEFT JOIN lelu_users u ON u.id = e.user_id
        WHERE e.mode = 'live'
        ORDER BY e.created_at DESC
        LIMIT ${RECENT_EVENTS_LIMIT}
      `;
      return rows.map((r) => ({
        traceId: String(r.trace_id ?? ""),
        actor: String(r.actor),
        action: String(r.action),
        decision: String(r.decision),
        reason: String(r.reason ?? ""),
        confidence: num(r.confidence),
        latencyMs: num(r.latency_ms),
        createdAt: iso(r.created_at) ?? "",
        email: r.email ? String(r.email) : null,
      }));
    }),

    // Every account, newest first, verified or not, so unverified signups can
    // be followed up. Includes usage so the admin can see who is actually
    // using the product.
    section("users list", async () => {
      const rows = await sql`
        SELECT
          u.id, u.name, u.email, u.email_verified, u.plan, u.created_at, u.last_login_at,
          COALESCE(k.keys, 0)    AS keys,
          COALESCE(e.calls, 0)   AS calls_30d,
          e.last_call_at
        FROM lelu_users u
        LEFT JOIN (
          SELECT user_id, COUNT(*) FILTER (WHERE NOT revoked) AS keys
          FROM lelu_api_keys GROUP BY user_id
        ) k ON k.user_id = u.id
        LEFT JOIN (
          SELECT user_id, COUNT(*) AS calls, MAX(created_at) AS last_call_at
          FROM lelu_audit_events
          WHERE mode = 'live' AND created_at > NOW() - INTERVAL '30 days'
          GROUP BY user_id
        ) e ON e.user_id = u.id
        ORDER BY u.created_at DESC
        LIMIT ${USER_LIST_LIMIT}
      `;
      return rows.map((r) => ({
        id: String(r.id),
        name: String(r.name ?? ""),
        email: String(r.email ?? ""),
        emailVerified: Boolean(r.email_verified),
        plan: String(r.plan ?? "free"),
        createdAt: iso(r.created_at) ?? "",
        lastLoginAt: iso(r.last_login_at),
        keys: num(r.keys),
        calls30d: num(r.calls_30d),
        lastCallAt: iso(r.last_call_at),
      }));
    }),

    // Most active users by live call volume in the window.
    section("topActive", async () => {
      const rows = await sql`
        SELECT u.id, u.email, u.name, COUNT(*) AS events
        FROM lelu_audit_events e
        JOIN lelu_users u ON u.id = e.user_id
        WHERE e.created_at > NOW() - ${windowInterval}::interval AND e.mode = 'live'
        GROUP BY u.id, u.email, u.name
        ORDER BY events DESC
        LIMIT 10
      `;
      return rows.map((r) => ({ id: String(r.id), email: String(r.email), name: String(r.name ?? ""), events: num(r.events) }));
    }),
  ]);

  return NextResponse.json({
    generatedAt: new Date().toISOString(),
    days,
    users,
    active,
    resources,
    decisions,
    signupTrend,
    decisionTrend,
    health,
    funnel,
    plans,
    topActions,
    recentEvents,
    userList,
    userListLimit: USER_LIST_LIMIT,
    topActive,
    errors,
  });
}
