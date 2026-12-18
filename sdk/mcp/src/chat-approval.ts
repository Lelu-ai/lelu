/**
 * Approving a held call in the chat (`lelu-mcp proxy --approve-in-chat`).
 *
 * While the proxy waits on a review, it can also ask the person at the MCP
 * client, with an MCP elicitation. The answer is sent to the engine as an
 * ordinary approve or deny with the reviewer key. The proxy's existing wait
 * then sees the review resolved and redeems it against the exact call, so
 * this is one more way to answer a review, not another way to run a call.
 *
 * Anything short of an explicit "approve" approves nothing. The design and its
 * limits are in docs/design/approve-in-chat.md.
 */

import { createHash } from "node:crypto";
import type { ElicitRequestFormParams, ElicitResult } from "@modelcontextprotocol/sdk/types.js";
import { resolveReviewerCredential } from "./local-engine.js";

// ─── Whether the proxy may approve at all ─────────────────────────────────────

/**
 * The key --approve-in-chat approves with, or why there is none. Only the
 * local engine's own generated key is used: when the user has moved the secret
 * off this machine, or configured their own reviewers, that choice stands.
 */
export async function chatReviewerKey(
  localEngine: boolean,
  home?: string,
  env: NodeJS.ProcessEnv = process.env,
): Promise<{ reviewerKey: string; unavailable?: undefined } | { reviewerKey?: undefined; unavailable: string }> {
  if (!localEngine) return { unavailable: "it only works with the local engine lelu-mcp starts" };
  const credential = await resolveReviewerCredential(home, env);
  switch (credential.kind) {
    case "file":
      return { reviewerKey: credential.secret };
    case "hash":
      return { unavailable: 'the reviewer key is not on this machine (you ran "lelu-mcp reviewer-key"), so the proxy can\'t approve' };
    case "env":
      return { unavailable: "the reviewers come from LELU_REVIEWER_KEYS or LELU_REVIEWER_KEY_HASHES" };
  }
}

// ─── The engine's side ────────────────────────────────────────────────────────

/** The fields of GET /v1/queue/{id} the prompt uses. */
export interface ReviewItem {
  status: string;
  reason?: string;
  /** Why the call was held. Absent on reviews of a tool definition. */
  why?: { checks: Array<{ check: string; outcome: string; reason: string }> };
}

export interface ReviewApi {
  getReview(reviewId: string, signal?: AbortSignal): Promise<ReviewItem>;
  /** Resolves with the HTTP status: 200 applied, 409 someone else answered first. */
  resolveReview(reviewId: string, verb: "approve" | "deny", note: string, signal?: AbortSignal): Promise<number>;
}

/** Reads and resolves reviews over HTTP. The reviewer key is sent only when resolving. */
export function httpReviewApi(
  engineUrl: string,
  apiKey: string | undefined,
  reviewerKey: string,
  timeoutMs: number,
): ReviewApi {
  const base = engineUrl.replace(/\/+$/, "");
  async function request(path: string, init: RequestInit, signal?: AbortSignal): Promise<{ status: number; text: string }> {
    const ctrl = new AbortController();
    const abort = () => ctrl.abort();
    const timer = setTimeout(abort, timeoutMs);
    if (signal?.aborted) abort();
    signal?.addEventListener("abort", abort, { once: true });
    try {
      const res = await fetch(`${base}${path}`, {
        ...init,
        // fetch repeats custom headers to the target of a redirect, and one of
        // ours is the reviewer key.
        redirect: "error",
        signal: ctrl.signal,
        headers: {
          "Content-Type": "application/json",
          ...(apiKey ? { Authorization: `Bearer ${apiKey}` } : {}),
          ...(init.headers as Record<string, string> | undefined),
        },
      });
      return { status: res.status, text: await res.text() };
    } finally {
      clearTimeout(timer);
      signal?.removeEventListener("abort", abort);
    }
  }
  return {
    async getReview(reviewId, signal) {
      const res = await request(`/v1/queue/${encodeURIComponent(reviewId)}`, { method: "GET" }, signal);
      if (res.status !== 200) throw new Error(`the engine returned ${res.status} for the review`);
      const json = JSON.parse(res.text) as Record<string, unknown>;
      const why = json["why"] as { checks?: unknown } | null | undefined;
      const checks = Array.isArray(why?.checks) ? why.checks : undefined;
      return {
        status: String(json["status"] ?? ""),
        ...(typeof json["reason"] === "string" ? { reason: json["reason"] } : {}),
        ...(checks
          ? {
              why: {
                checks: checks.map((c: unknown) => {
                  const o = (c && typeof c === "object" ? c : {}) as Record<string, unknown>;
                  return {
                    check: String(o["check"] ?? ""),
                    outcome: String(o["outcome"] ?? ""),
                    reason: String(o["reason"] ?? ""),
                  };
                }),
              },
            }
          : {}),
      };
    },
    async resolveReview(reviewId, verb, note, signal) {
      const res = await request(
        `/v1/queue/${encodeURIComponent(reviewId)}/${verb}`,
        { method: "POST", body: JSON.stringify({ note }), headers: { "X-Lelu-Reviewer-Key": reviewerKey } },
        signal,
      );
      return res.status;
    },
  };
}

// ─── What the person sees ─────────────────────────────────────────────────────

export const APPROVE_CHOICE = "Approve this call once";
export const DENY_CHOICE = "Deny";

/** Longest string value shown whole, in characters. */
const MAX_STRING = 600;
const STRING_HEAD = 400;
const STRING_TAIL = 150;
/** Longest the arguments may be once long strings are shortened. */
const MAX_ARGS = 4000;
const MAX_REASON = 400;
const MAX_NAME = 120;
/**
 * The width of the two summary lines under the first line. Some clients show
 * only the first few lines of a prompt (Claude Code shows three, blank ones
 * included, and can't expand the rest), so the call and its arguments come
 * first, each on one line short enough not to wrap in a narrow panel.
 */
const SUMMARY_WIDTH = 100;

/**
 * Everything that can hide or reorder text: control, format, private-use and
 * unassigned characters, characters that render as nothing, and spaces other
 * than the ordinary one.
 */
const HIDDEN = /[\p{C}\p{Default_Ignorable_Code_Point}\p{Zl}\p{Zp}]|(?! )\p{Zs}/gu;

/** Shows hidden characters as \u escapes. */
export function showHidden(text: string): string {
  return text.replace(HIDDEN, (ch) => {
    const cp = ch.codePointAt(0)!;
    return cp > 0xffff ? `\\u{${cp.toString(16)}}` : `\\u${cp.toString(16).padStart(4, "0")}`;
  });
}

function oneLine(text: string, max: number): string {
  const shown = showHidden(text);
  return shown.length > max ? `${shown.slice(0, max)}… (cut)` : shown;
}

const sha256 = (text: string) => createHash("sha256").update(text, "utf8").digest("hex");

/** The arguments as JSON lines, with long values shortened. `complete` is false if anything was left out. */
export function renderArgs(args: Record<string, unknown>): { lines: string[]; complete: boolean } {
  let complete = true;
  const json = JSON.stringify(
    args,
    (_key, value: unknown) => {
      if (typeof value !== "string" || value.length <= MAX_STRING) return value;
      complete = false;
      return `${value.slice(0, STRING_HEAD)} …[shortened: ${value.length} characters in all, SHA-256 ${sha256(value)}]… ${value.slice(-STRING_TAIL)}`;
    },
    2,
  );
  let lines = json.split("\n").map(showHidden);
  const shown = lines.join("\n");
  if (shown.length > MAX_ARGS) {
    complete = false;
    lines = [...shown.slice(0, MAX_ARGS).split("\n"), "…[the rest is not shown]"];
  }
  return { lines, complete };
}

/** The call a prompt is about. */
export interface HeldCall {
  reviewId: string;
  serverName: string;
  action: string;
  args: Record<string, unknown>;
  annotations?: Record<string, unknown>;
}

/** Why the call was held, in words a reviewer can use. */
function reasons(call: HeldCall, item: ReviewItem): string[] {
  const destructive = call.annotations?.["destructiveHint"] === true;
  const out = (item.why?.checks ?? [])
    .filter((c) => c.outcome === "review")
    .map((c) =>
      destructive &&
      ((c.check === "risk" && c.reason.includes("from annotation")) ||
        (c.check === "mcp_tool" && c.reason.includes("destructiveHint=true")))
        ? "The server marks this tool as destructive."
        : oneLine(c.reason, MAX_REASON));
  const unique = [...new Set(out.filter((r) => r !== ""))];
  return unique.length > 0 ? unique : [oneLine(item.reason || "A person must approve it.", MAX_REASON)];
}

/**
 * The prompt. Everything that comes from the server, the model or the engine
 * is in one block where each line is indented by four spaces: a client that
 * renders Markdown shows that as code, so nothing in it can become a link, an
 * image or text that looks like Lelu's.
 */
export function buildPrompt(call: HeldCall, item: ReviewItem): ElicitRequestFormParams {
  const { lines, complete } = renderArgs(call.args);
  const block = [
    `Server: ${oneLine(call.serverName, MAX_NAME)}`,
    `Call:   ${oneLine(call.action, MAX_NAME)}`,
    ...reasons(call, item).map((r) => `Why:    ${r}`),
    `Review: ${oneLine(call.reviewId, MAX_NAME)}`,
    "",
    "Arguments:",
    ...lines,
  ].map((l) => `    ${l}`);
  // Lines 2 and 3, for clients that show only the start of the message. They
  // are indented like the block, since the names and arguments come from the
  // server and the agent.
  const summary = [
    oneLine(`${call.action} on ${call.serverName}`, SUMMARY_WIDTH),
    oneLine(JSON.stringify(call.args), SUMMARY_WIDTH),
  ].map((l) => `    ${l}`);
  return {
    mode: "form",
    message: [
      "Lelu is holding a call until you decide.",
      ...summary,
      "",
      ...block,
      "",
      ...(complete ? [] : ["Not everything is shown: long arguments were shortened.", ""]),
      "Approving lets this exact call run once.",
    ].join("\n"),
    requestedSchema: {
      type: "object",
      properties: {
        // A plain enum, with no default: every elicitation client can show
        // it, and an untouched form has no answer in it.
        decision: { type: "string", title: "Decision", enum: [APPROVE_CHOICE, DENY_CHOICE] },
      },
      required: ["decision"],
    },
  };
}

/** What an answer means. undefined: nobody decided, so the call stays held. */
export function readAnswer(result: ElicitResult): "approve" | "deny" | undefined {
  if (result.action === "decline") return "deny";
  if (result.action !== "accept") return undefined;
  const decision = result.content?.["decision"];
  if (decision === APPROVE_CHOICE) return "approve";
  if (decision === DENY_CHOICE) return "deny";
  return undefined;
}

// ─── Asking ───────────────────────────────────────────────────────────────────

export interface ChatApprovalDeps {
  api: ReviewApi;
  /** Whether the client says it can show a form. */
  canAsk: () => boolean;
  /** Sends the elicitation. Rejects if the client can't show it or the signal aborts. */
  ask: (prompt: ElicitRequestFormParams, signal: AbortSignal) => Promise<ElicitResult>;
  /** The engine's pin status for the tool, or undefined when the call isn't to a tool. */
  toolStatus?: () => Promise<string>;
  /** The client's own name for itself, for the audit note. */
  clientName?: string;
  log: (msg: string) => void;
}

/** Pin states in which the review is about the call, not about a changed tool. */
const PINNED = new Set(["pinned", "first_sight_pinned"]);

/**
 * Asks about one held call and sends the answer to the engine. Never throws:
 * on any problem the review is left pending for the other channels. Aborting
 * the signal withdraws the prompt, and an answer that arrives after that is
 * dropped.
 */
export async function askInChat(call: HeldCall, deps: ChatApprovalDeps, signal: AbortSignal): Promise<void> {
  const { api, log } = deps;
  const stillHeld = `review ${call.reviewId} is still waiting for an answer elsewhere`;
  try {
    if (signal.aborted || !deps.canAsk()) return;
    const item = await api.getReview(call.reviewId, signal);
    if (item.status !== "pending") return;
    // Approving a tool-definition review accepts the changed definition from
    // then on, so "once" would be untrue. Those reviews have no `why`.
    if (!item.why) {
      log(`${call.action}: not asking in the chat: the review is not about a single call; ${stillHeld}`);
      return;
    }
    if (deps.toolStatus && !PINNED.has(await deps.toolStatus())) {
      log(`${call.action}: not asking in the chat: the tool's definition needs review; ${stillHeld}`);
      return;
    }
    if (signal.aborted) return;

    const verb = readAnswer(await deps.ask(buildPrompt(call, item), signal));
    if (signal.aborted) return;
    if (!verb) {
      log(`${call.action}: no decision was made in the chat; ${stillHeld}`);
      return;
    }
    const client = deps.clientName ? ` (client "${oneLine(deps.clientName, 64)}", as it named itself)` : "";
    const status = await api.resolveReview(
      call.reviewId, verb, `${verb === "approve" ? "approved" : "denied"} in chat${client}`, signal,
    );
    if (status === 200) return;
    log(status === 409
      ? `${call.action}: the answer in the chat came after someone else's; theirs counts`
      : `${call.action}: the engine did not accept the answer from the chat (${status}); ${stillHeld}`);
  } catch (err) {
    if (signal.aborted) return;
    log(`${call.action}: could not get an answer in the chat (${oneLine(err instanceof Error ? err.message : String(err), 200)}); ${stillHeld}`);
  }
}
