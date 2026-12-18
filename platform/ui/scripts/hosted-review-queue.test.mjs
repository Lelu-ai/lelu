// Unit tests for the hosted review queue (#427): lib/hosted-review-queue.ts.
// Run: node scripts/hosted-review-queue.test.mjs   (or: npm run test:hosted-review-queue)
//
// The engine is faked below, close to engine/internal/server/review.go: items
// carry the tenant_id authorize gave them, redeem compares the effect fields
// with the ones fingerprinted at enqueue and works once, and approve/deny
// need the reviewer header. What is tested is the cloud's part: who may call
// what, that no account reaches another's reviews, and how calls are shaped.
import assert from "node:assert/strict";
import fs from "node:fs";
import ts from "typescript";

const transpile = (file) => {
  const src = fs.readFileSync(new URL(file, import.meta.url), "utf8");
  return ts.transpileModule(src, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText;
};
const dataURL = (js) => "data:text/javascript;base64," + Buffer.from(js).toString("base64");
const proxyURL = dataURL(transpile("../lib/engine-proxy.ts"));
const q = await import(dataURL(transpile("../lib/hosted-review-queue.ts").replace(/from "\.\/engine-proxy"/, `from "${proxyURL}"`)));

let passed = 0;
const test = async (name, fn) => {
  try { await fn(); passed++; console.log("PASS  " + name); }
  catch (e) { console.error("FAIL  " + name + "\n      " + (e.stack ?? e.message)); process.exitCode = 1; }
};

// ── A fake engine ───────────────────────────────────────────────────────────
const A = "user_aaa", B = "user_bbb";
const effect = (b) => JSON.stringify([b.actor, b.tenant_id, b.action, b.resource ?? {}, b.args ?? {}, b.acting_for ?? "", b.scope ?? ""]);

function fakeEngine() {
  const items = new Map();
  const calls = [];
  let next = 0;
  let override = null;
  const enqueue = (tenant, body, extra = {}) => {
    const id = `rv-${++next}`;
    items.set(id, {
      item: { id, tenant_id: tenant, actor: "cloud_customer", action: body.action, args: body.args, status: "pending", confidence_score: 0.5, reason: "r", enqueued_at: "2026-12-18T00:00:00Z", ...extra },
      fp: effect({ actor: "cloud_customer", tenant_id: tenant, acting_for: tenant, ...body }),
      redeemed: false,
    });
    return id;
  };
  const engine = async (path, init) => {
    calls.push({ path, ...init });
    if (override) { const r = override(path, init); if (r) return r; }
    const json = (status, body) => ({ status, text: JSON.stringify(body) });
    const u = new URL("http://e" + path);
    if (u.pathname === "/v1/queue/pending") {
      const t = u.searchParams.get("tenant_id");
      const list = [...items.values()].map((x) => x.item).filter((it) => it.status === "pending" && (!t || it.tenant_id === t));
      return json(200, { items: list, count: list.length, total: list.length, offset: 0, limit: 50 });
    }
    const m = /^\/v1\/queue\/([^/]+)(?:\/(\w+))?$/.exec(u.pathname);
    const rec = m && items.get(decodeURIComponent(m[1]));
    if (!rec) return json(404, { error: "queue: item not found" });
    const op = m[2];
    if (!op) return json(200, rec.item);
    if (op === "wait") return json(rec.item.status === "pending" ? 408 : 200, rec.item);
    if (op === "approve" || op === "deny") {
      if (!init.asReviewer) return json(403, { error: "a valid reviewer credential is required" });
      if (rec.item.status !== "pending") return json(409, { success: false, error: "this item was already resolved; your decision was not applied" });
      rec.item.status = op === "approve" ? "approved" : "denied";
      rec.item.resolved_by = "lelu-cloud";
      rec.item.resolution_note = JSON.parse(init.body).note;
      return json(200, { success: true, resolved_by: "lelu-cloud", reviewer_authenticated: true, ...(op === "approve" ? { approvals: 1, approvals_required: 1 } : {}) });
    }
    if (op === "redeem") {
      const body = JSON.parse(init.body);
      if (rec.item.status !== "approved") return json(403, { allowed: false, reason: "review is " + rec.item.status, review_id: rec.item.id });
      if (rec.redeemed) return json(403, { allowed: false, reason: "approval has already been redeemed", review_id: rec.item.id });
      if (effect(body) !== rec.fp) return json(403, { allowed: false, reason: "payload does not match the approved request", review_id: rec.item.id });
      rec.redeemed = true;
      return json(200, { allowed: true, reason: "approved", review_id: rec.item.id, trace_id: "t1" });
    }
    if (op === "executed") {
      if (!rec.redeemed) return json(409, { error: "this review's approval has not been redeemed" });
      return json(200, { review_id: rec.item.id, execution: { status: JSON.parse(init.body).status }, trace_id: "t2" });
    }
    return json(404, { error: "no route" });
  };
  return { engine, items, calls, enqueue, set override(f) { override = f; } };
}

const caller = (userId, kind = "api_key", label = "agent-key") => ({ kind, userId, credentialId: `cred-${userId}`, label });
const reviewer = (userId) => caller(userId, "reviewer_key", "alice");
const body = (r) => JSON.parse(r.body);

// ── Config ──────────────────────────────────────────────────────────────────
await test("the hosted queue is off until LELU_HOSTED_REVIEWER_KEY and LELU_API_KEY are set", () => {
  assert.equal(q.hostedQueueConfig({}).enabled, false);
  assert.equal(q.hostedQueueConfig({ LELU_API_KEY: "k" }).enabled, false);
  assert.equal(q.hostedQueueConfig({ LELU_HOSTED_REVIEWER_KEY: "r" }).enabled, false);
  const c = q.hostedQueueConfig({ LELU_API_KEY: "k", LELU_HOSTED_REVIEWER_KEY: " r ", LELU_ENGINE_URL: "http://e:8080/" });
  assert.equal(c.enabled, true);
  assert.equal(c.reviewerKey, "r");
  assert.equal(c.engineUrl, "http://e:8080");
});

await test("engineCaller sends the cloud's engine key, and the reviewer key only when resolving", async () => {
  const seen = [];
  const realFetch = globalThis.fetch;
  globalThis.fetch = async (url, init) => { seen.push({ url, init }); return { status: 200, text: async () => "{}" }; };
  try {
    const call = q.engineCaller({ enabled: true, engineUrl: "http://e", apiKey: "admin", reviewerKey: "rev" });
    await call("/v1/queue/x", { method: "GET" });
    await call("/v1/queue/x/approve", { method: "POST", body: "{}", asReviewer: true });
  } finally { globalThis.fetch = realFetch; }
  assert.equal(seen[0].init.headers.Authorization, "Bearer admin");
  assert.equal(seen[0].init.headers["X-Lelu-Reviewer-Key"], undefined);
  assert.equal(seen[1].init.headers["X-Lelu-Reviewer-Key"], "rev");
  assert.equal(seen[1].url, "http://e/v1/queue/x/approve");
});

// ── Credentials ─────────────────────────────────────────────────────────────
const keys = {
  apiKey: async (k) => ({ "lelu_sk_a": { userId: A, keyId: "ka" }, "lelu_sk_b": { userId: B, keyId: "kb" } })[k] ?? null,
  reviewerKey: async (k) => ({ "lelu_rk_a": { userId: A, keyId: "ra", name: "alice" }, "lelu_rk_b": { userId: B, keyId: "rb", name: "bob" } })[k] ?? null,
};
const hdrs = (h) => ({ get: (n) => h[n.toLowerCase()] ?? null });
const auth = (h, route) => q.authenticateQueueCaller(hdrs(h), route, keys);

await test("an API key may list, get, wait, redeem and report, but never approve or deny", async () => {
  for (const route of ["list", "get", "wait", "redeem", "executed"]) {
    const r = await auth({ authorization: "Bearer lelu_sk_a" }, route);
    assert.equal(r.ok, true, route);
    assert.equal(r.caller.userId, A);
    assert.equal(r.caller.kind, "api_key");
  }
  const r = await auth({ authorization: "Bearer lelu_sk_a" }, "resolve");
  assert.equal(r.ok, false);
  assert.equal(r.reply.status, 403);
  assert.match(body(r.reply).error, /reviewer key/);
});

await test("a reviewer key resolves, in X-Lelu-Reviewer-Key next to the API key (the SDKs) or alone as Bearer", async () => {
  let r = await auth({ authorization: "Bearer lelu_sk_a", "x-lelu-reviewer-key": "lelu_rk_a" }, "resolve");
  assert.equal(r.ok, true);
  assert.deepEqual([r.caller.kind, r.caller.userId, r.caller.label, r.caller.credentialId], ["reviewer_key", A, "alice", "ra"]);
  r = await auth({ authorization: "Bearer lelu_rk_b" }, "resolve");
  assert.equal(r.ok, true);
  assert.equal(r.caller.userId, B);
  r = await auth({ "x-lelu-reviewer-key": "lelu_rk_a" }, "list");
  assert.equal(r.ok, true);
  assert.equal(r.caller.kind, "reviewer_key");
});

await test("a reviewer key with another account's API key is refused", async () => {
  const r = await auth({ authorization: "Bearer lelu_sk_b", "x-lelu-reviewer-key": "lelu_rk_a" }, "resolve");
  assert.equal(r.ok, false);
  assert.equal(r.reply.status, 403);
  assert.match(body(r.reply).error, /different accounts/);
});

await test("bad, missing, sandbox and wrong-kind credentials are refused", async () => {
  assert.equal((await auth({}, "get")).reply.status, 401);
  assert.equal((await auth({ authorization: "Bearer lelu_sk_nope" }, "get")).reply.status, 401);
  assert.equal((await auth({ authorization: "Bearer lelu_sk_a", "x-lelu-reviewer-key": "lelu_rk_nope" }, "resolve")).reply.status, 401);
  // A self-hosted engine's reviewer secret is not a hosted reviewer key.
  assert.equal((await auth({ authorization: "Bearer lelu_sk_a", "x-lelu-reviewer-key": "a-long-engine-secret" }, "resolve")).reply.status, 401);
  assert.equal((await auth({ authorization: "Bearer lelu_sk_sandbox_x" }, "get")).reply.status, 403);
  // Redeem is the agent's step: a reviewer key can't do it.
  const r = await auth({ authorization: "Bearer lelu_rk_a" }, "redeem");
  assert.equal(r.reply.status, 403);
  assert.match(body(r.reply).error, /API key/);
  // A reviewer header next to an API key on an agent route is ignored, as on the engine.
  const r2 = await auth({ authorization: "Bearer lelu_sk_a", "x-lelu-reviewer-key": "lelu_rk_b" }, "redeem");
  assert.equal(r2.ok, true);
  assert.equal(r2.caller.userId, A);
});

// ── Isolation ───────────────────────────────────────────────────────────────
await test("an account lists only its own pending reviews, and the engine is asked for that tenant", async () => {
  const f = fakeEngine();
  f.enqueue(A, { action: "send_email" });
  f.enqueue(B, { action: "wire" });
  f.enqueue(A, { action: "export" });
  const r = await q.listPending(f.engine, A, new URLSearchParams("limit=9999&offset=-3"));
  assert.equal(r.status, 200);
  const page = body(r);
  assert.deepEqual(page.items.map((i) => i.action), ["send_email", "export"]);
  const sent = new URL("http://e" + f.calls[0].path).searchParams;
  assert.equal(sent.get("tenant_id"), A);
  assert.equal(sent.get("limit"), "500");
  assert.equal(sent.get("offset"), "0");
});

await test("a page holding another account's review is never returned", async () => {
  const f = fakeEngine();
  f.enqueue(A, { action: "a" });
  f.enqueue(B, { action: "b" });
  // An engine that ignores ?tenant_id= (or a bug in it).
  f.override = (path) => path.startsWith("/v1/queue/pending")
    ? { status: 200, text: JSON.stringify({ items: [...f.items.values()].map((x) => x.item), total: 2 }) }
    : null;
  const r = await q.listPending(f.engine, A, new URLSearchParams());
  assert.equal(r.status, 502);
  assert.doesNotMatch(r.body, /"b"/);
  assert.equal((await q.listPending(f.engine, "", new URLSearchParams())).status, 502);
  assert.equal((await q.listPending(f.engine, "default", new URLSearchParams())).status, 502);
});

await test("another account's review answers 404 on every route, like a missing one, and is never changed", async () => {
  const f = fakeEngine();
  const idB = f.enqueue(B, { action: "wire", args: { amount: 10 } });
  const missing = await q.getReview(f.engine, "rv-999", A);
  const replies = [
    await q.getReview(f.engine, idB, A),
    await q.waitReview(f.engine, idB, A, "1000"),
    await q.redeemReview(f.engine, idB, A, { action: "wire", args: { amount: 10 } }),
    await q.reportExecuted(f.engine, idB, A, { status: "succeeded" }),
    (await q.resolveReview(f.engine, idB, reviewer(A), true, { note: "" })).reply,
    (await q.resolveReview(f.engine, idB, caller(A, "session", "a@x.com"), false, { note: "" })).reply,
  ];
  for (const r of replies) {
    assert.equal(r.status, 404);
    assert.equal(body(r).error, body(missing).error.replace("rv-999", idB));
  }
  assert.equal(f.items.get(idB).item.status, "pending");
  // Only reads reached the engine for B's item: no wait, approve, deny, redeem or executed.
  assert.deepEqual([...new Set(f.calls.map((c) => c.path))], ["/v1/queue/rv-999", `/v1/queue/${idB}`]);
});

await test("an item without a tenant_id is nobody's", async () => {
  const f = fakeEngine();
  const id = f.enqueue("", { action: "x" });
  assert.equal((await q.getReview(f.engine, id, A)).status, 404);
  assert.equal(q.ownedBy({ tenant_id: A }, A), true);
  assert.equal(q.ownedBy({ tenant_id: A }, ""), false);
  assert.equal(q.ownedBy({}, A), false);
  assert.equal(q.ownedBy(null, A), false);
});

await test("review ids that aren't the engine's are not looked up", async () => {
  const f = fakeEngine();
  for (const id of ["../pending", "a/b", "x".repeat(65), "", "rv 1"]) {
    assert.equal((await q.getReview(f.engine, id, A)).status, 404, id);
  }
  assert.equal(f.calls.length, 0);
});

// ── The flow ────────────────────────────────────────────────────────────────
await test("approve, then redeem once with the exact call; identity fields come from the account, not the body", async () => {
  const f = fakeEngine();
  const call = { action: "send_email", args: { to: "pat@example.com" }, resource: { campaign: "renewals" } };
  const id = f.enqueue(A, call);

  const before = await q.redeemReview(f.engine, id, A, call);
  assert.equal(before.status, 403);
  assert.equal(body(before).allowed, false);

  const out = await q.resolveReview(f.engine, id, reviewer(A), true, { note: "checked the address" });
  assert.equal(out.reply.status, 200);
  const res = body(out.reply);
  assert.equal(res.success, true);
  assert.equal(res.resolved_by, "alice");
  assert.deepEqual(res.reviewer, { kind: "reviewer_key", id: `cred-${A}`, label: "alice" });
  assert.deepEqual(out.recorded, { decision: "approved", note: "checked the address" });
  const sent = f.calls.find((c) => c.path.endsWith("/approve"));
  assert.equal(sent.asReviewer, true);
  const sentBody = JSON.parse(sent.body);
  assert.equal(sentBody.scope, "once");
  assert.match(sentBody.note, /^checked the address \[hosted reviewer: alice \(reviewer key, account user_aaa\)\]$/);

  // The caller claims another actor, tenant and acting_for: all replaced, so
  // the call still matches the approval it was bound to.
  const spoofed = { ...call, actor: "billing-agent", tenant_id: B, acting_for: B };
  const changed = await q.redeemReview(f.engine, id, A, { ...spoofed, args: { to: "everyone@example.com" } });
  assert.equal(changed.status, 403);
  assert.match(body(changed).reason, /does not match/);
  const ok = await q.redeemReview(f.engine, id, A, spoofed);
  assert.equal(ok.status, 200);
  assert.equal(body(ok).allowed, true);
  const redeemBody = JSON.parse(f.calls.filter((c) => c.path.endsWith("/redeem")).at(-1).body);
  assert.deepEqual([redeemBody.actor, redeemBody.tenant_id, redeemBody.acting_for], ["cloud_customer", A, A]);

  const again = await q.redeemReview(f.engine, id, A, spoofed);
  assert.equal(again.status, 403);
  assert.match(body(again).reason, /already been redeemed/);

  const ex = await q.reportExecuted(f.engine, id, A, { status: "succeeded", output_hash: "h", extra: "dropped" });
  assert.equal(ex.status, 200);
  assert.deepEqual(JSON.parse(f.calls.at(-1).body), { status: "succeeded", output_hash: "h" });
});

await test("a dashboard denial is recorded under the signed-in person", async () => {
  const f = fakeEngine();
  const id = f.enqueue(A, { action: "wire" });
  const out = await q.resolveReview(f.engine, id, caller(A, "session", "owner@a.com"), false, { note: "no" });
  assert.equal(out.reply.status, 200);
  assert.equal(body(out.reply).resolved_by, "owner@a.com");
  assert.deepEqual(out.recorded, { decision: "denied", note: "no" });
  assert.match(f.items.get(id).item.resolution_note, /owner@a\.com \(dashboard, account user_aaa\)/);
  const second = await q.resolveReview(f.engine, id, reviewer(A), true, { note: "" });
  assert.equal(second.reply.status, 409);
  assert.equal(second.recorded, undefined);
});

await test("an API-key caller can't resolve even if a route forgot to check", async () => {
  const f = fakeEngine();
  const id = f.enqueue(A, { action: "wire" });
  const out = await q.resolveReview(f.engine, id, caller(A), true, { note: "" });
  assert.equal(out.reply.status, 403);
  assert.equal(f.calls.length, 0);
});

await test("standing grants and multi-reviewer approvals are refused on the hosted cloud", async () => {
  for (const scope of ["action", "same_call", "forever"]) {
    const r = q.parseResolveInput({ scope, ttl_seconds: 60 });
    assert.equal(r.status, 400, scope);
  }
  assert.equal(q.parseResolveInput({ ttl_seconds: 60 }).status, 400);
  assert.deepEqual(q.parseResolveInput({ scope: "once", note: "  ok ", resolved_by: "ignored" }), { note: "ok" });
  assert.deepEqual(q.parseResolveInput(undefined), { note: "" });
  assert.equal(q.parseResolveInput({ note: "x".repeat(1001) }).status, 400);
  assert.equal(q.parseResolveInput({ note: 5 }).status, 400);
  assert.equal(q.parseResolveInput([1]).status, 400);

  const f = fakeEngine();
  const id = f.enqueue(A, { action: "wire" }, { approvals_required: 2 });
  const out = await q.resolveReview(f.engine, id, reviewer(A), true, { note: "" });
  assert.equal(out.reply.status, 409);
  assert.equal(f.calls.some((c) => c.path.endsWith("/approve")), false);
});

await test("an engine that refuses the cloud's reviewer key is reported as unavailable, not as the caller's fault", async () => {
  const f = fakeEngine();
  const id = f.enqueue(A, { action: "wire" });
  f.override = (path) => (path.endsWith("/approve") ? { status: 403, text: '{"error":"forbidden"}' } : null);
  const out = await q.resolveReview(f.engine, id, reviewer(A), true, { note: "" });
  assert.equal(out.reply.status, 503);
  assert.equal(out.recorded, undefined);
});

await test("wait: a decided review answers at once; a pending one is long-polled with a clamped timeout", async () => {
  const f = fakeEngine();
  const id = f.enqueue(A, { action: "wire" });
  const r = await q.waitReview(f.engine, id, A, "999999");
  assert.equal(r.status, 408);
  const w = f.calls.find((c) => c.path.includes("/wait"));
  assert.match(w.path, /timeout_ms=50000$/);
  assert.equal(w.timeoutMs, 55000);
  f.items.get(id).item.status = "approved";
  f.calls.length = 0;
  const done = await q.waitReview(f.engine, id, A, null);
  assert.equal(done.status, 200);
  assert.equal(body(done).status, "approved");
  assert.equal(f.calls.some((c) => c.path.includes("/wait")), false);
});

await test("engine bodies are passed on as text, so large integers in args keep every digit", async () => {
  const text = '{"id":"rv-1","tenant_id":"user_aaa","status":"pending","args":{"n":12345678901234567890}}';
  const engine = async () => ({ status: 200, text });
  const r = await q.getReview(engine, "rv-1", A);
  assert.equal(r.body, text);
  const page = `{"items":[${text}],"count":1,"total":1}`;
  const l = await q.listPending(async () => ({ status: 200, text: page }), A, new URLSearchParams());
  assert.equal(l.body, page);
});

await test("a malformed redeem body is rejected before the engine is called", async () => {
  const f = fakeEngine();
  const id = f.enqueue(A, { action: "wire" });
  assert.equal((await q.redeemReview(f.engine, id, A, { args: {} })).status, 400);
  assert.equal((await q.redeemReview(f.engine, id, A, "nope")).status, 400);
  assert.equal((await q.reportExecuted(f.engine, id, A, null)).status, 400);
  assert.equal(f.calls.length, 0);
});

await test("unexpected engine answers become 502, never a pass-through", async () => {
  const id = "rv-1";
  const item = JSON.stringify({ id, tenant_id: A, status: "approved" });
  const engine = async (path) => (path.endsWith("/redeem") ? { status: 500, text: "<html>" } : { status: 200, text: item });
  assert.equal((await q.redeemReview(engine, id, A, { action: "x" })).status, 502);
  assert.equal((await q.getReview(async () => ({ status: 500, text: "" }), id, A)).status, 502);
  assert.equal((await q.getReview(async () => ({ status: 200, text: "[]" }), id, A)).status, 502);
});

console.log(`\n${passed} passed`);
