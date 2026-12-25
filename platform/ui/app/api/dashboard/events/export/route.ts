import { NextRequest, NextResponse } from "next/server";
import { getCurrentUser } from "@/lib/auth";
import { searchEvents } from "@/lib/activity";
import { csvRow, parseEventQuery, type EventCursor } from "@/lib/activity-query";

const PAGE = 1_000;
const MAX_ROWS = 10_000;

/** The current Activity view as CSV: same filters, newest first, up to MAX_ROWS. */
export async function GET(req: NextRequest) {
  const session = await getCurrentUser();
  if (!session) return NextResponse.json({ error: "Unauthorized" }, { status: 401 });

  const parsed = parseEventQuery(req.nextUrl.searchParams);
  if (!parsed.ok) return NextResponse.json({ error: parsed.error }, { status: 400 });

  try {
    let csv = csvRow([
      "time", "trace_id", "agent", "action", "decision", "reason", "confidence",
      "latency_ms", "api_key", "input_hash", "output_hash", "policy_digest",
    ]);
    let cursor: EventCursor | undefined;
    let rows = 0;
    let more = true;
    while (more && rows < MAX_ROWS) {
      const page = await searchEvents(session.userId, { ...parsed.query, cursor, limit: PAGE });
      for (const e of page.events) {
        csv += csvRow([
          e.createdAt, e.traceId, e.actor, e.action, e.decision, e.reason, e.confidence,
          e.latencyMs, e.keyName ?? e.keyId, e.inputHash, e.outputHash, e.policyDigest,
        ]);
      }
      rows += page.events.length;
      more = page.nextCursor !== null;
      if (page.nextCursor) {
        const at = page.nextCursor.lastIndexOf("|");
        cursor = { ts: page.nextCursor.slice(0, at), id: page.nextCursor.slice(at + 1) };
      }
    }
    return new NextResponse(csv, {
      headers: {
        "Content-Type": "text/csv; charset=utf-8",
        "Content-Disposition": `attachment; filename="lelu-activity-${new Date().toISOString().slice(0, 10)}.csv"`,
        "Cache-Control": "no-store",
        "X-Row-Count": String(rows),
        "X-Truncated": String(more),
      },
    });
  } catch (err) {
    console.error("[dashboard/events/export]", err);
    return NextResponse.json({ error: "Export failed" }, { status: 500 });
  }
}
