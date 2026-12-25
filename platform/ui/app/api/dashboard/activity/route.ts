import { NextRequest, NextResponse } from "next/server";
import { getCurrentUser } from "@/lib/auth";
import { getActivity } from "@/lib/activity";
import { isRange, RANGES } from "@/lib/activity-query";

export async function GET(req: NextRequest) {
  const session = await getCurrentUser();
  if (!session) return NextResponse.json({ error: "Unauthorized" }, { status: 401 });

  const range = req.nextUrl.searchParams.get("range") ?? "7d";
  if (!isRange(range)) {
    return NextResponse.json({ error: `'range' must be one of: ${Object.keys(RANGES).join(", ")}.` }, { status: 400 });
  }
  try {
    return NextResponse.json(await getActivity(session.userId, range));
  } catch (err) {
    console.error("[dashboard/activity]", err);
    return NextResponse.json({ error: "Failed to load activity" }, { status: 500 });
  }
}
