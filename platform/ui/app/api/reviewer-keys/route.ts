import { type NextRequest, NextResponse } from "next/server";
import { getCurrentUser } from "@/lib/auth";
import { hostedQueueConfig } from "@/lib/hosted-review-queue";
import { createReviewerKey, listReviewerKeys } from "@/lib/reviewer-keys";
import { isSameOriginJSON } from "@/lib/same-origin";

export const dynamic = "force-dynamic";

// Reviewer keys for the hosted review queue (#427): list (GET) and create
// (POST). See lib/reviewer-keys.ts. Only served while the hosted queue is on.
export async function GET() {
  if (!hostedQueueConfig().enabled) return NextResponse.json({ error: "Not found" }, { status: 404 });
  const session = await getCurrentUser();
  if (!session) return NextResponse.json({ error: "Unauthorized" }, { status: 401 });
  try {
    return NextResponse.json({ keys: await listReviewerKeys(session.userId) });
  } catch (err) {
    console.error("[reviewer-keys/GET]", err);
    return NextResponse.json({ error: "Failed to fetch reviewer keys" }, { status: 500 });
  }
}

export async function POST(req: NextRequest) {
  if (!hostedQueueConfig().enabled) return NextResponse.json({ error: "Not found" }, { status: 404 });
  const session = await getCurrentUser();
  if (!session) return NextResponse.json({ error: "Unauthorized" }, { status: 401 });
  if (!isSameOriginJSON(req)) return NextResponse.json({ error: "Forbidden" }, { status: 403 });
  const body = (await req.json().catch(() => null)) as { name?: unknown } | null;
  const name = typeof body?.name === "string" ? body.name.trim() : "";
  if (!name) return NextResponse.json({ error: "Name the person or tool that will use this key." }, { status: 400 });
  if (name.length > 64) return NextResponse.json({ error: "The name must be 64 characters or less." }, { status: 400 });
  try {
    const out = await createReviewerKey(session.userId, name);
    if ("error" in out) return NextResponse.json({ error: out.error }, { status: 409 });
    return NextResponse.json(out, { status: 201 });
  } catch (err) {
    console.error("[reviewer-keys/POST]", err);
    return NextResponse.json({ error: "Failed to create the reviewer key" }, { status: 500 });
  }
}
