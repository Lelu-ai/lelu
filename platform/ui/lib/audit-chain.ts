// Hash chain and signatures for the hosted audit log (issue #428).
//
// Each account's events form their own chain: a sequence number with no gaps,
// a link to the previous event's hash, and an RS256 signature. The event is
// written in the self-hosted engine's receipt format (engine/internal/audit:
// receiptCore, canonicalizeReceipt, signEvent), so an exported hosted log is
// checked by the same `lelu-cli audit verify` that checks an engine's log:
//
//   hash      = base64url(SHA-256(canonical receipt JSON)), unpadded
//   signature = base64url(RSASSA-PKCS1-v1_5-SHA256(canonical receipt JSON))
//   kid       = base64url(SHA-256(SPKI DER of the public key)[:8])
//
// The canonical receipt is the JSON Go's encoding/json writes for the
// engine's receiptCore struct: fixed field order, Go's string escaping and
// number format. Hosted-only columns (key_id, rule, policy_name, mode) go in
// `resource`, which is signed, so every stored column of an event is covered.
//
// Pure: no database or network. lib/audit.ts does the storage.
import { createHash, createPrivateKey, createPublicKey, sign, verify, type KeyObject } from "node:crypto";

/** The engine's receipt event, as one line of an exported log. */
export interface ReceiptEvent {
  seq: number;
  tenant_id?: string;
  trace_id: string;
  timestamp: string;
  actor: string;
  action: string;
  resource?: Record<string, string> | null;
  confidence_score?: number;
  raw_confidence?: number;
  calibrated_confidence?: number;
  trust_tier?: string;
  provider_signal_present?: boolean;
  confidence_source?: string;
  actor_verified?: boolean;
  decision: string;
  reason?: string;
  downgraded_scope?: string;
  latency_ms?: number;
  input_hash?: string;
  output_hash?: string;
  policy_digest?: string;
  external_evidence_ref?: string;
  external_evidence_receipt_digest?: string;
  payload_mode?: string;
  payload_hash?: string;
  payload_keys?: string[];
  origin?: string;
  decision_path?: {
    matched_rule?: string;
    confidence_source?: string;
    missing_signal_mode?: string;
    checks?: string[];
  };
  prev_hash?: string;
  signature?: string;
  kid?: string;
}

/** The stored columns of one hosted event, before it is chained. */
export interface HostedEventContent {
  chainId: string;
  traceId: string;
  createdAt: Date;
  actor: string;
  action: string;
  keyId: string | null;
  rule: string;
  policyName: string | null;
  mode: string;
  confidence: number;
  trustTier: string | null;
  providerSignalPresent: boolean | null;
  /** Where the confidence came from (#378); null when not recorded. */
  confidenceSource: string | null;
  decision: string;
  reason: string;
  latencyMs: number;
  inputHash: string | null;
  outputHash: string | null;
  policyDigest: string | null;
}

/**
 * The chain an event belongs to: the account's user id, or the shared
 * sandbox. Fixed when the event is written; it is the receipt's tenant_id.
 */
export function chainIdFor(userId: string | null, mode: string): string {
  if (userId) return userId;
  return mode === "sandbox" ? "sandbox" : "unowned";
}

// ─── Values as stored ───────────────────────────────────────────────────────

/**
 * Text as Postgres will store it and Go will read it back: lone UTF-16
 * surrogates become U+FFFD (Node writes them to the database that way), and
 * NUL, which a Postgres TEXT column refuses, becomes U+FFFD too rather than
 * losing the whole event.
 */
export function storedText(s: string): string {
  let out = "";
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c === 0) {
      out += "\uFFFD";
    } else if (c >= 0xd800 && c <= 0xdbff) {
      const next = i + 1 < s.length ? s.charCodeAt(i + 1) : 0;
      if (next >= 0xdc00 && next <= 0xdfff) {
        out += s[i] + s[i + 1];
        i++;
      } else {
        out += "\uFFFD";
      }
    } else if (c >= 0xdc00 && c <= 0xdfff) {
      out += "\uFFFD";
    } else {
      out += s[i];
    }
  }
  return out;
}

/** confidence is NUMERIC(4,3): sign the value the column will hold. */
export function storedConfidence(n: number): number {
  if (!Number.isFinite(n)) return 0;
  const v = Number(n.toFixed(3));
  return v === 0 ? 0 : v; // no -0
}

/** Time to the millisecond, which a TIMESTAMPTZ column keeps exactly. */
export function storedTime(d: Date): Date {
  return new Date(Math.floor(d.getTime()));
}

/** The timestamp as Go's encoding/json writes a UTC time.Time (RFC 3339, trailing zeros cut). */
export function goTimestamp(d: Date): string {
  return d.toISOString().replace(/\.(\d*?)0*Z$/, (_m, frac: string) => (frac ? `.${frac}Z` : "Z"));
}

/** Normalizes an RFC 3339 UTC timestamp string the way Go re-encodes it. */
function canonicalTimestamp(s: string): string {
  const m = /^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(?:\.(\d+))?Z$/.exec(s);
  if (!m) return s;
  const frac = (m[2] ?? "").replace(/0+$/, "");
  return frac ? `${m[1]}.${frac}Z` : `${m[1]}Z`;
}

// ─── Canonical receipt ──────────────────────────────────────────────────────

/** A JSON string as Go's encoding/json writes it (it also escapes <, >, &, U+2028, U+2029). */
export function goString(s: string): string {
  return JSON.stringify(storedText(s)).replace(
    /[<>&\u2028\u2029]/g,
    (c) => `\\u${c.charCodeAt(0).toString(16).padStart(4, "0")}`,
  );
}

/** A float64 as Go's encoding/json writes it; JavaScript's shortest form matches it for finite values. */
function goNumber(n: number): string {
  if (!Number.isFinite(n)) throw new Error("audit: a receipt number must be finite");
  return n === 0 ? "0" : String(n);
}

function goResource(r: Record<string, string> | null | undefined): string {
  if (r === null || r === undefined) return "null";
  // Go sorts map keys by their UTF-8 bytes.
  const keys = Object.keys(r).sort((a, b) => Buffer.compare(Buffer.from(a, "utf8"), Buffer.from(b, "utf8")));
  return `{${keys.map((k) => `${goString(k)}:${goString(String(r[k]))}`).join(",")}}`;
}

/**
 * The bytes that are hashed and signed for an event: the engine's
 * receiptCore, field for field, with the same omitempty fields left out.
 */
export function canonicalReceipt(e: ReceiptEvent): string {
  const f: string[] = [];
  const str = (k: string, v: string | undefined) => f.push(`"${k}":${goString(v ?? "")}`);
  const num = (k: string, v: number | undefined) => f.push(`"${k}":${goNumber(v ?? 0)}`);
  str("prev_hash", e.prev_hash);
  f.push(`"seq":${goNumber(e.seq)}`);
  str("tenant_id", e.tenant_id);
  str("trace_id", e.trace_id);
  str("timestamp", canonicalTimestamp(e.timestamp));
  str("actor", e.actor);
  str("action", e.action);
  f.push(`"resource":${goResource(e.resource)}`);
  num("confidence_score", e.confidence_score);
  if (e.raw_confidence) num("raw_confidence", e.raw_confidence);
  if (e.calibrated_confidence) num("calibrated_confidence", e.calibrated_confidence);
  if (e.trust_tier) str("trust_tier", e.trust_tier);
  f.push(`"provider_signal_present":${e.provider_signal_present === true}`);
  if (e.confidence_source) str("confidence_source", e.confidence_source);
  f.push(`"actor_verified":${e.actor_verified === true}`);
  str("decision", e.decision);
  str("reason", e.reason);
  str("downgraded_scope", e.downgraded_scope);
  num("latency_ms", e.latency_ms);
  str("input_hash", e.input_hash);
  str("output_hash", e.output_hash);
  str("policy_digest", e.policy_digest);
  if (e.external_evidence_ref) str("external_evidence_ref", e.external_evidence_ref);
  if (e.external_evidence_receipt_digest) str("external_evidence_receipt_digest", e.external_evidence_receipt_digest);
  if (e.payload_mode) str("payload_mode", e.payload_mode);
  if (e.payload_hash) str("payload_hash", e.payload_hash);
  if (e.payload_keys && e.payload_keys.length > 0) f.push(`"payload_keys":[${e.payload_keys.map(goString).join(",")}]`);
  if (e.origin) str("origin", e.origin);
  if (e.decision_path) {
    const dp: string[] = [];
    if (e.decision_path.matched_rule) dp.push(`"matched_rule":${goString(e.decision_path.matched_rule)}`);
    if (e.decision_path.confidence_source) dp.push(`"confidence_source":${goString(e.decision_path.confidence_source)}`);
    if (e.decision_path.missing_signal_mode) dp.push(`"missing_signal_mode":${goString(e.decision_path.missing_signal_mode)}`);
    if (e.decision_path.checks && e.decision_path.checks.length > 0) dp.push(`"checks":[${e.decision_path.checks.map(goString).join(",")}]`);
    f.push(`"decision_path":{${dp.join(",")}}`);
  }
  return `{${f.join(",")}}`;
}

/** The event's chain hash: what the next event's prev_hash must be. */
export function chainHash(canonical: string): string {
  return createHash("sha256").update(canonical, "utf8").digest("base64url");
}

/**
 * A hosted event in receipt form. Hosted-only columns go in resource so the
 * signature covers them; origin is "caller" because the action and actor came
 * from the authorize request.
 */
export function receiptEventFor(
  c: HostedEventContent,
  chain: { seq: number; prevHash: string; signature?: string | null; kid?: string | null },
): ReceiptEvent {
  const resource: Record<string, string> = { mode: c.mode, rule: c.rule };
  if (c.keyId !== null) resource.key_id = c.keyId;
  if (c.policyName !== null) resource.policy_name = c.policyName;
  const e: ReceiptEvent = {
    seq: chain.seq,
    tenant_id: c.chainId,
    trace_id: c.traceId,
    timestamp: goTimestamp(c.createdAt),
    actor: c.actor,
    action: c.action,
    resource,
    confidence_score: storedConfidence(c.confidence),
    ...(c.trustTier ? { trust_tier: c.trustTier } : {}),
    provider_signal_present: c.providerSignalPresent === true,
    ...(c.confidenceSource ? { confidence_source: c.confidenceSource } : {}),
    decision: c.decision,
    reason: c.reason,
    latency_ms: c.latencyMs,
    input_hash: c.inputHash ?? "",
    output_hash: c.outputHash ?? "",
    policy_digest: c.policyDigest ?? "",
    origin: "caller",
    prev_hash: chain.prevHash,
  };
  if (chain.signature) e.signature = chain.signature;
  if (chain.kid) e.kid = chain.kid;
  return e;
}

// ─── Keys ───────────────────────────────────────────────────────────────────

export interface AuditSigner {
  privateKey: KeyObject;
  publicKey: KeyObject;
  kid: string;
}

export type SigningStatus =
  | { signing: "enabled"; kid: string }
  | { signing: "disabled"; reason: "not_configured" | "invalid_key" };

/** The engine's kid scheme (audit.DeriveKeyID): SHA-256 of the SPKI DER, first 8 bytes, base64url. */
export function deriveKid(publicKey: KeyObject): string {
  const der = publicKey.export({ type: "spki", format: "der" });
  return createHash("sha256").update(der).digest().subarray(0, 8).toString("base64url");
}

// A PEM in an environment variable often arrives with its newlines escaped,
// or base64-encoded whole so it fits on one line.
function pemFromEnv(raw: string): string {
  const v = raw.trim();
  if (v.includes("-----BEGIN")) return v.replace(/\\n/g, "\n");
  return Buffer.from(v, "base64").toString("utf8");
}

function splitPems(text: string): string[] {
  return text.match(/-----BEGIN [A-Z ]+-----[\s\S]+?-----END [A-Z ]+-----/g) ?? [];
}

function checkRsa(key: KeyObject): void {
  if (key.asymmetricKeyType !== "rsa") throw new Error("the key must be an RSA key (RS256)");
  const bits = key.asymmetricKeyDetails?.modulusLength ?? 0;
  if (bits < 2048) throw new Error(`the key must be at least 2048 bits, not ${bits}`);
}

let signerCache: { raw: string; signer: AuditSigner | null; error: string | null } | undefined;

/**
 * The current signing key, from LELU_AUDIT_SIGNING_KEY (an RSA private key,
 * PEM). Null when it is unset or unusable: events are then chained but not
 * signed, and the API, export and dashboard say so. A bad key is reported
 * once in the server log and never stops an authorize call.
 */
export function auditSigner(env: NodeJS.ProcessEnv = process.env): AuditSigner | null {
  const raw = env.LELU_AUDIT_SIGNING_KEY ?? "";
  if (signerCache && signerCache.raw === raw) return signerCache.signer;
  let signer: AuditSigner | null = null;
  let error: string | null = null;
  if (raw.trim()) {
    try {
      const privateKey = createPrivateKey(pemFromEnv(raw));
      checkRsa(privateKey);
      const publicKey = createPublicKey(privateKey);
      signer = { privateKey, publicKey, kid: deriveKid(publicKey) };
    } catch (err) {
      error = err instanceof Error ? err.message : String(err);
      console.error(`[audit] LELU_AUDIT_SIGNING_KEY is not usable, so audit events are not signed: ${error}`);
    }
  }
  signerCache = { raw, signer, error };
  return signer;
}

export function signingStatus(env: NodeJS.ProcessEnv = process.env): SigningStatus {
  const signer = auditSigner(env);
  if (signer) return { signing: "enabled", kid: signer.kid };
  return { signing: "disabled", reason: (env.LELU_AUDIT_SIGNING_KEY ?? "").trim() ? "invalid_key" : "not_configured" };
}

export function signCanonical(canonical: string, privateKey: KeyObject): string {
  return sign("sha256", Buffer.from(canonical, "utf8"), privateKey).toString("base64url");
}

export interface Jwk {
  kty: string;
  kid: string;
  use: "sig";
  alg: "RS256";
  n: string;
  e: string;
}

function jwkOf(publicKey: KeyObject): Jwk {
  const j = publicKey.export({ format: "jwk" }) as { kty: string; n: string; e: string };
  return { kty: j.kty, kid: deriveKid(publicKey), use: "sig", alg: "RS256", n: j.n, e: j.e };
}

/**
 * The public keys that verify hosted audit events: the current key, then the
 * retired ones in LELU_AUDIT_RETIRED_PUBLIC_KEYS (PEM public keys, one after
 * another). Keeping a retired key listed keeps the events it signed
 * verifiable after a rotation.
 */
export function auditJwks(env: NodeJS.ProcessEnv = process.env): { keys: Jwk[] } {
  const keys: Jwk[] = [];
  const seen = new Set<string>();
  const add = (k: KeyObject) => {
    const jwk = jwkOf(k);
    if (seen.has(jwk.kid)) return;
    seen.add(jwk.kid);
    keys.push(jwk);
  };
  const signer = auditSigner(env);
  if (signer) add(signer.publicKey);
  const retired = (env.LELU_AUDIT_RETIRED_PUBLIC_KEYS ?? "").trim();
  if (retired) {
    for (const pem of splitPems(pemFromEnv(retired))) {
      try {
        const k = createPublicKey(pem);
        checkRsa(k);
        add(k);
      } catch (err) {
        console.error(`[audit] skipping an unusable key in LELU_AUDIT_RETIRED_PUBLIC_KEYS: ${err instanceof Error ? err.message : err}`);
      }
    }
  }
  return { keys };
}

/** Only for tests: forget the parsed signing key. */
export function resetAuditSignerCache(): void {
  signerCache = undefined;
}

// ─── Verification ───────────────────────────────────────────────────────────
//
// The same checks as the engine's audit.VerifyLog, for tests and for anyone
// who wants to check an export from Node. `lelu-cli audit verify` is the
// reference verifier.

export type VerifyFailureReason = "broken_link" | "bad_genesis" | "bad_signature" | "unsigned" | "unknown_key";

export interface HostedVerifyReport {
  events: number;
  failures: { index: number; seq: number; trace_id: string; reasons: VerifyFailureReason[] }[];
  gaps: { after: number; before: number; count: number }[];
  missing: number;
  head_missing: number;
  out_of_order: { index: number; seq: number; prev_seq: number }[];
  truncated: number;
  verified: boolean;
}

function verifySignature(canonical: string, signature: string, pub: KeyObject): boolean {
  try {
    return verify("sha256", Buffer.from(canonical, "utf8"), pub, Buffer.from(signature, "base64url"));
  } catch {
    return false;
  }
}

export function verifyHostedLog(
  events: ReceiptEvent[],
  jwks: { keys: { kid?: string; kty: string; n: string; e: string }[] } | null,
  opts: { genesisPrevHash?: string; highWater?: number } = {},
): HostedVerifyReport {
  const keys = new Map<string, KeyObject>();
  for (const k of jwks?.keys ?? []) {
    if (k.kty !== "RSA") continue;
    keys.set(k.kid ?? "", createPublicKey({ key: { kty: "RSA", n: k.n, e: k.e }, format: "jwk" }));
  }
  const rep: HostedVerifyReport = {
    events: events.length,
    failures: [],
    gaps: [],
    missing: 0,
    head_missing: 0,
    out_of_order: [],
    truncated: 0,
    verified: false,
  };
  const genesis = opts.genesisPrevHash ?? "";
  let prevSeq = 0;
  let lastSeq = 0;
  events.forEach((e, i) => {
    if (i === 0) {
      if (genesis === "" && e.seq > 1) rep.head_missing = e.seq - 1;
    } else if (e.seq <= prevSeq) {
      rep.out_of_order.push({ index: i, seq: e.seq, prev_seq: prevSeq });
    } else if (e.seq > prevSeq + 1) {
      const count = e.seq - prevSeq - 1;
      rep.gaps.push({ after: prevSeq, before: e.seq, count });
      rep.missing += count;
    }
    prevSeq = e.seq;
    lastSeq = Math.max(lastSeq, e.seq);
  });
  if (opts.highWater !== undefined && opts.highWater > lastSeq) rep.truncated = opts.highWater - lastSeq;

  let expectedPrev = genesis;
  events.forEach((e, i) => {
    const reasons: VerifyFailureReason[] = [];
    if ((e.prev_hash ?? "") !== expectedPrev) reasons.push(i === 0 ? "bad_genesis" : "broken_link");
    const canonical = canonicalReceipt(e);
    const pub = keys.get(e.kid ?? "") ?? (!e.kid && keys.size === 1 ? [...keys.values()][0] : undefined);
    if (!e.signature) reasons.push("unsigned");
    else if (!pub) reasons.push("unknown_key");
    else if (!verifySignature(canonical, e.signature, pub)) reasons.push("bad_signature");
    if (reasons.length > 0) rep.failures.push({ index: i, seq: e.seq, trace_id: e.trace_id, reasons });
    expectedPrev = chainHash(canonical);
  });
  rep.verified =
    rep.failures.length === 0 &&
    rep.missing === 0 &&
    rep.head_missing === 0 &&
    rep.out_of_order.length === 0 &&
    rep.truncated === 0;
  return rep;
}
