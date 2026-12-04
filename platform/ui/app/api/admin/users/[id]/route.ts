import { type NextRequest, NextResponse } from "next/server";
import { getAdminUser } from "@/lib/auth";
import { db } from "@/lib/db";

export const dynamic = "force-dynamic";
export const maxDuration = 30;

// One account, in detail, for the admin user drawer — owner/admin only.
// Read-only: profile, API keys (prefix only, never the key), resource counts,
// decision mix, and the latest live calls.

const num = (v: unknown) => Number(v ?? 0);
const iso = (v: unknown) => (v instanceof Date ? v.toISOString() : v ? String(v) : null);

export async function GET(_req: NextRequest, { params }: { params: Promise<{ id: string }> }) {
  const admin = await getAdminUser();
  if (!admin) {
    // 404 rather than 403 so the endpoint's existence isn't advertised.
    return NextResponse.json({ error: "Not found" }, { status: 404 });
  }

  const { id } = await params;

  try {
    const sql = db();
    const [user] = await sql`
      SELECT id, name, email, email_verified, plan, created_at, last_login_at
      FROM lelu_users WHERE id = ${id}
    `;
    if (!user) return NextResponse.json({ error: "User not found" }, { status: 404 });

    const [keys, [counts], [mix], events, oauth] = await Promise.all([
      sql`
        SELECT name, key_prefix, created_at, last_used_at, revoked
        FROM lelu_api_keys WHERE user_id = ${id}
        ORDER BY created_at DESC
      `,
      sql`
        SELECT
          (SELECT COUNT(*) FROM lelu_agents   WHERE user_id = ${id}) AS agents,
          (SELECT COUNT(*) FROM lelu_policies WHERE user_id = ${id}) AS policies
      `,
      sql`
        SELECT
          COUNT(*)                                          AS total,
          COUNT(*) FILTER (WHERE decision = 'allowed')      AS allowed,
          COUNT(*) FILTER (WHERE decision = 'denied')       AS denied,
          COUNT(*) FILTER (WHERE decision = 'human_review') AS review,
          COUNT(*) FILTER (WHERE decision = 'compute')      AS compute,
          MIN(created_at)                                   AS first_call,
          MAX(created_at)                                   AS last_call
        FROM lelu_audit_events WHERE user_id = ${id} AND mode = 'live'
      `,
      sql`
        SELECT trace_id, actor, action, decision, reason, confidence, latency_ms, created_at
        FROM lelu_audit_events WHERE user_id = ${id} AND mode = 'live'
        ORDER BY created_at DESC LIMIT 15
      `,
      sql`SELECT provider FROM lelu_oauth_accounts WHERE user_id = ${id}`.catch(() => []),
    ]);

    return NextResponse.json({
      user: {
        id: String(user.id),
        name: String(user.name ?? ""),
        email: String(user.email),
        emailVerified: Boolean(user.email_verified),
        plan: String(user.plan ?? "free"),
        createdAt: iso(user.created_at),
        lastLoginAt: iso(user.last_login_at),
        signInMethods: oauth.map((o) => String(o.provider)),
      },
      keys: keys.map((k) => ({
        name: String(k.name),
        prefix: String(k.key_prefix),
        createdAt: iso(k.created_at),
        lastUsedAt: iso(k.last_used_at),
        revoked: Boolean(k.revoked),
      })),
      agents: num(counts.agents),
      policies: num(counts.policies),
      decisions: {
        total: num(mix.total),
        allowed: num(mix.allowed),
        denied: num(mix.denied),
        humanReview: num(mix.review),
        compute: num(mix.compute),
        firstCallAt: iso(mix.first_call),
        lastCallAt: iso(mix.last_call),
      },
      events: events.map((e) => ({
        traceId: String(e.trace_id ?? ""),
        actor: String(e.actor),
        action: String(e.action),
        decision: String(e.decision),
        reason: String(e.reason ?? ""),
        confidence: num(e.confidence),
        latencyMs: num(e.latency_ms),
        createdAt: iso(e.created_at) ?? "",
      })),
    });
  } catch (err) {
    console.error("[admin/users] detail", err);
    return NextResponse.json({ error: err instanceof Error ? err.message : "Failed to load user" }, { status: 500 });
  }
}
