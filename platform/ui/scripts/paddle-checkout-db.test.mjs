// Database tests for server-created Paddle checkouts (#222):
//   lib/billing/checkout.ts  createCheckout: POST /transactions, stored against the user
//   lib/billing/plan.ts      applyPlanChange: the webhook finds the user by that transaction
// Paddle's API is not called: fetch is replaced with a stub. The database is
// real Postgres, from DATABASE_URL; the tables are created by ensureSchema.
// Run: DATABASE_URL=postgres://... node scripts/paddle-checkout-db.test.mjs
//      (or: npm run test:billing-db). Without DATABASE_URL it skips, unless
//      LELU_REQUIRE_DB_TESTS=true (CI), where a missing database is a failure.
//
// The modules import each other through the "@/..." alias and import the
// postgres driver, so they are transpiled with the repo's own `typescript`
// into a temp directory with those imports rewritten, then loaded from there.
import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import ts from "typescript";

if (!process.env.DATABASE_URL) {
  if (process.env.LELU_REQUIRE_DB_TESTS === "true") {
    console.error("FAIL  DATABASE_URL is not set, and LELU_REQUIRE_DB_TESTS=true");
    process.exit(1);
  }
  console.log("SKIP  DATABASE_URL is not set; no database tests run");
  process.exit(0);
}

const UI_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const OUT = fs.mkdtempSync(path.join(os.tmpdir(), "lelu-billing-db-"));
process.on("exit", () => fs.rmSync(OUT, { recursive: true, force: true }));
const built = new Map();

// Transpiles `file` (absolute .ts path) and everything it imports into OUT.
function build(file) {
  if (built.has(file)) return built.get(file);
  const target = path.join(OUT, path.relative(UI_ROOT, file)).replace(/\.ts$/, ".mjs");
  built.set(file, target);
  const src = fs.readFileSync(file, "utf8");
  let js = ts.transpileModule(src, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText;
  js = js.replace(/(from\s+|import\s+)(["'])([^"']+)\2/g, (whole, kw, q, spec) => {
    let dep;
    if (spec.startsWith("@/")) dep = path.join(UI_ROOT, spec.slice(2));
    else if (spec.startsWith(".")) dep = path.resolve(path.dirname(file), spec);
    else if (spec.startsWith("node:")) return whole;
    else return `${kw}${q}${import.meta.resolve(spec)}${q}`; // npm package, from platform/ui
    if (!dep.endsWith(".ts")) dep += ".ts";
    return `${kw}${q}${pathToFileURL(build(dep)).href}${q}`;
  });
  fs.mkdirSync(path.dirname(target), { recursive: true });
  fs.writeFileSync(target, js);
  return target;
}
const load = (rel) => import(pathToFileURL(build(path.join(UI_ROOT, rel))).href);

const { db, ensureSchema } = await load("lib/db.ts");
const { createCheckout } = await load("lib/billing/checkout.ts");
const { applyPlanChange } = await load("lib/billing/plan.ts");
const { planChangeFromEvent } = await load("lib/billing/paddle.ts");

let passed = 0;
const test = async (name, fn) => {
  try { await fn(); passed++; console.log(`PASS  ${name}`); }
  catch (e) { console.error(`FAIL  ${name}\n      ${e.stack ?? e.message}`); process.exitCode = 1; }
};

await ensureSchema();
const sql = db();
const run = randomUUID().slice(0, 8);
const created = [];

async function newUser(over = {}) {
  const id = `billing-test-${run}-${created.length}`;
  created.push(id);
  await sql`INSERT INTO lelu_users (id, name, email) VALUES (${id}, 'Billing Test', ${`${id}@example.test`})`;
  const cols = { plan: "free", billing_provider: null, billing_customer_id: null, billing_subscription_id: null, plan_event_at: null, ...over };
  await sql`
    UPDATE lelu_users
    SET plan = ${cols.plan}, billing_provider = ${cols.billing_provider}, billing_customer_id = ${cols.billing_customer_id},
        billing_subscription_id = ${cols.billing_subscription_id}, plan_event_at = ${cols.plan_event_at}
    WHERE id = ${id}
  `;
  return id;
}
const userRow = async (id) => (await sql`SELECT plan, billing_provider, billing_customer_id, billing_subscription_id FROM lelu_users WHERE id = ${id}`)[0];

// A stand-in for Paddle's API: records each request and answers with `reply`.
function paddleStub(reply) {
  const calls = [];
  const fetchImpl = async (url, init) => {
    calls.push({ url, method: init.method, headers: init.headers, body: JSON.parse(init.body) });
    const r = typeof reply === "function" ? reply(calls.length) : reply;
    return new Response(JSON.stringify(r.body), { status: r.status ?? 200, headers: { "Content-Type": "application/json" } });
  };
  return { calls, fetchImpl };
}
let txnSeq = 0;
const newTxn = () => `txn_${run}_${++txnSeq}`;
const API = { apiKey: "pdl_test_key", apiBase: "https://paddle.test" };

const PRICES = { pri_s: "starter", pri_g: "growth" };
const forPrice = (id) => PRICES[id] ?? null;
// A signed webhook body, as the webhook route would parse it.
const event = (type, data, occurredAt = "2026-12-01T10:00:00Z") => planChangeFromEvent({
  event_type: type, occurred_at: occurredAt,
  data: { status: type === "subscription.canceled" ? "canceled" : "active", items: [{ price: { id: "pri_s" } }], ...data },
}, forPrice);

// ── createCheckout ──
await test("creates the transaction on Paddle and stores it against the signed-in user", async () => {
  const user = await newUser();
  const txn = newTxn();
  const paddle = paddleStub({ body: { data: { id: txn, status: "draft" } } });
  const r = await createCheckout({ userId: user, plan: "starter", priceId: "pri_s", ...API, fetchImpl: paddle.fetchImpl });
  assert.deepEqual(r, { ok: true, transactionId: txn, customerId: null });
  assert.equal(paddle.calls.length, 1);
  assert.equal(paddle.calls[0].url, "https://paddle.test/transactions");
  assert.equal(paddle.calls[0].method, "POST");
  assert.equal(paddle.calls[0].headers.Authorization, "Bearer pdl_test_key");
  assert.deepEqual(paddle.calls[0].body, { items: [{ price_id: "pri_s", quantity: 1 }] });
  const rows = await sql`SELECT user_id, plan, price_id FROM lelu_paddle_checkouts WHERE transaction_id = ${txn}`;
  assert.deepEqual(rows.map((r) => ({ ...r })), [{ user_id: user, plan: "starter", price_id: "pri_s" }]);
});

await test("a returning Paddle customer is put on the transaction", async () => {
  const user = await newUser({ billing_provider: "paddle", billing_customer_id: `ctm_${run}_back`, billing_subscription_id: `sub_${run}_old` });
  const paddle = paddleStub({ body: { data: { id: newTxn() } } });
  const r = await createCheckout({ userId: user, plan: "growth", priceId: "pri_g", ...API, fetchImpl: paddle.fetchImpl });
  assert.equal(r.ok, true);
  assert.equal(r.customerId, `ctm_${run}_back`);
  assert.equal(paddle.calls[0].body.customer_id, `ctm_${run}_back`);
});

await test("a paying subscriber gets 409 and Paddle is not called", async () => {
  const user = await newUser({ plan: "starter", billing_provider: "paddle", billing_customer_id: `ctm_${run}_paying`, billing_subscription_id: `sub_${run}_paying` });
  const paddle = paddleStub({ body: { data: { id: newTxn() } } });
  const r = await createCheckout({ userId: user, plan: "growth", priceId: "pri_g", ...API, fetchImpl: paddle.fetchImpl });
  assert.equal(r.ok, false); assert.equal(r.status, 409); assert.equal(r.code, "has_subscription");
  assert.equal(paddle.calls.length, 0);
});

await test("a Paddle error or an answer with no transaction id stores nothing", async () => {
  const user = await newUser();
  for (const reply of [{ status: 400, body: { error: { code: "bad_request" } } }, { body: { data: { id: "sub_x" } } }]) {
    const paddle = paddleStub(reply);
    const r = await createCheckout({ userId: user, plan: "starter", priceId: "pri_s", ...API, fetchImpl: paddle.fetchImpl });
    assert.equal(r.ok, false); assert.equal(r.status, 502);
  }
  const rows = await sql`SELECT 1 FROM lelu_paddle_checkouts WHERE user_id = ${user}`;
  assert.equal(rows.length, 0);
});

// ── webhook matching ──
async function checkoutFor(user, plan = "starter") {
  const txn = newTxn();
  const paddle = paddleStub({ body: { data: { id: txn } } });
  const r = await createCheckout({ userId: user, plan, priceId: plan === "starter" ? "pri_s" : "pri_g", ...API, fetchImpl: paddle.fetchImpl });
  assert.equal(r.ok, true);
  return txn;
}

await test("subscription.created is matched to the user by the stored transaction id", async () => {
  const user = await newUser();
  const txn = await checkoutFor(user);
  const n = await applyPlanChange("paddle", event("subscription.created", { id: `sub_${run}_a`, customer_id: `ctm_${run}_a`, transaction_id: txn }));
  assert.equal(n, 1);
  assert.deepEqual({ ...(await userRow(user)) }, {
    plan: "starter", billing_provider: "paddle", billing_customer_id: `ctm_${run}_a`, billing_subscription_id: `sub_${run}_a`,
  });
});

await test("custom_data.user_id is ignored: a payer cannot upgrade or attach another account", async () => {
  const payer = await newUser();
  const victim = await newUser();
  const txn = await checkoutFor(payer);
  // The payer's own checkout, labelled with the victim's id in the browser.
  const n = await applyPlanChange("paddle", event("subscription.created", {
    id: `sub_${run}_b`, customer_id: `ctm_${run}_b`, transaction_id: txn, custom_data: { user_id: victim },
  }));
  assert.equal(n, 1);
  assert.equal((await userRow(payer)).plan, "starter");
  assert.deepEqual({ ...(await userRow(victim)) }, { plan: "free", billing_provider: null, billing_customer_id: null, billing_subscription_id: null });
});

await test("a transaction our server did not create matches nobody, whatever custom_data says", async () => {
  const victim = await newUser();
  const n = await applyPlanChange("paddle", event("subscription.created", {
    id: `sub_${run}_c`, customer_id: `ctm_${run}_c`, transaction_id: `txn_${run}_browser`, custom_data: { user_id: victim },
  }));
  assert.equal(n, 0);
  assert.equal((await userRow(victim)).plan, "free");
});

await test("later events without a transaction id follow the stored customer; stale ones are ignored", async () => {
  const user = await newUser();
  const txn = await checkoutFor(user);
  const sub = { id: `sub_${run}_d`, customer_id: `ctm_${run}_d` };
  assert.equal(await applyPlanChange("paddle", event("subscription.created", { ...sub, transaction_id: txn }, "2026-12-01T10:00:00Z")), 1);
  assert.equal(await applyPlanChange("paddle", event("subscription.updated", { ...sub, items: [{ price: { id: "pri_g" } }] }, "2026-12-02T10:00:00Z")), 1);
  assert.equal((await userRow(user)).plan, "growth");
  // A retried event older than the one applied changes nothing.
  assert.equal(await applyPlanChange("paddle", event("subscription.updated", sub, "2026-12-01T12:00:00Z")), 0);
  assert.equal((await userRow(user)).plan, "growth");
  assert.equal(await applyPlanChange("paddle", event("subscription.canceled", sub, "2026-12-03T10:00:00Z")), 1);
  assert.equal((await userRow(user)).plan, "free");
});

await test("a checkout does not replace a different subscription the user is still paying for", async () => {
  const user = await newUser();
  const txn = await checkoutFor(user); // created while on Free
  await sql`UPDATE lelu_users SET plan = 'growth', billing_provider = 'paddle', billing_subscription_id = ${`sub_${run}_live`} WHERE id = ${user}`;
  const n = await applyPlanChange("paddle", event("subscription.created", { id: `sub_${run}_second`, customer_id: `ctm_${run}_e`, transaction_id: txn }));
  assert.equal(n, 0);
  assert.equal((await userRow(user)).billing_subscription_id, `sub_${run}_live`);
});

await test("a user back on Free after cancelling can subscribe again through a new checkout", async () => {
  const user = await newUser({ plan: "free", billing_provider: "paddle", billing_customer_id: `ctm_${run}_f`, billing_subscription_id: `sub_${run}_ended` });
  const txn = await checkoutFor(user, "growth");
  const n = await applyPlanChange("paddle", event("subscription.created", {
    id: `sub_${run}_new`, customer_id: `ctm_${run}_f`, transaction_id: txn, items: [{ price: { id: "pri_g" } }],
  }));
  assert.equal(n, 1);
  const row = await userRow(user);
  assert.equal(row.plan, "growth"); assert.equal(row.billing_subscription_id, `sub_${run}_new`);
});

// Deleting the users removes their checkouts too (ON DELETE CASCADE).
await sql`DELETE FROM lelu_users WHERE id IN ${sql(created)}`;
await sql.end();

console.log(`\n${passed} test(s) passed${process.exitCode ? ", with failures" : ""}`);
