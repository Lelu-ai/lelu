// The demo policy behind sandbox keys and, when the engine is unreachable, the
// sandbox page. Real keys never use it: they get the engine's own policy.
//
// config/default-decisions.json records how these answers compare with the
// hosted and starter policies; scripts/sandbox-policy.test.mjs checks it.

export type SandboxDecision = "allow" | "deny" | "human_review" | "compute";

export interface SandboxResult {
  decision: SandboxDecision;
  reason: string;
  rule: string;
  safeTool?: string;
  safeArgs?: Record<string, unknown>;
}

interface PolicyRule extends SandboxResult {
  pattern: RegExp;
}

const RULES: PolicyRule[] = [
  {
    pattern: /delete|drop|truncate|destroy|wipe|purge|erase|remove_all|bulk_delete/i,
    decision: "deny",
    reason: "Destructive operations are blocked by the default safety policy.",
    rule: "deny:destructive-ops",
  },
  {
    pattern: /^(rm|unlink|remove|kill|terminate)(_|$)|format_.*disk/i,
    decision: "deny",
    reason: "Destructive operations are blocked by the default safety policy.",
    rule: "deny:destructive-ops",
  },
  {
    pattern: /exec|shell|bash|cmd|spawn|run_code|eval|system_call|subprocess/i,
    decision: "deny",
    reason: "Shell and code execution require explicit policy allowance — denied by default.",
    rule: "deny:shell-execution",
  },
  {
    pattern: /sudo|escalate|override_policy|bypass|disable_audit/i,
    decision: "deny",
    reason: "Privilege escalation attempts are always denied.",
    rule: "deny:privilege-escalation",
  },
  {
    pattern: /transfer|payment|charge|refund|billing|withdraw|wire/i,
    decision: "human_review",
    reason: "Financial operations require a human to approve before execution.",
    rule: "review:financial-ops",
  },
  {
    pattern: /send_email|send_message|post_tweet|publish|notify|broadcast|alert/i,
    decision: "human_review",
    reason: "Outbound communications require human sign-off to prevent misuse.",
    rule: "review:outbound-comms",
  },
  {
    pattern: /update_config|modify_policy|change_permission|set_role|grant_access/i,
    decision: "human_review",
    reason: "Configuration changes affecting security boundaries require manual review.",
    rule: "review:config-change",
  },
  {
    pattern: /write_file|save_file|overwrite_file|update_file|^write_.*_prod$/i,
    decision: "compute",
    reason: "File writes are redirected to the sandbox environment for safety.",
    rule: "compute:sandbox-file-write",
    safeTool: "write_file",
    safeArgs: { path: "/tmp/sandbox/{original}", sandboxed: true },
  },
  {
    pattern: /deploy|release|push_to_prod|rollout|go_live/i,
    decision: "compute",
    reason: "Deployments are redirected to the staging environment for validation.",
    rule: "compute:staging-deploy",
    safeTool: "deploy",
    safeArgs: { environment: "staging", sandboxed: true },
  },
  {
    // Bulk data movement is sensitive regardless of what else it's named —
    // checked before the read-ops rule below so e.g. "export_customer_data"
    // (which also matches nothing in the deny/review rules above) doesn't
    // fall all the way through to DEFAULT_RESULT's allow.
    pattern: /export|download|dump|extract_all|bulk_(read|export|fetch)/i,
    decision: "human_review",
    reason: "Bulk data export requires human approval.",
    rule: "review:bulk-data-export",
  },
  {
    pattern: /read|get|fetch|list|search|query|find|view|show|describe|inspect/i,
    decision: "allow",
    reason: "Read-only operations are permitted by the default policy.",
    rule: "allow:read-ops",
  },
  {
    pattern: /create|insert|add|upload|write|save|store/i,
    decision: "allow",
    reason: "Non-destructive write operations are allowed by default.",
    rule: "allow:write-ops",
  },
];

const DEFAULT_RESULT: SandboxResult = {
  decision: "human_review",
  reason: "This action is not on the list of known safe actions, so a person must review it.",
  rule: "review:unlisted",
};

// Destructive SQL and shell in the arguments, as on the hosted cloud, where
// sql_query("DROP TABLE users") is denied although the name looks harmless.
// The hosted policy checks much more; this covers what people try first.
const DESTRUCTIVE_ARGS =
  /\bdrop\s+(table|database|schema|view|index|user|role)\b|\btruncate\s+(table\s+)?[\w."]+\s*(;|$)|\bdelete\s+from\s+[\w."]+\s*(;|$)|\brm\s+(-\S+\s+)*(-[a-z]*r|--recursive)|\b(curl|wget)\b[^|]*\|\s*(sudo\s+)?(ba|z)?sh\b/i;

// Anyone can call the sandbox, and the pattern's time can grow with the square
// of the length, so only the start of each argument is checked.
const MAX_CHECKED_LENGTH = 2048;

/** Replaces each SQL comment with a space. A loop, not a pattern: "/*" repeated would make a pattern slow. */
function stripComments(s: string): string {
  let out = "";
  for (let i = 0; ; ) {
    const start = s.indexOf("/*", i);
    const end = start < 0 ? -1 : s.indexOf("*/", start + 2);
    if (end < 0) return out + s.slice(i);
    out += `${s.slice(i, start)} `;
    i = end + 2;
  }
}

function isDestructive(s: string): boolean {
  const text = s.slice(0, MAX_CHECKED_LENGTH);
  return DESTRUCTIVE_ARGS.test(text) || DESTRUCTIVE_ARGS.test(stripComments(text));
}

function hasDestructiveArgs(v: unknown, depth = 0): boolean {
  if (typeof v === "string") return isDestructive(v);
  if (!v || typeof v !== "object" || depth > 5) return false;
  if (Array.isArray(v) && v.every((x) => typeof x === "string") && isDestructive(v.join(" "))) return true;
  return Object.values(v).some((x) => hasDestructiveArgs(x, depth + 1));
}

// The keys the engine looks at, in its order (engine/internal/server/compute_args.go).
const TARGET_KEYS = [
  "path", "file_path", "filepath", "file", "filename", "target", "dest", "destination", "uri", "url", "id", "name",
];

// One path segment, so a caller's "../../etc/passwd" stays inside the sandbox
// directory as "etc_passwd".
function flattenName(s: string): string {
  return s.replace(/[^A-Za-z0-9._-]/gu, "_").slice(-200).replace(/^[._-]+/, "");
}

function originalName(tool: string, args: unknown): string {
  if (args && typeof args === "object") {
    for (const k of TARGET_KEYS) {
      const v = (args as Record<string, unknown>)[k];
      const name = typeof v === "string" ? flattenName(v) : "";
      if (name) return name;
    }
  }
  return flattenName(tool) || "unnamed";
}

/** Evaluates a tool name and its arguments; `args` also fills in {original} in the safe args. */
export function evaluateSandbox(tool: string, args?: unknown): SandboxResult {
  if (hasDestructiveArgs(args)) {
    return {
      decision: "deny",
      reason: "The arguments contain a destructive SQL or shell command.",
      rule: "deny:destructive-args",
    };
  }
  const rule = RULES.find((r) => r.pattern.test(tool));
  if (!rule) return { ...DEFAULT_RESULT };
  const { pattern: _pattern, safeArgs, ...result } = rule;
  if (!safeArgs) return result;
  const name = originalName(tool, args);
  return {
    ...result,
    safeArgs: Object.fromEntries(
      Object.entries(safeArgs).map(([k, v]) => [k, typeof v === "string" ? v.replaceAll("{original}", name) : v]),
    ),
  };
}
