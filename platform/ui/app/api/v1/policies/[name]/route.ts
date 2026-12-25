import { NextRequest, NextResponse } from "next/server";
import { isValidPolicyName } from "@/lib/policy-yaml";
import { resolveUserId } from "@/lib/request-auth";

// Proxy to the platform's policy store, which this app calls with its admin
// key. Callers must be signed in (session cookie) or send one of their API
// keys, and only ever reach their own tenant's policies: the platform scopes
// policies by X-Tenant-ID, set here from the authenticated user, never from
// the request.

const PLATFORM_URL = (process.env.PLATFORM_URL ?? "http://platform:9090").replace(/\/$/, "");
const API_KEY = process.env.PLATFORM_API_KEY ?? "platform-dev-key";

// Policy documents are small YAML files; anything bigger is refused here
// rather than forwarded.
const MAX_CONTENT_BYTES = 256 * 1024;
const MAX_VERSION_LEN = 64;

type Resolved = { ok: true; userId: string; name: string } | { ok: false; res: NextResponse };

async function authorize(req: NextRequest, params: Promise<{ name: string }>): Promise<Resolved> {
  const userId = await resolveUserId(req);
  if (!userId) return { ok: false, res: NextResponse.json({ error: "Unauthorized" }, { status: 401 }) };
  // The hosted cloud (Vercel) has no policy store behind this route, and its
  // engine evaluates every call with one shared policy (#215), so a policy
  // saved here would not apply.
  if (process.env.VERCEL) {
    return {
      ok: false,
      res: NextResponse.json(
        {
          error:
            "The policy API is not available on the hosted cloud yet: hosted calls are decided by Lelu's shared cloud policy. Self-host the engine to use your own.",
          docs: "https://lelu-ai.com/docs/installation",
        },
        { status: 501 },
      ),
    };
  }
  const { name } = await params;
  if (!isValidPolicyName(name)) {
    return {
      ok: false,
      res: NextResponse.json(
        { error: "Invalid policy name. Use 1-128 letters, digits, '.', '_' or '-'." },
        { status: 400 },
      ),
    };
  }
  return { ok: true, userId, name };
}

function platformUrl(name: string): string {
  return `${PLATFORM_URL}/api/v1/policies/${encodeURIComponent(name)}`;
}

function platformHeaders(userId: string): Record<string, string> {
  return {
    "Content-Type": "application/json",
    Authorization: `Bearer ${API_KEY}`,
    "X-Tenant-ID": userId,
  };
}

// The platform's error text can name internals (tenant ids, SQL errors), so
// it is logged, and the caller gets the status with a generic message.
async function upstreamError(res: Response, where: string): Promise<NextResponse> {
  const detail = await res.text().catch(() => "");
  console.error(`[v1/policies] ${where}: platform answered ${res.status}`, detail.slice(0, 500));
  if (res.status === 404) return NextResponse.json({ error: "Policy not found" }, { status: 404 });
  if (res.status === 400) return NextResponse.json({ error: "The policy was rejected" }, { status: 400 });
  return NextResponse.json({ error: "Policy service error" }, { status: 502 });
}

// Belt and braces: a policy the platform returns for another tenant (an
// upstream that ignores X-Tenant-ID) is never shown.
async function ownPolicy(res: Response, userId: string): Promise<NextResponse> {
  const data = (await res.json().catch(() => null)) as Record<string, unknown> | null;
  if (!data || typeof data !== "object") {
    return NextResponse.json({ error: "Policy service error" }, { status: 502 });
  }
  if (data.tenant_id !== userId) {
    console.error("[v1/policies] platform returned another tenant's policy; withheld");
    return NextResponse.json({ error: "Policy not found" }, { status: 404 });
  }
  return NextResponse.json(data);
}

export async function PUT(request: NextRequest, { params }: { params: Promise<{ name: string }> }) {
  const auth = await authorize(request, params);
  if (!auth.ok) return auth.res;

  let body: unknown;
  try {
    body = await request.json();
  } catch {
    return NextResponse.json({ error: "Invalid JSON body" }, { status: 400 });
  }
  const { content, version } = (body as Record<string, unknown>) ?? {};
  if (typeof content !== "string" || !content.trim()) {
    return NextResponse.json({ error: "'content' is required and must be a string" }, { status: 400 });
  }
  if (Buffer.byteLength(content, "utf8") > MAX_CONTENT_BYTES) {
    return NextResponse.json({ error: "'content' is too large (max 256 KB)" }, { status: 413 });
  }
  if (version !== undefined && (typeof version !== "string" || version.length > MAX_VERSION_LEN)) {
    return NextResponse.json(
      { error: `'version' must be a string of ${MAX_VERSION_LEN} characters or less` },
      { status: 400 },
    );
  }

  try {
    const response = await fetch(platformUrl(auth.name), {
      method: "PUT",
      headers: platformHeaders(auth.userId),
      body: JSON.stringify({ content, ...(version !== undefined ? { version } : {}) }),
      signal: AbortSignal.timeout(8_000),
    });
    if (!response.ok) return upstreamError(response, "PUT");
    return ownPolicy(response, auth.userId);
  } catch (error) {
    console.error("[v1/policies] PUT failed:", error);
    return NextResponse.json({ error: "Failed to update policy" }, { status: 500 });
  }
}

export async function GET(request: NextRequest, { params }: { params: Promise<{ name: string }> }) {
  const auth = await authorize(request, params);
  if (!auth.ok) return auth.res;

  try {
    const response = await fetch(platformUrl(auth.name), {
      headers: platformHeaders(auth.userId),
      signal: AbortSignal.timeout(8_000),
    });
    if (!response.ok) return upstreamError(response, "GET");
    return ownPolicy(response, auth.userId);
  } catch (error) {
    console.error("[v1/policies] GET failed:", error);
    return NextResponse.json({ error: "Failed to fetch policy" }, { status: 500 });
  }
}
