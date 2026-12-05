// Reading engine responses, and the errors for ones that aren't usable.
//
// A server that doesn't serve an endpoint often answers with an HTML page: the
// hosted cloud (lelu-ai.com) serves authorize but not the review queue, and
// its 404 page used to reach the agent as "Unexpected token '<', "<!DOCTYPE
// "... is not valid JSON". These helpers turn that, and a JSON 404/501, into an
// error that names the request and the status.

/** Added to errors for a response that suggests the endpoint isn't served here. */
export const MISSING_ENDPOINT_HINT =
  "This endpoint may not exist on this server; the hosted cloud (lelu-ai.com) does not serve the review queue yet.";

/** Longest piece of a non-JSON body kept on an error. Never put in the message. */
const BODY_PREVIEW_CHARS = 100;

/** An engine response that was not a usable answer. A plain Error, with fields added. */
export class EngineHttpError extends Error {
  readonly status: number;
  readonly method: string;
  readonly path: string;
  /** The response's Content-Type, for a body that wasn't JSON. */
  readonly contentType?: string;
  /** At most the first 100 characters of a body that wasn't JSON. */
  readonly bodyPreview?: string;

  constructor(
    message: string,
    info: { status: number; method: string; path: string; contentType?: string; bodyPreview?: string },
  ) {
    super(message);
    this.name = "EngineHttpError";
    this.status = info.status;
    this.method = info.method;
    this.path = info.path;
    if (info.contentType !== undefined) this.contentType = info.contentType;
    if (info.bodyPreview !== undefined) this.bodyPreview = info.bodyPreview;
  }
}

export type EngineBody =
  | { ok: true; json: Record<string, unknown> }
  | { ok: false; contentType: string; bodyPreview: string };

/** Parses a response body as JSON without throwing. An empty body reads as `{}`. */
export async function readEngineBody(res: Response): Promise<EngineBody> {
  const contentType = res.headers.get("content-type") ?? "";
  const text = await res.text();
  if (text.trim() === "") return { ok: true, json: {} };
  try {
    const parsed: unknown = JSON.parse(text);
    return {
      ok: true,
      json: parsed !== null && typeof parsed === "object" ? (parsed as Record<string, unknown>) : {},
    };
  } catch {
    return { ok: false, contentType, bodyPreview: text.slice(0, BODY_PREVIEW_CHARS) };
  }
}

function pathOnly(path: string): string {
  return path.split("?")[0] ?? path;
}

/** The error for a response whose body wasn't JSON, whatever its status. */
export function nonJsonError(
  method: string,
  path: string,
  status: number,
  body: { contentType: string; bodyPreview: string },
): EngineHttpError {
  const p = pathOnly(path);
  return new EngineHttpError(
    `${method} ${p} returned HTTP ${status} with a non-JSON body (${body.contentType || "no content-type"}). ${MISSING_ENDPOINT_HINT}`,
    {
      status,
      method,
      path: p,
      ...(body.contentType ? { contentType: body.contentType } : {}),
      bodyPreview: body.bodyPreview,
    },
  );
}

/**
 * The error for a JSON error response. A 404 or 501 names the request and
 * status, with the engine's `error` message when it sent one. Any other status
 * keeps the caller's existing message, built by `legacy` from that `error`.
 */
export function engineStatusError(
  method: string,
  path: string,
  status: number,
  json: Record<string, unknown>,
  legacy: (error: string | undefined) => string,
): EngineHttpError {
  const p = pathOnly(path);
  const error = typeof json["error"] === "string" && json["error"] ? (json["error"] as string) : undefined;
  let message: string;
  if (status === 404 || status === 501) {
    message = error
      ? `${method} ${p} returned HTTP ${status}: ${error}`
      : `${method} ${p} returned HTTP ${status}. ${MISSING_ENDPOINT_HINT}`;
  } else {
    message = legacy(error);
  }
  return new EngineHttpError(message, { status, method, path: p });
}
