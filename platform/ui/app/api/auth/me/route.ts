import { getCurrentUser, getSsoRole, isAdminEmail } from "@/lib/auth";
import { NextResponse } from "next/server";

export async function GET() {
  try {
    const session = await getCurrentUser();
    if (!session) {
      return NextResponse.json({ user: null }, { status: 401 });
    }
    let ssoRole: string | null = null;
    try {
      ssoRole = await getSsoRole(session.userId);
    } catch (err) {
      console.error("[auth/me] SSO role lookup failed", err);
    }
    return NextResponse.json({
      user: {
        email: session.email,
        name: session.name,
        userId: session.userId,
        isAdmin: isAdminEmail(session.email) || ssoRole === "admin",
        // The role from the user's latest SSO sign-in, or null.
        ssoRole,
      },
    });
  } catch (err) {
    console.error("[auth/me]", err);
    return NextResponse.json({ user: null }, { status: 500 });
  }
}
