// Query parameters and CSV output for the dashboard's activity routes. Pure,
// so scripts/dashboard.test.mjs can load it directly.

export const RANGES = {
  "1h": { label: "Last hour", ms: 3_600_000, bucketSec: 120 },
  "24h": { label: "Last 24 hours", ms: 86_400_000, bucketSec: 3_600 },
  "7d": { label: "Last 7 days", ms: 7 * 86_400_000, bucketSec: 21_600 },
  "30d": { label: "Last 30 days", ms: 30 * 86_400_000, bucketSec: 86_400 },
} as const;
export type RangeId = keyof typeof RANGES;

export function isRange(v: unknown): v is RangeId {
  return typeof v === "string" && Object.hasOwn(RANGES, v);
}

export const DECISIONS = ["allowed", "denied", "human_review", "compute"] as const;

export interface EventCursor {
  /** created_at exactly as Postgres printed it: a JS Date would drop the microseconds. */
  ts: string;
  id: string;
}

export interface EventQuery {
  q?: string;
  actor?: string;
  action?: string;
  keyId?: string;
  decision?: (typeof DECISIONS)[number];
  range?: RangeId;
  /** Leave out reviewer decisions and redemptions, which are logged but aren't calls. */
  callsOnly?: true;
  cursor?: EventCursor;
  limit: number;
}

const MAX_TEXT = 128;
const TS_RE = /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}(\.\d{1,6})?[+-]\d{2}(:\d{2}){0,2}$/;

export function encodeCursor(c: EventCursor): string {
  return `${c.ts}|${c.id}`;
}

export function parseEventQuery(params: URLSearchParams): { ok: true; query: EventQuery } | { ok: false; error: string } {
  const query: EventQuery = { limit: 50 };
  for (const [name, key] of [["q", "q"], ["actor", "actor"], ["action", "action"], ["key", "keyId"]] as const) {
    const v = params.get(name)?.trim();
    if (!v) continue;
    if (v.length > MAX_TEXT) return { ok: false, error: `'${name}' must be ${MAX_TEXT} characters or less.` };
    query[key] = v;
  }
  const decision = params.get("decision");
  if (decision) {
    if (!(DECISIONS as readonly string[]).includes(decision)) {
      return { ok: false, error: `'decision' must be one of: ${DECISIONS.join(", ")}.` };
    }
    query.decision = decision as EventQuery["decision"];
  }
  const range = params.get("range");
  if (range) {
    if (!isRange(range)) return { ok: false, error: `'range' must be one of: ${Object.keys(RANGES).join(", ")}.` };
    query.range = range;
  }
  if (params.get("calls") === "1") query.callsOnly = true;
  const limit = params.get("limit");
  if (limit) {
    const n = Number(limit);
    if (!Number.isInteger(n) || n < 1 || n > 200) return { ok: false, error: "'limit' must be between 1 and 200." };
    query.limit = n;
  }
  const cursor = params.get("cursor");
  if (cursor) {
    const at = cursor.lastIndexOf("|");
    const ts = cursor.slice(0, at);
    const id = cursor.slice(at + 1);
    if (at < 0 || !TS_RE.test(ts) || !/^\d{1,18}$/.test(id)) return { ok: false, error: "'cursor' is not valid." };
    query.cursor = { ts, id };
  }
  return { ok: true, query };
}

/** A search term as a literal ILIKE pattern: "_" and "%" match themselves. */
export function likePattern(term: string): string {
  return `%${term.replace(/[\\%_]/g, "\\$&")}%`;
}

/**
 * One CSV cell. Actor and action names come from agents, so a value that a
 * spreadsheet would run as a formula is prefixed with a quote mark.
 */
export function csvCell(value: unknown): string {
  let s = value === null || value === undefined ? "" : String(value);
  if (typeof value === "string" && /^[=+\-@\t\r]/.test(s)) s = `'${s}`;
  return /[",\r\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s;
}

export function csvRow(values: readonly unknown[]): string {
  return `${values.map(csvCell).join(",")}\r\n`;
}
