import { NextResponse } from "next/server";
import { getCurrentUser } from "@/lib/auth";
import { reviewQueueStatus } from "@/lib/review-status";

/** Is there a review queue here, and how many calls wait in it? Drives the navigation badge. */
export async function GET() {
  const session = await getCurrentUser();
  if (!session) return NextResponse.json({ error: "Unauthorized" }, { status: 401 });
  return NextResponse.json(await reviewQueueStatus(session.userId));
}
