import { NextRequest, NextResponse } from "next/server";
import { SESSION_COOKIE, endSession } from "@/lib/auth";
import { discover, endSessionUrl } from "@/lib/sso";
import { BASE_URL, ssoConfigOrNull } from "@/lib/sso-route";

export async function POST(req: NextRequest) {
  // End the session on the server, not just in this browser: a copy of the
  // cookie stops working too.
  try {
    await endSession(req.cookies.get(SESSION_COOKIE)?.value);
  } catch (err) {
    console.error("[auth/logout] endSession failed", err);
  }

  // With LELU_SSO_IDP_LOGOUT=true and an IdP that has an end_session_endpoint,
  // tell the browser to go there next so the IdP session ends too.
  let idpLogoutUrl: string | null = null;
  const sso = ssoConfigOrNull();
  if (sso?.idpLogout) {
    try {
      idpLogoutUrl = endSessionUrl(await discover(sso.issuer), sso, `${BASE_URL}/login`);
    } catch (err) {
      console.error("[auth/logout] IdP logout unavailable:", err instanceof Error ? err.message : err);
    }
  }

  const res = NextResponse.json({ ok: true, ...(idpLogoutUrl ? { redirect: idpLogoutUrl } : {}) });
  res.cookies.set(SESSION_COOKIE, "", {
    httpOnly: true,
    sameSite: "lax",
    path: "/",
    maxAge: 0,
    secure: process.env.NODE_ENV === "production",
  });
  return res;
}
