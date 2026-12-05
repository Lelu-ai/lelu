import { NextRequest, NextResponse } from "next/server";
import { exchangeCode, fetchProfile, safeNextPath } from "@/lib/oauth";
import { findOrCreateOAuthUser, createSession, SESSION_COOKIE, cookieOptions, recordLogin } from "@/lib/auth";
import { OAUTH_EMAIL_UNVERIFIED } from "@/lib/oauth-link";
import { ssoGateFor } from "@/lib/sso-route";

const BASE_URL = process.env.NEXT_PUBLIC_BASE_URL ?? "https://lelu-ai.com";
const STATE_COOKIE = "lelu_oauth_state";

export async function GET(req: NextRequest) {
  const fail = (reason: string) => NextResponse.redirect(`${BASE_URL}/login?error=${reason}`);

  const code = req.nextUrl.searchParams.get("code");
  const state = req.nextUrl.searchParams.get("state");
  const stateCookie = req.cookies.get(STATE_COOKIE)?.value;

  if (!code || !state) return fail("oauth_missing_params");
  if (!stateCookie) return fail("oauth_expired");

  let saved: { state: string; next: string };
  try {
    saved = JSON.parse(stateCookie);
  } catch {
    return fail("oauth_invalid_state");
  }
  if (saved.state !== state) return fail("oauth_invalid_state");

  try {
    const redirectUri = `${BASE_URL}/api/auth/github/callback`;
    const accessToken = await exchangeCode("github", code, redirectUri);
    const profile = await fetchProfile("github", accessToken);
    // An organization that requires SSO owns sign-in for its domains.
    // Fails closed: broken SSO settings refuse the sign-in rather than allow it.
    const gate = ssoGateFor(profile.email);
    if (gate.kind === "sso_required") return fail("sso_required");
    if (gate.kind === "sso_unavailable") return fail("sso_unavailable");
    const user = await findOrCreateOAuthUser("github", profile);

    try {
      await recordLogin(user.id);
    } catch (err) {
      console.error("[auth/github/callback] recordLogin failed", err);
    }

    const jwt = await createSession(user);

    const res = NextResponse.redirect(`${BASE_URL}${safeNextPath(saved.next)}`);
    res.cookies.set(SESSION_COOKIE, jwt, cookieOptions(60 * 60 * 24 * 7));
    res.cookies.delete(STATE_COOKIE);
    return res;
  } catch (err) {
    if (err instanceof Error && err.message === OAUTH_EMAIL_UNVERIFIED) {
      return fail("oauth_email_unverified");
    }
    console.error("[auth/github/callback]", err);
    return fail("oauth_failed");
  }
}
