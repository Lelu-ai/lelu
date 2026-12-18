import { NextResponse } from "next/server";
import { auditJwks } from "@/lib/audit-chain";

// Public keys that verify the signatures on hosted audit events (the current
// key and any retired ones), by kid. Public, like an engine's
// /.well-known/jwks.json:
//   lelu-cli audit verify hosted-audit.jsonl --jwks https://<host>/api/v1/audit/jwks
// An empty key list means this deployment does not sign its audit events.
export const dynamic = "force-dynamic";

export async function GET() {
  return NextResponse.json(auditJwks(), {
    headers: { "Cache-Control": "public, max-age=300" },
  });
}
