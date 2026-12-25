// Client-side evaluation of dashboard policy rules, used to test a rule and to
// replay a draft against real traffic before saving it. Pure, no imports.
//
// Two matchers exist on purpose. The dashboard treats a pattern as a
// case-insensitive regular expression (lib/policies.ts evaluateWithPolicies).
// A self-hosted engine that receives the same rule through policy sync reads
// it as a glob, where only "*" is special
// (engine/internal/evaluator/normalize.go). "delete|drop" therefore matches
// here and never matches there, and "refund" matches "issue_refund" here but
// only the exact name there, so the UI has to be able to say so.

export type RuleDecision = "allow" | "deny" | "human_review" | "compute";

export interface MatchRule {
  id: string;
  pattern: string;
  decision: RuleDecision;
  reason: string;
}

/** Why a pattern can't be used, or null when it can. */
export function patternError(pattern: string): string | null {
  if (!pattern.trim()) return "Enter a pattern. An empty one matches every tool.";
  try {
    new RegExp(pattern, "i");
    return null;
  } catch {
    return "This isn't a valid regular expression.";
  }
}

export function ruleMatches(rule: Pick<MatchRule, "pattern">, tool: string): boolean {
  try {
    return new RegExp(rule.pattern, "i").test(tool);
  } catch {
    return false;
  }
}

/** First matching rule wins; null when nothing matches, which the engine denies. */
export function evaluateRules<R extends Pick<MatchRule, "pattern">>(rules: readonly R[], tool: string): R | null {
  return rules.find((r) => ruleMatches(r, tool)) ?? null;
}

/** True when the pattern uses regex syntax that an engine reads as plain characters. */
export function usesRegexSyntax(pattern: string): boolean {
  return /[|^$()[\]{}+?\\]|\.[*+?]/.test(pattern);
}

/** How an engine reads a pattern differently from the dashboard, or null when it needs no note. */
export function engineNote(pattern: string): string | null {
  if (!pattern.trim()) return null;
  if (usesRegexSyntax(pattern)) return "A self-hosted engine reads only * as a wildcard, so it won't match this pattern. There, write one rule per word, like *delete*.";
  if (!pattern.includes("*")) return `A self-hosted engine matches this only when it is the whole tool name. To match part of a name there, write *${pattern}*.`;
  return null;
}

// ── Replay ──────────────────────────────────────────────────────────────────

/** One tool name with how many real calls got each decision. */
export interface ActionHistory {
  action: string;
  allowed: number;
  denied: number;
  humanReview: number;
  compute: number;
}

export interface ReplayRow {
  action: string;
  calls: number;
  /** Calls whose decision the draft would change. */
  changed: number;
  after: RuleDecision;
  ruleId: string | null;
  before: { allow: number; deny: number; human_review: number; compute: number };
}

export interface ReplayResult {
  calls: number;
  changed: number;
  newlyBlocked: number;
  newlyAllowed: number;
  rows: ReplayRow[];
  /** Real calls each rule would have decided. */
  hits: Record<string, number>;
  unmatched: number;
}

export function replayRules(rules: readonly MatchRule[], history: readonly ActionHistory[]): ReplayResult {
  const result: ReplayResult = { calls: 0, changed: 0, newlyBlocked: 0, newlyAllowed: 0, rows: [], hits: {}, unmatched: 0 };
  for (const h of history) {
    const before = { allow: h.allowed, deny: h.denied, human_review: h.humanReview, compute: h.compute };
    const calls = before.allow + before.deny + before.human_review + before.compute;
    if (!calls) continue;
    const rule = evaluateRules(rules, h.action);
    const after: RuleDecision = rule?.decision ?? "deny";
    const changed = calls - before[after];
    result.calls += calls;
    result.changed += changed;
    if (rule) result.hits[rule.id] = (result.hits[rule.id] ?? 0) + calls;
    else result.unmatched += calls;
    if (after === "allow") result.newlyAllowed += changed;
    else result.newlyBlocked += before.allow;
    result.rows.push({ action: h.action, calls, changed, after, ruleId: rule?.id ?? null, before });
  }
  result.rows.sort((a, b) => b.changed - a.changed || b.calls - a.calls);
  return result;
}
