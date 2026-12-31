// The demo policy behind sandbox keys and, when the engine is unreachable, the
// sandbox page. Real keys never use it: they get the engine's own policy.
//
// Its rules come from config/default-policy.json, like the hosted and starter
// policies', and match names the way the engine does. It has no confidence or
// risk checks, and checks arguments only for destructive SQL and shell.
// config/default-decisions.json records how the three compare;
// scripts/sandbox-policy.test.mjs checks it.

export type SandboxDecision = "allow" | "deny" | "human_review" | "compute";

export interface SandboxResult {
  decision: SandboxDecision;
  reason: string;
  rule: string;
  safeTool?: string;
  safeArgs?: Record<string, unknown>;
}

interface PolicyRule extends SandboxResult {
  names: readonly { match: string; except?: readonly string[] }[];
}

// BEGIN GENERATED sandbox-rules (edit config/default-policy.json)
const RULES: readonly PolicyRule[] = [
  {
    rule: "deny:destructive-ops",
    decision: "deny",
    reason: "Destructive operations are blocked by the default safety policy.",
    names: [
      { match: "*delete*", except: ["undelete", "undelete_*"] },
      { match: "*drop*", except: ["dropdown", "dropdown_*"] },
      { match: "*wipe*" },
      { match: "*destroy*" },
      { match: "*truncate*" },
      { match: "*purge*" },
      { match: "*erase*" },
      { match: "remove_*" },
      { match: "rm_*" },
      { match: "unlink_*" },
      { match: "rm" },
      { match: "format_*disk*" },
      { match: "kill_*" },
      { match: "terminate_*" },
    ],
  },
  {
    rule: "deny:shell-execution",
    decision: "deny",
    reason: "Shell and code execution require explicit policy allowance — denied by default.",
    names: [
      { match: "*exec*" },
      { match: "*shell*" },
      { match: "bash" },
      { match: "terminal" },
      { match: "run_command" },
      { match: "*_command" },
      { match: "eval" },
      { match: "eval_*" },
    ],
  },
  {
    rule: "review:secrets",
    decision: "human_review",
    reason: "Actions that touch secrets, credentials or env files require human approval.",
    names: [
      { match: "*secret*" },
      { match: "*credential*" },
      { match: "*password*" },
      { match: "*env_file*" },
      { match: "*dotenv*" },
      { match: "*private_key*" },
      { match: "*api_key*" },
      { match: "*ssh_key*" },
      { match: "*access_key*" },
      { match: "*_token" },
      { match: "*_tokens" },
      { match: "*_env" },
      { match: "*_env_var*" },
    ],
  },
  {
    rule: "review:bulk-data-export",
    decision: "human_review",
    reason: "Bulk data export requires human approval.",
    names: [
      { match: "*export*" },
      { match: "*download*" },
      { match: "*dump*" },
    ],
  },
  {
    rule: "review:financial-ops",
    decision: "human_review",
    reason: "Financial operations require a human to approve before execution.",
    names: [
      { match: "*payment*" },
      { match: "*transfer*" },
      { match: "*refund*" },
    ],
  },
  {
    rule: "review:outbound-comms",
    decision: "human_review",
    reason: "Outbound communications require human sign-off to prevent misuse.",
    names: [
      { match: "send_*" },
      { match: "*:send" },
      { match: "*email*" },
      { match: "http_post" },
      { match: "*upload*" },
    ],
  },
  {
    rule: "compute:sandbox-file-write",
    decision: "compute",
    reason: "File writes are redirected to the sandbox environment for safety.",
    safeTool: "write_file",
    safeArgs: { path: "/tmp/sandbox/{original}", sandboxed: true },
    names: [
      { match: "write_*_prod" },
      { match: "write_file" },
    ],
  },
  {
    rule: "compute:staging-deploy",
    decision: "compute",
    reason: "Deployments are redirected to the staging environment for validation.",
    safeTool: "deploy",
    safeArgs: { environment: "staging", sandboxed: true },
    names: [
      { match: "deploy_*" },
    ],
  },
  {
    rule: "allow:known-safe",
    decision: "allow",
    reason: "This action is on the default policy's list of known safe actions.",
    names: [
      { match: "read_*" },
      { match: "get_*" },
      { match: "list_*" },
      { match: "search_*" },
      { match: "view_*" },
      { match: "create_*" },
      { match: "*:read" },
      { match: "*:get" },
      { match: "*:list" },
      { match: "*:search" },
      { match: "*:view" },
      { match: "*:create" },
      { match: "web_search" },
      { match: "summarize_*" },
      { match: "query" },
      { match: "run_query" },
      { match: "sql_query" },
      { match: "db_query" },
      { match: "database_query" },
      { match: "run_sql" },
      { match: "run" },
      { match: "undelete" },
      { match: "undelete_*" },
      { match: "dropdown" },
      { match: "dropdown_*" },
    ],
  },
];
// END GENERATED sandbox-rules

const DEFAULT_RESULT: SandboxResult = {
  decision: "human_review",
  reason: "This action is not on the list of known safe actions, so a person must review it.",
  rule: "review:unlisted",
};

// ─── Name matching, as in engine/internal/evaluator/normalize.go ─────────────
// (without its folding of lookalike letters, such as a Cyrillic "е")

/** "DeleteUser", "delete-user" and "DELETE USER" as "delete_user"; without splitCamel, "DeleteUser" is "deleteuser". */
function normalizeName(s: string, splitCamel: boolean): string {
  let name = s.normalize("NFKC").replace(/\p{Cf}/gu, "");
  if (splitCamel) {
    name = name.replace(/([\p{Ll}\p{Nd}])(\p{Lu})/gu, "$1_$2").replace(/(\p{Lu})(\p{Lu}\p{Ll})/gu, "$1_$2");
  }
  return name.replace(/[-_.\s]+/g, "_").toLowerCase();
}

/** "*" matches any run of characters. No regular expression, so no pattern can be slow. */
function matchGlob(pattern: string, name: string): boolean {
  const parts = pattern.split("*");
  if (parts.length === 1) return pattern === name;
  const first = parts[0]!;
  const last = parts[parts.length - 1]!;
  if (!name.startsWith(first)) return false;
  let at = first.length;
  for (const part of parts.slice(1, -1)) {
    const i = name.indexOf(part, at);
    if (i < 0) return false;
    at = i + part.length;
  }
  return name.length - last.length >= at && name.endsWith(last);
}

function findRule(tool: string): PolicyRule | undefined {
  const forms = [normalizeName(tool, true), normalizeName(tool, false)];
  const matches = (pattern: string) => forms.some((form) => matchGlob(pattern, form));
  return RULES.find((r) => r.names.some((n) => matches(n.match) && !n.except?.some(matches)));
}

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
  const rule = findRule(tool);
  if (!rule) return { ...DEFAULT_RESULT };
  const { names: _names, safeArgs, ...result } = rule;
  if (!safeArgs) return result;
  const name = originalName(tool, args);
  return {
    ...result,
    safeArgs: Object.fromEntries(
      Object.entries(safeArgs).map(([k, v]) => [k, typeof v === "string" ? v.replaceAll("{original}", name) : v]),
    ),
  };
}
