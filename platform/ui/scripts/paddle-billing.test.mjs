// Unit and database-backed tests for lib/billing (plans, Paddle signature and
// event mapping, checkout state, and server-side checkout transaction binding).
// Run: node scripts/paddle-billing.test.mjs   (or: npm run test:billing)
// The modules are TypeScript, so they are transpiled in memory with the repo's
// own `typescript` dependency; no extra tooling is needed.
import assert from "node:assert/strict";
import { createHmac } from "node:crypto";
import fs from "node:fs";
import { DatabaseSync } from "node:sqlite";
import ts from "typescript";

const load = async (file, rewrite = (s) => s) => {
  const src = rewrite(fs.readFileSync(new URL(file, import.meta.url), "utf8"));
  const js = ts.transpileModule(src, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText;
  return import("data:text/javascript;base64," + Buffer.from(js).toString("base64"));
};
const m = await load("../lib/billing/paddle.ts");
const cs = await load("../lib/billing/checkout-state.ts");
const p = await load("../lib/billing/plans.ts");
const planDb = await load("../lib/billing/plan.ts", (src) =>
  src.replace(/import\s+\{[^}]*\}\s+from\s+"@\/lib\/db";/, 'const db = () => { throw new Error("unexpected default db()"); }; const ensureSchema = async () => {};'),
);

let passed = 0;
const test = async (name, fn) => {
  try { await fn(); passed++; console.log("PASS  " + name); }
  catch (e) { console.error("FAIL  " + name + "\n      " + (e && e.stack || e)); process.exitCode = 1; }
};

const SECRET = "pdl_ntfset_test_secret";
const NOW = 1_800_000_000;
const sign = (body, ts = NOW, secret = SECRET) => `ts=${ts};h1=${createHmac("sha256", secret).update(`${ts}:${body}`).digest("hex")}`;
const body = JSON.stringify({ event_type: "subscription.created", occurred_at: "2026-11-18T10:00:00Z", data: { id: "sub_1" } });

// ── signature ──
test("accepts a correctly signed body", () => assert.equal(m.verifyPaddleSignature(body, sign(body), SECRET, NOW), true));
test("rejects a tampered body", () => assert.equal(m.verifyPaddleSignature(body + " ", sign(body), SECRET, NOW), false));
test("rejects the wrong secret", () => assert.equal(m.verifyPaddleSignature(body, sign(body, NOW, "other"), SECRET, NOW), false));
test("rejects a missing or empty header", () => {
  assert.equal(m.verifyPaddleSignature(body, null, SECRET, NOW), false);
  assert.equal(m.verifyPaddleSignature(body, "", SECRET, NOW), false);
});
test("rejects a missing secret", () => assert.equal(m.verifyPaddleSignature(body, sign(body), "", NOW), false));
test("rejects a header with no h1 or no ts", () => {
  assert.equal(m.verifyPaddleSignature(body, `ts=${NOW}`, SECRET, NOW), false);
  assert.equal(m.verifyPaddleSignature(body, "h1=abcd", SECRET, NOW), false);
});
test("rejects a stale timestamp, accepts one inside the tolerance", () => {
  assert.equal(m.verifyPaddleSignature(body, sign(body, NOW - 301), SECRET, NOW), false);
  assert.equal(m.verifyPaddleSignature(body, sign(body, NOW - 299), SECRET, NOW), true);
  assert.equal(m.verifyPaddleSignature(body, sign(body, NOW + 301), SECRET, NOW), false);
});
test("rejects non-hex and wrong-length signatures without throwing", () => {
  assert.equal(m.verifyPaddleSignature(body, `ts=${NOW};h1=not-hex`, SECRET, NOW), false);
  assert.equal(m.verifyPaddleSignature(body, `ts=${NOW};h1=abcd`, SECRET, NOW), false);
});
test("accepts when any one of several h1 values matches (secret rotation)", () => {
  const good = sign(body).split(";")[1];
  assert.equal(m.verifyPaddleSignature(body, `ts=${NOW};h1=${"0".repeat(64)};${good}`, SECRET, NOW), true);
});


// ── plans ──
test("plans: Free 1K hard stop, Starter $20/100K, Growth $99/1M, both billing overage", () => {
  assert.deepEqual([p.PLANS.free.includedCalls, p.PLANS.free.overage, p.PLANS.free.priceUsd], [1000, false, 0]);
  assert.deepEqual([p.PLANS.starter.includedCalls, p.PLANS.starter.overage, p.PLANS.starter.priceUsd], [100000, true, 20]);
  assert.deepEqual([p.PLANS.growth.includedCalls, p.PLANS.growth.overage, p.PLANS.growth.priceUsd], [1000000, true, 99]);
  assert.equal(p.PLANS.free.auditRetentionDays, 30);
  assert.equal(p.PLANS.starter.auditRetentionDays, null);
});
test("normalizePlan: legacy 'paid' is Starter; unknown values are Free, never paid", () => {
  assert.equal(p.normalizePlan("paid"), "starter");
  for (const s of ["starter", "growth", "enterprise", "free"]) assert.equal(p.normalizePlan(s), s);
  for (const s of [null, undefined, "", "pro", "PAID", "admin"]) assert.equal(p.normalizePlan(s), "free", String(s));
});
test("decideQuota: Free stops at its limit", () => {
  assert.equal(p.decideQuota("free", 999).allowed, true);
  assert.equal(p.decideQuota("free", 1000).allowed, false);
  assert.equal(p.decideQuota("free", 5000).allowed, false);
});
test("decideQuota: paid plans keep going past the limit and count the overage", () => {
  const q = p.decideQuota("starter", 100_250);
  assert.deepEqual([q.allowed, q.limit, q.overageCalls], [true, 100000, 250]);
  assert.equal(p.decideQuota("growth", 10).overageCalls, 0);
});
test("decideQuota: a positive per-account override replaces the plan's volume", () => {
  assert.equal(p.decideQuota("enterprise", 0, 5_000_000).limit, 5000000);
  assert.equal(p.decideQuota("free", 1500, 2000).allowed, true);
  for (const bad of [null, undefined, 0, -5, NaN]) assert.equal(p.decideQuota("starter", 0, bad).limit, 100000, String(bad));
});
test("overage: partial blocks round up; nothing over means nothing billed", () => {
  assert.equal(p.overageBlocks(0), 0);
  assert.equal(p.overageBlocks(-3), 0);
  assert.equal(p.overageBlocks(1), 1);
  assert.equal(p.overageBlocks(1000), 1);
  assert.equal(p.overageBlocks(1001), 2);
  assert.equal(p.overageUsd(250), 0.5);
  assert.equal(p.overageUsd(2_000_000), 1000);
});
test("isUpgrade follows price order", () => {
  assert.equal(p.isUpgrade("free", "starter"), true);
  assert.equal(p.isUpgrade("starter", "growth"), true);
  assert.equal(p.isUpgrade("growth", "starter"), false);
  assert.equal(p.isUpgrade("starter", "starter"), false);
});
test("previousMonthRange covers the whole prior UTC month, including across a year", () => {
  const r = p.previousMonthRange(new Date("2026-12-01T03:00:00Z"));
  assert.deepEqual([r.start.toISOString(), r.end.toISOString()], ["2026-11-01T00:00:00.000Z", "2026-12-01T00:00:00.000Z"]);
  const j = p.previousMonthRange(new Date("2027-01-15T12:00:00Z"));
  assert.deepEqual([j.start.toISOString(), j.end.toISOString()], ["2026-12-01T00:00:00.000Z", "2027-01-01T00:00:00.000Z"]);
});
test("priceIdsFromEnv: Starter is required; the old PADDLE_PRICE_ID still works for it", () => {
  assert.equal(p.priceIdsFromEnv({}), null);
  assert.deepEqual(p.priceIdsFromEnv({ PADDLE_PRICE_ID: "pri_old" }), { starter: "pri_old", growth: null, overage: null, legacyStarter: null });
  assert.deepEqual(
    p.priceIdsFromEnv({ PADDLE_PRICE_ID: "pri_old", PADDLE_PRICE_ID_STARTER: "pri_s", PADDLE_PRICE_ID_GROWTH: "pri_g", PADDLE_PRICE_ID_OVERAGE: "pri_o" }),
    { starter: "pri_s", growth: "pri_g", overage: "pri_o", legacyStarter: "pri_old" },
  );
});
const IDS = { starter: "pri_s", growth: "pri_g", overage: "pri_o", legacyStarter: "pri_old" };
test("planForPriceId maps only our plan prices; overage and unknown prices grant nothing", () => {
  assert.equal(p.planForPriceId("pri_s", IDS), "starter");
  assert.equal(p.planForPriceId("pri_g", IDS), "growth");
  for (const x of ["pri_o", "pri_other", "", null, undefined]) assert.equal(p.planForPriceId(x, IDS), null, String(x));
  assert.equal(p.planForPriceId("pri_s", null), null);
});
test("existing Pro subscribers on the old price are recognised as Starter", () => {
  assert.equal(p.planForPriceId("pri_old", IDS), "starter");
  assert.equal(p.planForPriceId("pri_old", { ...IDS, legacyStarter: null }), null);
});

// ── Paddle event mapping ──
const forPrice = (id) => p.planForPriceId(id, IDS);
test("isPayingStatus: paying and grace states only", () => {
  for (const s of ["active", "trialing", "past_due"]) assert.equal(m.isPayingStatus(s), true, s);
  for (const s of ["canceled", "paused", "", undefined, null, "weird"]) assert.equal(m.isPayingStatus(s), false, String(s));
});

const ev = (event_type, status, extra = {}, price = "pri_s") => ({
  event_type, occurred_at: "2026-11-18T10:00:00Z",
  data: {
    id: "sub_1",
    customer_id: "ctm_1",
    transaction_id: event_type === "subscription.created" ? "txn_1" : undefined,
    status,
    custom_data: { user_id: "user-1" },
    items: [{ price: { id: price } }],
    ...extra,
  },
});

test("an active Starter subscription maps to a starter change using transaction_id and ignoring custom_data.user_id", () => {
  const c = m.planChangeFromEvent(ev("subscription.created", "active"), forPrice);
  assert.deepEqual({ ...c, occurredAt: c.occurredAt.toISOString() }, {
    transactionId: "txn_1", customerId: "ctm_1", subscriptionId: "sub_1", plan: "starter",
    occurredAt: "2026-11-18T10:00:00.000Z", eventType: "subscription.created",
  });
  assert.equal("userId" in c, false);
});
test("the plan follows the subscription's price (Growth, and a switch between plans)", () => {
  assert.equal(m.planChangeFromEvent(ev("subscription.created", "active", {}, "pri_g"), forPrice).plan, "growth");
  assert.equal(m.planChangeFromEvent(ev("subscription.updated", "active", {}, "pri_s"), forPrice).plan, "starter");
});
test("the first known price wins when a subscription has several items", () => {
  const e = ev("subscription.updated", "active", { items: [{ price: { id: "pri_addon" } }, { price: { id: "pri_g" } }] });
  assert.equal(m.planChangeFromEvent(e, forPrice).plan, "growth");
});
test("a paying subscription to an unknown price is ignored, not guessed", () => {
  assert.equal(m.planChangeFromEvent(ev("subscription.created", "active", {}, "pri_other"), forPrice), null);
  assert.equal(m.planChangeFromEvent(ev("subscription.created", "active", { items: [] }), forPrice), null);
  assert.equal(m.planChangeFromEvent(ev("subscription.created", "active", { items: "x" }), forPrice), null);
});
test("subscription.canceled and subscription.paused are always free, whatever the price", () => {
  assert.equal(m.planChangeFromEvent(ev("subscription.canceled", "active"), forPrice).plan, "free");
  assert.equal(m.planChangeFromEvent(ev("subscription.paused", "active", {}, "pri_other"), forPrice).plan, "free");
});
test("past_due keeps the user on their plan (grace period)", () =>
  assert.equal(m.planChangeFromEvent(ev("subscription.past_due", "past_due", {}, "pri_g"), forPrice).plan, "growth"));
test("a later event without transaction_id still carries subscription_id and customer_id", () => {
  const c = m.planChangeFromEvent(ev("subscription.updated", "active", { custom_data: null }), forPrice);
  assert.equal(c.transactionId, null);
  assert.equal(c.subscriptionId, "sub_1");
  assert.equal(c.customerId, "ctm_1");
});
test("non-subscription events are ignored", () => {
  assert.equal(m.planChangeFromEvent(ev("transaction.completed", "completed"), forPrice), null);
  assert.equal(m.planChangeFromEvent(ev("customer.created", "active"), forPrice), null);
});
test("malformed payloads are ignored, never thrown", () => {
  for (const bad of [null, undefined, "x", 5, [], {}, { event_type: "subscription.created" },
    { event_type: "subscription.created", occurred_at: "garbage", data: {} },
    { event_type: "subscription.created", occurred_at: "2026-11-18T10:00:00Z", data: null }]) {
    assert.equal(m.planChangeFromEvent(bad, forPrice), null, JSON.stringify(bad));
  }
});

// ── config and request bodies ──
test("paddleConfig is null unless client token, API key, and prices are all set", () => {
  assert.equal(m.paddleConfig(null, {}), null);
  assert.equal(m.paddleConfig(null, { NEXT_PUBLIC_PADDLE_CLIENT_TOKEN: "test_x", PADDLE_API_KEY: "key_x" }), null);
  assert.equal(m.paddleConfig(IDS, {}), null);
  assert.equal(m.paddleConfig(IDS, { NEXT_PUBLIC_PADDLE_CLIENT_TOKEN: "test_x" }), null);
  assert.equal(m.paddleConfig(IDS, { PADDLE_API_KEY: "key_x" }), null);
});
test("paddleConfig defaults to the sandbox and only uses production when asked", () => {
  const base = { NEXT_PUBLIC_PADDLE_CLIENT_TOKEN: "test_x", PADDLE_API_KEY: "key_x" };
  assert.equal(m.paddleConfig(IDS, base).environment, "sandbox");
  assert.equal(m.paddleConfig(IDS, { ...base, PADDLE_ENVIRONMENT: "production" }).environment, "production");
  assert.equal(m.paddleApiBase({}), "https://sandbox-api.paddle.com");
  assert.equal(m.paddleApiBase({ PADDLE_ENVIRONMENT: "production" }), "https://api.paddle.com");
});
test("checkoutTransactionRequest builds a server-side POST /transactions body", () => {
  assert.deepEqual(m.checkoutTransactionRequest("pri_s", "user-1"), {
    items: [{ price_id: "pri_s", quantity: 1 }],
    custom_data: { user_id: "user-1" },
  });
  assert.deepEqual(m.checkoutTransactionRequest("pri_g", "user-1", "ctm_1"), {
    items: [{ price_id: "pri_g", quantity: 1 }],
    customer_id: "ctm_1",
    custom_data: { user_id: "user-1" },
  });
});
test("changePlanRequest: upgrades charge now, downgrades credit the next bill", () => {
  assert.deepEqual(m.changePlanRequest("pri_g", true), { items: [{ price_id: "pri_g", quantity: 1 }], proration_billing_mode: "prorated_immediately" });
  assert.equal(m.changePlanRequest("pri_s", false).proration_billing_mode, "prorated_next_billing_period");
});
test("overageChargeRequest adds the blocks to the next renewal invoice", () => {
  assert.deepEqual(m.overageChargeRequest("pri_o", 7), { effective_from: "next_billing_period", items: [{ price_id: "pri_o", quantity: 7 }] });
});

// ── checkout state (pricing page / dashboard) ──
const okBody = {
  environment: "sandbox", clientToken: "test_x", priceIds: { starter: "pri_s", growth: "pri_g" },
  email: "a@b.co", userId: "u1", currentPlan: "free", hasSubscription: false, paddleCustomerId: null,
};
test("config 200 with a complete body is ready", () => {
  const r = cs.classifyConfigResponse(200, okBody);
  assert.equal(r.status, "ready"); assert.deepEqual(r.config, okBody);
});
test("paddleCustomerId passes through only when it is a Paddle customer id", () => {
  assert.equal(cs.classifyConfigResponse(200, { ...okBody, paddleCustomerId: "ctm_123" }).config.paddleCustomerId, "ctm_123");
  assert.equal(cs.classifyConfigResponse(200, { ...okBody, paddleCustomerId: "u1" }).config.paddleCustomerId, null);
  const { paddleCustomerId, ...older } = okBody;
  assert.equal(cs.classifyConfigResponse(200, older).config.paddleCustomerId, null);
});
test("Growth may be unconfigured (null) and the body is still ready", () => {
  assert.equal(cs.classifyConfigResponse(200, { ...okBody, priceIds: { starter: "pri_s", growth: null } }).status, "ready");
});
test("config 401 means signed out, 503 means billing is not configured", () => {
  assert.equal(cs.classifyConfigResponse(401, { error: "Unauthorized" }).status, "signed_out");
  assert.equal(cs.classifyConfigResponse(503, { error: "x" }).status, "unconfigured");
});
test("anything else, or an incomplete body, is an error, never ready", () => {
  assert.equal(cs.classifyConfigResponse(500, okBody).status, "error");
  assert.equal(cs.classifyConfigResponse(200, null).status, "error");
  assert.equal(cs.classifyConfigResponse(200, "x").status, "error");
  for (const k of ["clientToken", "userId"]) assert.equal(cs.classifyConfigResponse(200, { ...okBody, [k]: "" }).status, "error", k);
  assert.equal(cs.classifyConfigResponse(200, { ...okBody, environment: "staging" }).status, "error");
  assert.equal(cs.classifyConfigResponse(200, { ...okBody, email: undefined }).status, "error");
  assert.equal(cs.classifyConfigResponse(200, { ...okBody, priceIds: { starter: "", growth: "pri_g" } }).status, "error");
  assert.equal(cs.classifyConfigResponse(200, { ...okBody, priceIds: undefined }).status, "error");
  assert.equal(cs.classifyConfigResponse(200, { ...okBody, currentPlan: "pro" }).status, "error");
  assert.equal(cs.classifyConfigResponse(200, { ...okBody, hasSubscription: "yes" }).status, "error");
});
test("planAction: free users check out; subscribers switch in place; current plan is current", () => {
  const cfg = (over) => ({ ...okBody, ...over });
  assert.equal(cs.planAction(cfg({}), "starter"), "checkout");
  assert.equal(cs.planAction(cfg({ currentPlan: "starter", hasSubscription: true }), "growth"), "change");
  assert.equal(cs.planAction(cfg({ currentPlan: "growth", hasSubscription: true }), "starter"), "change");
  assert.equal(cs.planAction(cfg({ currentPlan: "starter", hasSubscription: true }), "starter"), "current");
  assert.equal(cs.planAction(cfg({ priceIds: { starter: "pri_s", growth: null } }), "growth"), "unavailable");
  assert.equal(cs.planAction(cfg({ currentPlan: "enterprise", hasSubscription: true }), "growth"), "contact");
  // A canceled subscriber (back on free, old subscription id kept) checks out again.
  assert.equal(cs.planAction(cfg({ currentPlan: "free", hasSubscription: true }), "starter"), "checkout");
});
test("a signed-out visitor returns to the pricing page with that plan's checkout set to open", () => {
  assert.equal(cs.loginUrlForUpgrade("growth"), "/login?next=%2Fpricing%3Fupgrade%3Dgrowth");
});

// ── database-backed tests (lib/billing/plan.ts against real SQLite / Postgres) ──
// Executes the actual SQL queries from lib/billing/plan.ts against a real
// relational database (in-memory SQLite via node:sqlite by default, or real
// PostgreSQL when TEST_DATABASE_URL is set).
async function createTestDb() {
  if (process.env.TEST_DATABASE_URL) {
    const { default: postgres } = await import("postgres");
    const pg = postgres(process.env.TEST_DATABASE_URL, { max: 1, onnotice: () => {} });
    await pg`
      CREATE TABLE IF NOT EXISTS lelu_users (
        id TEXT PRIMARY KEY,
        name TEXT NOT NULL,
        email TEXT UNIQUE NOT NULL,
        plan TEXT NOT NULL DEFAULT 'free',
        plan_updated_at TIMESTAMPTZ,
        plan_event_at TIMESTAMPTZ,
        billing_provider TEXT,
        billing_customer_id TEXT,
        billing_subscription_id TEXT
      )
    `;
    await pg`
      CREATE UNIQUE INDEX IF NOT EXISTS idx_lelu_users_billing_customer
        ON lelu_users (billing_provider, billing_customer_id) WHERE billing_customer_id IS NOT NULL
    `;
    await pg`
      CREATE UNIQUE INDEX IF NOT EXISTS idx_lelu_users_billing_subscription
        ON lelu_users (billing_provider, billing_subscription_id) WHERE billing_subscription_id IS NOT NULL
    `;
    await pg`
      CREATE TABLE IF NOT EXISTS lelu_paddle_checkout_transactions (
        transaction_id TEXT PRIMARY KEY,
        user_id TEXT NOT NULL REFERENCES lelu_users(id) ON DELETE CASCADE,
        plan TEXT NOT NULL,
        subscription_id TEXT,
        created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
        completed_at TIMESTAMPTZ
      )
    `;
    await pg`DELETE FROM lelu_paddle_checkout_transactions`;
    await pg`DELETE FROM lelu_users`;
    return {
      sql: pg,
      async seedUser({ id, email, plan = "free", provider = null, customerId = null, subscriptionId = null, planEventAt = null }) {
        await pg`
          INSERT INTO lelu_users (id, name, email, plan, billing_provider, billing_customer_id, billing_subscription_id, plan_event_at)
          VALUES (${id}, ${id}, ${email}, ${plan}, ${provider}, ${customerId}, ${subscriptionId}, ${planEventAt})
        `;
      },
      async getUser(id) {
        const rows = await pg`SELECT * FROM lelu_users WHERE id = ${id}`;
        return rows[0] ?? null;
      },
      async getTx(txId) {
        const rows = await pg`SELECT * FROM lelu_paddle_checkout_transactions WHERE transaction_id = ${txId}`;
        return rows[0] ?? null;
      },
      async close() {
        await pg.end();
      },
    };
  }

  const sqlite = new DatabaseSync(":memory:");
  sqlite.exec(`
    PRAGMA foreign_keys = ON;
    CREATE TABLE lelu_users (
      id TEXT PRIMARY KEY,
      name TEXT NOT NULL,
      email TEXT UNIQUE NOT NULL,
      plan TEXT NOT NULL DEFAULT 'free',
      plan_updated_at TEXT,
      plan_event_at TEXT,
      billing_provider TEXT,
      billing_customer_id TEXT,
      billing_subscription_id TEXT
    );
    CREATE UNIQUE INDEX idx_lelu_users_billing_customer
      ON lelu_users (billing_provider, billing_customer_id) WHERE billing_customer_id IS NOT NULL;
    CREATE UNIQUE INDEX idx_lelu_users_billing_subscription
      ON lelu_users (billing_provider, billing_subscription_id) WHERE billing_subscription_id IS NOT NULL;
    CREATE TABLE lelu_paddle_checkout_transactions (
      transaction_id TEXT PRIMARY KEY,
      user_id TEXT NOT NULL REFERENCES lelu_users(id) ON DELETE CASCADE,
      plan TEXT NOT NULL,
      subscription_id TEXT,
      created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
      completed_at TEXT
    );
    CREATE INDEX idx_lelu_paddle_checkout_transactions_user
      ON lelu_paddle_checkout_transactions (user_id, created_at DESC);
  `);

  const sql = async (strings, ...values) => {
    const query = strings.join("?").replace(/\bNOW\(\)/gi, "CURRENT_TIMESTAMP");
    const params = values.map((v) => (v instanceof Date ? v.toISOString() : v === undefined ? null : v));
    return sqlite.prepare(query).all(...params);
  };

  return {
    sql,
    async seedUser({ id, email, plan = "free", provider = null, customerId = null, subscriptionId = null, planEventAt = null }) {
      await sql`
        INSERT INTO lelu_users (id, name, email, plan, billing_provider, billing_customer_id, billing_subscription_id, plan_event_at)
        VALUES (${id}, ${id}, ${email}, ${plan}, ${provider}, ${customerId}, ${subscriptionId}, ${planEventAt})
      `;
    },
    async getUser(id) {
      const rows = await sql`SELECT * FROM lelu_users WHERE id = ${id}`;
      return rows[0] ?? null;
    },
    async getTx(txId) {
      const rows = await sql`SELECT * FROM lelu_paddle_checkout_transactions WHERE transaction_id = ${txId}`;
      return rows[0] ?? null;
    },
    async close() {
      sqlite.close();
    },
  };
}

const makeChange = (event_type, status, extra = {}, price = "pri_s", occurred_at = "2026-12-01T10:00:00Z") => {
  const payload = {
    event_type,
    occurred_at,
    data: {
      id: "sub_1",
      customer_id: "ctm_1",
      status,
      items: [{ price: { id: price } }],
      ...extra,
    },
  };
  const change = m.planChangeFromEvent(payload, forPrice);
  assert.ok(change, `expected PlanChange for ${event_type}`);
  return change;
};

await test("DB: server-side checkout transaction binds subscription to authenticated user", async () => {
  const db = await createTestDb();
  try {
    await db.seedUser({ id: "user-a", email: "a@example.com" });
    await planDb.recordCheckoutTransaction({ transactionId: "txn_a1", userId: "user-a", plan: "starter" }, db.sql);

    const txBefore = await db.getTx("txn_a1");
    assert.equal(txBefore.user_id, "user-a");
    assert.equal(txBefore.plan, "starter");
    assert.equal(txBefore.subscription_id, null);

    const change = makeChange("subscription.created", "active", {
      id: "sub_a1",
      customer_id: "ctm_a1",
      transaction_id: "txn_a1",
    });
    const updated = await planDb.applyPlanChange("paddle", change, db.sql);
    assert.equal(updated, 1);

    const user = await db.getUser("user-a");
    assert.equal(user.plan, "starter");
    assert.equal(user.billing_provider, "paddle");
    assert.equal(user.billing_customer_id, "ctm_a1");
    assert.equal(user.billing_subscription_id, "sub_a1");

    const txAfter = await db.getTx("txn_a1");
    assert.equal(txAfter.subscription_id, "sub_a1");
    assert.ok(txAfter.completed_at);
  } finally {
    await db.close();
  }
});

await test("DB: spoofed custom_data.user_id is ignored — subscription goes to transaction owner, never victim", async () => {
  const db = await createTestDb();
  try {
    await db.seedUser({ id: "user-victim", email: "victim@example.com", plan: "growth", provider: "paddle", customerId: "ctm_victim", subscriptionId: "sub_victim" });
    await db.seedUser({ id: "user-attacker", email: "attacker@example.com", plan: "free" });

    // Attacker creates a legitimate server transaction for their own account,
    // but the webhook carries a spoofed custom_data.user_id pointing to victim.
    await planDb.recordCheckoutTransaction({ transactionId: "txn_atk1", userId: "user-attacker", plan: "starter" }, db.sql);
    const change = makeChange("subscription.created", "active", {
      id: "sub_atk1",
      customer_id: "ctm_atk1",
      transaction_id: "txn_atk1",
      custom_data: { user_id: "user-victim" },
    });
    const updated = await planDb.applyPlanChange("paddle", change, db.sql);
    assert.equal(updated, 1);

    const victim = await db.getUser("user-victim");
    assert.equal(victim.plan, "growth");
    assert.equal(victim.billing_subscription_id, "sub_victim");

    const attacker = await db.getUser("user-attacker");
    assert.equal(attacker.plan, "starter");
    assert.equal(attacker.billing_subscription_id, "sub_atk1");
  } finally {
    await db.close();
  }
});

await test("DB: browser-crafted checkout with unknown transaction_id and spoofed custom_data.user_id is rejected", async () => {
  const db = await createTestDb();
  try {
    await db.seedUser({ id: "user-free-victim", email: "free@example.com", plan: "free" });
    await db.seedUser({ id: "user-paid-victim", email: "paid@example.com", plan: "growth", provider: "paddle", customerId: "ctm_paid", subscriptionId: "sub_paid" });

    // Attacker opens checkout in browser with spoofed custom_data.user_id;
    // transaction_id was never recorded by our server.
    for (const victimId of ["user-free-victim", "user-paid-victim"]) {
      const created = makeChange("subscription.created", "active", {
        id: `sub_rogue_${victimId}`,
        customer_id: `ctm_rogue_${victimId}`,
        transaction_id: `txn_rogue_${victimId}`,
        custom_data: { user_id: victimId },
      });
      assert.equal(await planDb.applyPlanChange("paddle", created, db.sql), 0);

      const canceled = makeChange("subscription.canceled", "canceled", {
        id: `sub_rogue_${victimId}`,
        customer_id: `ctm_rogue_${victimId}`,
        custom_data: { user_id: victimId },
      }, "pri_s", "2026-12-01T10:05:00Z");
      assert.equal(await planDb.applyPlanChange("paddle", canceled, db.sql), 0);
    }

    assert.equal((await db.getUser("user-free-victim")).plan, "free");
    assert.equal((await db.getUser("user-free-victim")).billing_subscription_id, null);
    assert.equal((await db.getUser("user-paid-victim")).plan, "growth");
    assert.equal((await db.getUser("user-paid-victim")).billing_subscription_id, "sub_paid");
  } finally {
    await db.close();
  }
});

await test("DB: unknown transaction_id is rejected even if customer_id matches an existing user", async () => {
  const db = await createTestDb();
  try {
    await db.seedUser({ id: "user-1", email: "u1@example.com", plan: "free", provider: "paddle", customerId: "ctm_1" });
    const change = makeChange("subscription.created", "active", {
      id: "sub_unknown",
      customer_id: "ctm_1",
      transaction_id: "txn_never_recorded",
    });
    assert.equal(await planDb.applyPlanChange("paddle", change, db.sql), 0);
    assert.equal((await db.getUser("user-1")).plan, "free");
    assert.equal((await db.getUser("user-1")).billing_subscription_id, null);
  } finally {
    await db.close();
  }
});

await test("DB: a stored checkout transaction cannot be rebound to a different subscription", async () => {
  const db = await createTestDb();
  try {
    await db.seedUser({ id: "user-1", email: "u1@example.com" });
    await planDb.recordCheckoutTransaction({ transactionId: "txn_1", userId: "user-1", plan: "starter" }, db.sql);

    const first = makeChange("subscription.created", "active", { id: "sub_1", customer_id: "ctm_1", transaction_id: "txn_1" }, "pri_s", "2026-12-01T10:00:00Z");
    assert.equal(await planDb.applyPlanChange("paddle", first, db.sql), 1);

    const rebound = makeChange("subscription.created", "active", { id: "sub_2", customer_id: "ctm_2", transaction_id: "txn_1" }, "pri_g", "2026-12-01T10:01:00Z");
    assert.equal(await planDb.applyPlanChange("paddle", rebound, db.sql), 0);
    assert.equal((await db.getUser("user-1")).billing_subscription_id, "sub_1");
    assert.equal((await db.getUser("user-1")).plan, "starter");
  } finally {
    await db.close();
  }
});

await test("DB: duplicate and out-of-order webhook deliveries are handled idempotently", async () => {
  const db = await createTestDb();
  try {
    await db.seedUser({ id: "user-dup", email: "dup@example.com" });
    await planDb.recordCheckoutTransaction({ transactionId: "txn_dup", userId: "user-dup", plan: "starter" }, db.sql);
    // Recording the same transaction id twice is a safe no-op.
    await planDb.recordCheckoutTransaction({ transactionId: "txn_dup", userId: "user-dup", plan: "starter" }, db.sql);

    const created = makeChange("subscription.created", "active", { id: "sub_dup", customer_id: "ctm_dup", transaction_id: "txn_dup" }, "pri_s", "2026-12-01T10:00:00Z");
    assert.equal(await planDb.applyPlanChange("paddle", created, db.sql), 1);
    // Exact duplicate delivery of subscription.created succeeds idempotently.
    assert.equal(await planDb.applyPlanChange("paddle", created, db.sql), 1);
    assert.equal((await db.getUser("user-dup")).plan, "starter");
    assert.equal((await db.getUser("user-dup")).billing_subscription_id, "sub_dup");

    // Newer upgrade arrives.
    const upgraded = makeChange("subscription.updated", "active", { id: "sub_dup", customer_id: "ctm_dup" }, "pri_g", "2026-12-01T10:05:00Z");
    assert.equal(await planDb.applyPlanChange("paddle", upgraded, db.sql), 1);
    assert.equal((await db.getUser("user-dup")).plan, "growth");

    // Duplicate delivery of the older subscription.created must NOT downgrade back to starter.
    assert.equal(await planDb.applyPlanChange("paddle", created, db.sql), 0);
    assert.equal((await db.getUser("user-dup")).plan, "growth");
  } finally {
    await db.close();
  }
});

await test("DB: legitimate lifecycle (checkout -> activate -> upgrade -> downgrade -> past_due -> cancel -> re-subscribe)", async () => {
  const db = await createTestDb();
  try {
    await db.seedUser({ id: "user-life", email: "life@example.com" });

    // 1. Server checkout + subscription.created (Starter)
    await planDb.recordCheckoutTransaction({ transactionId: "txn_life1", userId: "user-life", plan: "starter" }, db.sql);
    assert.equal(
      await planDb.applyPlanChange("paddle", makeChange("subscription.created", "active", { id: "sub_life1", customer_id: "ctm_life", transaction_id: "txn_life1" }, "pri_s", "2026-12-01T10:00:00Z"), db.sql),
      1,
    );
    assert.equal((await db.getUser("user-life")).plan, "starter");

    // 2. subscription.activated (no transaction_id, matched by billing_subscription_id)
    assert.equal(
      await planDb.applyPlanChange("paddle", makeChange("subscription.activated", "active", { id: "sub_life1", customer_id: "ctm_life" }, "pri_s", "2026-12-01T10:00:05Z"), db.sql),
      1,
    );
    assert.equal((await db.getUser("user-life")).plan, "starter");

    // 3. Upgrade Starter -> Growth
    assert.equal(
      await planDb.applyPlanChange("paddle", makeChange("subscription.updated", "active", { id: "sub_life1", customer_id: "ctm_life" }, "pri_g", "2026-12-05T12:00:00Z"), db.sql),
      1,
    );
    assert.equal((await db.getUser("user-life")).plan, "growth");

    // 4. Downgrade Growth -> Starter
    assert.equal(
      await planDb.applyPlanChange("paddle", makeChange("subscription.updated", "active", { id: "sub_life1", customer_id: "ctm_life" }, "pri_s", "2026-12-10T12:00:00Z"), db.sql),
      1,
    );
    assert.equal((await db.getUser("user-life")).plan, "starter");

    // 5. Past due keeps paid plan (grace period)
    assert.equal(
      await planDb.applyPlanChange("paddle", makeChange("subscription.past_due", "past_due", { id: "sub_life1", customer_id: "ctm_life" }, "pri_s", "2026-12-15T12:00:00Z"), db.sql),
      1,
    );
    assert.equal((await db.getUser("user-life")).plan, "starter");

    // 6. Canceled moves user back to Free
    assert.equal(
      await planDb.applyPlanChange("paddle", makeChange("subscription.canceled", "canceled", { id: "sub_life1", customer_id: "ctm_life" }, "pri_s", "2026-12-20T12:00:00Z"), db.sql),
      1,
    );
    assert.equal((await db.getUser("user-life")).plan, "free");

    // 7. Re-subscribe via a new server checkout transaction
    await planDb.recordCheckoutTransaction({ transactionId: "txn_life2", userId: "user-life", plan: "growth" }, db.sql);
    assert.equal(
      await planDb.applyPlanChange("paddle", makeChange("subscription.created", "active", { id: "sub_life2", customer_id: "ctm_life", transaction_id: "txn_life2" }, "pri_g", "2026-12-25T12:00:00Z"), db.sql),
      1,
    );
    const resub = await db.getUser("user-life");
    assert.equal(resub.plan, "growth");
    assert.equal(resub.billing_subscription_id, "sub_life2");

    // 8. Late event on the old canceled subscription cannot affect the new subscription
    assert.equal(
      await planDb.applyPlanChange("paddle", makeChange("subscription.canceled", "canceled", { id: "sub_life1", customer_id: "ctm_life" }, "pri_s", "2026-12-26T12:00:00Z"), db.sql),
      0,
    );
    assert.equal((await db.getUser("user-life")).plan, "growth");
  } finally {
    await db.close();
  }
});

console.log(`\n${passed} test(s) passed${process.exitCode ? ", with failures" : ""}`);
