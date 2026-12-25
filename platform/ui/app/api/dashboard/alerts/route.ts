import { NextResponse } from "next/server";
import { getCurrentUser } from "@/lib/auth";
import { getAlerts } from "@/lib/activity";

export async function GET() {
  const session = await getCurrentUser();
  if (!session) return NextResponse.json({ error: "Unauthorized" }, { status: 401 });
  try {
    return NextResponse.json({ alerts: await getAlerts(session.userId) });
  } catch (err) {
    console.error("[dashboard/alerts]", err);
    return NextResponse.json({ error: "Failed to load alerts" }, { status: 500 });
  }
}
