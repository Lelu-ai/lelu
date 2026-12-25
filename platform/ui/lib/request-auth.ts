import { NextRequest } from "next/server";
import { getCurrentUser } from "./auth";
import { validateApiKey } from "./apikeys";
import { bearerToken } from "./engine-proxy";

/**
 * Resolves the acting user for an API route from either auth mechanism:
 * an `Authorization: Bearer lelu_sk_…` API key (SDK / curl callers) or the
 * dashboard session cookie. Returns null when neither is valid.
 */
export async function resolveUserId(req: NextRequest): Promise<string | null> {
  const key = bearerToken(req.headers.get("authorization"));
  if (key) {
    const result = await validateApiKey(key);
    return result?.userId ?? null;
  }
  const session = await getCurrentUser();
  return session?.userId ?? null;
}
