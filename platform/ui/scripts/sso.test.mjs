// Tests for lib/sso.ts (OpenID Connect sign-in for the dashboard) against an
// in-process fake OpenID provider: discovery, JWKS and a token endpoint that
// checks PKCE, with ID tokens signed by a key generated here.
// Run: node scripts/sso.test.mjs   (or: npm run test:sso)
// The module is TypeScript, so it is transpiled in memory with the repo's own
// `typescript` dependency, like the other script tests.
import assert from "node:assert/strict";
import crypto from "node:crypto";
import fs from "node:fs";
import http from "node:http";
import ts from "typescript";

const load = async (file) => {
  const src = fs.readFileSync(new URL(file, import.meta.url), "utf8");
  const js = ts.transpileModule(src, { compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 } }).outputText;
  return import("data:text/javascript;base64," + Buffer.from(js).toString("base64"));
};
const m = await load("../lib/sso.ts");

let passed = 0;
const test = async (name, fn) => {
  try { await fn(); passed++; console.log("PASS  " + name); }
  catch (e) { console.error("FAIL  " + name + "\n      " + (e && e.message || e)); process.exitCode = 1; }
};

// ── fake provider ────────────────────────────────────────────────────────────

const rsa = crypto.generateKeyPairSync("rsa", { modulusLength: 2048 });
const ec = crypto.generateKeyPairSync("ec", { namedCurve: "P-256" });
const other = crypto.generateKeyPairSync("rsa", { modulusLength: 2048 });
const jwk = (k, kid, alg) => ({ ...k.publicKey.export({ format: "jwk" }), kid, alg, use: "sig" });

const b64 = (o) => Buffer.from(JSON.stringify(o)).toString("base64url");
function sign(claims, { alg = "RS256", kid = "k1", key = rsa.privateKey, header = {} } = {}) {
  const h = b64({ alg, kid, typ: "JWT", ...header });
  const p = b64(claims);
  const input = `${h}.${p}`;
  let sig;
  if (alg === "none") sig = Buffer.alloc(0);
  else if (alg.startsWith("HS")) sig = crypto.createHmac("sha256", "client-secret").update(input).digest();
  else if (alg.startsWith("ES")) sig = crypto.sign("sha256", Buffer.from(input), { key, dsaEncoding: "ieee-p1363" });
  else sig = crypto.sign("sha256", Buffer.from(input), key);
  return `${input}.${sig.toString("base64url")}`;
}

const provider = {
  keys: [jwk(rsa, "k1", "RS256"), jwk(ec, "e1", "ES256")],
  jwksHits: 0,
  // code → { claims, challenge }
  codes: new Map(),
  lastTokenRequest: null,
  discoveryIssuer: null,
};

const server = http.createServer(async (req, res) => {
  const url = new URL(req.url, "http://localhost");
  const send = (status, body) => { res.writeHead(status, { "Content-Type": "application/json" }); res.end(JSON.stringify(body)); };
  if (url.pathname === "/.well-known/openid-configuration") {
    return send(200, {
      issuer: provider.discoveryIssuer ?? ISSUER,
      authorization_endpoint: ISSUER + "/authorize",
      token_endpoint: ISSUER + "/token",
      jwks_uri: ISSUER + "/jwks",
      end_session_endpoint: ISSUER + "/logout",
      id_token_signing_alg_values_supported: ["RS256", "ES256"],
    });
  }
  if (url.pathname === "/jwks") { provider.jwksHits++; return send(200, { keys: provider.keys }); }
  if (url.pathname === "/token" && req.method === "POST") {
    let body = "";
    for await (const chunk of req) body += chunk;
    const form = new URLSearchParams(body);
    provider.lastTokenRequest = { form, auth: req.headers.authorization ?? null };
    const entry = provider.codes.get(form.get("code"));
    if (!entry) return send(400, { error: "invalid_grant", error_description: "secret-ish detail" });
    provider.codes.delete(form.get("code"));
    // PKCE: the verifier must hash to the challenge sent with the authorize request.
    const challenge = crypto.createHash("sha256").update(form.get("code_verifier") ?? "").digest("base64url");
    if (challenge !== entry.challenge) return send(400, { error: "invalid_grant" });
    return send(200, { access_token: "at", token_type: "Bearer", id_token: entry.idToken });
  }
  send(404, {});
});
await new Promise((r) => server.listen(0, "127.0.0.1", r));
const ISSUER = `http://localhost:${server.address().port}`;

const env = (over = {}) => ({
  LELU_SSO_ISSUER: ISSUER,
  LELU_SSO_CLIENT_ID: "lelu-dashboard",
  LELU_SSO_CLIENT_SECRET: "client-secret",
  LELU_SSO_GROUP_ROLES: "lelu-admins:admin,lelu-reviewers:reviewer",
  ...over,
});
const cfgOf = (over) => m.ssoConfigFromEnv(env(over));
const now = Math.floor(Date.now() / 1000);
const claimsFor = (flow, over = {}) => ({
  iss: ISSUER, sub: "user-123", aud: "lelu-dashboard", iat: now, exp: now + 300,
  nonce: flow.nonce, email: "Ada@Acme.example", email_verified: true, name: "Ada", groups: ["lelu-reviewers"], ...over,
});

/** Runs the whole flow the routes run: start → IdP → callback → verified claims. */
async function signIn(cfg, { claims = (f) => claimsFor(f), tamperVerifier = false } = {}) {
  m.clearSsoCaches();
  const meta = await m.discover(cfg.issuer);
  const flow = m.newFlowState("/dashboard");
  const sealed = m.sealFlowState(flow, "jwt-secret");
  const authorize = new URL(m.buildAuthorizeUrl(meta, cfg, flow, "https://app.example/api/auth/sso/callback"));
  const code = crypto.randomBytes(8).toString("hex");
  provider.codes.set(code, { challenge: authorize.searchParams.get("code_challenge"), idToken: sign(claims(flow)) });
  // Callback side.
  const opened = m.openFlowState(sealed, "jwt-secret");
  assert.ok(opened && m.stateMatches(opened, authorize.searchParams.get("state")));
  const idToken = await m.exchangeCode(meta, cfg, code, tamperVerifier ? "wrong-verifier" : opened.verifier, "https://app.example/api/auth/sso/callback");
  return m.verifyIdToken(idToken, meta, cfg, opened.nonce);
}

// ── configuration ────────────────────────────────────────────────────────────

await test("no issuer means SSO is off", () => {
  assert.equal(m.ssoConfigFromEnv({}), null);
});
await test("bad settings fail loudly instead of loosening access", () => {
  assert.throws(() => m.ssoConfigFromEnv(env({ LELU_SSO_ISSUER: "http://idp.example" })), m.SsoConfigError);
  assert.throws(() => m.ssoConfigFromEnv(env({ LELU_SSO_CLIENT_ID: "" })), m.SsoConfigError);
  assert.throws(() => m.ssoConfigFromEnv(env({ LELU_SSO_GROUP_ROLES: "admins:owner" })), m.SsoConfigError);
  assert.throws(() => m.ssoConfigFromEnv(env({ LELU_SSO_GROUP_ROLES: "nocolon" })), m.SsoConfigError);
  assert.throws(() => m.ssoConfigFromEnv(env({ LELU_SSO_JIT: "maybe" })), m.SsoConfigError);
  assert.throws(() => m.ssoConfigFromEnv(env({ LELU_SSO_REQUIRED: "true" })), /ALLOWED_DOMAINS/);
  assert.throws(() => m.ssoConfigFromEnv(env({ LELU_SSO_CLOCK_SKEW_SECONDS: "-5" })), m.SsoConfigError);
});
await test("group:role parsing: the last colon splits, entries are comma-separated", () => {
  assert.equal(m.parseGroupRoles("team:lelu:admin").get("team:lelu"), "admin");
  const roles = m.parseGroupRoles(" lelu-admins:Admin , lelu-reviewers:reviewer ");
  assert.equal(roles.get("lelu-admins"), "admin");
  assert.equal(roles.get("lelu-reviewers"), "reviewer");
  // A group name containing a comma (an LDAP DN) can't be written here; the
  // half before the comma is rejected rather than silently mis-mapped.
  assert.throws(() => m.parseGroupRoles("cn=admins,ou=x:admin"), /is not group:role/);
});

// ── the flow ─────────────────────────────────────────────────────────────────

await test("success: PKCE S256, state, nonce and a verified ID token", async () => {
  const cfg = cfgOf();
  const claims = await signIn(cfg);
  assert.equal(claims.sub, "user-123");
  const sent = provider.lastTokenRequest.form;
  assert.equal(sent.get("grant_type"), "authorization_code");
  assert.equal(sent.get("client_secret"), "client-secret"); // client_secret_post by default
  assert.ok(sent.get("code_verifier"));
});
await test("the authorize URL carries an S256 challenge, never the verifier", async () => {
  m.clearSsoCaches();
  const cfg = cfgOf();
  const meta = await m.discover(cfg.issuer);
  const flow = m.newFlowState("/x");
  const u = new URL(m.buildAuthorizeUrl(meta, cfg, flow, "https://app.example/cb"));
  assert.equal(u.searchParams.get("code_challenge_method"), "S256");
  assert.equal(u.searchParams.get("code_challenge"), m.pkceChallenge(flow.verifier));
  assert.ok(!u.toString().includes(flow.verifier));
  assert.equal(u.searchParams.get("nonce"), flow.nonce);
});
await test("a wrong PKCE verifier is refused by the token endpoint", async () => {
  await assert.rejects(signIn(cfgOf(), { tamperVerifier: true }), /token exchange failed \(400, invalid_grant\)/);
});
await test("a failed token exchange never echoes the provider's error description", async () => {
  m.clearSsoCaches();
  const cfg = cfgOf();
  const meta = await m.discover(cfg.issuer);
  await assert.rejects(m.exchangeCode(meta, cfg, "unknown", "v", "https://x/cb"), (e) => !e.message.includes("secret-ish"));
});
await test("client_secret_basic puts the credentials in the Authorization header", async () => {
  await signIn(cfgOf({ LELU_SSO_TOKEN_AUTH: "client_secret_basic" }));
  assert.match(provider.lastTokenRequest.auth, /^Basic /);
  assert.equal(provider.lastTokenRequest.form.get("client_secret"), null);
});

// ── state ────────────────────────────────────────────────────────────────────

await test("bad state: a different state value is refused", () => {
  const flow = m.newFlowState("/x");
  assert.equal(m.stateMatches(flow, "attacker"), false);
  assert.equal(m.stateMatches(flow, null), false);
  assert.equal(m.stateMatches(flow, flow.state), true);
});
await test("bad state: a tampered or foreign flow cookie is refused", () => {
  const flow = m.newFlowState("/x");
  const sealed = m.sealFlowState(flow, "jwt-secret");
  assert.equal(m.openFlowState(sealed, "other-secret"), null);
  const [body, mac] = sealed.split(".");
  const evil = Buffer.from(JSON.stringify({ ...flow, next: "//evil.example" })).toString("base64url");
  assert.equal(m.openFlowState(`${evil}.${mac}`, "jwt-secret"), null);
  assert.equal(m.openFlowState(undefined, "jwt-secret"), null);
  assert.deepEqual(m.openFlowState(`${body}.${mac}`, "jwt-secret"), flow);
});
await test("an expired flow cookie is refused", () => {
  const flow = m.newFlowState("/x", Date.now() - 11 * 60 * 1000);
  assert.equal(m.openFlowState(m.sealFlowState(flow, "s"), "s"), null);
});

// ── ID token checks ──────────────────────────────────────────────────────────

await test("bad nonce is refused", async () => {
  await assert.rejects(signIn(cfgOf(), { claims: (f) => claimsFor(f, { nonce: "replayed" }) }), /nonce/);
  await assert.rejects(signIn(cfgOf(), { claims: (f) => { const c = claimsFor(f); delete c.nonce; return c; } }), /nonce/);
});
await test("wrong audience is refused", async () => {
  await assert.rejects(signIn(cfgOf(), { claims: (f) => claimsFor(f, { aud: "someone-else" }) }), /audience/);
});
await test("several audiences need azp to be this client", async () => {
  await assert.rejects(signIn(cfgOf(), { claims: (f) => claimsFor(f, { aud: ["lelu-dashboard", "api"] }) }), /azp/);
  const ok = await signIn(cfgOf(), { claims: (f) => claimsFor(f, { aud: ["lelu-dashboard", "api"], azp: "lelu-dashboard" }) });
  assert.equal(ok.sub, "user-123");
});
await test("wrong issuer is refused", async () => {
  await assert.rejects(signIn(cfgOf(), { claims: (f) => claimsFor(f, { iss: "https://evil.example" }) }), /issuer/);
});
await test("expired token is refused, within the clock skew it is accepted", async () => {
  await assert.rejects(signIn(cfgOf(), { claims: (f) => claimsFor(f, { exp: now - 120 }) }), /expired/);
  const ok = await signIn(cfgOf(), { claims: (f) => claimsFor(f, { exp: now - 30 }) }); // default skew 60s
  assert.equal(ok.sub, "user-123");
  await assert.rejects(signIn(cfgOf({ LELU_SSO_CLOCK_SKEW_SECONDS: "0" }), { claims: (f) => claimsFor(f, { exp: now - 30 }) }), /expired/);
});
await test("a token issued in the future or not yet valid is refused", async () => {
  await assert.rejects(signIn(cfgOf(), { claims: (f) => claimsFor(f, { iat: now + 600 }) }), /future/);
  await assert.rejects(signIn(cfgOf(), { claims: (f) => claimsFor(f, { nbf: now + 600 }) }), /not valid yet/);
});
await test("alg none, HS256 and an unknown key are refused", async () => {
  m.clearSsoCaches();
  const cfg = cfgOf();
  const meta = await m.discover(cfg.issuer);
  const flow = m.newFlowState("/x");
  const c = claimsFor(flow);
  await assert.rejects(m.verifyIdToken(sign(c, { alg: "none" }), meta, cfg, flow.nonce), /algorithm/);
  await assert.rejects(m.verifyIdToken(sign(c, { alg: "HS256" }), meta, cfg, flow.nonce), /algorithm/);
  await assert.rejects(m.verifyIdToken(sign(c, { kid: "k1", key: other.privateKey }), meta, cfg, flow.nonce), /signature/);
  await assert.rejects(m.verifyIdToken(sign(c, { kid: "nope" }), meta, cfg, flow.nonce), /no matching signing key/);
});
await test("ES256 tokens verify", async () => {
  m.clearSsoCaches();
  const cfg = cfgOf();
  const meta = await m.discover(cfg.issuer);
  const flow = m.newFlowState("/x");
  const t = sign(claimsFor(flow), { alg: "ES256", kid: "e1", key: ec.privateKey });
  assert.equal((await m.verifyIdToken(t, meta, cfg, flow.nonce)).sub, "user-123");
});
await test("a rotated key is picked up by refetching the JWKS", async () => {
  m.clearSsoCaches();
  const cfg = cfgOf();
  const meta = await m.discover(cfg.issuer);
  const flow = m.newFlowState("/x");
  await m.verifyIdToken(sign(claimsFor(flow)), meta, cfg, flow.nonce); // caches k1 only
  const rotated = crypto.generateKeyPairSync("rsa", { modulusLength: 2048 });
  provider.keys = [...provider.keys, jwk(rotated, "k2", "RS256")];
  // The first refetch on an unknown kid is allowed once the cache is a minute old:
  // simulate by clearing (a fresh cache entry would rate-limit the refetch).
  m.clearSsoCaches();
  const meta2 = await m.discover(cfg.issuer);
  const t = sign(claimsFor(flow), { kid: "k2", key: rotated.privateKey });
  assert.equal((await m.verifyIdToken(t, meta2, cfg, flow.nonce)).sub, "user-123");
});
await test("discovery for a different issuer is refused (mix-up)", async () => {
  m.clearSsoCaches();
  provider.discoveryIssuer = "https://other-idp.example";
  try { await assert.rejects(m.discover(ISSUER), /does not match/); }
  finally { provider.discoveryIssuer = null; }
});

// ── claims → identity and role ───────────────────────────────────────────────

await test("group→role mapping: the highest mapped role wins", async () => {
  const cfg = cfgOf();
  const claims = await signIn(cfg, { claims: (f) => claimsFor(f, { groups: ["staff", "lelu-reviewers", "lelu-admins"] }) });
  const r = m.identityFromClaims(claims, cfg);
  assert.equal(r.ok, true);
  assert.equal(r.identity.role, "admin");
  assert.equal(r.identity.email, "ada@acme.example");
  assert.equal(r.identity.issuer, ISSUER);
  assert.equal(r.identity.subject, "user-123");
});
await test("unmapped groups get the default role; default none refuses", async () => {
  const claims = await signIn(cfgOf(), { claims: (f) => claimsFor(f, { groups: ["staff"] }) });
  assert.equal(m.identityFromClaims(claims, cfgOf()).identity.role, "member");
  assert.deepEqual(m.identityFromClaims(claims, cfgOf({ LELU_SSO_DEFAULT_ROLE: "none" })), { ok: false, reason: "no_role" });
});
await test("a different groups claim (app roles) can be used", async () => {
  const cfg = cfgOf({ LELU_SSO_GROUPS_CLAIM: "roles" });
  const claims = await signIn(cfg, { claims: (f) => claimsFor(f, { groups: [], roles: ["lelu-admins"] }) });
  assert.equal(m.identityFromClaims(claims, cfg).identity.role, "admin");
});
await test("domain allowlist: other domains are refused, listed domains are trusted", async () => {
  const cfg = cfgOf({ LELU_SSO_ALLOWED_DOMAINS: "acme.example" });
  const claims = await signIn(cfg, { claims: (f) => claimsFor(f, { email_verified: undefined }) });
  const ok = m.identityFromClaims(claims, cfg);
  assert.equal(ok.identity.emailTrusted, true); // Entra sends no email_verified
  const other = await signIn(cfg, { claims: (f) => claimsFor(f, { email: "eve@evil.example" }) });
  assert.deepEqual(m.identityFromClaims(other, cfg), { ok: false, reason: "domain_not_allowed" });
});
await test("without an allowlist the email must be verified to be trusted", async () => {
  const claims = await signIn(cfgOf(), { claims: (f) => claimsFor(f, { email_verified: false }) });
  assert.equal(m.identityFromClaims(claims, cfgOf()).identity.emailTrusted, false);
  const noEmail = await signIn(cfgOf(), { claims: (f) => claimsFor(f, { email: undefined }) });
  assert.deepEqual(m.identityFromClaims(noEmail, cfgOf()), { ok: false, reason: "no_email" });
});

// ── provisioning and SSO-required ────────────────────────────────────────────

const d = (o) => m.decideSsoLink({ alreadyLinked: false, emailTrusted: true, existingUser: false, jit: true, ...o });
await test("an identity already linked signs in to its user", () => {
  assert.deepEqual(d({ alreadyLinked: true, emailTrusted: false, jit: false }), { kind: "use-linked" });
});
await test("an untrusted email never links to or creates an account", () => {
  assert.deepEqual(d({ emailTrusted: false, existingUser: true }), { kind: "reject-untrusted-email" });
  assert.deepEqual(d({ emailTrusted: false }), { kind: "reject-untrusted-email" });
});
await test("a trusted email links to the existing account", () => {
  assert.deepEqual(d({ existingUser: true, jit: false }), { kind: "link-existing" });
});
await test("JIT on creates the account; JIT off refuses an unknown user", () => {
  assert.deepEqual(d({}), { kind: "create" });
  assert.deepEqual(d({ jit: false }), { kind: "reject-not-provisioned" });
  assert.equal(m.ssoConfigFromEnv(env({ LELU_SSO_JIT: "false" })).jit, false);
});
await test("SSO-required applies to the listed domains only", () => {
  const cfg = cfgOf({ LELU_SSO_ALLOWED_DOMAINS: "acme.example, @corp.example", LELU_SSO_REQUIRED: "true" });
  assert.equal(m.ssoRequiredFor("ada@acme.example", cfg), true);
  assert.equal(m.ssoRequiredFor(" Bob@CORP.example ", cfg), true);
  assert.equal(m.ssoRequiredFor("someone@gmail.com", cfg), false);
  assert.equal(m.ssoRequiredFor("ada@acme.example", cfgOf({ LELU_SSO_ALLOWED_DOMAINS: "acme.example" })), false);
  assert.equal(m.ssoRequiredFor("ada@acme.example", null), false);
});
await test("IdP logout URL only when enabled and advertised", async () => {
  m.clearSsoCaches();
  const meta = await m.discover(ISSUER);
  assert.equal(m.endSessionUrl(meta, cfgOf(), "https://app.example/login"), null);
  const u = new URL(m.endSessionUrl(meta, cfgOf({ LELU_SSO_IDP_LOGOUT: "true" }), "https://app.example/login"));
  assert.equal(u.searchParams.get("client_id"), "lelu-dashboard");
  assert.equal(u.searchParams.get("post_logout_redirect_uri"), "https://app.example/login");
});

// ── fail closed when SSO settings can't be loaded (ssoSignInGate) ──
const gate = (email, over) => m.ssoSignInGate(email, env(over)).kind;
const REQ = { LELU_SSO_REQUIRED: "true", LELU_SSO_ALLOWED_DOMAINS: "acme.example" };
await test("a valid config: SSO domain refused, other domains allowed", () => {
  assert.equal(gate("ada@acme.example", REQ), "sso_required");
  assert.equal(gate("ada@other.example", REQ), "allow");
  assert.equal(gate("ada@acme.example", {}), "allow");
});
await test("no SSO settings at all allows password sign-in", () => {
  assert.equal(m.ssoSignInGate("ada@acme.example", {}).kind, "allow");
});
await test("a broken config with SSO required refuses the SSO domain instead of allowing it", () => {
  // Before: the config error made ssoConfigOrNull return null, and password
  // sign-in went through for the very domain SSO was meant to own.
  assert.equal(gate("ada@acme.example", { ...REQ, LELU_SSO_CLIENT_ID: "" }), "sso_unavailable");
  assert.equal(gate("ada@acme.example", { ...REQ, LELU_SSO_ISSUER: "http://idp.example" }), "sso_unavailable");
  assert.equal(gate("ada@acme.example", { ...REQ, LELU_SSO_GROUP_ROLES: "admins:owner" }), "sso_unavailable");
});
await test("a broken config still allows domains SSO would never cover", () => {
  assert.equal(gate("ada@other.example", { ...REQ, LELU_SSO_CLIENT_ID: "" }), "allow");
});
await test("a broken config without required SSO allows password sign-in", () => {
  assert.equal(gate("ada@acme.example", { LELU_SSO_CLIENT_ID: "" }), "allow");
  assert.equal(gate("ada@acme.example", { LELU_SSO_CLIENT_ID: "", LELU_SSO_REQUIRED: "false" }), "allow");
});
await test("an unreadable LELU_SSO_REQUIRED or missing domains refuses everyone", () => {
  assert.equal(gate("ada@other.example", { LELU_SSO_REQUIRED: "yes please" }), "sso_unavailable");
  assert.equal(gate("ada@other.example", { LELU_SSO_REQUIRED: "true" }), "sso_unavailable");
});
await test("LELU_SSO_REQUIRED without an issuer refuses the SSO domain", () => {
  const e = { LELU_SSO_REQUIRED: "true", LELU_SSO_ALLOWED_DOMAINS: "acme.example" };
  assert.equal(m.ssoSignInGate("ada@acme.example", e).kind, "sso_unavailable");
  assert.equal(m.ssoSignInGate("ada@other.example", e).kind, "allow");
});

server.close();
console.log(`\n${passed} passed${process.exitCode ? ", some FAILED" : ""}`);
