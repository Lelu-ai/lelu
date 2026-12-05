import { NextRequest, NextResponse } from "next/server";
import { safeNextPath } from "@/lib/oauth";
import { buildAuthorizeUrl, discover, newFlowState, sealFlowState, SSO_STATE_COOKIE, SSO_STATE_TTL } from "@/lib/sso";
import { flowCookieOptions, jwtSecret, ssoConfigOrResponse, SSO_REDIRECT_URI } from "@/lib/sso-route";

// Starts an OpenID Connect sign-in: authorization code flow with PKCE, state
// and nonce. The state, nonce, PKCE verifier and return path travel in an
// HMAC-signed, httpOnly cookie scoped to /api/auth/sso.
export async function GET(req: NextRequest) {
  const cfg = ssoConfigOrResponse();
  if (cfg instanceof NextResponse) return cfg;

  try {
    const meta = await discover(cfg.issuer);
    const flow = newFlowState(safeNextPath(req.nextUrl.searchParams.get("next")));
    const res = NextResponse.redirect(buildAuthorizeUrl(meta, cfg, flow, SSO_REDIRECT_URI));
    res.cookies.set(SSO_STATE_COOKIE, sealFlowState(flow, jwtSecret()), flowCookieOptions(SSO_STATE_TTL));
    return res;
  } catch (err) {
    console.error("[auth/sso] could not start sign-in:", err instanceof Error ? err.message : err);
    return NextResponse.redirect(new URL("/login?error=sso_unavailable", req.nextUrl));
  }
}
