import { NextRequest, NextResponse } from "next/server";
import { getCurrentUser } from "@/lib/auth";
import { searchEvents } from "@/lib/activity";
import { parseEventQuery } from "@/lib/activity-query";

export async function GET(req: NextRequest) {
  const session = await getCurrentUser();
  if (!session) return NextResponse.json({ error: "Unauthorized" }, { status: 401 });

  const parsed = parseEventQuery(req.nextUrl.searchParams);
  if (!parsed.ok) return NextResponse.json({ error: parsed.error }, { status: 400 });
  try {
    return NextResponse.json(await searchEvents(session.userId, parsed.query));
  } catch (err) {
    console.error("[dashboard/events]", err);
    return NextResponse.json({ error: "Failed to load events" }, { status: 500 });
  }
}
