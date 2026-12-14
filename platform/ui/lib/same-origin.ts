import type { NextRequest } from "next/server";

/**
 * True when a state-changing request comes from this site: a JSON body (a
 * cross-site HTML form can't send one without a CORS preflight) and, when the
 * browser sends Origin, an Origin matching the request's host. The session
 * cookie is SameSite=lax as well, so a cross-site POST carries no session.
 */
export function isSameOriginJSON(req: NextRequest): boolean {
  const type = req.headers.get("content-type") ?? "";
  if (!type.toLowerCase().startsWith("application/json")) return false;
  const origin = req.headers.get("origin");
  if (!origin) return true;
  const host = req.headers.get("x-forwarded-host") ?? req.headers.get("host");
  try {
    return new URL(origin).host === host;
  } catch {
    return false;
  }
}
