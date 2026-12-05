import { NextRequest, NextResponse } from "next/server";
import { validateApiKey } from "@/lib/apikeys";
import { listAuditEvents } from "@/lib/audit";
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
  const { searchParams } = new URL(req.url);
  // limit: 1-500, default 20. cursor: the next_cursor of the previous page
  // (an event id); 0 or absent starts from the newest event.
  const limitParam = searchParams.get("limit");
  const cursorParam = searchParams.get("cursor");
  const limit = limitParam === null ? 20 : Number(limitParam);
  if (!Number.isInteger(limit) || limit < 1) {
    return NextResponse.json({ error: "'limit' must be a positive integer." }, { status: 400 });
  }
  const cursor = cursorParam === null || cursorParam === "" ? 0 : Number(cursorParam);
  if (!Number.isSafeInteger(cursor) || cursor < 0) {
    return NextResponse.json({ error: "'cursor' must be a non-negative integer." }, { status: 400 });
  }
  const pageSize = Math.min(limit, 500);
  const actor = searchParams.get("actor") ?? undefined;
  const action = searchParams.get("action") ?? undefined;
  const decision = searchParams.get("decision") ?? undefined;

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
      limit: pageSize,
      beforeId: cursor || null,
    });

    return NextResponse.json({
      events,
      count: events.length,
      limit: pageSize,
      cursor,
      // ids are BIGSERIAL, which the Postgres driver returns as strings; the
      // SDKs' types (and docs) say this is a number.
      next_cursor: events.length === pageSize ? Number(events[events.length - 1]?.id ?? 0) : 0,
    });
  } catch (err) {
    console.error("[api/v1/audit]", err);
    return NextResponse.json({ error: "Failed to fetch audit events." }, { status: 500 });
  }
}
