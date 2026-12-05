// Shared bits of the SSO routes (app/api/auth/sso/*).
import { NextResponse } from "next/server";
import { ssoConfigFromEnv, SsoConfigError, ssoSignInGate, type SsoConfig, type SsoSignInGate } from "./sso";

export const BASE_URL = process.env.NEXT_PUBLIC_BASE_URL ?? "https://lelu-ai.com";
export const SSO_REDIRECT_URI = `${BASE_URL}/api/auth/sso/callback`;

/** The SSO config, or a response explaining why SSO can't be used. */
export function ssoConfigOrResponse(): SsoConfig | NextResponse {
  try {
    const cfg = ssoConfigFromEnv();
    if (cfg) return cfg;
    return NextResponse.json({ error: "Single sign-on is not configured. Set LELU_SSO_ISSUER." }, { status: 501 });
  } catch (err) {
    console.error("[auth/sso] invalid SSO configuration:", err instanceof SsoConfigError ? err.message : err);
    return NextResponse.json({ error: "Single sign-on is misconfigured. See the server log." }, { status: 500 });
  }
}

/**
 * The SSO config for display and logout (the status and logout routes).
 * null when SSO is not configured. A setting that is set but invalid also
 * gives null here, so it must not decide whether SSO is required: use
 * ssoGateFor, which fails closed.
 */
export function ssoConfigOrNull(): SsoConfig | null {
  try {
    return ssoConfigFromEnv();
  } catch {
    return null;
  }
}

/**
 * Whether a password, Google or GitHub sign-in (or a sign-up) for this email
 * may go ahead. Fails closed when the SSO settings can't be loaded; see
 * ssoSignInGate in lib/sso.ts.
 */
export function ssoGateFor(email: string): SsoSignInGate {
  const gate = ssoSignInGate(email);
  if (gate.kind === "sso_unavailable") {
    console.error("[auth/sso] SSO settings can't be loaded; refusing non-SSO sign-in:", gate.error);
  }
  return gate;
}

/** The response for a sign-in refused by ssoGateFor, or null to go ahead. */
export function ssoGateResponse(email: string): NextResponse | null {
  const gate = ssoGateFor(email);
  if (gate.kind === "sso_required") {
    return NextResponse.json({ error: SSO_REQUIRED_MESSAGE, code: "SSO_REQUIRED" }, { status: 403 });
  }
  if (gate.kind === "sso_unavailable") {
    return NextResponse.json({ error: SSO_UNAVAILABLE_MESSAGE, code: "SSO_MISCONFIGURED" }, { status: 503 });
  }
  return null;
}

/** The flow cookie is only sent to the SSO routes. */
export function flowCookieOptions(maxAge: number) {
  return {
    httpOnly: true,
    // Lax: the callback is a top-level GET navigation from the IdP.
    sameSite: "lax" as const,
    path: "/api/auth/sso",
    maxAge,
    secure: process.env.NODE_ENV === "production",
  };
}

export function jwtSecret(): string {
  const s = process.env.JWT_SECRET;
  if (!s) throw new Error("JWT_SECRET is not set");
  return s;
}

/** The response for a password, Google or GitHub sign-in that must go through SSO. */
export const SSO_REQUIRED_MESSAGE = "Your organization requires single sign-on. Use the SSO button to sign in.";

/** The response when sign-in is refused because the SSO settings are broken. */
export const SSO_UNAVAILABLE_MESSAGE =
  "Sign-in is unavailable: single sign-on is misconfigured on this server. Contact your administrator.";
