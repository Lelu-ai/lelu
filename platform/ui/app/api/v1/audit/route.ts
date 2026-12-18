import { NextRequest, NextResponse } from "next/server";
import { validateApiKey } from "@/lib/apikeys";
import { auditNextCursor, listAuditEvents, parseAuditQuery } from "@/lib/audit";
import { signingStatus } from "@/lib/audit-chain";
import { PLANS } from "@/lib/billing/plans";
import { getUserPlan } from "@/lib/quota";

export async function GET(req: NextRequest) {
  // --- Auth ---
  const authHeader = req.headers.get("authorization");
  if (!authHeader || !authHeader.startsWith("Bearer ")) {
    return NextResponse.json(
      { error: "Missing or invalid Authorization header. Use: Bearer <api_key>" },
      { status: 401 }
    );
  }

  const apiKey = authHeader.slice(7).trim();
  const isSandbox = apiKey.startsWith("lelu_sk_sandbox_");

  let userId: string | null = null;

  if (!isSandbox) {
    const result = await validateApiKey(apiKey);
    if (!result) {
      return NextResponse.json({ error: "Invalid or revoked API key." }, { status: 401 });
    }
    userId = result.userId;
  }

  // --- Query params ---
  const parsed = parseAuditQuery(new URL(req.url).searchParams);
  if (!parsed.ok) return NextResponse.json({ error: parsed.error }, { status: 400 });
  const { limit: pageSize, cursor, actor, action, decision, traceId } = parsed.query;

  // --- Fetch ---
  // A sandbox key (the public demo key) sees only the shared sandbox's events,
  // never any account's. An account key sees its own, within its plan's
  // audit history.
  try {
    const sinceDays = userId ? PLANS[await getUserPlan(userId)].auditRetentionDays : null;
    const events = await listAuditEvents({
      ...(isSandbox ? { sandbox: true } : { userId }),
      sinceDays,
      actor,
      action,
      decision,
      traceId,
      limit: pageSize,
      beforeId: cursor || null,
    });

    return NextResponse.json({
      events,
      count: events.length,
      limit: pageSize,
      cursor,
      next_cursor: auditNextCursor(events, pageSize),
      // Whether new events are signed; see /api/v1/audit/export and /api/v1/audit/jwks.
      integrity: signingStatus(),
    });
  } catch (err) {
    console.error("[api/v1/audit]", err);
    return NextResponse.json({ error: "Failed to fetch audit events." }, { status: 500 });
  }
}
