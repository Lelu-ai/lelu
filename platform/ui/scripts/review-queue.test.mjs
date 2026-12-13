// Unit tests for the self-hosted review queue (#381): lib/review-queue.ts,
// lib/visible-text.ts and lib/same-origin.ts.
// Run: node scripts/review-queue.test.mjs   (or: npm run test:review-queue)
import assert from "node:assert/strict";
import fs from "node:fs";
import ts from "typescript";

const load = async (file) => {
  const src = fs.readFileSync(new URL(file, import.meta.url), "utf8");
  const js = ts.transpileModule(src, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText;
  return import("data:text/javascript;base64," + Buffer.from(js).toString("base64"));
};
const rq = await load("../lib/review-queue.ts");
const vt = await load("../lib/visible-text.ts");
const so = await load("../lib/same-origin.ts");

let passed = 0;
const test = async (name, fn) => {
  try { await fn(); passed++; console.log("PASS  " + name); }
  catch (e) { console.error("FAIL  " + name + "\n      " + e.message); process.exitCode = 1; }
};

// A fake engine: records each request and answers from `respond`.
const calls = [];
let respond = () => ({ status: 200, body: {} });
globalThis.fetch = async (url, init = {}) => {
  calls.push({ url: String(url), init });
  const { status, body } = respond(String(url), init);
  return { ok: status >= 200 && status < 300, status, json: async () => body };
};
const cfg = (over = {}) => ({ enabled: true, engineUrl: "http://engine", apiKey: "admin-key", reviewerKey: "rev-key", ...over });

await test("off unless LELU_DASHBOARD_REVIEW_QUEUE is on", () => {
  assert.equal(rq.reviewQueueConfig({}).enabled, false);
  assert.equal(rq.reviewQueueConfig({ LELU_DASHBOARD_REVIEW_QUEUE: "off" }).enabled, false);
  for (const v of ["on", "true", "1", "YES"]) assert.equal(rq.reviewQueueConfig({ LELU_DASHBOARD_REVIEW_QUEUE: v }).enabled, true, v);
  assert.equal(rq.reviewQueueConfig({ LELU_ENGINE_URL: "http://e:8080/" }).engineUrl, "http://e:8080");
});

await test("lists pending reviews with the admin key, clamping limit and offset", async () => {
  calls.length = 0;
  respond = () => ({ status: 200, body: { items: [{ id: "a" }], total: 7 } });
  const page = await rq.listPendingReviews(cfg(), 5000, -3);
  assert.deepEqual(page, { items: [{ id: "a" }], total: 7 });
  assert.equal(calls[0].url, "http://engine/v1/queue/pending?limit=200&offset=0");
  assert.equal(calls[0].init.headers.Authorization, "Bearer admin-key");
});

await test("resolves with the reviewer key, never the admin key", async () => {
  calls.length = 0;
  respond = () => ({ status: 200, body: { success: true } });
  await rq.resolveReview(cfg(), "abc-123", { decision: "deny", note: "no" });
  assert.equal(calls[0].url, "http://engine/v1/queue/abc-123/deny");
  assert.equal(calls[0].init.method, "POST");
  assert.equal(calls[0].init.headers["X-Lelu-Reviewer-Key"], "rev-key");
  assert.equal(calls[0].init.headers.Authorization, undefined);
});

await test("refuses to resolve without a reviewer key, and rejects odd ids", async () => {
  await assert.rejects(rq.resolveReview(cfg({ reviewerKey: "" }), "abc", { decision: "approve", note: "" }), (e) => e.status === 503);
  await assert.rejects(rq.resolveReview(cfg(), "../policy", { decision: "approve", note: "" }), (e) => e.status === 404);
  await assert.rejects(rq.getReview(cfg(), "a/b"), (e) => e.status === 404);
});

await test("passes 404 and 409 through, maps other engine errors to 502", async () => {
  for (const [status, want] of [[404, 404], [409, 409], [500, 502], [403, 502]]) {
    respond = () => ({ status, body: { error: `engine ${status}` } });
    await assert.rejects(rq.getReview(cfg(), "abc"), (e) => e.status === want && e.message === `engine ${status}`);
  }
  globalThis.fetch = async () => { throw new Error("down"); };
  await assert.rejects(rq.getReview(cfg(), "abc"), (e) => e.status === 502);
});

await test("validates resolve bodies", () => {
  assert.equal(typeof rq.parseResolveBody(null), "string");
  assert.equal(typeof rq.parseResolveBody({ decision: "maybe" }), "string");
  assert.match(rq.parseResolveBody({ decision: "deny", note: "  " }), /why you are denying/);
  assert.match(rq.parseResolveBody({ decision: "approve", note: "x".repeat(1001) }), /1000/);
  assert.deepEqual(rq.parseResolveBody({ decision: "approve" }), { decision: "approve", note: "" });
  assert.deepEqual(rq.parseResolveBody({ decision: "deny", note: " checked " }), { decision: "deny", note: "checked" });
});

await test("visibleText writes out characters a reader would not see", () => {
  assert.equal(vt.visibleText("pat@example.com​"), "pat@example.com[U+200B]");
  assert.equal(vt.visibleText("abc‮evil"), "abc[U+202E]evil");
  assert.equal(vt.visibleText("hi\u{E0041}"), "hi[U+E0041]");
  assert.equal(vt.visibleText("a\u0007b"), "a[U+0007]b");
  assert.equal(vt.visibleText("line\n\ttab"), "line\n\ttab", "newline and tab stay");
  assert.equal(vt.visibleText("<b>plain</b> é 日本"), "<b>plain</b> é 日本");
  assert.equal(vt.hasHiddenChars("ok"), false);
  assert.equal(vt.hasHiddenChars("o‍k"), true);
});

await test("state-changing requests must be same-origin JSON", () => {
  const req = (headers) => ({ headers: new Headers(headers) });
  assert.equal(so.isSameOriginJSON(req({ "content-type": "application/json", host: "dash.example", origin: "https://dash.example" })), true);
  assert.equal(so.isSameOriginJSON(req({ "content-type": "application/json", host: "dash.example" })), true, "no Origin header");
  assert.equal(so.isSameOriginJSON(req({ "content-type": "application/json", host: "dash.example", origin: "https://evil.example" })), false);
  assert.equal(so.isSameOriginJSON(req({ "content-type": "application/x-www-form-urlencoded", host: "dash.example", origin: "https://dash.example" })), false);
  assert.equal(so.isSameOriginJSON(req({ "content-type": "application/json", host: "dash.example", origin: "null" })), false);
});

console.log(`\n${passed} passed${process.exitCode ? ", some FAILED" : ""}`);
