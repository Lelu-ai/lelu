/**
 * `lelu-mcp approve [review-id]` and `lelu-mcp deny [review-id]` — answer a
 * held call from a terminal.
 *
 * Several engines can be running (one per MCP server entry), and only the one
 * holding the call can release it. The answer is sent to every running engine:
 * an engine that started later may have read the same review from the shared
 * database, so the first to accept it need not be the one that holds the call.
 *
 * Only a person at a terminal may run this. An agent's shell usually has no
 * terminal, so the command refuses to run without one. That stops an accident,
 * not an agent set on getting round it: see "Keep the reviewer secret out of
 * the agent's reach" in docs/MCP_SERVER.md.
 */

import * as fs from "node:fs";
import * as path from "node:path";
import { createInterface } from "node:readline";
import { Writable } from "node:stream";
import { renderArgs, showHidden } from "./chat-approval.js";
import { runningEngines, type EngineRecord } from "./engine-registry.js";
import { reviewerKeyHashPath, reviewerKeyPath } from "./local-engine.js";

export type Verb = "approve" | "deny";

const TIMEOUT_MS = 10_000;
/** Longest `args_exact` printed. */
const MAX_EXACT_ARGS = 4000;

export interface PendingReview {
  id: string;
  actor: string;
  action: string;
  reason: string;
  enqueuedAt: string;
  /** What approving would let run, one line each. See describeCall. */
  call: string[];
}

export interface ReviewKeys {
  apiKey: string;
  reviewerKey: string;
}

async function call(engine: EngineRecord, keys: ReviewKeys, method: string, route: string, body?: object) {
  const res = await fetch(`${engine.url.replace(/\/+$/, "")}${route}`, {
    method,
    // fetch repeats custom headers to the target of a redirect, and one of
    // ours is the reviewer key.
    redirect: "error",
    signal: AbortSignal.timeout(TIMEOUT_MS),
    headers: {
      "Content-Type": "application/json",
      // Resolving takes the agent's key as well. Listing takes the reviewer key
      // alone: with the agent's key the engine answers as if to the agent, 403.
      ...(method === "POST" ? { Authorization: `Bearer ${keys.apiKey}` } : {}),
      "X-Lelu-Reviewer-Key": keys.reviewerKey,
    },
    ...(body ? { body: JSON.stringify(body) } : {}),
  });
  return { status: res.status, text: await res.text() };
}

function engineError(status: number, text: string): Error {
  if (status === 401 || status === 403) {
    return new Error(
      "The engine refused the reviewer secret. If you replaced it with \"lelu-mcp reviewer-key\", use the new one, " +
        "and restart your MCP client if you haven't since.",
    );
  }
  return new Error(`The engine answered ${status}: ${text.trim().slice(0, 300)}`);
}

/**
 * What an approval would bind, as lines to print. The agent chose this text, so
 * hidden characters are shown as escapes, and anything left out is said so.
 */
export function describeCall(item: Record<string, unknown>): string[] {
  const out: string[] = [];
  const isMap = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null && !Array.isArray(v);
  const add = (label: string, value: Record<string, unknown>) => {
    const { lines, complete } = renderArgs(value);
    out.push(`${label}: ${lines[0]}`, ...lines.slice(1));
    if (!complete) out.push("(Not everything is shown: long values were shortened.)");
  };
  if (isMap(item["resource"]) && Object.keys(item["resource"]).length > 0) add("Resource", item["resource"]);
  for (const [key, label] of [["acting_for", "Acting for"], ["scope", "Scope"]] as const) {
    if (typeof item[key] === "string" && item[key] !== "") add(label, { [key]: item[key] });
  }
  if (typeof item["args_exact"] === "string" && item["args_exact"] !== "") {
    // JSON.parse would round a number in here, so print the engine's own text.
    const text = showHidden(item["args_exact"]);
    out.push(`Arguments: ${text.slice(0, MAX_EXACT_ARGS)}`);
    if (text.length > MAX_EXACT_ARGS) out.push("(Not everything is shown: the arguments were cut.)");
  } else if (isMap(item["args"]) && Object.keys(item["args"]).length > 0) {
    add("Arguments", item["args"]);
  } else {
    out.push("Arguments: none sent to Lelu");
  }
  if (item["args_truncated"] === true) out.push("(The engine kept only a preview of these arguments.)");
  if (item["args_redacted"] === true) out.push("(The engine redacted values in these arguments.)");
  return out;
}

/** What the running engines are holding, oldest first, each review once. */
export async function pendingReviews(engines: EngineRecord[], keys: ReviewKeys): Promise<PendingReview[]> {
  const byId = new Map<string, PendingReview>();
  const pages = await Promise.allSettled(engines.map((e) => call(e, keys, "GET", "/v1/queue/pending?limit=500")));
  const answers = pages.flatMap((p) => (p.status === "fulfilled" ? [p.value] : []));
  if (answers.length === 0) throw new Error("No running Lelu engine answered.");
  if (!answers.some((a) => a.status === 200)) throw engineError(answers[0]!.status, answers[0]!.text);
  for (const a of answers) {
    if (a.status !== 200) continue;
    const { items } = JSON.parse(a.text) as { items?: Array<Record<string, unknown>> | null };
    for (const i of items ?? []) {
      const str = (k: string) => (typeof i[k] === "string" ? (i[k] as string) : "");
      if (str("id")) {
        byId.set(str("id"), {
          id: str("id"), actor: str("actor"), action: str("action"), reason: str("reason"), enqueuedAt: str("enqueued_at"),
          call: describeCall(i),
        });
      }
    }
  }
  return [...byId.values()].sort((a, b) => a.enqueuedAt.localeCompare(b.enqueuedAt));
}

/** Answers a review at every engine that knows it. Throws unless one accepted the answer. */
export async function resolveReview(
  engines: EngineRecord[], keys: ReviewKeys, verb: Verb, id: string, note: string,
): Promise<void> {
  const results = await Promise.allSettled(
    engines.map((e) => call(e, keys, "POST", `/v1/queue/${encodeURIComponent(id)}/${verb}`, { note })),
  );
  const answers = results.flatMap((r) => (r.status === "fulfilled" ? [r.value] : []));
  if (answers.some((a) => a.status === 200)) return;
  if (answers.length === 0) throw new Error("No running Lelu engine answered.");
  const other = answers.find((a) => a.status !== 404);
  if (other?.status === 409) throw new Error(`Review ${id} was already answered, or has expired.`);
  if (other) throw engineError(other.status, other.text);
  throw new Error(`No running engine holds review ${id}. It may have expired, or its MCP client may have been closed.`);
}

/** Text an agent chose, made safe to print: no control characters or bidi overrides, on one line. */
export function printable(s: string, max = 200): string {
  // eslint-disable-next-line no-control-regex
  const clean = s.replace(/[\u0000-\u001f\u007f-\u009f\u200b-\u200f\u2028-\u202e\u2060-\u2069\ufeff]/g, "\ufffd");
  return clean.length > max ? `${clean.slice(0, max)}…` : clean;
}

function askSecret(prompt: string): Promise<string> {
  process.stderr.write(prompt);
  // readline echoes what is typed to its output, so give it one that drops it.
  const silent = new Writable({ write: (_chunk, _enc, done) => done() });
  const rl = createInterface({ input: process.stdin, output: silent, terminal: true });
  return new Promise((resolve, reject) => {
    let answered = false;
    rl.once("line", (line) => {
      answered = true;
      rl.close();
      process.stderr.write("\n");
      resolve(line.trim());
    });
    rl.once("close", () => { if (!answered) reject(new Error("Cancelled.")); });
  });
}

/** The reviewer secret: the generated file, or typed in once it has been moved off this machine. */
async function reviewerKey(home: string): Promise<string> {
  if (!fs.existsSync(reviewerKeyHashPath(home))) {
    try {
      const key = fs.readFileSync(reviewerKeyPath(home), "utf8").trim();
      if (key) return key;
    } catch { /* ask for it */ }
  }
  const key = await askSecret("Reviewer secret (not shown): ");
  if (!key) throw new Error("No reviewer secret given.");
  return key;
}

/** Runs `lelu-mcp approve|deny [review-id] [--note <text>]`. */
export async function runReview(verb: Verb, id: string | undefined, flags: Record<string, string>, home: string): Promise<void> {
  if (!process.stdin.isTTY || !process.stdout.isTTY) {
    throw new Error(`"lelu-mcp ${verb}" is for a person to run in their own terminal, and this isn't one. Nothing was answered.`);
  }
  const engines = runningEngines(home);
  if (engines.length === 0) {
    throw new Error(`No local Lelu engine is running (looked in ${home}). A held call ends when its MCP client closes.`);
  }
  let apiKey: string;
  try {
    apiKey = fs.readFileSync(path.join(home, "engine.key"), "utf8").trim();
  } catch {
    throw new Error(`Could not read the engine's key in ${home}.`);
  }
  const keys = { apiKey, reviewerKey: await reviewerKey(home) };

  if (id) {
    await resolveReview(engines, keys, verb, id, flags["note"] ?? "");
    console.log(`${verb === "approve" ? "Approved" : "Denied"} ${id}.`);
    return;
  }
  const reviews = await pendingReviews(engines, keys);
  if (reviews.length === 0) {
    console.log("Nothing is waiting for review.");
    return;
  }
  for (const r of reviews) {
    console.log(`${r.id}  ${printable(r.action)}  (asked by ${printable(r.actor)})`);
    if (r.reason) console.log(`    ${printable(r.reason, 400)}`);
    for (const line of r.call) console.log(`    ${line}`);
  }
  console.log(`\nTo ${verb} one: npx lelu-mcp ${verb} <review-id>`);
}
