// OpenID Connect single sign-on for the dashboard: authorization code flow
// with PKCE, state and nonce, ID token verification, and the mapping from
// ID token claims to a Lelu user and role.
//
// Like lib/oauth.ts this is hand-rolled on fetch() and node:crypto, with no
// auth library. It imports nothing from the rest of the app, so the tests
// (scripts/sso.test.mjs) can load it on its own. The database side (linking
// and creating users) is in lib/auth.ts; the routes are app/api/auth/sso/*.

import {
  constants as cryptoConstants,
  createHash,
  createHmac,
  createPublicKey,
  randomBytes,
  timingSafeEqual,
  verify as cryptoVerify,
  type JsonWebKey,
} from "node:crypto";

// ── Configuration ─────────────────────────────────────────────────────────────

export type SsoRole = "admin" | "reviewer" | "member";
const ROLE_RANK: Record<SsoRole, number> = { member: 1, reviewer: 2, admin: 3 };
const ROLES = Object.keys(ROLE_RANK) as SsoRole[];

export interface SsoConfig {
  issuer: string;
  clientId: string;
  /** Empty for a public client (PKCE only). */
  clientSecret: string;
  scopes: string;
  /** Claim holding the user's groups (or app roles), e.g. "groups" or "roles". */
  groupsClaim: string;
  /** Group name → role. The highest role among the user's groups wins. */
  groupRoles: Map<string, SsoRole>;
  /** Role for a user none of whose groups is mapped. null: refuse them. */
  defaultRole: SsoRole | null;
  /** Lower-case email domains this IdP is authoritative for. Empty: any. */
  allowedDomains: string[];
  /** Create a Lelu account on first sign-in. */
  jit: boolean;
  /** Refuse password, Google and GitHub sign-in for emails in allowedDomains. */
  required: boolean;
  /** Also end the IdP session on logout (RP-initiated logout). */
  idpLogout: boolean;
  /** Tolerance for exp/iat/nbf, in seconds. */
  clockSkewSeconds: number;
  /** How the client authenticates at the token endpoint. */
  tokenAuth: "client_secret_basic" | "client_secret_post";
  /** Button text on the login page. */
  label: string;
}

export class SsoConfigError extends Error {}

function parseBool(value: string | undefined, fallback: boolean): boolean {
  if (value === undefined || value.trim() === "") return fallback;
  const v = value.trim().toLowerCase();
  if (v === "true" || v === "1" || v === "yes") return true;
  if (v === "false" || v === "0" || v === "no") return false;
  throw new SsoConfigError(`expected true or false, got "${value}"`);
}

function parseRole(value: string, what: string): SsoRole {
  const v = value.trim().toLowerCase();
  if ((ROLES as string[]).includes(v)) return v as SsoRole;
  throw new SsoConfigError(`${what}: unknown role "${value}" (use admin, reviewer or member)`);
}

/** "lelu-admins:admin,lelu-reviewers:reviewer". A group name may contain ":"; the last one splits. */
export function parseGroupRoles(value: string | undefined): Map<string, SsoRole> {
  const out = new Map<string, SsoRole>();
  if (!value) return out;
  for (const entry of value.split(",")) {
    const e = entry.trim();
    if (!e) continue;
    const i = e.lastIndexOf(":");
    if (i <= 0 || i === e.length - 1) {
      throw new SsoConfigError(`LELU_SSO_GROUP_ROLES: "${e}" is not group:role`);
    }
    out.set(e.slice(0, i).trim(), parseRole(e.slice(i + 1), "LELU_SSO_GROUP_ROLES"));
  }
  return out;
}

/**
 * Reads the SSO settings. Returns null when SSO is not configured
 * (LELU_SSO_ISSUER unset). Throws SsoConfigError on a setting that is set
 * but wrong, so a typo fails loudly instead of quietly loosening access.
 */
export function ssoConfigFromEnv(env: Record<string, string | undefined> = process.env): SsoConfig | null {
  const issuer = (env.LELU_SSO_ISSUER ?? "").trim();
  if (!issuer) return null;
  if (!/^https:\/\//.test(issuer) && !/^http:\/\/(localhost|127\.0\.0\.1)(:\d+)?(\/|$)/.test(issuer)) {
    throw new SsoConfigError("LELU_SSO_ISSUER must be an https URL (http is allowed only for localhost)");
  }
  const clientId = (env.LELU_SSO_CLIENT_ID ?? "").trim();
  if (!clientId) throw new SsoConfigError("LELU_SSO_CLIENT_ID is required when LELU_SSO_ISSUER is set");

  const defaultRoleRaw = (env.LELU_SSO_DEFAULT_ROLE ?? "member").trim().toLowerCase();
  const allowedDomains = (env.LELU_SSO_ALLOWED_DOMAINS ?? "")
    .split(",")
    .map((d) => d.trim().toLowerCase().replace(/^@/, ""))
    .filter(Boolean);
  const required = parseBool(env.LELU_SSO_REQUIRED, false);
  if (required && allowedDomains.length === 0) {
    throw new SsoConfigError("LELU_SSO_REQUIRED needs LELU_SSO_ALLOWED_DOMAINS: it applies to those domains");
  }
  const skew = env.LELU_SSO_CLOCK_SKEW_SECONDS === undefined ? 60 : Number(env.LELU_SSO_CLOCK_SKEW_SECONDS);
  if (!Number.isInteger(skew) || skew < 0 || skew > 600) {
    throw new SsoConfigError("LELU_SSO_CLOCK_SKEW_SECONDS must be an integer from 0 to 600");
  }
  const tokenAuth = (env.LELU_SSO_TOKEN_AUTH ?? "client_secret_post").trim();
  if (tokenAuth !== "client_secret_post" && tokenAuth !== "client_secret_basic") {
    throw new SsoConfigError("LELU_SSO_TOKEN_AUTH must be client_secret_post or client_secret_basic");
  }

  return {
    issuer,
    clientId,
    clientSecret: env.LELU_SSO_CLIENT_SECRET ?? "",
    scopes: (env.LELU_SSO_SCOPES ?? "openid email profile").trim(),
    groupsClaim: (env.LELU_SSO_GROUPS_CLAIM ?? "groups").trim() || "groups",
    groupRoles: parseGroupRoles(env.LELU_SSO_GROUP_ROLES),
    defaultRole: defaultRoleRaw === "none" ? null : parseRole(defaultRoleRaw, "LELU_SSO_DEFAULT_ROLE"),
    allowedDomains,
    jit: parseBool(env.LELU_SSO_JIT, true),
    required,
    idpLogout: parseBool(env.LELU_SSO_IDP_LOGOUT, false),
    clockSkewSeconds: skew,
    tokenAuth,
    label: (env.LELU_SSO_LABEL ?? "").trim() || "Continue with SSO",
  };
}

function emailDomain(email: string): string {
  const at = email.lastIndexOf("@");
  return at < 0 ? "" : email.slice(at + 1).toLowerCase();
}

/** True when this email must sign in through SSO (password, Google and GitHub are refused). */
export function ssoRequiredFor(email: string, cfg: SsoConfig | null): boolean {
  return Boolean(cfg?.required && cfg.allowedDomains.includes(emailDomain(email.trim())));
}

/**
 * Whether a password (or Google/GitHub) sign-in or sign-up may go ahead for
 * this email, failing closed. A valid config decides as ssoRequiredFor does.
 * When the SSO settings are present but can't be loaded (a typo, a missing
 * client id, LELU_SSO_REQUIRED without an issuer), the answer is
 * "sso_unavailable", unless the settings that can still be read show SSO
 * would never apply to this email: LELU_SSO_REQUIRED clearly off, or
 * LELU_SSO_ALLOWED_DOMAINS listing domains that don't include it. A broken
 * config must not quietly turn "SSO required" into "password allowed".
 */
export type SsoSignInGate =
  | { kind: "allow" }
  | { kind: "sso_required" }
  | { kind: "sso_unavailable"; error: string };

export function ssoSignInGate(
  email: string,
  env: Record<string, string | undefined> = process.env,
): SsoSignInGate {
  let cfg: SsoConfig | null;
  let error: string;
  try {
    cfg = ssoConfigFromEnv(env);
    if (cfg) return ssoRequiredFor(email, cfg) ? { kind: "sso_required" } : { kind: "allow" };
    // No issuer. Fine unless SSO was asked to be required: then the issuer
    // is missing, not SSO switched off.
    error = "LELU_SSO_REQUIRED is set but LELU_SSO_ISSUER is not";
  } catch (err) {
    error = err instanceof Error ? err.message : String(err);
  }

  const requiredRaw = (env.LELU_SSO_REQUIRED ?? "").trim().toLowerCase();
  if (requiredRaw === "" || requiredRaw === "false" || requiredRaw === "0" || requiredRaw === "no") {
    return { kind: "allow" };
  }
  const domains = (env.LELU_SSO_ALLOWED_DOMAINS ?? "")
    .split(",")
    .map((d) => d.trim().toLowerCase().replace(/^@/, ""))
    .filter(Boolean);
  if (domains.length > 0 && !domains.includes(emailDomain(email.trim()))) return { kind: "allow" };
  return { kind: "sso_unavailable", error };
}

// ── Discovery and keys ────────────────────────────────────────────────────────

export interface ProviderMetadata {
  issuer: string;
  authorization_endpoint: string;
  token_endpoint: string;
  jwks_uri: string;
  end_session_endpoint?: string;
  id_token_signing_alg_values_supported?: string[];
}

const CACHE_MS = 10 * 60 * 1000;
const discoveryCache = new Map<string, { at: number; meta: ProviderMetadata }>();
const jwksCache = new Map<string, { at: number; keys: JsonWebKey[] }>();

/** Test hook: forget cached discovery documents and keys. */
export function clearSsoCaches(): void {
  discoveryCache.clear();
  jwksCache.clear();
}

async function getJson(url: string): Promise<unknown> {
  const res = await fetch(url, { headers: { Accept: "application/json" }, signal: AbortSignal.timeout(10_000) });
  if (!res.ok) throw new Error(`GET ${url} returned ${res.status}`);
  return res.json();
}

export async function discover(issuer: string): Promise<ProviderMetadata> {
  const hit = discoveryCache.get(issuer);
  if (hit && Date.now() - hit.at < CACHE_MS) return hit.meta;
  const url = issuer.replace(/\/+$/, "") + "/.well-known/openid-configuration";
  const meta = (await getJson(url)) as ProviderMetadata;
  // The document must describe the issuer we asked about, or a token from a
  // different issuer could be accepted (OpenID Connect Discovery §4.3).
  if (meta.issuer !== issuer) {
    throw new Error(`discovery issuer "${meta.issuer}" does not match LELU_SSO_ISSUER "${issuer}"`);
  }
  for (const k of ["authorization_endpoint", "token_endpoint", "jwks_uri"] as const) {
    if (typeof meta[k] !== "string" || !meta[k]) throw new Error(`discovery document has no ${k}`);
  }
  discoveryCache.set(issuer, { at: Date.now(), meta });
  return meta;
}

async function getKeys(jwksUri: string, refresh: boolean): Promise<JsonWebKey[]> {
  const hit = jwksCache.get(jwksUri);
  if (hit && !refresh && Date.now() - hit.at < CACHE_MS) return hit.keys;
  // A refresh asked for by an unknown kid is limited to once a minute, so a
  // stream of forged tokens can't make us hammer the IdP.
  if (hit && refresh && Date.now() - hit.at < 60_000) return hit.keys;
  const body = (await getJson(jwksUri)) as { keys?: JsonWebKey[] };
  const keys = Array.isArray(body.keys) ? body.keys : [];
  jwksCache.set(jwksUri, { at: Date.now(), keys });
  return keys;
}

// ── PKCE, state and nonce ────────────────────────────────────────────────────

const b64url = (buf: Buffer) => buf.toString("base64url");

export function randomToken(bytes = 32): string {
  return b64url(randomBytes(bytes));
}

export function pkceChallenge(verifier: string): string {
  return b64url(createHash("sha256").update(verifier).digest());
}

/** What the start route remembers until the callback, in a signed cookie. */
export interface SsoFlowState {
  state: string;
  nonce: string;
  verifier: string;
  next: string;
  /** Unix seconds after which the flow is refused. */
  exp: number;
}

export const SSO_STATE_COOKIE = "lelu_sso_flow";
export const SSO_STATE_TTL = 10 * 60;

export function newFlowState(next: string, now = Date.now()): SsoFlowState {
  return {
    state: randomToken(),
    nonce: randomToken(),
    verifier: randomToken(48),
    next,
    exp: Math.floor(now / 1000) + SSO_STATE_TTL,
  };
}

/** Signs the flow state so the callback only accepts what the start route set. */
export function sealFlowState(flow: SsoFlowState, secret: string): string {
  const body = b64url(Buffer.from(JSON.stringify(flow)));
  const mac = b64url(createHmac("sha256", secret).update(body).digest());
  return `${body}.${mac}`;
}

export function openFlowState(sealed: string | undefined, secret: string, now = Date.now()): SsoFlowState | null {
  if (!sealed) return null;
  const [body, mac] = sealed.split(".");
  if (!body || !mac) return null;
  const want = createHmac("sha256", secret).update(body).digest();
  const got = Buffer.from(mac, "base64url");
  if (got.length !== want.length || !timingSafeEqual(got, want)) return null;
  try {
    const flow = JSON.parse(Buffer.from(body, "base64url").toString()) as SsoFlowState;
    if (typeof flow.exp !== "number" || flow.exp < Math.floor(now / 1000)) return null;
    return flow;
  } catch {
    return null;
  }
}

function sameString(a: string, b: string): boolean {
  const x = Buffer.from(a);
  const y = Buffer.from(b);
  return x.length === y.length && timingSafeEqual(x, y);
}

/** Constant-time state comparison for the callback. */
export function stateMatches(flow: SsoFlowState, returned: string | null): boolean {
  return typeof returned === "string" && sameString(flow.state, returned);
}

export function buildAuthorizeUrl(meta: ProviderMetadata, cfg: SsoConfig, flow: SsoFlowState, redirectUri: string): string {
  const url = new URL(meta.authorization_endpoint);
  url.searchParams.set("response_type", "code");
  url.searchParams.set("client_id", cfg.clientId);
  url.searchParams.set("redirect_uri", redirectUri);
  url.searchParams.set("scope", cfg.scopes);
  url.searchParams.set("state", flow.state);
  url.searchParams.set("nonce", flow.nonce);
  url.searchParams.set("code_challenge", pkceChallenge(flow.verifier));
  url.searchParams.set("code_challenge_method", "S256");
  return url.toString();
}

// ── Token exchange ────────────────────────────────────────────────────────────

/** Exchanges the code for an ID token. Errors never include token values. */
export async function exchangeCode(
  meta: ProviderMetadata,
  cfg: SsoConfig,
  code: string,
  verifier: string,
  redirectUri: string,
): Promise<string> {
  const form = new URLSearchParams({
    grant_type: "authorization_code",
    code,
    redirect_uri: redirectUri,
    code_verifier: verifier,
  });
  const headers: Record<string, string> = {
    "Content-Type": "application/x-www-form-urlencoded",
    Accept: "application/json",
  };
  if (cfg.clientSecret && cfg.tokenAuth === "client_secret_basic") {
    const enc = (s: string) => encodeURIComponent(s);
    headers.Authorization = "Basic " + Buffer.from(`${enc(cfg.clientId)}:${enc(cfg.clientSecret)}`).toString("base64");
  } else {
    form.set("client_id", cfg.clientId);
    if (cfg.clientSecret) form.set("client_secret", cfg.clientSecret);
  }
  const res = await fetch(meta.token_endpoint, {
    method: "POST",
    headers,
    body: form,
    signal: AbortSignal.timeout(10_000),
  });
  const data = (await res.json().catch(() => ({}))) as { id_token?: string; error?: string };
  if (!res.ok || typeof data.id_token !== "string") {
    // Only the OAuth error code: the body of a failed response is not logged.
    throw new Error(`token exchange failed (${res.status}${data.error ? `, ${String(data.error).slice(0, 64)}` : ""})`);
  }
  return data.id_token;
}

// ── ID token verification ────────────────────────────────────────────────────

export type IdTokenClaims = Record<string, unknown> & {
  iss: string;
  sub: string;
  aud: string | string[];
  exp: number;
  iat?: number;
  nbf?: number;
  nonce?: string;
  azp?: string;
  email?: string;
  email_verified?: boolean | string;
  name?: string;
  preferred_username?: string;
};

export class IdTokenError extends Error {}

const ALGS: Record<string, { hash: string; kind: "rsa" | "pss" | "ec" }> = {
  RS256: { hash: "sha256", kind: "rsa" },
  RS384: { hash: "sha384", kind: "rsa" },
  RS512: { hash: "sha512", kind: "rsa" },
  PS256: { hash: "sha256", kind: "pss" },
  PS384: { hash: "sha384", kind: "pss" },
  PS512: { hash: "sha512", kind: "pss" },
  ES256: { hash: "sha256", kind: "ec" },
  ES384: { hash: "sha384", kind: "ec" },
  ES512: { hash: "sha512", kind: "ec" },
};

function pickKey(keys: JsonWebKey[], kid: string | undefined, alg: string): JsonWebKey | undefined {
  const kty = ALGS[alg]!.kind === "ec" ? "EC" : "RSA";
  const usable = keys.filter((k) => k.kty === kty && (k.use === undefined || k.use === "sig"));
  if (kid !== undefined) return usable.find((k) => (k as { kid?: string }).kid === kid);
  return usable.length === 1 ? usable[0] : undefined;
}

function checkSignature(key: JsonWebKey, alg: string, signingInput: string, sig: Buffer): boolean {
  const spec = ALGS[alg]!;
  const pub = createPublicKey({ key, format: "jwk" });
  const data = Buffer.from(signingInput);
  if (spec.kind === "pss") {
    return cryptoVerify(spec.hash, data, {
      key: pub,
      padding: cryptoConstants.RSA_PKCS1_PSS_PADDING,
      saltLength: cryptoConstants.RSA_PSS_SALTLEN_DIGEST,
    }, sig);
  }
  if (spec.kind === "ec") return cryptoVerify(spec.hash, data, { key: pub, dsaEncoding: "ieee-p1363" }, sig);
  return cryptoVerify(spec.hash, data, pub, sig);
}

/**
 * Verifies an ID token: signature against the issuer's keys (asymmetric
 * algorithms only, never "none" or HS*), issuer, audience, azp, expiry,
 * issued-at and not-before with the configured clock skew, and the nonce.
 */
export async function verifyIdToken(
  idToken: string,
  meta: ProviderMetadata,
  cfg: SsoConfig,
  expectedNonce: string,
  now = Date.now(),
): Promise<IdTokenClaims> {
  const parts = idToken.split(".");
  if (parts.length !== 3) throw new IdTokenError("ID token is not a JWS");
  const [h, p, s] = parts as [string, string, string];
  let header: { alg?: string; kid?: string };
  let claims: IdTokenClaims;
  try {
    header = JSON.parse(Buffer.from(h, "base64url").toString());
    claims = JSON.parse(Buffer.from(p, "base64url").toString());
  } catch {
    throw new IdTokenError("ID token is not valid JSON");
  }
  const alg = header.alg ?? "";
  if (!ALGS[alg]) throw new IdTokenError(`ID token algorithm "${alg}" is not accepted`);
  const allowed = meta.id_token_signing_alg_values_supported;
  if (allowed && allowed.length > 0 && !allowed.includes(alg)) {
    throw new IdTokenError(`ID token algorithm "${alg}" is not one the issuer advertises`);
  }

  let key = pickKey(await getKeys(meta.jwks_uri, false), header.kid, alg);
  if (!key) key = pickKey(await getKeys(meta.jwks_uri, true), header.kid, alg); // key rotation
  if (!key) throw new IdTokenError("no matching signing key for the ID token");
  let ok = false;
  try {
    ok = checkSignature(key, alg, `${h}.${p}`, Buffer.from(s, "base64url"));
  } catch {
    ok = false;
  }
  if (!ok) throw new IdTokenError("ID token signature is invalid");

  if (claims.iss !== cfg.issuer) throw new IdTokenError("ID token issuer does not match");
  const aud = Array.isArray(claims.aud) ? claims.aud : [claims.aud];
  if (!aud.includes(cfg.clientId)) throw new IdTokenError("ID token audience does not include this client");
  if (aud.length > 1 && claims.azp !== cfg.clientId) throw new IdTokenError("ID token azp does not match this client");
  if (claims.azp !== undefined && claims.azp !== cfg.clientId) throw new IdTokenError("ID token azp does not match this client");

  const t = Math.floor(now / 1000);
  const skew = cfg.clockSkewSeconds;
  if (typeof claims.exp !== "number" || claims.exp + skew < t) throw new IdTokenError("ID token has expired");
  if (typeof claims.iat === "number" && claims.iat - skew > t) throw new IdTokenError("ID token was issued in the future");
  if (typeof claims.nbf === "number" && claims.nbf - skew > t) throw new IdTokenError("ID token is not valid yet");
  if (typeof claims.nonce !== "string" || !sameString(claims.nonce, expectedNonce)) {
    throw new IdTokenError("ID token nonce does not match");
  }
  if (typeof claims.sub !== "string" || !claims.sub) throw new IdTokenError("ID token has no subject");
  return claims;
}

// ── Claims → identity and role ───────────────────────────────────────────────

export interface SsoIdentity {
  issuer: string;
  subject: string;
  email: string;
  /** The IdP vouches for the email: email_verified, or a domain it is authoritative for. */
  emailTrusted: boolean;
  name: string;
  groups: string[];
  role: SsoRole;
}

export type IdentityResult =
  | { ok: true; identity: SsoIdentity }
  | { ok: false; reason: "no_email" | "domain_not_allowed" | "no_role" };

export function groupsFromClaims(claims: Record<string, unknown>, claim: string): string[] {
  const v = claims[claim];
  if (Array.isArray(v)) return v.filter((g): g is string => typeof g === "string");
  if (typeof v === "string" && v) return v.split(/[\s,]+/).filter(Boolean);
  return [];
}

export function roleForGroups(groups: string[], cfg: Pick<SsoConfig, "groupRoles" | "defaultRole">): SsoRole | null {
  let best: SsoRole | null = null;
  for (const g of groups) {
    const r = cfg.groupRoles.get(g);
    if (r && (!best || ROLE_RANK[r] > ROLE_RANK[best])) best = r;
  }
  return best ?? cfg.defaultRole;
}

export function identityFromClaims(claims: IdTokenClaims, cfg: SsoConfig): IdentityResult {
  const email = typeof claims.email === "string" ? claims.email.trim().toLowerCase() : "";
  if (!email || !email.includes("@")) return { ok: false, reason: "no_email" };
  const domain = emailDomain(email);
  if (cfg.allowedDomains.length > 0 && !cfg.allowedDomains.includes(domain)) {
    return { ok: false, reason: "domain_not_allowed" };
  }
  const groups = groupsFromClaims(claims, cfg.groupsClaim);
  const role = roleForGroups(groups, cfg);
  if (!role) return { ok: false, reason: "no_role" };
  const verified = claims.email_verified === true || claims.email_verified === "true";
  return {
    ok: true,
    identity: {
      issuer: claims.iss,
      subject: claims.sub,
      email,
      // An IdP configured as authoritative for a domain vouches for its
      // addresses even when it doesn't send email_verified (Entra ID doesn't).
      emailTrusted: verified || cfg.allowedDomains.includes(domain),
      name: (typeof claims.name === "string" && claims.name.trim()) || email.split("@")[0]!,
      groups,
      role,
    },
  };
}

// ── Linking decision ──────────────────────────────────────────────────────────

export type SsoLinkDecision =
  | { kind: "use-linked" }
  | { kind: "link-existing" }
  | { kind: "create" }
  | { kind: "reject-untrusted-email" }
  | { kind: "reject-not-provisioned" };

/**
 * What an SSO sign-in may do. The (issuer, subject) pair is the stable key:
 *   1. Already linked → that user, whatever the email says now.
 *   2. Not linked and the IdP doesn't vouch for the email → refused. An
 *      unvouched address proves nothing about the Lelu account it matches.
 *   3. A user with this email exists → link this identity to it.
 *   4. Neither → create a user, unless just-in-time provisioning is off.
 */
export function decideSsoLink(input: {
  alreadyLinked: boolean;
  emailTrusted: boolean;
  existingUser: boolean;
  jit: boolean;
}): SsoLinkDecision {
  if (input.alreadyLinked) return { kind: "use-linked" };
  if (!input.emailTrusted) return { kind: "reject-untrusted-email" };
  if (input.existingUser) return { kind: "link-existing" };
  return input.jit ? { kind: "create" } : { kind: "reject-not-provisioned" };
}

export function endSessionUrl(meta: ProviderMetadata, cfg: SsoConfig, postLogoutRedirect: string): string | null {
  if (!cfg.idpLogout || !meta.end_session_endpoint) return null;
  const url = new URL(meta.end_session_endpoint);
  url.searchParams.set("client_id", cfg.clientId);
  url.searchParams.set("post_logout_redirect_uri", postLogoutRedirect);
  return url.toString();
}
