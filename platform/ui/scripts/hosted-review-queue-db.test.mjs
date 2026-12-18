// Database tests for the hosted review queue (#427): the lelu_reviewer_keys
// and lelu_review_decisions migration in lib/db.ts, lib/reviewer-keys.ts,
// lib/review-decisions.ts, and review events in the signed audit chain
// (lib/audit.ts appendAuditEvent), which must not count as authorize calls.
// Run: PGLITE=/path/to/node_modules/@electric-sql/pglite node scripts/hosted-review-queue-db.test.mjs
//      (or: npm run test:hosted-review-queue-db). Without PGLITE it skips.
// PGlite is Postgres compiled to WASM; it is not an app dependency, so
// install it anywhere and point PGLITE at it.
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import ts from "typescript";

const PGLITE = process.env.PGLITE;
if (!PGLITE) {
  console.log("SKIP  set PGLITE to an installed @electric-sql/pglite to run the database tests");
  process.exit(0);
}

const transpile = (src) =>
  ts.transpileModule(src, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText;
const dataUrl = (js) => `data:text/javascript;base64,${Buffer.from(js).toString("base64")}`;
const read = (f) => fs.readFileSync(new URL(f, import.meta.url), "utf8");

let passed = 0;
const test = async (name, fn) => {
  try { await fn(); passed++; console.log("PASS  " + name); }
  catch (e) { console.error("FAIL  " + name + "\n      " + (e.stack ?? e.message)); process.exitCode = 1; }
};

const { PGlite } = await import(pathToFileURL(path.join(PGLITE, "dist/index.js")).href);
const pg = new PGlite();
// A postgres.js-shaped client over PGlite: tagged template, begin(), and a
// result with .count for UPDATE.
const tagFor = (q) => (strings, ...values) => {
  let text = strings[0];
  values.forEach((_, i) => (text += `$${i + 1}${strings[i + 1]}`));
  return q.query(text, values).then((r) => {
    const rows = r.rows.map((row) => Object.fromEntries(Object.entries(row).map(([k, v]) => [k, typeof v === "bigint" ? String(v) : v])));
    rows.count = r.affectedRows ?? rows.length;
    return rows;
  });
};
const sql = tagFor(pg);
sql.begin = (fn) => pg.transaction((tx) => fn(tagFor(tx)));
globalThis.__reviewTestPostgres = () => sql;
process.env.DATABASE_URL = "postgres://pglite";

const proxyUrl = dataUrl(transpile(read("../lib/engine-proxy.ts")));
const queueUrl = dataUrl(transpile(read("../lib/hosted-review-queue.ts")).replace(/from "\.\/engine-proxy"/, `from "${proxyUrl}"`));
const dbUrl = dataUrl(transpile(read("../lib/db.ts").replace('import postgres from "postgres";', "const postgres = globalThis.__reviewTestPostgres;")));
const chainUrl = dataUrl(transpile(read("../lib/audit-chain.ts")));
const withDeps = (file) =>
  dataUrl(
    transpile(read(file))
      .replace(/from "\.\/db"/, `from "${dbUrl}"`)
      .replace(/from "\.\/hosted-review-queue"/, `from "${queueUrl}"`)
      .replace(/from "\.\/audit-chain"/, `from "${chainUrl}"`),
  );
const db = await import(dbUrl);
const queue = await import(queueUrl);
const rk = await import(withDeps("../lib/reviewer-keys.ts"));
const decisions = await import(withDeps("../lib/review-decisions.ts"));
const audit = await import(withDeps("../lib/audit.ts"));

await db.ensureSchema();
await sql`INSERT INTO lelu_users (id, name, email) VALUES ('ua', 'A', 'a@example.test'), ('ub', 'B', 'b@example.test')`;

await test("the migration creates the reviewer key and decision tables, and runs twice", async () => {
  // A second instance runs the migration on a database that has them.
  const again = await import(dataUrl(transpile(read("../lib/db.ts").replace('import postgres from "postgres";', "const postgres = globalThis.__reviewTestPostgres;")) + "\n// second instance"));
  await again.ensureSchema();
  const tables = await sql`SELECT table_name FROM information_schema.tables WHERE table_name IN ('lelu_reviewer_keys', 'lelu_review_decisions') ORDER BY 1`;
  assert.deepEqual(tables.map((t) => t.table_name), ["lelu_review_decisions", "lelu_reviewer_keys"]);
});

let keyA;
await test("a reviewer key is stored hashed, validates to its account and name, and stops working when revoked", async () => {
  const made = await rk.createReviewerKey("ua", "alice");
  assert.ok(!("error" in made));
  keyA = made;
  assert.match(made.fullKey, /^lelu_rk_[0-9a-f]{12}_[A-Za-z0-9_-]{43}$/);
  const [row] = await sql`SELECT key_hash, key_prefix FROM lelu_reviewer_keys WHERE id = ${made.key.id}`;
  assert.notEqual(row.key_hash, made.fullKey);
  assert.equal(row.key_hash.length, 64);
  assert.deepEqual(await rk.validateReviewerKey(made.fullKey), { userId: "ua", keyId: made.key.id, name: "alice" });
  assert.equal(await rk.validateReviewerKey(made.fullKey + "x"), null);
  assert.equal(await rk.validateReviewerKey("lelu_sk_" + made.fullKey.slice(8)), null);
  const [used] = await sql`SELECT last_used_at FROM lelu_reviewer_keys WHERE id = ${made.key.id}`;
  assert.ok(used.last_used_at);

  // Another account can neither see nor revoke it.
  assert.deepEqual(await rk.listReviewerKeys("ub"), []);
  assert.equal(await rk.revokeReviewerKey(made.key.id, "ub"), false);
  assert.ok(await rk.validateReviewerKey(made.fullKey));

  const other = await rk.createReviewerKey("ua", "bot");
  assert.equal(await rk.revokeReviewerKey(other.key.id, "ua"), true);
  assert.equal(await rk.revokeReviewerKey(other.key.id, "ua"), false);
  assert.equal(await rk.validateReviewerKey(other.fullKey), null);
  const listed = await rk.listReviewerKeys("ua");
  assert.deepEqual(listed.map((k) => [k.name, k.revoked]).sort(), [["alice", false], ["bot", true]]);
  assert.equal(JSON.stringify(listed).includes(made.fullKey), false);
});

await test("an account holds at most MAX_REVIEWER_KEYS active reviewer keys", async () => {
  for (let i = (await rk.listReviewerKeys("ub")).length; i < rk.MAX_REVIEWER_KEYS; i++) {
    assert.ok(!("error" in (await rk.createReviewerKey("ub", `k${i}`))));
  }
  const over = await rk.createReviewerKey("ub", "one too many");
  assert.match(over.error, /at most 25/);
});

await test("decisions are recorded per account with who made them and how", async () => {
  const keyCaller = { kind: "reviewer_key", userId: "ua", credentialId: keyA.key.id, label: "alice" };
  const sessionCaller = { kind: "session", userId: "ua", credentialId: "ua", label: "a@example.test" };
  await decisions.recordReviewDecision("rv-1", keyCaller, "approved", "looks right");
  await decisions.recordReviewDecision("rv-2", sessionCaller, "denied", "no");
  const listed = await decisions.listReviewDecisions("ua");
  assert.deepEqual(
    listed.map((d) => [d.reviewId, d.decision, d.via, d.reviewerId, d.reviewerLabel, d.note]).sort(),
    [["rv-1", "approved", "reviewer_key", keyA.key.id, "alice", "looks right"], ["rv-2", "denied", "dashboard", "ua", "a@example.test", "no"]],
  );
  assert.deepEqual(await decisions.listReviewDecisions("ub"), []);
  await assert.rejects(sql`INSERT INTO lelu_review_decisions (review_id, user_id, decision, via, reviewer_id, reviewer_label) VALUES ('x', 'ua', 'maybe', 'dashboard', 'ua', 'a')`);
});

await test("review decisions and redemptions join the account's audit chain, outside call counts", async () => {
  const caller = { kind: "reviewer_key", userId: "ua", credentialId: keyA.key.id, label: "alice" };
  await audit.logAuditEvent({ traceId: "req_1", userId: "ua", keyId: "k", actor: "agent", action: "send_email", decision: "human_review", reason: "held", rule: "engine", confidence: 0.5, latencyMs: 3, mode: "live" });
  await audit.logAuditEvent(queue.reviewAuditEvent("rv-1", caller, "approved", "looks right"));
  await audit.logAuditEvent(queue.redeemAuditEvent("rv-1", { kind: "api_key", userId: "ua", credentialId: "k", label: "k" }, true, "approved"));
  await audit.logAuditEvent(queue.reviewAuditEvent("rv-2", { ...caller, kind: "session", label: "a@example.test" }, "denied", ""));
  const rows = await sql`SELECT action, decision, actor, mode, rule, reason, seq, chain_id FROM lelu_audit_events WHERE user_id = 'ua' ORDER BY seq`;
  assert.deepEqual(rows.map((r) => [r.action, r.decision, r.mode, Number(r.seq), r.chain_id]), [
    ["send_email", "human_review", "live", 1, "ua"],
    ["review:approve", "allowed", "review", 2, "ua"],
    ["review:redeem", "allowed", "review", 3, "ua"],
    ["review:deny", "denied", "review", 4, "ua"],
  ]);
  assert.equal(rows[1].actor, "reviewer:alice");
  assert.match(rows[1].reason, /^human_review rv-1 approved by alice \(reviewer key\): looks right$/);
  assert.match(rows[3].reason, /by a@example\.test \(dashboard\)$/);
  // The dashboard's call counts, quota and overage billing count live rows only.
  const stats = await audit.getAuditStats("ua");
  assert.equal(stats.total, 1);
  assert.equal(stats.human_review, 1);
  const [{ n }] = await sql`SELECT COUNT(*)::int AS n FROM lelu_audit_events WHERE user_id = 'ua' AND mode = 'live'`;
  assert.equal(n, 1);
});

console.log(`\n${passed} passed`);
