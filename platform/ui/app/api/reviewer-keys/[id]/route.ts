import { type NextRequest, NextResponse } from "next/server";
import { getCurrentUser } from "@/lib/auth";
import { hostedQueueConfig } from "@/lib/hosted-review-queue";
import { revokeReviewerKey } from "@/lib/reviewer-keys";

export const dynamic = "force-dynamic";

type Ctx = { params: Promise<{ id: string }> };

// Revokes one of the account's reviewer keys (#427).
export async function DELETE(_req: NextRequest, { params }: Ctx) {
  if (!hostedQueueConfig().enabled) return NextResponse.json({ error: "Not found" }, { status: 404 });
  const session = await getCurrentUser();
  if (!session) return NextResponse.json({ error: "Unauthorized" }, { status: 401 });
  const { id } = await params;
  try {
    const revoked = await revokeReviewerKey(id, session.userId);
    if (!revoked) return NextResponse.json({ error: "Not found" }, { status: 404 });
    return NextResponse.json({ ok: true });
  } catch (err) {
    console.error("[reviewer-keys/DELETE]", err);
    return NextResponse.json({ error: "Failed to revoke the reviewer key" }, { status: 500 });
  }
}
