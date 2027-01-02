// Turns an audit event's decision and reason into something a developer can
// act on: what happened, and what to do next. Pure (no imports), so client
// components can use it and scripts/dashboard.test.mjs can load it directly.
//
// The kinds are read from the reasons the engine writes. A reason this file
// does not know falls back to the plain decision, never to a guess.

export type StoredDecision = "allowed" | "denied" | "human_review" | "compute";

export type DecisionKind =
  | "allowed"
  | "injection"
  | "missing_confidence"
  | "low_confidence"
  | "destructive"
  | "policy_deny"
  | "review_confidence"
  | "review_policy"
  | "redirect"
  | "reviewed";

export interface KindInfo {
  /** Short label for lists and charts. */
  label: string;
  /** What happened, in one sentence. */
  what: string;
  /** What the developer can do about it. */
  next: string;
  /** Docs page that covers it. */
  docs: string;
  /** Events worth a security look, not just an integration fix. */
  security: boolean;
}

export const KIND_INFO: Record<DecisionKind, KindInfo> = {
  allowed: {
    label: "Allowed by policy",
    what: "The action matched the policy and nothing else stopped it, so the agent was told to go ahead.",
    next: "Nothing to do. If this action should not run unattended, add a rule for it.",
    docs: "/docs/concepts/decisions",
    security: false,
  },
  injection: {
    label: "Prompt injection",
    what: "The input contained text that tries to override the agent's instructions, so the call was blocked.",
    next: "Find where that text came from (a ticket, web page or tool result) and treat that source as untrusted.",
    docs: "/docs/prompt-injection",
    security: true,
  },
  missing_confidence: {
    label: "No confidence signal",
    what: "The call carried no confidence signal from the model provider, and the hosted engine denies calls without one.",
    next: "Request logprobs from your model and pass the signal with the call. For Claude, which has no logprobs, send a consistency signal instead.",
    docs: "/docs/confidence#providing-confidence",
    security: false,
  },
  low_confidence: {
    label: "Confidence too low",
    what: "The model was not confident enough in this action for it to run.",
    next: "Give the agent more context for this task, or let it ask the user before it tries again.",
    docs: "/docs/confidence",
    security: false,
  },
  destructive: {
    label: "Destructive action",
    what: "The action deletes data or runs commands, which the default policy never allows.",
    next: "Check why the agent tried this. If it is legitimate, give it a narrower tool, or self-host with your own policy.",
    docs: "/docs/concepts/policies",
    security: true,
  },
  policy_deny: {
    label: "Denied by policy",
    what: "A policy rule denies this action.",
    next: "If the agent needs it, change the policy that applies. Otherwise remove the tool from the agent.",
    docs: "/docs/concepts/policies",
    security: false,
  },
  review_confidence: {
    label: "Unsure, needs review",
    what: "The action is permitted, but the model was not confident enough to do it unattended.",
    next: "Treat it as not allowed until a person approves it.",
    docs: "/docs/approvals",
    security: false,
  },
  review_policy: {
    label: "Needs human approval",
    what: "Policy says a person has to approve this kind of action.",
    next: "Treat it as not allowed until a person approves it.",
    docs: "/docs/approvals",
    security: false,
  },
  redirect: {
    label: "Redirected to a safer tool",
    what: "The action was swapped for a safer one, which the response names along with its arguments.",
    next: "Run the safe tool from the response instead of the original call.",
    docs: "/docs/concepts/decisions",
    security: false,
  },
  reviewed: {
    label: "Review decision",
    what: "A person decided a held call, or an agent used an approval. This is a record in the log, not a tool call.",
    next: "An approval covers the exact call that was held, and can be used once within 15 minutes.",
    docs: "/docs/approvals",
    security: false,
  },
};

export function classifyDecision(decision: string, reason: string | null | undefined): DecisionKind {
  const r = (reason ?? "").toLowerCase();
  // lib/hosted-review-queue.ts reviewAuditEvent and redeemAuditEvent
  if (/^human_review \S+ (approved|denied|approval recorded) by |^redeem review /.test(r)) return "reviewed";
  if (decision === "allowed" || decision === "allow") return "allowed";
  if (decision === "compute") return "redirect";
  if (r.includes("prompt injection")) return "injection";
  if (decision === "human_review") return /\bconfidence\b/.test(r) ? "review_confidence" : "review_policy";
  if (r.startsWith("no confidence signal")) return "missing_confidence";
  if (/\bconfidence \d+(\.\d+)?%/.test(r)) return "low_confidence";
  if (/destructive|command-execution|code execution/.test(r)) return "destructive";
  return "policy_deny";
}

/** The threshold a confidence decision was measured against, when the reason states it. */
export function confidenceThreshold(reason: string | null | undefined): number | null {
  const m = /threshold[^\d]{0,3}(\d+(?:\.\d+)?)%/i.exec(reason ?? "");
  return m ? Number(m[1]) / 100 : null;
}

// ── Alerts ──────────────────────────────────────────────────────────────────

export interface AlertInput {
  /** Blocked and held calls in the last 24 hours, by kind. */
  kinds: Partial<Record<DecisionKind, number>>;
  /** Calls waiting in the review queue right now. */
  reviewsWaiting?: number;
  quota: { used: number; limit: number; overage: boolean };
  keys: { name: string; expiresAt: string | null; revoked: boolean }[];
}

export interface Alert {
  id: string;
  severity: "critical" | "warning" | "info";
  title: string;
  body: string;
  href: string;
  action: string;
}

const DAY = 86_400_000;
const plural = (n: number, one: string, many = `${one}s`) => `${n.toLocaleString("en-US")} ${n === 1 ? one : many}`;

export function buildAlerts(input: AlertInput, now: number = Date.now()): Alert[] {
  const alerts: Alert[] = [];
  const { kinds, quota } = input;

  if (kinds.injection) {
    alerts.push({
      id: "injection",
      severity: "critical",
      title: `${plural(kinds.injection, "prompt injection")} blocked`,
      body: "In the last 24 hours. Check which source the text came from.",
      href: "/audit?decision=denied&q=prompt+injection&range=24h",
      action: "Investigate",
    });
  }
  if (input.reviewsWaiting) {
    alerts.push({
      id: "reviews",
      severity: "warning",
      title: `${plural(input.reviewsWaiting, "call")} waiting for your review`,
      body: "Agents are held until you approve or deny.",
      href: "/reviews",
      action: "Decide",
    });
  }
  if (!quota.overage && quota.used >= quota.limit) {
    alerts.push({
      id: "quota",
      severity: "critical",
      title: "Monthly calls used up",
      body: `All ${quota.limit.toLocaleString("en-US")} calls are used, so new ones are refused and your agents are told no.`,
      href: "/pricing",
      action: "See plans",
    });
  } else if (!quota.overage && quota.used >= quota.limit * 0.8) {
    alerts.push({
      id: "quota",
      severity: "warning",
      title: `${Math.floor((quota.used / quota.limit) * 100)}% of monthly calls used`,
      body: `Free stops at ${quota.limit.toLocaleString("en-US")} calls. After that, calls are refused.`,
      href: "/pricing",
      action: "See plans",
    });
  }
  if (kinds.destructive) {
    alerts.push({
      id: "destructive",
      severity: "warning",
      title: `${plural(kinds.destructive, "destructive action")} blocked`,
      body: "In the last 24 hours. Agents tried to delete data or run commands.",
      href: "/audit?decision=denied&q=destructive&range=24h",
      action: "Review",
    });
  }
  const live = input.keys.filter((k) => !k.revoked);
  const expired = live.filter((k) => k.expiresAt && new Date(k.expiresAt).getTime() <= now);
  const expiring = live.filter((k) => {
    if (!k.expiresAt) return false;
    const left = new Date(k.expiresAt).getTime() - now;
    return left > 0 && left <= 7 * DAY;
  });
  if (expired.length || expiring.length) {
    const list = expired.length ? expired : expiring;
    alerts.push({
      id: "key-expiry",
      severity: "warning",
      title: expired.length ? `${plural(list.length, "API key")} expired` : `${plural(list.length, "API key")} expiring soon`,
      body: `${list.map((k) => k.name).slice(0, 3).join(", ")}${list.length > 3 ? ` and ${list.length - 3} more` : ""}. Create a replacement and update your agents.`,
      href: "/api-key",
      action: "Manage keys",
    });
  }
  if (kinds.missing_confidence) {
    alerts.push({
      id: "missing-confidence",
      severity: "info",
      title: `${plural(kinds.missing_confidence, "call")} sent without a confidence signal`,
      body: "In the last 24 hours. The hosted engine denies these. It is usually a missing SDK option.",
      href: "/docs/confidence#providing-confidence",
      action: "How to fix",
    });
  }
  return alerts;
}
