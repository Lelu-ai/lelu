import { NextResponse } from "next/server";
import { ssoConfigOrNull } from "@/lib/sso-route";

// Tells the login page whether to show the SSO button. Reveals nothing about
// the IdP beyond the button label.
export async function GET() {
  const cfg = ssoConfigOrNull();
  return NextResponse.json({ enabled: Boolean(cfg), label: cfg?.label ?? null, required: Boolean(cfg?.required) });
}
