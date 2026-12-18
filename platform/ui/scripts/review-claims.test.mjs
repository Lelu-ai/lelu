// Tests that the marketing pages claim a hosted review queue only when it is
// live (#427): lib/review-claims.ts, hostedReviewQueueEnabled in
// lib/hosted-review-queue.ts, and the server pages that choose per request.
// Run: node scripts/review-claims.test.mjs   (or: npm run test:review-claims)
import assert from "node:assert/strict";
import fs from "node:fs";
import ts from "typescript";

const read = (f) => fs.readFileSync(new URL(f, import.meta.url), "utf8");
const transpile = (src) =>
  ts.transpileModule(src, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText;
const dataUrl = (js) => `data:text/javascript;base64,${Buffer.from(js).toString("base64")}`;
const claims = await import(dataUrl(transpile(read("../lib/review-claims.ts"))));
const proxyUrl = dataUrl(transpile(read("../lib/engine-proxy.ts")));
const queue = await import(dataUrl(transpile(read("../lib/hosted-review-queue.ts")).replace(/from "\.\/engine-proxy"/, `from "${proxyUrl}"`)));

let passed = 0;
const test = (name, fn) => {
  try { fn(); passed++; console.log("PASS  " + name); }
  catch (e) { console.error("FAIL  " + name + "\n      " + (e.stack ?? e.message)); process.exitCode = 1; }
};

test("hostedReviewQueueEnabled needs both the reviewer secret and the engine key", () => {
  assert.equal(queue.hostedReviewQueueEnabled({}), false);
  assert.equal(queue.hostedReviewQueueEnabled({ LELU_API_KEY: "k" }), false);
  assert.equal(queue.hostedReviewQueueEnabled({ LELU_HOSTED_REVIEWER_KEY: "r" }), false);
  assert.equal(queue.hostedReviewQueueEnabled({ LELU_API_KEY: "k", LELU_HOSTED_REVIEWER_KEY: "  " }), false);
  assert.equal(queue.hostedReviewQueueEnabled({ LELU_API_KEY: "k", LELU_HOSTED_REVIEWER_KEY: "r" }), true);
});

test("off: the copy says self-hosted only and pricing lists no hosted queue", () => {
  const c = claims.reviewClaims(false);
  assert.match(c.homeOutcome, /Self-hosted today/);
  assert.match(c.homeFeature, /coming to the hosted cloud/);
  assert.match(c.registerBenefit, /Coming to the hosted cloud/);
  assert.equal(c.pricingListsQueue, false);
  const features = ["a", claims.HOSTED_REVIEW_PRICING_LINE, "b"];
  assert.deepEqual(claims.pricingFeatures(features, false), ["a", "b"]);
  const rows = [{ label: "x" }, { label: claims.HOSTED_REVIEW_COMPARE_LABEL }];
  assert.deepEqual(claims.pricingRows(rows, false), [{ label: "x" }]);
});

test("on: the copy names the dashboard, keeps Slack self-hosted, and pricing lists the queue", () => {
  const c = claims.reviewClaims(true);
  for (const s of [c.homeOutcome, c.homeFeature, c.registerBenefit]) assert.doesNotMatch(s, /coming|self-hosted today/i);
  assert.match(c.homeFeature, /Slack approvals need a self-hosted engine/);
  const features = ["a", claims.HOSTED_REVIEW_PRICING_LINE];
  assert.deepEqual(claims.pricingFeatures(features, true), features);
  const rows = [{ label: claims.HOSTED_REVIEW_COMPARE_LABEL }];
  assert.deepEqual(claims.pricingRows(rows, true), rows);
});

test("home, pricing, register and the approvals docs decide per request, from the helper", () => {
  for (const f of ["../app/page.tsx", "../app/pricing/page.tsx", "../app/register/page.tsx", "../app/docs/approvals/page.tsx"]) {
    const src = read(f);
    assert.doesNotMatch(src, /^"use client"/, f);
    assert.match(src, /await connection\(\)/, f);
    assert.match(src, /hostedReviewQueueEnabled\(\)/, f);
  }
});

test("the client views take their review copy from lib/review-claims, never hard-coded", () => {
  const copies = [...new Set([true, false].flatMap((h) => Object.values(claims.reviewClaims(h)).filter((v) => typeof v === "string")))];
  for (const f of ["../app/home-view.tsx", "../app/pricing/pricing-view.tsx", "../app/register/register-view.tsx"]) {
    const src = read(f);
    assert.match(src, /@\/lib\/review-claims/, f);
    for (const c of [...copies, claims.HOSTED_REVIEW_PRICING_LINE, claims.HOSTED_REVIEW_COMPARE_LABEL]) {
      assert.equal(src.includes(`"${c}"`), false, `${f} hard-codes "${c}"`);
    }
  }
});

console.log(`\n${passed} passed`);
