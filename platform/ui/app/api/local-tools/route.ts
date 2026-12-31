import { NextResponse } from "next/server";
import { getAdminUser } from "@/lib/auth";
import { listLocalTools, localToolsConfig } from "@/lib/local-tools";

export const dynamic = "force-dynamic";

// What machines reported with `lelu-mcp audit --report`, for the Security page.
// Self-hosted admins only; see lib/local-tools.ts.
export async function GET() {
  const cfg = localToolsConfig();
  // 404 rather than 403 so the endpoint's existence isn't advertised.
  if (!cfg.enabled || !(await getAdminUser())) return NextResponse.json({ error: "Not found" }, { status: 404 });
  try {
    return NextResponse.json({ hosts: await listLocalTools(cfg) });
  } catch (err) {
    return NextResponse.json({ error: err instanceof Error ? err.message : "Engine error" }, { status: 502 });
  }
}
