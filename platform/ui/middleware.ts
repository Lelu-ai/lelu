import { NextRequest, NextResponse } from "next/server";

// Pages that need a dashboard session. API routes don't belong here: they check
// the caller themselves, and some (/api/policies) also take an API key, which a
// redirect to /login would turn away before the route could read it.
const PROTECTED = ["/dashboard", "/audit", "/policies", "/traces", "/api-key", "/admin", "/agents", "/nhi", "/reviews", "/connect"];
const SESSION_COOKIE = "lelu_session";

export function middleware(req: NextRequest) {
  const { pathname } = req.nextUrl;

  const isProtected = PROTECTED.some((p) => pathname === p || pathname.startsWith(p + "/"));
  if (!isProtected) return NextResponse.next();

  const token = req.cookies.get(SESSION_COOKIE)?.value;
  if (!token) {
    const loginUrl = req.nextUrl.clone();
    loginUrl.pathname = "/login";
    loginUrl.searchParams.set("next", pathname);
    return NextResponse.redirect(loginUrl);
  }

  return NextResponse.next();
}

export const config = {
  matcher: ["/dashboard/:path*", "/audit/:path*", "/policies/:path*", "/traces/:path*", "/api-key/:path*", "/admin/:path*", "/agents/:path*", "/nhi/:path*", "/reviews/:path*", "/connect/:path*"],
};
