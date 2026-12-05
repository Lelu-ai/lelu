import { NextRequest, NextResponse } from "next/server";
import { resolveUserId } from "@/lib/request-auth";
import { getPolicy, updatePolicy, deletePolicy } from "@/lib/policies";
import { pushPolicyToEngine } from "@/lib/policy-sync";
import { validateRules } from "@/lib/policy-yaml";

export async function GET(
  _req: NextRequest,
  { params }: { params: Promise<{ id: string }> }
) {
  const userId = await resolveUserId(_req);
  if (!userId) return NextResponse.json({ error: "Unauthorized" }, { status: 401 });

  const { id } = await params;
  const policy = await getPolicy(id, userId);
  if (!policy) return NextResponse.json({ error: "Not found" }, { status: 404 });
  return NextResponse.json({ policy });
}

export async function PUT(
  req: NextRequest,
  { params }: { params: Promise<{ id: string }> }
) {
  const userId = await resolveUserId(req);
  if (!userId) return NextResponse.json({ error: "Unauthorized" }, { status: 401 });

  const { id } = await params;

  let body: unknown;
  try { body = await req.json(); } catch {
    return NextResponse.json({ error: "Invalid request body" }, { status: 400 });
  }

  const { name, description, rules, isActive } = (body as Record<string, unknown>) ?? {};

  if (typeof name === "string" && (!name.trim() || name.length > 64)) {
    return NextResponse.json({ error: "Name must be 1-64 characters" }, { status: 400 });
  }
  let checkedRules: ReturnType<typeof validateRules> | null = null;
  if (rules !== undefined) {
    checkedRules = validateRules(rules);
    if (!checkedRules.ok) return NextResponse.json({ error: checkedRules.error }, { status: 400 });
  }

  try {
    const policy = await updatePolicy(id, userId, {
      ...(typeof name === "string" ? { name: name.trim() } : {}),
      ...(typeof description === "string" ? { description: description.trim() } : {}),
      ...(checkedRules?.ok ? { rules: checkedRules.rules } : {}),
      ...(typeof isActive === "boolean" ? { isActive } : {}),
    });
    if (!policy) return NextResponse.json({ error: "Not found" }, { status: 404 });

    pushPolicyToEngine(userId).then((result) => {
      if (!result.ok) console.warn("[policies/PUT] engine sync failed:", result.error);
    }).catch((err) => console.warn("[policies/PUT] engine sync error:", err));

    return NextResponse.json({ policy });
  } catch (err) {
    console.error("[policies/PUT]", err);
    return NextResponse.json({ error: "Failed to update policy" }, { status: 500 });
  }
}

export async function DELETE(
  req: NextRequest,
  { params }: { params: Promise<{ id: string }> }
) {
  const userId = await resolveUserId(req);
  if (!userId) return NextResponse.json({ error: "Unauthorized" }, { status: 401 });

  const { id } = await params;

  try {
    await deletePolicy(id, userId);

    pushPolicyToEngine(userId).then((result) => {
      if (!result.ok) console.warn("[policies/DELETE] engine sync failed:", result.error);
    }).catch((err) => console.warn("[policies/DELETE] engine sync error:", err));

    return NextResponse.json({ deleted: true });
  } catch (err) {
    console.error("[policies/DELETE]", err);
    return NextResponse.json({ error: "Failed to delete policy" }, { status: 500 });
  }
}
