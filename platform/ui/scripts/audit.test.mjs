// Tests for the audit query behind GET /api/v1/audit (lib/audit.ts):
// query parsing, the trace_id filter and cursor paging.
// Run: node scripts/audit.test.mjs   (or: npm run test:audit)
//
// lib/audit.ts is transpiled in memory like the other script tests. Its
// database import is swapped for a fake `sql` tag that reads the real query's
// bound parameters (by the SQL just before each one) and applies them to
// in-memory rows, so the test exercises the query's actual filters, not a copy.
import assert from "node:assert/strict";
import fs from "node:fs";
import ts from "typescript";

const calls = [];
let ROWS = [];

function fakeSql(strings, ...values) {
  const text = strings.join("$?");
  calls.push({ text, values });
  if (/FROM lelu_audit_chain_heads/.test(text)) return Promise.resolve([{ seq: "0", hash: "" }]);
  if (/clock_timestamp/.test(text)) return Promise.resolve([{ now: new Date("2026-12-18T10:00:00.120Z") }]);
  if (!/FROM lelu_audit_events/.test(text)) return Promise.resolve([]);
  const bound = {};
  values.forEach((v, i) => {
    // `${x}::text IS NULL OR ...` guards: the comparison that follows carries the value.
    if (/^::\w+ IS (NOT )?NULL/.test(strings[i + 1])) return;
    const m = /(user_id =|created_at >=|actor ILIKE|action ILIKE|decision =|trace_id =|id <|LIMIT)\s*$/.exec(strings[i]);
    if (!m) throw new Error(`unexpected parameter after: ${strings[i].slice(-60)}`);
    bound[m[1]] = v;
  });
  const like = (pattern, value) => value.toLowerCase().includes(String(pattern).replace(/^%|%$/g, "").toLowerCase());
  const out = ROWS.filter((r) =>
    (bound["user_id ="] != null ? r.user_id === bound["user_id ="] : r.user_id === null && r.mode === "sandbox") &&
    (bound["created_at >="] == null || r.created_at >= bound["created_at >="]) &&
    like(bound["actor ILIKE"], r.actor) &&
    like(bound["action ILIKE"], r.action) &&
    (bound["decision ="] == null || r.decision === bound["decision ="]) &&
    (bound["trace_id ="] == null || r.trace_id === bound["trace_id ="]) &&
    (bound["id <"] == null || r.id < bound["id <"]),
  )
    .sort((a, b) => b.created_at - a.created_at || b.id - a.id)
    .slice(0, bound.LIMIT)
    // BIGSERIAL ids come back from the driver as strings.
    .map((r) => ({ ...r, id: String(r.id) }));
  return Promise.resolve(out);
}
fakeSql.begin = (fn) => fn(fakeSql);
globalThis.__auditTestDb = { db: () => fakeSql, ensureSchema: async () => {} };

// lib/audit.ts imports lib/audit-chain.ts (pure); load that one as is.
const chainJs = ts.transpileModule(fs.readFileSync(new URL("../lib/audit-chain.ts", import.meta.url), "utf8"), {
  compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 },
}).outputText;
const chainUrl = `data:text/javascript;base64,${Buffer.from(chainJs).toString("base64")}`;

const src = fs
  .readFileSync(new URL("../lib/audit.ts", import.meta.url), "utf8")
  .replace(/import \{ db, ensureSchema \} from "\.\/db";/, "const { db, ensureSchema } = globalThis.__auditTestDb;");
assert.ok(src.includes("globalThis.__auditTestDb"), "lib/audit.ts db import not found");
const js = ts
  .transpileModule(src, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } })
  .outputText.replace(/from "\.\/audit-chain"/, `from "${chainUrl}"`);
assert.ok(js.includes(chainUrl), "lib/audit.ts audit-chain import not found");
const audit = await import(`data:text/javascript;base64,${Buffer.from(js).toString("base64")}`);

let passed = 0;
const test = async (name, fn) => {
  try { await fn(); passed++; console.log(`PASS  ${name}`); }
  catch (e) { console.error(`FAIL  ${name}\n      ${e.message}`); process.exitCode = 1; }
};

// What the route does with one request (app/api/v1/audit/route.ts).
async function getPage(userId, qs) {
  const parsed = audit.parseAuditQuery(new URLSearchParams(qs));
  assert.equal(parsed.ok, true, parsed.error);
  const q = parsed.query;
  const events = await audit.listAuditEvents({
    userId, sinceDays: null, actor: q.actor, action: q.action, decision: q.decision, traceId: q.traceId,
    limit: q.limit, beforeId: q.cursor || null,
  });
  return { events, next_cursor: audit.auditNextCursor(events, q.limit) };
}

async function pageAll(userId, qs) {
  const pages = [];
  let cursor = 0;
  for (let guard = 0; guard < 50; guard++) {
    const page = await getPage(userId, `${qs}&cursor=${cursor}`);
    pages.push(page);
    if (!page.next_cursor) return pages;
    if (cursor) assert.ok(page.next_cursor < cursor, `next_cursor must advance: ${page.next_cursor} after ${cursor}`);
    cursor = page.next_cursor;
  }
  throw new Error("paging never ended");
}

const row = (id, over = {}) => ({
  id, trace_id: `tr_other_${id}`, user_id: "u1", key_id: "k1", actor: "bot", action: "read_invoice",
  decision: "allowed", reason: "", rule: "engine", policy_name: null, confidence: 0.9, latency_ms: 5,
  mode: "live", input_hash: null, output_hash: null, policy_digest: null, created_at: 1_000 + id, ...over,
});

// 40 events for u1; every third belongs to trace tr_A (13 events). u2 and the
// sandbox also have tr_A events, which u1 must never see.
function seed() {
  ROWS = [];
  for (let id = 1; id <= 40; id++) ROWS.push(row(id, id % 3 === 0 ? { trace_id: "tr_A" } : {}));
  ROWS.push(row(41, { user_id: "u2", trace_id: "tr_A" }));
  ROWS.push(row(42, { user_id: null, mode: "sandbox", trace_id: "tr_A" }));
}
const traceIds = () => ROWS.filter((r) => r.user_id === "u1" && r.trace_id === "tr_A").map((r) => r.id).sort((a, b) => b - a);

await test("trace_id filters to one trace and pages past the first page until next_cursor is 0", async () => {
  seed();
  const pages = await pageAll("u1", "trace_id=tr_A&limit=5");
  assert.deepEqual(pages.map((p) => p.events.length), [5, 5, 3]);
  const ids = pages.flatMap((p) => p.events.map((e) => Number(e.id)));
  assert.deepEqual(ids, traceIds(), "every tr_A event of u1, newest first, no repeats");
  for (const p of pages) for (const e of p.events) assert.equal(e.trace_id, "tr_A");
  assert.equal(pages.at(-1).next_cursor, 0);
  assert.equal(typeof pages[0].next_cursor, "number");
});

await test("a last page that is exactly full is followed by an empty page with next_cursor 0", async () => {
  seed();
  // 13 events with limit 13: one full page, then an empty one ends the walk.
  const pages = await pageAll("u1", "trace_id=tr_A&limit=13");
  assert.deepEqual(pages.map((p) => p.events.length), [13, 0]);
  assert.equal(pages[1].next_cursor, 0);
});

await test("trace_id is a bound parameter, never part of the SQL text", async () => {
  seed();
  calls.length = 0;
  const evil = "tr_A' OR '1'='1";
  const page = await getPage("u1", `trace_id=${encodeURIComponent(evil)}`);
  assert.equal(page.events.length, 0);
  const q = calls.find((c) => /FROM lelu_audit_events/.test(c.text));
  assert.ok(q.values.includes(evil));
  assert.ok(!q.text.includes("tr_A"), "the trace id must not be interpolated into the SQL");
  assert.match(q.text, /trace_id = \$\?/);
});

await test("without trace_id every event of the user pages through", async () => {
  seed();
  const pages = await pageAll("u1", "limit=500");
  assert.equal(pages.flatMap((p) => p.events).length, 40);
});

await test("trace_id combines with the other filters", async () => {
  seed();
  ROWS.find((r) => r.id === 9).decision = "denied";
  const page = await getPage("u1", "trace_id=tr_A&decision=denied");
  assert.deepEqual(page.events.map((e) => Number(e.id)), [9]);
});

await test("parseAuditQuery validates and caps", async () => {
  const p = (qs) => audit.parseAuditQuery(new URLSearchParams(qs));
  assert.equal(p("").query.limit, 20);
  assert.equal(p("limit=9999").query.limit, 500);
  assert.equal(p("limit=0").ok, false);
  assert.equal(p("limit=2.5").ok, false);
  assert.equal(p("cursor=-1").ok, false);
  assert.equal(p("cursor=abc").ok, false);
  assert.equal(p("decision=bogus").ok, false);
  assert.match(p("decision=deny").error, /allowed, denied, human_review, compute/);
  assert.equal(p("decision=denied").query.decision, "denied");
  assert.equal(p("decision=").query.decision, undefined);
  assert.equal(p("trace_id=").query.traceId, undefined);
  assert.equal(p(`trace_id=${"x".repeat(129)}`).ok, false);
  assert.equal(p("trace_id=req_1&cursor=17").query.traceId, "req_1");
  assert.equal(p("trace_id=req_1&cursor=17").query.cursor, 17);
});

await test("provider_signal_present is written and read back, null when not recorded (#253)", async () => {
  calls.length = 0;
  await audit.logAuditEvent({
    traceId: "tr_sig", userId: "u1", keyId: "k1", actor: "bot", action: "wire_transfer",
    decision: "human_review", reason: "", rule: "engine", confidence: 0.9, latencyMs: 3, mode: "live",
    providerSignalPresent: false,
  });
  const insert = calls.find((c) => /INSERT INTO lelu_audit_events/.test(c.text));
  assert.ok(insert, "no INSERT issued");
  // The column list and the VALUES list are in the same order.
  const flagAt = (ins) => {
    const cols = /\(([^)]*provider_signal_present[^)]*)\)/.exec(ins.text)[1].split(",").map((c) => c.trim());
    return ins.values[cols.indexOf("provider_signal_present")];
  };
  assert.equal(flagAt(insert), false);

  calls.length = 0;
  await audit.logAuditEvent({
    traceId: "tr_nosig", userId: "u1", keyId: "k1", actor: "bot", action: "read",
    decision: "allowed", reason: "", rule: "engine", confidence: 0.9, latencyMs: 3, mode: "live",
  });
  assert.equal(flagAt(calls.find((c) => /INSERT INTO lelu_audit_events/.test(c.text))), null, "absent flag is stored as NULL");

  ROWS = [row(1, { provider_signal_present: true }), row(2, { provider_signal_present: false }), row(3)];
  const events = await audit.listAuditEvents({ userId: "u1", sinceDays: null, limit: 10 });
  assert.deepEqual(events.map((e) => [Number(e.id), e.provider_signal_present]), [[3, null], [2, false], [1, true]]);
});

await test("confidence_source is written and read back, null when not recorded (#378)", async () => {
  calls.length = 0;
  await audit.logAuditEvent({
    traceId: "tr_cons", userId: "u1", keyId: "k1", actor: "bot", action: "send_email",
    decision: "human_review", reason: "", rule: "engine", confidence: 0.8, latencyMs: 3, mode: "live",
    providerSignalPresent: false, confidenceSource: "consistency",
  });
  const insert = calls.find((c) => /INSERT INTO lelu_audit_events/.test(c.text));
  // The column list and the VALUES list are in the same order.
  const sourceAt = (ins) => {
    const cols = /\(([^)]*confidence_source[^)]*)\)/.exec(ins.text)[1].split(",").map((c) => c.trim());
    return ins.values[cols.indexOf("confidence_source")];
  };
  assert.equal(sourceAt(insert), "consistency");

  calls.length = 0;
  await audit.logAuditEvent({
    traceId: "tr_old", userId: "u1", keyId: "k1", actor: "bot", action: "read",
    decision: "allowed", reason: "", rule: "engine", confidence: 0.9, latencyMs: 3, mode: "live",
  });
  assert.equal(sourceAt(calls.find((c) => /INSERT INTO lelu_audit_events/.test(c.text))), null, "absent source is stored as NULL");

  ROWS = [row(1, { confidence_source: "logprobs" }), row(2, { confidence_source: "consistency" }), row(3)];
  const events = await audit.listAuditEvents({ userId: "u1", sinceDays: null, limit: 10 });
  assert.deepEqual(events.map((e) => [Number(e.id), e.confidence_source]), [[3, null], [2, "consistency"], [1, "logprobs"]]);
});

console.log(`\n${passed} passed${process.exitCode ? ", some FAILED" : ""}`);
