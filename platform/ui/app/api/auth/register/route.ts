import { NextRequest, NextResponse } from "next/server";
import { createUser, createVerificationToken } from "@/lib/auth";
import { emailConfigured, sendVerificationEmail } from "@/lib/email";
import { clientIp, rateLimitedResponse, registerByIp } from "@/lib/rate-limit";
import { ssoGateResponse } from "@/lib/sso-route";

const NAME_RE = /^[a-zA-Z\s'\-.]{2,80}$/;
const EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]{2,}$/;

export async function POST(req: NextRequest) {
  const limited = await registerByIp.checkShared(clientIp(req.headers));
  if (!limited.allowed) return rateLimitedResponse(limited);

  let body: unknown;
  try {
    body = await req.json();
  } catch {
    return NextResponse.json({ error: "Invalid request body" }, { status: 400 });
  }

  const { name, email, password } = (body as Record<string, unknown>) ?? {};

  if (typeof name !== "string" || !NAME_RE.test(name.trim())) {
    return NextResponse.json(
      { error: "Name must be 2–80 characters (letters, spaces, hyphens, apostrophes)" },
      { status: 400 }
    );
  }
  if (typeof email !== "string" || !EMAIL_RE.test(email.trim())) {
    return NextResponse.json({ error: "Invalid email address" }, { status: 400 });
  }
  if (typeof password !== "string" || password.length < 8) {
    return NextResponse.json({ error: "Password must be at least 8 characters" }, { status: 400 });
  }
  if (password.length > 128) {
    return NextResponse.json({ error: "Password too long" }, { status: 400 });
  }
  const ssoRefusal = ssoGateResponse(email);
  if (ssoRefusal) return ssoRefusal;

  // Without a configured email provider a verification link could never arrive,
  // so the account is created pre-verified instead of locking the user out.
  const requiresVerification = emailConfigured();

  let userId: string;
  let userName: string;
  let userEmail: string;
  try {
    const user = await createUser(name.trim(), email.trim(), password, {
      emailVerified: !requiresVerification,
    });
    userId = user.id;
    userName = user.name;
    userEmail = user.email;
  } catch (err: unknown) {
    if (err instanceof Error && err.message === "EMAIL_TAKEN") {
      return NextResponse.json(
        { error: "An account with this email already exists" },
        { status: 409 }
      );
    }
    console.error("[auth/register] createUser failed:", err);
    return NextResponse.json({ error: "Registration failed. Please try again." }, { status: 500 });
  }

  if (requiresVerification) {
    try {
      const token = await createVerificationToken(userId);
      await sendVerificationEmail(userEmail, userName, token);
    } catch (err) {
      // The account stays unverified: marking it verified here would let
      // anyone sign up with an address they don't own whenever sending fails.
      // The user can ask for a new link from the sign-in page
      // (/api/auth/resend-verification).
      console.error("[auth/register] verification email failed:", err);
      return NextResponse.json({ ok: true, requiresVerification: true, emailSent: false }, { status: 201 });
    }
  }

  return NextResponse.json({ ok: true, requiresVerification, emailSent: requiresVerification }, { status: 201 });
}
