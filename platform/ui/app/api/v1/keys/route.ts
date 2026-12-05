import { NextRequest, NextResponse } from "next/server";
import { getCurrentUser } from "@/lib/auth";
import { resolveUserId } from "@/lib/request-auth";
import { createApiKey, listApiKeys } from "@/lib/apikeys";

// Key management. Keys always belong to a user account. Listing accepts a
// dashboard session cookie or an existing `Authorization: Bearer lelu_sk_…`
// key. Creating a key needs a signed-in dashboard session: if an API key
// could mint keys, a leaked key could make non-expiring copies of itself
// that survive its own revocation.

export async function GET(req: NextRequest) {
  const userId = await resolveUserId(req);
  if (!userId) {
    return NextResponse.json({ error: "Unauthorized" }, { status: 401 });
  }

  try {
    const keys = await listApiKeys(userId);
    return NextResponse.json({ keys });
  } catch (err) {
    console.error("[v1/keys/GET]", err);
    return NextResponse.json({ error: "Failed to fetch keys" }, { status: 500 });
  }
}

export async function POST(req: NextRequest) {
  if (req.headers.get("authorization")) {
    return NextResponse.json(
      { error: "API keys can't create API keys. Create keys from the dashboard while signed in." },
      { status: 403 },
    );
  }
  const session = await getCurrentUser();
  if (!session) {
    return NextResponse.json({ error: "Unauthorized" }, { status: 401 });
  }
  const userId = session.userId;

  let body: unknown;
  try {
    body = await req.json();
  } catch {
    return NextResponse.json({ error: "Invalid request body" }, { status: 400 });
  }

  const { name, expiresInDays } = (body as Record<string, unknown>) ?? {};
  if (typeof name !== "string" || !name.trim()) {
    return NextResponse.json({ error: "Key name is required" }, { status: 400 });
  }
  if (name.length > 64) {
    return NextResponse.json({ error: "Key name must be 64 characters or less" }, { status: 400 });
  }
  if (
    expiresInDays !== undefined &&
    (typeof expiresInDays !== "number" || !Number.isFinite(expiresInDays) || expiresInDays <= 0)
  ) {
    return NextResponse.json({ error: "expiresInDays must be a positive number" }, { status: 400 });
  }

  try {
    const result = await createApiKey(userId, name.trim(), expiresInDays as number | undefined);
    return NextResponse.json({ key: result.key, fullKey: result.fullKey }, { status: 201 });
  } catch (err) {
    console.error("[v1/keys/POST]", err);
    return NextResponse.json({ error: "Failed to create key" }, { status: 500 });
  }
}
