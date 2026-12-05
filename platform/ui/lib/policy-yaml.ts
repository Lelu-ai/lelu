// Validation and YAML output for dashboard policy rules.
//
// Rules are written by users, so every value is checked against what the
// engine accepts and every string is emitted as an escaped, double-quoted
// YAML scalar: a rule can never add keys, rules or documents to the policy.
//
// No imports, so scripts/policy-yaml.test.mjs can load it directly.

export const RULE_DECISIONS = ["allow", "deny", "human_review", "compute"] as const;
export type RuleDecision = (typeof RULE_DECISIONS)[number];

export interface RuleInput {
  id: string;
  pattern: string;
  decision: RuleDecision;
  reason: string;
}

export const MAX_RULES = 200;
const MAX_ID_LEN = 128;
const MAX_PATTERN_LEN = 256;
const MAX_REASON_LEN = 500;

const POLICY_NAME_RE = /^[A-Za-z0-9_.-]{1,128}$/;

/** Policy names for the platform API: no slashes, no "..", nothing that needs escaping. */
export function isValidPolicyName(name: unknown): name is string {
  return typeof name === "string" && POLICY_NAME_RE.test(name) && !name.includes("..");
}

export function isRuleDecision(v: unknown): v is RuleDecision {
  return typeof v === "string" && (RULE_DECISIONS as readonly string[]).includes(v);
}

/**
 * Checks rules sent by a client and returns them with only the known fields,
 * or an error message for a 400.
 */
export function validateRules(input: unknown): { ok: true; rules: RuleInput[] } | { ok: false; error: string } {
  if (!Array.isArray(input)) return { ok: false, error: "'rules' must be an array." };
  if (input.length > MAX_RULES) return { ok: false, error: `A policy can have at most ${MAX_RULES} rules.` };
  const rules: RuleInput[] = [];
  for (let i = 0; i < input.length; i++) {
    const r = input[i] as Record<string, unknown> | null;
    const at = `rules[${i}]`;
    if (!r || typeof r !== "object" || Array.isArray(r)) return { ok: false, error: `${at} must be an object.` };
    if (typeof r.id !== "string" || !r.id || r.id.length > MAX_ID_LEN) {
      return { ok: false, error: `${at}.id must be a string of 1-${MAX_ID_LEN} characters.` };
    }
    // An empty pattern is allowed: the editor adds blank rules for the user to fill in.
    if (typeof r.pattern !== "string" || r.pattern.length > MAX_PATTERN_LEN) {
      return { ok: false, error: `${at}.pattern must be a string of ${MAX_PATTERN_LEN} characters or less.` };
    }
    if (!isRuleDecision(r.decision)) {
      return { ok: false, error: `${at}.decision must be one of: ${RULE_DECISIONS.join(", ")}.` };
    }
    const reason = r.reason ?? "";
    if (typeof reason !== "string" || reason.length > MAX_REASON_LEN) {
      return { ok: false, error: `${at}.reason must be a string of ${MAX_REASON_LEN} characters or less.` };
    }
    rules.push({ id: r.id, pattern: r.pattern, decision: r.decision, reason });
  }
  return { ok: true, rules };
}

/**
 * Rules as read back from storage, made safe to render and compile. Rows
 * written before the jsonb double-encoding fix (lib/policies.ts) hold the
 * rules array as a JSON *string*, so a string is parsed once. Anything that
 * is not an array, and any entry that is not a well-formed rule, is dropped
 * instead of crashing the policies page or the engine sync.
 */
export function normalizeStoredRules(value: unknown): RuleInput[] {
  let v = value;
  if (typeof v === "string") {
    try {
      v = JSON.parse(v);
    } catch {
      return [];
    }
  }
  if (!Array.isArray(v)) return [];
  const rules: RuleInput[] = [];
  for (const r of v as unknown[]) {
    if (!r || typeof r !== "object" || Array.isArray(r)) continue;
    const { id, pattern, decision, reason } = r as Record<string, unknown>;
    if (typeof id !== "string" || !id || typeof pattern !== "string" || !isRuleDecision(decision)) continue;
    rules.push({ id, pattern, decision, reason: typeof reason === "string" ? reason : "" });
  }
  return rules;
}

/**
 * A double-quoted YAML scalar. JSON string syntax is valid YAML, and JSON
 * escapes quotes, backslashes and C0 controls; the characters YAML parsers
 * treat as line breaks or refuse (DEL, C1 controls, U+2028/2029, BOM) are
 * escaped as well.
 */
export function yamlString(value: string): string {
  return JSON.stringify(value).replace(
    /[\u007f-\u009f\u2028\u2029\ufeff]/g,
    (c) => `\\u${c.charCodeAt(0).toString(16).padStart(4, "0")}`,
  );
}

/**
 * Serialises rules into the engine's YAML rules block. The engine evaluates
 * rules in order; first match wins. Throws on a decision outside the enum
 * (rules stored before validation existed), so a bad rule is never pushed.
 */
export function compileToEngineYaml(rules: ReadonlyArray<{ id: unknown; pattern: unknown; decision: unknown; reason?: unknown }>): string {
  const lines: string[] = ['version: "1"'];

  if (rules.length === 0) {
    // An explicit empty list so the engine clears any prior rules.
    lines.push("rules: []");
  } else {
    lines.push("rules:");
    for (const rule of rules) {
      if (!isRuleDecision(rule.decision)) {
        throw new Error(`invalid rule decision: ${JSON.stringify(rule.decision)}`);
      }
      lines.push(`  - id: ${yamlString(String(rule.id ?? ""))}`);
      lines.push(`    match: ${yamlString(String(rule.pattern ?? ""))}`);
      lines.push(`    decision: ${yamlString(rule.decision)}`);
      const reason = typeof rule.reason === "string" ? rule.reason : "";
      if (reason) lines.push(`    reason: ${yamlString(reason)}`);
    }
  }

  return `${lines.join("\n")}\n`;
}
