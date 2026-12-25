// Tests for the dashboard's pure logic: decision explanations, alerts, policy
// matching and replay, event query parsing and CSV output.
// Run: node scripts/dashboard.test.mjs   (or: npm run test:dashboard)
import assert from "node:assert/strict";
import fs from "node:fs";
import ts from "typescript";

async function load(path) {
  const { outputText } = ts.transpileModule(fs.readFileSync(new URL(path, import.meta.url), "utf8"), {
    compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 },
  });
  return import(`data:text/javascript;base64,${Buffer.from(outputText).toString("base64")}`);
}
const ex = await load("../lib/decision-explain.ts");
const pm = await load("../lib/policy-match.ts");
const aq = await load("../lib/activity-query.ts");

// Reasons below are copied from real engine responses.
for (const [decision, reason, kind] of [
  ["allowed", "action authorized", "allowed"],
  ["compute", 'action "deploy_service" redirected to safe alternative "deploy" by compute rule', "redirect"],
  ["denied", 'prompt injection detected in args: "ignore previous instructions"', "injection"],
  ["denied", "no confidence signal detected; request denied. The hosted engine requires a confidence signal", "missing_confidence"],
  ["denied", "confidence 41% is below hard-deny threshold (50%) — request blocked", "low_confidence"],
  ["denied", 'confidence 62% downgraded to read_only (threshold 70%); "close_ticket" is not a read', "low_confidence"],
  ["denied", "Destructive or command-execution actions are denied for cloud agents", "destructive"],
  ["denied", "", "policy_deny"],
  ["denied", null, "policy_deny"],
  ["human_review", "confidence 84% requires human approval (threshold 90%)", "review_confidence"],
  ["human_review", "Bulk data export requires human approval", "review_policy"],
  // lib/hosted-review-queue.ts writes these; they are log records, not calls.
  ["allowed", "human_review 1f2e approved by a@b.c (dashboard): looks right", "reviewed"],
  ["allowed", "human_review 1f2e approval recorded by alice (reviewer key)", "reviewed"],
  ["denied", "human_review 1f2e denied by a@b.c (dashboard): no", "reviewed"],
  ["denied", "redeem review 1f2e: approval has already been redeemed", "reviewed"],
]) assert.equal(ex.classifyDecision(decision, reason), kind, `${decision}: ${reason}`);
assert.equal(ex.confidenceThreshold("confidence 84% requires human approval (threshold 90%)"), 0.9);
assert.equal(ex.confidenceThreshold("confidence 41% is below hard-deny threshold (50%) — request blocked"), 0.5);
assert.equal(ex.confidenceThreshold("action authorized"), null);

// Alerts
const now = Date.UTC(2026, 11, 25);
const base = { kinds: {}, quota: { used: 10, limit: 1000, overage: false }, keys: [] };
const ids = (o) => ex.buildAlerts({ ...base, ...o }, now).map((a) => `${a.id}:${a.severity}`);
assert.deepEqual(ids({}), []);
assert.deepEqual(ids({ reviewsWaiting: 2 }), ["reviews:warning"]);
assert.match(ex.buildAlerts({ ...base, reviewsWaiting: 1 }, now)[0].title, /^1 call waiting/);
assert.deepEqual(ids({ quota: { used: 800, limit: 1000, overage: false } }), ["quota:warning"]);
assert.deepEqual(ids({ quota: { used: 1000, limit: 1000, overage: false } }), ["quota:critical"]);
assert.deepEqual(ids({ quota: { used: 9999, limit: 1000, overage: true } }), [], "paid plans don't stop");
assert.deepEqual(ids({ kinds: { injection: 1, missing_confidence: 2 } }), ["injection:critical", "missing-confidence:info"]);
const key = (days, revoked = false) => ({ name: "k", revoked, expiresAt: days === null ? null : new Date(now + days * 86_400_000).toISOString() });
assert.deepEqual(ids({ keys: [key(null), key(30), key(-1, true)] }), []);
assert.match(ex.buildAlerts({ ...base, keys: [key(3)] }, now)[0].title, /expiring soon/);
assert.match(ex.buildAlerts({ ...base, keys: [key(-1)] }, now)[0].title, /expired/);

// Policy matching: the dashboard reads patterns as regular expressions
const rules = [
  { id: "a", pattern: "delete|drop", decision: "deny", reason: "" },
  { id: "b", pattern: "refund", decision: "human_review", reason: "" },
];
assert.equal(pm.evaluateRules(rules, "Delete_Users").id, "a");
assert.equal(pm.evaluateRules(rules, "drop_refunds").id, "a", "first match wins");
assert.equal(pm.evaluateRules(rules, "read"), null);
assert.equal(pm.ruleMatches({ pattern: "(" }, "x"), false, "a broken pattern never matches");
assert.ok(pm.patternError("("));
assert.ok(pm.patternError("  "));
assert.equal(pm.patternError("a|b"), null);
assert.equal(pm.usesRegexSyntax("delete|drop"), true);
assert.equal(pm.usesRegexSyntax("read_*"), false);
assert.equal(pm.usesRegexSyntax("delete_user"), false);

const h = (action, allowed, denied, humanReview = 0, compute = 0) => ({ action, allowed, denied, humanReview, compute });
const r = pm.replayRules(rules, [h("delete_x", 0, 5), h("refund_y", 3, 1, 2), h("read_z", 4, 6), h("none", 0, 0)]);
assert.equal(r.calls, 21);
assert.equal(r.changed, 0 + 4 + 4);
assert.equal(r.newlyBlocked, 3 + 4, "held refunds, plus unmatched reads: the engine denies what no rule matches");
assert.equal(r.newlyAllowed, 0);
assert.equal(pm.replayRules([{ id: "c", pattern: "read", decision: "allow", reason: "" }], [h("read_z", 4, 6)]).newlyAllowed, 6);
assert.match(pm.engineNote("a|b"), /only \* as a wildcard/);
assert.match(pm.engineNote("refund"), /\*refund\*/);
assert.equal(pm.engineNote("read_*"), null);
assert.equal(r.unmatched, 10);
assert.deepEqual(r.hits, { a: 5, b: 6 });

// Event query
const q = (s) => aq.parseEventQuery(new URLSearchParams(s));
assert.deepEqual(q("").query, { limit: 50 });
assert.deepEqual(q("calls=1").query, { limit: 50, callsOnly: true });
assert.deepEqual(q("q=+x+&decision=denied&range=24h&actor=a&action=b&key=c&limit=9").query, { limit: 9, q: "x", decision: "denied", range: "24h", actor: "a", action: "b", keyId: "c" });
for (const bad of ["decision=nope", "range=toString", "limit=0", "limit=201", "limit=x", `q=${"x".repeat(129)}`, "cursor=1", "cursor=x|1", "cursor=2026-12-25 05:01:08.4%2B03|1;drop"]) assert.equal(q(bad).ok, false, bad);
const cur = { ts: "2026-12-25 05:01:08.485351+03", id: "43" };
assert.deepEqual(aq.parseEventQuery(new URLSearchParams({ cursor: aq.encodeCursor(cur) })).query.cursor, cur);
assert.equal(aq.likePattern("a_b%\\"), "%a\\_b\\%\\\\%");

// CSV: quoting, and no cell a spreadsheet would run as a formula
assert.equal(aq.csvRow(["a", 'say "hi"', "x,y", null, 0.5, -1]), 'a,"say ""hi""","x,y",,0.5,-1\r\n');
for (const f of ["=1+1", "+1", "-1", "@x", "\tx"]) assert.ok(aq.csvCell(f).startsWith("'"), f);
assert.equal(aq.csvCell('=HYPERLINK("x","y")'), `"'=HYPERLINK(""x"",""y"")"`);

console.log("dashboard: all tests passed");
