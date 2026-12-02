import { NextRequest, NextResponse } from "next/server";
import { findUserByEmail, verifyPassword, createSession, SESSION_COOKIE, cookieOptions, recordLogin } from "@/lib/auth";
import { ssoRequiredFor } from "@/lib/sso";
import { ssoConfigOrNull, SSO_REQUIRED_MESSAGE } from "@/lib/sso-route";

// Constant-time dummy hash to prevent timing-based email enumeration
const DUMMY_HASH =
  "0000000000000000000000000000000000000000000000000000000000000000:" +
  "0000000000000000000000000000000000000000000000000000000000000000" +
  "0000000000000000000000000000000000000000000000000000000000000000";

export async function POST(req: NextRequest) {
  let body: unknown;
  try {
    body = await req.json();
  } catch {
    return NextResponse.json({ error: "Invalid request body" }, { status: 400 });
  }

  const { email, password } = (body as Record<string, unknown>) ?? {};

  if (typeof email !== "string" || !email.trim()) {
    return NextResponse.json({ error: "Email is required" }, { status: 400 });
  }
  if (typeof password !== "string" || !password) {
    return NextResponse.json({ error: "Password is required" }, { status: 400 });
  }

  // Decided by the email's domain alone, so it says nothing about whether an
  // account exists.
  if (ssoRequiredFor(email, ssoConfigOrNull())) {
    return NextResponse.json({ error: SSO_REQUIRED_MESSAGE, code: "SSO_REQUIRED" }, { status: 403 });
  }

  try {
    const user = await findUserByEmail(email);

    // Always run verifyPassword to prevent timing attacks. OAuth-only users
    // (passwordHash null) fall through to the dummy hash just like a
    // nonexistent user — same failure, same timing, no password to check.
    const valid = user?.passwordHash
      ? verifyPassword(password, user.passwordHash)
      : verifyPassword(password, DUMMY_HASH);

    if (!user || !valid) {
      return NextResponse.json({ error: "Invalid email or password" }, { status: 401 });
    }

    if (!user.emailVerified) {
      return NextResponse.json(
        {
          error: "Please verify your email before signing in. Check your inbox for the verification link.",
          code: "EMAIL_NOT_VERIFIED",
        },
        { status: 403 }
      );
    }

    // Stamp last login for activity analytics; never block login on this.
    try {
      await recordLogin(user.id);
    } catch (err) {
      console.error("[auth/login] recordLogin failed", err);
    }

    const jwt = await createSession(user);

    const res = NextResponse.json({
      ok: true,
      user: { id: user.id, name: user.name, email: user.email },
    });
    res.cookies.set(SESSION_COOKIE, jwt, cookieOptions(60 * 60 * 24 * 7));
    return res;
  } catch (err) {
    console.error("[auth/login]", err);
    return NextResponse.json({ error: "Login failed. Please try again." }, { status: 500 });
  }
}
