// Tests for the hosted audit log's hash chain and signatures (#428):
// lib/audit-chain.ts (canonical receipt, hashing, signing, keys, verifier)
// and lib/audit.ts appendAuditEvent / export.
// Run: node scripts/audit-chain.test.mjs   (or: npm run test:audit-chain)
//
// Optional, when available:
//   PGLITE=/path/to/node_modules/@electric-sql/pglite  runs the real schema
//     migration (lib/db.ts) and the real append/export SQL on PGlite
//     (Postgres compiled to WASM), including a legacy table and many appends
//     started at once. PGlite has one connection, so it runs transactions one
//     at a time: this checks the SQL and that interleaved appends never fork
//     a chain, not Postgres's row locking itself.
//   LELU_CLI=/path/to/lelu-cli  also checks the exported logs with the
//     engine's `lelu-cli audit verify`, the verifier customers use.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { pathToFileURL } from "node:url";
import ts from "typescript";

const transpile = (src) =>
  ts.transpileModule(src, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText;
const dataUrl = (js) => `data:text/javascript;base64,${Buffer.from(js).toString("base64")}`;
const read = (f) => fs.readFileSync(new URL(f, import.meta.url), "utf8");

const chainUrl = dataUrl(transpile(read("../lib/audit-chain.ts")));
const chain = await import(chainUrl);

let passed = 0;
let skipped = 0;
const test = async (name, fn) => {
  try {
    await fn();
    passed++;
    console.log(`PASS  ${name}`);
  } catch (e) {
    console.error(`FAIL  ${name}\n      ${e.stack ?? e.message}`);
    process.exitCode = 1;
  }
};
const skip = (name, why) => {
  skipped++;
  console.log(`SKIP  ${name} (${why})`);
};

const genKey = () => crypto.generateKeyPairSync("rsa", { modulusLength: 2048 });
const pem = (k) => k.export({ type: "pkcs8", format: "pem" });
const pubPem = (k) => k.export({ type: "spki", format: "pem" });
const KEY_A = genKey();
const KEY_B = genKey();

function withEnv(env, fn) {
  const saved = { ...process.env };
  for (const k of ["LELU_AUDIT_SIGNING_KEY", "LELU_AUDIT_RETIRED_PUBLIC_KEYS"]) delete process.env[k];
  Object.assign(process.env, env);
  chain.resetAuditSignerCache();
  try {
    return fn();
  } finally {
    for (const k of Object.keys(process.env)) if (!(k in saved)) delete process.env[k];
    Object.assign(process.env, saved);
    chain.resetAuditSignerCache();
  }
}

// Builds a chain the way appendAuditEvent does, without a database.
function buildChain(n, privateKey, { kid, chainId = "u1", start = 1, prevHash = "" } = {}) {
  const events = [];
  let prev = prevHash;
  for (let i = 0; i < n; i++) {
    const seq = start + i;
    const content = {
      chainId,
      traceId: `req_${seq}`,
      createdAt: new Date(Date.UTC(2026, 11, 18, 10, 0, 0, seq * 10)),
      actor: seq % 2 ? "billing-agent" : "<script>&\u2028",
      action: "refund_payment",
      keyId: "key_1",
      rule: "engine",
      policyName: null,
      mode: "live",
      confidence: 0.87654,
      trustTier: seq % 3 ? null : "high",
      providerSignalPresent: seq % 2 === 0,
      decision: seq % 4 ? "allowed" : "denied",
      reason: `reason ${seq} "quoted"\n`,
      latencyMs: seq,
      inputHash: "ab".repeat(32),
      outputHash: null,
      policyDigest: null,
    };
    const e = chain.receiptEventFor(content, { seq, prevHash: prev });
    const canonical = chain.canonicalReceipt(e);
    if (privateKey) {
      e.signature = chain.signCanonical(canonical, privateKey);
      e.kid = kid;
    }
    prev = chain.chainHash(canonical);
    events.push(e);
  }
  return events;
}
const jwksOf = (...keys) => ({
  keys: keys.map((k) => ({ ...k.publicKey.export({ format: "jwk" }), kid: chain.deriveKid(k.publicKey), alg: "RS256", use: "sig" })),
});
const kidA = chain.deriveKid(KEY_A.publicKey);
const kidB = chain.deriveKid(KEY_B.publicKey);
// Export lines are JSON; verify what a customer parses back, not the objects in memory.
const roundTrip = (events) => events.map((e) => JSON.parse(JSON.stringify(e)));
const reasons = (rep) => rep.failures.map((f) => [f.seq, f.reasons.join("+")]);

// ─── Canonical form ──────────────────────────────────────────────────────────

await test("canonical receipt matches Go's encoding/json for the engine's receiptCore", () => {
  const e = chain.receiptEventFor(
    {
      chainId: "u1", traceId: "req_1", createdAt: new Date("2026-12-18T10:00:00.120Z"), actor: "a<b>&c\u2028",
      action: "x", keyId: null, rule: "engine", policyName: "p", mode: "live", confidence: 0.9, trustTier: null,
      providerSignalPresent: null, decision: "allowed", reason: "", latencyMs: 0, inputHash: null, outputHash: null,
      policyDigest: null,
    },
    { seq: 1, prevHash: "" },
  );
  assert.equal(
    chain.canonicalReceipt(e),
    '{"prev_hash":"","seq":1,"tenant_id":"u1","trace_id":"req_1","timestamp":"2026-12-18T10:00:00.12Z",' +
      '"actor":"a\\u003cb\\u003e\\u0026c\\u2028","action":"x","resource":{"mode":"live","policy_name":"p","rule":"engine"},' +
      '"confidence_score":0.9,"provider_signal_present":false,"actor_verified":false,"decision":"allowed","reason":"",' +
      '"downgraded_scope":"","latency_ms":0,"input_hash":"","output_hash":"","policy_digest":"","origin":"caller"}',
  );
  assert.equal(chain.goTimestamp(new Date("2026-12-18T10:00:00.000Z")), "2026-12-18T10:00:00Z");
  assert.equal(chain.goTimestamp(new Date("2026-12-18T10:00:00.007Z")), "2026-12-18T10:00:00.007Z");
});

await test("values are normalized to what the columns store", () => {
  assert.equal(chain.storedConfidence(0.87654), 0.877);
  assert.equal(Object.is(chain.storedConfidence(-0), 0), true);
  assert.equal(chain.storedConfidence(Number.NaN), 0);
  assert.equal(chain.storedText("a\u0000b\uD800c\uD83D\uDE00"), "a\uFFFDb\uFFFDc\uD83D\uDE00");
});

// ─── Tamper detection ────────────────────────────────────────────────────────

await test("an untouched signed chain verifies", () => {
  const rep = chain.verifyHostedLog(roundTrip(buildChain(8, KEY_A.privateKey, { kid: kidA })), jwksOf(KEY_A), { highWater: 8 });
  assert.equal(rep.verified, true, JSON.stringify(rep));
});

await test("an edited event fails its signature, and only it", () => {
  const events = roundTrip(buildChain(6, KEY_A.privateKey, { kid: kidA }));
  events[2].decision = "allowed" === events[2].decision ? "denied" : "allowed";
  const rep = chain.verifyHostedLog(events, jwksOf(KEY_A));
  assert.equal(rep.verified, false);
  // The edited event's own signature fails, and its hash changed, so the
  // next event's link no longer matches.
  assert.deepEqual(reasons(rep), [[3, "bad_signature"], [4, "broken_link"]]);
});

await test("an edited hosted-only column (resource) is caught too", () => {
  const events = roundTrip(buildChain(3, KEY_A.privateKey, { kid: kidA }));
  events[0].resource.key_id = "key_2";
  assert.deepEqual(reasons(chain.verifyHostedLog(events, jwksOf(KEY_A)))[0], [1, "bad_signature"]);
});

await test("a removed event shows as a gap and a broken link", () => {
  const events = roundTrip(buildChain(6, KEY_A.privateKey, { kid: kidA }));
  events.splice(3, 1);
  const rep = chain.verifyHostedLog(events, jwksOf(KEY_A));
  assert.equal(rep.missing, 1);
  assert.deepEqual(rep.gaps, [{ after: 3, before: 5, count: 1 }]);
  assert.deepEqual(reasons(rep), [[5, "broken_link"]]);
});

await test("a removed and renumbered event still breaks the chain", () => {
  // Someone who deletes seq 4 and renumbers the rest leaves no gap, but
  // cannot re-sign: the renumbered events fail their signatures.
  const events = roundTrip(buildChain(6, KEY_A.privateKey, { kid: kidA }));
  events.splice(3, 1);
  for (let i = 3; i < events.length; i++) events[i].seq -= 1;
  const rep = chain.verifyHostedLog(events, jwksOf(KEY_A));
  assert.equal(rep.missing, 0);
  assert.equal(rep.verified, false);
  assert.deepEqual(rep.failures[0].reasons, ["broken_link", "bad_signature"]);
});

await test("removed first events and a cut tail are reported", () => {
  const events = roundTrip(buildChain(6, KEY_A.privateKey, { kid: kidA }));
  const rep = chain.verifyHostedLog(events.slice(2, 4), jwksOf(KEY_A), { highWater: 6 });
  assert.equal(rep.head_missing, 2);
  assert.equal(rep.truncated, 2);
  assert.deepEqual(reasons(rep), [[3, "bad_genesis"]]);
  // A later segment verifies on its own given the hash it continues from.
  const seg = chain.verifyHostedLog(events.slice(2), jwksOf(KEY_A), { genesisPrevHash: events[2].prev_hash });
  assert.equal(seg.verified, true);
});

await test("reordered events are out of order and break links", () => {
  const events = roundTrip(buildChain(5, KEY_A.privateKey, { kid: kidA }));
  [events[1], events[2]] = [events[2], events[1]];
  const rep = chain.verifyHostedLog(events, jwksOf(KEY_A));
  assert.equal(rep.out_of_order.length, 1);
  assert.deepEqual(reasons(rep).map(([, r]) => r), ["broken_link", "broken_link", "broken_link"]);
});

await test("a wrong key or an unknown kid does not verify", () => {
  const events = roundTrip(buildChain(3, KEY_A.privateKey, { kid: kidA }));
  // B published under A's kid: signatures fail.
  const forged = { keys: [{ ...jwksOf(KEY_B).keys[0], kid: kidA }] };
  assert.deepEqual(reasons(chain.verifyHostedLog(events, forged)).map(([, r]) => r), ["bad_signature", "bad_signature", "bad_signature"]);
  assert.deepEqual(reasons(chain.verifyHostedLog(events, jwksOf(KEY_B))).map(([, r]) => r), ["unknown_key", "unknown_key", "unknown_key"]);
  // Re-signing an edited event with another key is caught by the kid.
  const resigned = roundTrip(buildChain(3, KEY_A.privateKey, { kid: kidA }));
  resigned[2].reason = "edited";
  resigned[2].signature = chain.signCanonical(chain.canonicalReceipt(resigned[2]), KEY_B.privateKey);
  assert.deepEqual(reasons(chain.verifyHostedLog(resigned, jwksOf(KEY_A))), [[3, "bad_signature"]]);
});

await test("a chain across a key rotation verifies with both keys published", () => {
  const first = buildChain(3, KEY_A.privateKey, { kid: kidA });
  const last = first.at(-1);
  const rest = buildChain(3, KEY_B.privateKey, {
    kid: kidB, start: 4, prevHash: chain.chainHash(chain.canonicalReceipt({ ...last, signature: undefined, kid: undefined })),
  });
  const events = roundTrip([...first, ...rest]);
  assert.equal(chain.verifyHostedLog(events, jwksOf(KEY_A, KEY_B)).verified, true);
  assert.equal(chain.verifyHostedLog(events, jwksOf(KEY_B)).verified, false, "dropping the retired key loses the old events");
});

await test("an unsigned chain still shows removal, but reports itself unsigned", () => {
  const events = roundTrip(buildChain(4, null));
  events.splice(1, 1);
  const rep = chain.verifyHostedLog(events, { keys: [] });
  assert.equal(rep.missing, 1);
  assert.ok(rep.failures.every((f) => f.reasons.includes("unsigned")));
  assert.deepEqual(rep.failures.find((f) => f.seq === 3).reasons, ["broken_link", "unsigned"]);
});

// ─── Keys ────────────────────────────────────────────────────────────────────

await test("no signing key: signing disabled, JWKS empty, nothing throws", () => {
  withEnv({}, () => {
    assert.equal(chain.auditSigner(), null);
    assert.deepEqual(chain.signingStatus(), { signing: "disabled", reason: "not_configured" });
    assert.deepEqual(chain.auditJwks(), { keys: [] });
  });
});

await test("an unusable signing key is reported, not thrown", () => {
  const small = crypto.generateKeyPairSync("rsa", { modulusLength: 1024 });
  const ed = crypto.generateKeyPairSync("ed25519");
  const err = console.error;
  const logged = [];
  console.error = (m) => logged.push(m);
  try {
    for (const bad of ["not a key", pem(small.privateKey), pem(ed.privateKey)]) {
      withEnv({ LELU_AUDIT_SIGNING_KEY: bad }, () => {
        assert.equal(chain.auditSigner(), null);
        assert.deepEqual(chain.signingStatus(), { signing: "disabled", reason: "invalid_key" });
      });
    }
  } finally {
    console.error = err;
  }
  assert.equal(logged.length, 3);
});

await test("the signing key loads from PEM, escaped PEM or base64; JWKS lists current and retired keys", () => {
  const p = pem(KEY_A.privateKey);
  for (const v of [p, p.replace(/\n/g, "\\n"), Buffer.from(p).toString("base64")]) {
    withEnv({ LELU_AUDIT_SIGNING_KEY: v }, () => {
      assert.deepEqual(chain.signingStatus(), { signing: "enabled", kid: kidA });
    });
  }
  withEnv({ LELU_AUDIT_SIGNING_KEY: p, LELU_AUDIT_RETIRED_PUBLIC_KEYS: pubPem(KEY_B.publicKey) + pubPem(KEY_A.publicKey) }, () => {
    const jwks = chain.auditJwks();
    assert.deepEqual(jwks.keys.map((k) => k.kid), [kidA, kidB]);
    assert.ok(jwks.keys.every((k) => k.kty === "RSA" && k.alg === "RS256" && k.n && k.e));
    assert.match(kidA, /^[A-Za-z0-9_-]{11}$/);
  });
});

// ─── Real SQL on PGlite ──────────────────────────────────────────────────────

const PGLITE = process.env.PGLITE;
const LELU_CLI = process.env.LELU_CLI;

function cliVerify(events, jwks, args = []) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "lelu-audit-"));
  try {
    fs.writeFileSync(path.join(dir, "log.jsonl"), events.map((e) => JSON.stringify(e)).join("\n") + "\n");
    fs.writeFileSync(path.join(dir, "jwks.json"), JSON.stringify(jwks));
    try {
      const out = execFileSync(LELU_CLI, ["audit", "verify", path.join(dir, "log.jsonl"), "--jwks", path.join(dir, "jwks.json"), "--json", ...args], { encoding: "utf8" });
      return { code: 0, report: JSON.parse(out) };
    } catch (e) {
      if (e.status !== 1) throw new Error(`lelu-cli exited ${e.status}: ${e.stderr}`);
      return { code: 1, report: JSON.parse(e.stdout) };
    }
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
}

if (LELU_CLI) {
  await test("lelu-cli audit verify accepts an untouched hosted chain and catches edits, removals, reordering and a wrong key", () => {
    const good = roundTrip(buildChain(8, KEY_A.privateKey, { kid: kidA }));
    const ok = cliVerify(good, jwksOf(KEY_A), ["--high-water", "8"]);
    assert.equal(ok.code, 0, JSON.stringify(ok.report));
    assert.equal(ok.report.verified, true);

    const edited = roundTrip(good);
    edited[4].reason = "nothing to see";
    assert.equal(cliVerify(edited, jwksOf(KEY_A)).code, 1);

    const removed = roundTrip(good);
    removed.splice(5, 1);
    const r = cliVerify(removed, jwksOf(KEY_A));
    assert.equal(r.code, 1);
    assert.equal(r.report.missing, 1);

    const reordered = roundTrip(good);
    [reordered[1], reordered[2]] = [reordered[2], reordered[1]];
    assert.equal(cliVerify(reordered, jwksOf(KEY_A)).code, 1);

    assert.equal(cliVerify(good, { keys: [{ ...jwksOf(KEY_B).keys[0], kid: kidA }] }).code, 1);
    assert.equal(cliVerify(good.slice(0, 6), jwksOf(KEY_A), ["--high-water", "8"]).code, 1, "cut tail");
  });
} else {
  skip("lelu-cli audit verify on hosted chains", "set LELU_CLI to a built lelu-cli");
}

if (PGLITE) {
  const { PGlite } = await import(pathToFileURL(path.join(PGLITE, "dist/index.js")).href);
  const pg = new PGlite();

  // A postgres.js-shaped client over PGlite: tagged template and begin().
  // (postgres.js returns BIGINT and NUMERIC as strings; the code under test
  // converts with Number() either way.)
  const norm = (rows) =>
    rows.map((r) => Object.fromEntries(Object.entries(r).map(([k, v]) => [k, typeof v === "bigint" ? String(v) : v])));
  const tagFor = (q) => (strings, ...values) => {
    let text = strings[0];
    values.forEach((_, i) => (text += `$${i + 1}${strings[i + 1]}`));
    return q.query(text, values).then((r) => norm(r.rows));
  };
  const sql = tagFor(pg);
  sql.begin = (fn) => pg.transaction((tx) => fn(tagFor(tx)));
  const fakePostgres = () => sql;

  // Legacy table and rows, as a database looks before this change.
  await pg.exec(`
    CREATE TABLE lelu_users (id TEXT PRIMARY KEY, name TEXT NOT NULL, email TEXT UNIQUE NOT NULL, password_hash TEXT,
      email_verified BOOLEAN NOT NULL DEFAULT FALSE, created_at TIMESTAMPTZ NOT NULL DEFAULT NOW());
    INSERT INTO lelu_users (id, name, email) VALUES ('u1', 'One', 'one@example.test'), ('u2', 'Two', 'two@example.test');
    CREATE TABLE lelu_audit_events (id BIGSERIAL PRIMARY KEY, trace_id TEXT NOT NULL DEFAULT '',
      user_id TEXT REFERENCES lelu_users(id) ON DELETE SET NULL, key_id TEXT, actor TEXT NOT NULL, action TEXT NOT NULL,
      decision TEXT NOT NULL CHECK (decision IN ('allowed', 'denied', 'human_review', 'compute')),
      reason TEXT NOT NULL DEFAULT '', rule TEXT NOT NULL DEFAULT '', policy_name TEXT,
      confidence NUMERIC(4,3) NOT NULL DEFAULT 1.0, latency_ms INTEGER NOT NULL DEFAULT 0, mode TEXT NOT NULL DEFAULT 'live',
      input_hash TEXT, output_hash TEXT, policy_digest TEXT, created_at TIMESTAMPTZ NOT NULL DEFAULT NOW());
    INSERT INTO lelu_audit_events (user_id, actor, action, decision) VALUES ('u1', 'old', 'legacy_a', 'allowed'), ('u1', 'old', 'legacy_b', 'denied');
  `);

  globalThis.__chainTestPostgres = fakePostgres;
  process.env.DATABASE_URL = "postgres://pglite";
  const dbSrc = read("../lib/db.ts").replace('import postgres from "postgres";', "const postgres = globalThis.__chainTestPostgres;");
  const dbUrl = dataUrl(transpile(dbSrc));
  const auditJs = transpile(read("../lib/audit.ts"))
    .replace(/from "\.\/db"/, `from "${dbUrl}"`)
    .replace(/from "\.\/audit-chain"/, `from "${chainUrl}"`);
  const audit = await import(dataUrl(auditJs));

  const event = (userId, i, over = {}) => ({
    traceId: `req_${userId}_${i}`, userId, keyId: "key_1", actor: `agent-${i % 3}`, action: "refund_payment",
    decision: i % 5 ? "allowed" : "denied", reason: `r${i} <&>`, rule: "engine", confidence: 0.91234, latencyMs: i,
    mode: userId ? "live" : "sandbox", inputHash: "cd".repeat(32), outputHash: "ef".repeat(32),
    ...(i % 2 ? { providerSignalPresent: true, trustTier: "high", confidenceSource: "logprobs" } : { confidenceSource: "consistency" }), ...over,
  });
  const exportChain = async (chainId) => {
    const head = await audit.getAuditChainHead(chainId);
    const rows = await audit.listChainEvents({ chainId, afterSeq: 0, upToSeq: head?.seq ?? 0, limit: 5000 });
    return { head, lines: rows.map((r) => JSON.parse(JSON.stringify(audit.toReceiptEvent(r)))) };
  };

  process.env.LELU_AUDIT_SIGNING_KEY = pem(KEY_A.privateKey);
  chain.resetAuditSignerCache();

  await test("PGlite: the migration keeps legacy rows outside the chain", async () => {
    await audit.logAuditEvent(event("u1", 0));
    const rows = await sql`SELECT action, chain_id, seq, prev_hash FROM lelu_audit_events WHERE user_id = 'u1' ORDER BY id`;
    assert.deepEqual(rows.map((r) => [r.action, r.chain_id, r.seq === null ? null : Number(r.seq)]), [["legacy_a", null, null], ["legacy_b", null, null], ["refund_payment", "u1", 1]]);
    assert.equal(rows[2].prev_hash, "", "the chain starts at seq 1 from genesis");
    const page = await audit.listAuditEvents({ userId: "u1", limit: 10 });
    assert.equal(page.length, 3);
    assert.equal(page.find((e) => e.action === "legacy_a").seq, null);
  });

  await test("PGlite: appends started at once number each account's chain without gaps or forks", async () => {
    const jobs = [];
    for (let i = 1; i <= 60; i++) jobs.push(audit.appendAuditEvent(sql, event(i % 3 === 0 ? "u2" : "u1", i)));
    for (let i = 1; i <= 10; i++) jobs.push(audit.appendAuditEvent(sql, event(null, i)));
    const results = await Promise.all(jobs);
    assert.equal(results.length, 70);
    for (const [chainId, count] of [["u1", 41], ["u2", 20], ["sandbox", 10]]) {
      const { head, lines } = await exportChain(chainId);
      assert.equal(head.seq, count, chainId);
      assert.deepEqual(lines.map((e) => e.seq), Array.from({ length: count }, (_, i) => i + 1), chainId);
      const rep = chain.verifyHostedLog(lines, chain.auditJwks(), { highWater: head.seq });
      assert.equal(rep.verified, true, `${chainId}: ${JSON.stringify(rep)}`);
      assert.equal(lines.at(-1).prev_hash !== "", true);
      assert.ok(lines.every((e) => e.tenant_id === chainId && e.kid === kidA));
      if (LELU_CLI) assert.equal(cliVerify(lines, chain.auditJwks(), ["--high-water", String(head.seq)]).code, 0, chainId);
    }
  });

  await test("PGlite: the API rows carry seq, prev_hash, hash, signature and kid; next_cursor paging still works", async () => {
    const all = [];
    let cursor = 0;
    for (;;) {
      const events = await audit.listAuditEvents({ userId: "u1", limit: 7, beforeId: cursor || null });
      all.push(...events);
      cursor = audit.auditNextCursor(events, 7);
      if (!cursor) break;
    }
    assert.equal(all.length, 43, "41 chained + 2 legacy, no repeats");
    assert.equal(new Set(all.map((e) => String(e.id))).size, 43);
    const chained = all.filter((e) => e.seq !== null);
    assert.ok(chained.every((e) => typeof e.seq === "number" && e.hash && e.signature && e.kid === kidA && typeof e.prev_hash === "string"));
  });

  await test("PGlite: an edited or deleted row in the database is caught in the next export", async () => {
    await sql`UPDATE lelu_audit_events SET reason = 'edited' WHERE chain_id = 'u2' AND seq = 5`;
    await sql`UPDATE lelu_audit_events SET confidence = 0.1 WHERE chain_id = 'u2' AND seq = 8`;
    await sql`DELETE FROM lelu_audit_events WHERE chain_id = 'u2' AND seq = 12`;
    const { head, lines } = await exportChain("u2");
    const rep = chain.verifyHostedLog(lines, chain.auditJwks(), { highWater: head.seq });
    assert.equal(rep.verified, false);
    assert.deepEqual(reasons(rep), [[5, "bad_signature"], [6, "broken_link"], [8, "bad_signature"], [9, "broken_link"], [13, "broken_link"]]);
    assert.equal(rep.missing, 1);
    if (LELU_CLI) {
      const cli = cliVerify(lines, chain.auditJwks(), ["--high-water", String(head.seq)]);
      assert.equal(cli.code, 1);
      assert.equal(cli.report.missing, 1);
      assert.deepEqual(cli.report.failures.map((f) => f.seq), [5, 6, 8, 9, 13]);
    }
  });

  await test("PGlite: without a signing key events are chained, unsigned, and say so", async () => {
    delete process.env.LELU_AUDIT_SIGNING_KEY;
    chain.resetAuditSignerCache();
    await audit.appendAuditEvent(sql, event("u1", 99));
    const [row] = await sql`SELECT seq, signature, kid, prev_hash FROM lelu_audit_events WHERE trace_id = 'req_u1_99'`;
    assert.equal(Number(row.seq), 42);
    assert.equal(row.signature, null);
    assert.equal(row.kid, null);
    assert.ok(row.prev_hash);
    assert.deepEqual(chain.signingStatus(), { signing: "disabled", reason: "not_configured" });
  });

  await test("PGlite: a failed append uses no number", async () => {
    await assert.rejects(audit.appendAuditEvent(sql, event("u1", 100, { decision: "bogus" })));
    await audit.appendAuditEvent(sql, event("u1", 101));
    const { lines } = await exportChain("u1");
    assert.deepEqual(lines.slice(-2).map((e) => [e.seq, e.trace_id]), [[42, "req_u1_99"], [43, "req_u1_101"]]);
    assert.equal(chain.verifyHostedLog(lines, jwksOf(KEY_A)).missing, 0);
  });
} else {
  skip("PGlite: migration, appends and export on real Postgres SQL", "set PGLITE to an installed @electric-sql/pglite");
}

console.log(`\n${passed} passed, ${skipped} skipped${process.exitCode ? ", some FAILED" : ""}`);
