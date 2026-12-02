// Shared bits of the SSO routes (app/api/auth/sso/*).
import { NextResponse } from "next/server";
import { ssoConfigFromEnv, SsoConfigError, type SsoConfig } from "./sso";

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
 * The SSO config for checks elsewhere (the login routes, the status route).
 * null when SSO is not configured. A setting that is set but invalid also
 * gives null here and is reported by the SSO routes themselves.
 */
export function ssoConfigOrNull(): SsoConfig | null {
  try {
    return ssoConfigFromEnv();
  } catch {
    return null;
  }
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
