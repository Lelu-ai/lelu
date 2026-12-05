import { NextRequest, NextResponse } from "next/server";
import {
  discover,
  exchangeCode,
  identityFromClaims,
  IdTokenError,
  openFlowState,
  SSO_STATE_COOKIE,
  stateMatches,
  verifyIdToken,
} from "@/lib/sso";
import {
  createSession,
  cookieOptions,
  findOrCreateSsoUser,
  recordLogin,
  SESSION_COOKIE,
  SESSION_TTL,
  SSO_EMAIL_UNTRUSTED,
  SSO_NOT_PROVISIONED,
} from "@/lib/auth";
import { BASE_URL, flowCookieOptions, jwtSecret, ssoConfigOrResponse, SSO_REDIRECT_URI } from "@/lib/sso-route";
import { safeNextPath } from "@/lib/safe-next";

// Completes an OpenID Connect sign-in. Every outcome clears the flow cookie,
// so one flow can be completed at most once.
export async function GET(req: NextRequest) {
  const fail = (reason: string) => {
    const res = NextResponse.redirect(`${BASE_URL}/login?error=${reason}`);
    res.cookies.set(SSO_STATE_COOKIE, "", flowCookieOptions(0));
    return res;
  };

  const cfg = ssoConfigOrResponse();
  if (cfg instanceof NextResponse) return cfg;

  const params = req.nextUrl.searchParams;
  const flow = openFlowState(req.cookies.get(SSO_STATE_COOKIE)?.value, jwtSecret());
  if (!flow) return fail("sso_expired");
  // State is checked before anything else the IdP sent, including an error,
  // so a forged callback can't even end someone's sign-in attempt.
  if (!stateMatches(flow, params.get("state"))) return fail("sso_invalid_state");
  // The IdP refused or the user cancelled. Only the fact is kept.
  if (params.get("error")) return fail("sso_denied");
  const code = params.get("code");
  if (!code) return fail("sso_missing_params");

  try {
    const meta = await discover(cfg.issuer);
    const idToken = await exchangeCode(meta, cfg, code, flow.verifier, SSO_REDIRECT_URI);
    const claims = await verifyIdToken(idToken, meta, cfg, flow.nonce);

    const mapped = identityFromClaims(claims, cfg);
    if (!mapped.ok) return fail(`sso_${mapped.reason}`);

    const user = await findOrCreateSsoUser(mapped.identity, { jit: cfg.jit });
    try {
      await recordLogin(user.id);
    } catch (err) {
      console.error("[auth/sso/callback] recordLogin failed", err);
    }

    const jwt = await createSession(user);
    const res = NextResponse.redirect(`${BASE_URL}${safeNextPath(flow.next)}`);
    res.cookies.set(SESSION_COOKIE, jwt, cookieOptions(SESSION_TTL));
    res.cookies.set(SSO_STATE_COOKIE, "", flowCookieOptions(0));
    return res;
  } catch (err) {
    if (err instanceof Error && err.message === SSO_EMAIL_UNTRUSTED) return fail("sso_email_untrusted");
    if (err instanceof Error && err.message === SSO_NOT_PROVISIONED) return fail("sso_not_provisioned");
    // Messages from lib/sso.ts never contain token values.
    const msg = err instanceof Error ? err.message : String(err);
    console.error(`[auth/sso/callback] ${err instanceof IdTokenError ? "ID token rejected: " : ""}${msg}`);
    return fail(err instanceof IdTokenError ? "sso_invalid_token" : "sso_failed");
  }
}
