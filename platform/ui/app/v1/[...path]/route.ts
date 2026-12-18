import { NextRequest, NextResponse } from "next/server";
import { unsupportedEngineRoute } from "@/lib/engine-proxy";

// Every /v1/* path the hosted cloud does not serve: standing grants
// (/v1/grants), queue paths other than those in app/v1/queue, output scanning, MCP tool checks, session taint, tokens and
// the rest of the engine API. They used to fall through to the site's HTML 404
// page, which the SDKs and lelu-mcp then failed to parse as JSON ("Unexpected
// token '<'"). They now answer a JSON 501 that says what is missing.
//
// This cannot shadow POST /v1/agent/authorize (app/v1/agent/authorize): a
// route with no dynamic segments always matches before a catch-all in Next.js.

type Ctx = { params: Promise<{ path: string[] }> };

async function notServed(_req: NextRequest, { params }: Ctx) {
  const { path } = await params;
  const { status, body } = unsupportedEngineRoute(path ?? []);
  return NextResponse.json(body, { status });
}

export const GET = notServed;
export const POST = notServed;
export const PUT = notServed;
export const PATCH = notServed;
export const DELETE = notServed;
