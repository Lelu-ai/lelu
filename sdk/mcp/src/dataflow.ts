/**
 * Deterministic dataflow tracking for the MCP proxy (#219):
 *
 *   1. Canary tokens: plants a unique marker (lelu-canary-<hex>) in each
 *      untrusted tool/resource wrapper. If that marker appears in any later
 *      tool call's arguments, data deterministically flowed from untrusted
 *      output into the call, so the call is routed to human review.
 *
 *   2. Value labels: hashes normalized chunks and detected secrets from tool
 *      and resource outputs in a bounded LRU store, labelling them "untrusted"
 *      or "secret" (following CaMeL / FIDES). When labelled bytes reappear in
 *      a later call's arguments (e.g. send_email.body, http_post.url), the
 *      matched labels are attached to the authorize request so YAML and Rego
 *      policies can gate egress.
 *
 * Neither mechanism requires the client to send a session_id, and neither
 * stores raw secret bytes — only per-instance keyed HMAC-SHA256 fingerprints
 * and bounded metadata.
 */

import { createHmac, randomBytes } from "node:crypto";

export type ValueLabel = "untrusted" | "secret";

export interface DataflowOptions {
  /** Plant and detect canary tokens in untrusted outputs. Default true. */
  canaries?: boolean;
  /** Track SHA-256 value-label hashes for tool/resource outputs. Default true. */
  valueLabels?: boolean;
  /** Maximum planted canary tokens kept in memory (LRU eviction). Default 512. */
  maxCanaries?: number;
  /** Maximum labelled chunk hashes kept in memory (LRU eviction). Default 10_000. */
  maxChunks?: number;
  /** Maximum chunk hashes indexed from a single output. Default 1_000. */
  maxChunksPerOutput?: number;
}

export interface CanaryMatch {
  triggered: boolean;
  /** Sources (e.g. `tool "fetch_page"`) whose planted canary appeared in args. */
  sources: string[];
  /** Number of distinct planted canary tokens matched. */
  count: number;
}

export interface ArgumentInspection {
  canary: CanaryMatch;
  /** Sorted unique labels matched in the call's arguments. */
  valueLabels: ValueLabel[];
}

interface CanaryRecord {
  source: string;
  createdAt: number;
}

const CANARY_PREFIX = "lelu-canary-";
const CANARY_RE = /lelu-canary-[0-9a-f]{16}/gi;

const LABEL_UNTRUSTED = 1;
const LABEL_SECRET = 2;

const DEFAULT_MAX_CANARIES = 512;
const DEFAULT_MAX_CHUNKS = 10_000;
const DEFAULT_MAX_CHUNKS_PER_OUTPUT = 1_000;

const SHINGLE_WORDS = 5;
const MIN_UNTRUSTED_CHUNK_LEN = 24;
const MIN_SECRET_LEN = 8;
const MAX_ARG_STRINGS = 1_000;
const MAX_WALK_DEPTH = 16;
const MAX_KV_KEY_LEN = 256;

/**
 * Maximum characters scanned per text input during secret and untrusted-chunk
 * extraction. Bounds per-output CPU time linearly even on huge tool payloads.
 */
export const MAX_SCAN_INPUT_CHARS = 256 * 1024;

// Known credential / secret patterns.
const SECRET_PATTERNS: readonly RegExp[] = [
  // OpenAI / Anthropic / similar sk- keys
  /\bsk-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_-]{16,}\b/g,
  // Stripe live/test keys
  /\b(?:sk|pk|rk)_(?:live|test)_[A-Za-z0-9]{16,}\b/g,
  // GitHub personal / OAuth / fine-grained tokens
  /\bgh[pousr]_[A-Za-z0-9]{20,}\b/g,
  /\bgithub_pat_[A-Za-z0-9_]{20,}\b/g,
  // AWS access key ID
  /\bAKIA[0-9A-Z]{16}\b/g,
  // Slack tokens
  /\bxox[baprs]-[A-Za-z0-9-]{10,}\b/g,
  // Google API keys
  /\bAIza[0-9A-Za-z_-]{35}\b/g,
  // JWTs
  /\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b/g,
  // Connection strings with embedded user:pass@host (scheme bounded to avoid backtracking)
  /\b[a-z][a-z0-9+.-]{1,23}:\/\/[^:\s/@"'<>]+:([^@\s/"'<>]+)@[^\s"'<>]+/gi,
];

const PEM_BLOCK_RE =
  /-----BEGIN [A-Z0-9 ]{0,32}PRIVATE KEY-----[\s\S]{16,16384}?-----END [A-Z0-9 ]{0,32}PRIVATE KEY-----/g;

// Key-name matchers used by the linear-time KV scanner below.
const SECRET_KEY_KEYWORD_RE =
  /(?:secret|password|passwd|api_?key|auth_?token|access_?token|private_?key|client_?secret|credential)/i;
const GENERIC_KEY_RE = /^[A-Za-z_][A-Za-z0-9_.-]{1,63}$/;

// Tool or resource source names that strongly indicate secret material.
const SENSITIVE_SOURCE_RE =
  /(?:^|[\W_])(?:secret|secrets|vault|credential|credentials|password|passwords|keychain|ssh|id_rsa|id_ed25519)(?:$|[\W_])|\.env\b/i;

const PLACEHOLDER_SECRET_RE = /^(?:\*+|x+|redacted|changeme|placeholder|example|dummy|your_[a-z0-9_]+|<[^>]+>)$/i;

function isAsciiSpace(code: number): boolean {
  return code === 32 || code === 9 || code === 10 || code === 13 || code === 12 || code === 11;
}

function isKeyChar(code: number): boolean {
  return (
    (code >= 65 && code <= 90) || // A-Z
    (code >= 97 && code <= 122) || // a-z
    (code >= 48 && code <= 57) || // 0-9
    code === 95 || // _
    code === 46 || // .
    code === 45 // -
  );
}

function isQuote(code: number): boolean {
  return code === 34 || code === 39; // " or '
}

function isKeyBoundary(code: number): boolean {
  return (
    isAsciiSpace(code) ||
    code === 44 || // ,
    code === 59 || // ;
    code === 123 || // {
    code === 40 || // (
    code === 34 || // "
    code === 39 || // '
    code === 92 // \
  );
}

function isValueStop(code: number): boolean {
  return (
    isAsciiSpace(code) ||
    code === 34 || // "
    code === 39 || // '
    code === 44 || // ,
    code === 59 || // ;
    code === 125 || // }
    code === 93 || // ]
    code === 41 // )
  );
}

/**
 * Single-pass O(n) scanner for `key: value` and `key=value` pairs.
 * Replaces backtracking regexes that exhibited quadratic runtime on long
 * whitespace runs or repeated keyword tokens.
 */
function scanKvSecrets(input: string, sensitiveSource: boolean, add: (raw: string) => void): void {
  const n = input.length;
  let i = 0;

  while (i < n) {
    const c = input.charCodeAt(i);
    if (!isKeyChar(c)) {
      i++;
      continue;
    }

    const atBoundary = i === 0 || isKeyBoundary(input.charCodeAt(i - 1));
    const keyStart = i;
    while (i < n && isKeyChar(input.charCodeAt(i))) {
      i++;
    }
    if (!atBoundary) {
      continue;
    }

    const keyEnd = i;

    // Optional whitespace, optional closing quote, optional whitespace before `:` or `=`.
    while (i < n && isAsciiSpace(input.charCodeAt(i))) {
      i++;
    }
    if (i < n && isQuote(input.charCodeAt(i))) {
      i++;
      while (i < n && isAsciiSpace(input.charCodeAt(i))) {
        i++;
      }
    }

    if (i >= n) break;
    const sep = input.charCodeAt(i);
    if (sep !== 58 /* : */ && sep !== 61 /* = */) {
      // Not a key-value separator; continue scanning from current `i` without
      // rewinding so total work remains strictly O(n).
      continue;
    }
    i++; // consume `:` or `=`

    const keyLen = keyEnd - keyStart;
    if (keyLen > MAX_KV_KEY_LEN) {
      continue;
    }

    const key = input.slice(keyStart, keyEnd);
    const matchesKey =
      SECRET_KEY_KEYWORD_RE.test(key) || (sensitiveSource && GENERIC_KEY_RE.test(key));
    if (!matchesKey) {
      continue;
    }

    // Optional whitespace and optional opening quote before the value.
    while (i < n && isAsciiSpace(input.charCodeAt(i))) {
      i++;
    }
    if (i < n && isQuote(input.charCodeAt(i))) {
      i++;
    }

    const valStart = i;
    while (i < n && !isValueStop(input.charCodeAt(i))) {
      i++;
    }
    if (i - valStart >= MIN_SECRET_LEN) {
      add(input.slice(valStart, i));
    }
  }
}

function isUsableSecret(s: string): boolean {
  const trimmed = s.trim();
  if (trimmed.length < MIN_SECRET_LEN) return false;
  if (PLACEHOLDER_SECRET_RE.test(trimmed)) return false;
  return true;
}

/**
 * Extracts secret-like substrings from `text`. When `sensitiveSource` is true
 * (e.g. a secret-reading tool or `.env` resource), non-placeholder key=value
 * values and substantial tokens are also treated as secrets.
 */
export function extractSecretCandidates(text: string, sensitiveSource = false): string[] {
  const input = text.length > MAX_SCAN_INPUT_CHARS ? text.slice(0, MAX_SCAN_INPUT_CHARS) : text;
  const out = new Set<string>();
  const add = (raw: string) => {
    const trimmed = raw.trim();
    if (isUsableSecret(trimmed)) out.add(trimmed);
  };

  for (const re of SECRET_PATTERNS) {
    re.lastIndex = 0;
    let m: RegExpExecArray | null;
    while ((m = re.exec(input)) !== null) {
      add(m[0]);
      // Capture group 1 (e.g. password in connection string) if present.
      if (m[1]) add(m[1]);
    }
  }

  if (input.includes("PRIVATE KEY-----")) {
    PEM_BLOCK_RE.lastIndex = 0;
    let pem: RegExpExecArray | null;
    while ((pem = PEM_BLOCK_RE.exec(input)) !== null) {
      add(pem[0]);
      for (const line of pem[0].split(/\r?\n/)) {
        const t = line.trim();
        if (t.length >= 24 && !t.startsWith("-----")) add(t);
      }
    }
  }

  scanKvSecrets(input, sensitiveSource, add);

  if (sensitiveSource) {
    // Single-value secret outputs (e.g. `read_secret` returning just the token).
    const trimmed = input.trim();
    if (trimmed.length >= MIN_SECRET_LEN && !/\s/.test(trimmed)) {
      add(trimmed);
    }
  }

  return [...out];
}

/**
 * Extracts normalized rolling word-window shingles and long standalone tokens
 * from `text` for "untrusted" dataflow matching.
 */
export function extractUntrustedChunks(text: string): string[] {
  const input = text.length > MAX_SCAN_INPUT_CHARS ? text.slice(0, MAX_SCAN_INPUT_CHARS) : text;
  const normalized = input.toLowerCase().replace(/\s+/g, " ").trim();
  if (!normalized) return [];
  const words = normalized.split(" ");
  const out: string[] = [];

  if (words.length >= SHINGLE_WORDS) {
    for (let i = 0; i <= words.length - SHINGLE_WORDS; i++) {
      const shingle = words.slice(i, i + SHINGLE_WORDS).join(" ");
      if (shingle.length >= MIN_UNTRUSTED_CHUNK_LEN) {
        out.push(shingle);
      }
    }
  } else if (normalized.length >= MIN_UNTRUSTED_CHUNK_LEN) {
    out.push(normalized);
  }

  for (const w of words) {
    if (w.length >= MIN_UNTRUSTED_CHUNK_LEN) {
      out.push(w);
    }
  }

  return out;
}

/** Collects all string values (and object keys) from a nested JSON value. */
export function collectStrings(value: unknown, out: string[] = [], depth = 0): string[] {
  if (depth > MAX_WALK_DEPTH || out.length >= MAX_ARG_STRINGS) return out;
  if (typeof value === "string") {
    if (value.length > 0) out.push(value);
    return out;
  }
  if (Array.isArray(value)) {
    for (const item of value) {
      if (out.length >= MAX_ARG_STRINGS) break;
      collectStrings(item, out, depth + 1);
    }
    return out;
  }
  if (value && typeof value === "object") {
    for (const [k, v] of Object.entries(value as Record<string, unknown>)) {
      if (out.length >= MAX_ARG_STRINGS) break;
      if (k.length > 0) out.push(k);
      collectStrings(v, out, depth + 1);
    }
  }
  return out;
}

function maybeDecodeUri(s: string): string | undefined {
  if (!s.includes("%")) return undefined;
  try {
    const decoded = decodeURIComponent(s);
    return decoded !== s ? decoded : undefined;
  } catch {
    return undefined;
  }
}

function extractUrlParamValues(s: string): string[] {
  if (!/^[a-z][a-z0-9+.-]*:\/\//i.test(s)) return [];
  try {
    const u = new URL(s);
    const out: string[] = [];
    for (const v of u.searchParams.values()) {
      if (v.length >= MIN_SECRET_LEN) out.push(v);
    }
    if (u.password && u.password.length >= MIN_SECRET_LEN) {
      out.push(decodeURIComponent(u.password));
    }
    return out;
  } catch {
    return [];
  }
}

export class DataflowTracker {
  private readonly canariesEnabled: boolean;
  private readonly valueLabelsEnabled: boolean;
  private readonly maxCanaries: number;
  private readonly maxChunks: number;
  private readonly maxChunksPerOutput: number;

  // Per-instance ephemeral 256-bit key for in-memory chunk fingerprints so
  // digests cannot be precomputed or reversed across processes.
  private readonly fingerprintKey: Buffer = randomBytes(32);

  // Insertion-ordered Maps used as bounded LRU caches.
  private readonly canaries = new Map<string, CanaryRecord>();
  private readonly chunks = new Map<string, number>();

  // Fingerprints are ephemeral in-memory identifiers keyed with a randomly
  // generated per-process HMAC key (never persisted or used as password
  // hashes). They exist solely for keyed in-memory set-membership checks on
  // the hot path, so slow password-hashing KDFs (scrypt/Argon2) are
  // intentionally not used here.
  private fingerprint(value: string): string {
    return createHmac("sha256", this.fingerprintKey).update(value, "utf8").digest("hex");
  }

  constructor(opts: DataflowOptions = {}) {
    this.canariesEnabled = opts.canaries !== false;
    this.valueLabelsEnabled = opts.valueLabels !== false;
    this.maxCanaries = Math.max(1, opts.maxCanaries ?? DEFAULT_MAX_CANARIES);
    this.maxChunks = Math.max(1, opts.maxChunks ?? DEFAULT_MAX_CHUNKS);
    this.maxChunksPerOutput = Math.max(1, opts.maxChunksPerOutput ?? DEFAULT_MAX_CHUNKS_PER_OUTPUT);
  }

  /** Number of canary tokens currently tracked (for diagnostics/tests). */
  get canaryCount(): number {
    return this.canaries.size;
  }

  /** Number of labelled chunk hashes currently tracked (for diagnostics/tests). */
  get chunkCount(): number {
    return this.chunks.size;
  }

  /**
   * Generates and records a unique canary token for an untrusted output source.
   * Returns undefined when canary tracking is disabled.
   */
  plantCanary(source: string): string | undefined {
    if (!this.canariesEnabled) return undefined;
    const token = `${CANARY_PREFIX}${randomBytes(8).toString("hex")}`;
    this.setCanary(token, { source, createdAt: Date.now() });
    return token;
  }

  private setCanary(token: string, record: CanaryRecord): void {
    if (this.canaries.has(token)) {
      this.canaries.delete(token);
    } else if (this.canaries.size >= this.maxCanaries) {
      const oldest = this.canaries.keys().next().value;
      if (oldest !== undefined) this.canaries.delete(oldest);
    }
    this.canaries.set(token, record);
  }

  private setChunk(hash: string, mask: number): void {
    const existing = this.chunks.get(hash);
    if (existing !== undefined) {
      this.chunks.delete(hash);
      this.chunks.set(hash, existing | mask);
      return;
    }
    if (this.chunks.size >= this.maxChunks) {
      const oldest = this.chunks.keys().next().value;
      if (oldest !== undefined) this.chunks.delete(oldest);
    }
    this.chunks.set(hash, mask);
  }

  /**
   * Indexes chunks of an untrusted tool or resource output as "secret" or
   * "untrusted" SHA-256 digests in the bounded store.
   */
  recordOutput(source: string, texts: readonly string[]): void {
    if (!this.valueLabelsEnabled || texts.length === 0) return;
    const sensitiveSource = SENSITIVE_SOURCE_RE.test(source);
    let indexed = 0;

    for (const text of texts) {
      if (!text || indexed >= this.maxChunksPerOutput) break;

      for (const secret of extractSecretCandidates(text, sensitiveSource)) {
        if (indexed >= this.maxChunksPerOutput) break;
        this.setChunk(this.fingerprint(secret), LABEL_SECRET);
        indexed++;
      }

      for (const chunk of extractUntrustedChunks(text)) {
        if (indexed >= this.maxChunksPerOutput) break;
        this.setChunk(this.fingerprint(chunk), LABEL_UNTRUSTED);
        indexed++;
      }
    }
  }

  /** Checks whether any planted canary token appears in `args`. */
  checkCanaries(args: Record<string, unknown>): CanaryMatch {
    if (!this.canariesEnabled || this.canaries.size === 0) {
      return { triggered: false, sources: [], count: 0 };
    }
    const strings = collectStrings(args);
    const matchedTokens = new Set<string>();
    const sources = new Set<string>();

    const scan = (s: string) => {
      CANARY_RE.lastIndex = 0;
      let m: RegExpExecArray | null;
      while ((m = CANARY_RE.exec(s)) !== null) {
        const token = m[0].toLowerCase();
        const rec = this.canaries.get(token);
        if (rec) {
          matchedTokens.add(token);
          sources.add(rec.source);
        }
      }
    };

    for (const s of strings) {
      scan(s);
      const decoded = maybeDecodeUri(s);
      if (decoded) scan(decoded);
    }

    return {
      triggered: matchedTokens.size > 0,
      sources: [...sources],
      count: matchedTokens.size,
    };
  }

  /**
   * Inspects a tool call's arguments for both planted canary tokens and
   * previously recorded labelled chunks ("secret" / "untrusted").
   */
  inspectArgs(args: Record<string, unknown>): ArgumentInspection {
    const canary = this.checkCanaries(args);
    let matchedMask = canary.triggered ? LABEL_UNTRUSTED : 0;

    if (this.valueLabelsEnabled && this.chunks.size > 0) {
      const strings = collectStrings(args);
      const checkString = (s: string) => {
        if ((matchedMask & (LABEL_SECRET | LABEL_UNTRUSTED)) === (LABEL_SECRET | LABEL_UNTRUSTED)) {
          return;
        }

        // 1. Secret pattern matches.
        if ((matchedMask & LABEL_SECRET) === 0) {
          for (const secret of extractSecretCandidates(s, false)) {
            const mask = this.chunks.get(this.fingerprint(secret));
            if (mask !== undefined && (mask & LABEL_SECRET) !== 0) {
              matchedMask |= LABEL_SECRET;
              break;
            }
          }
        }

        // 2. Tokenized secret lookup (catches secret values embedded in URLs,
        //    email bodies, headers, etc. without their original key name).
        if ((matchedMask & LABEL_SECRET) === 0) {
          for (const tok of s.split(/\s+/)) {
            const clean = tok.replace(/^["'`(<[{]+|["'`)>\]}.,;!?]+$/g, "");
            if (clean.length >= MIN_SECRET_LEN) {
              const mask = this.chunks.get(this.fingerprint(clean));
              if (mask !== undefined && (mask & LABEL_SECRET) !== 0) {
                matchedMask |= LABEL_SECRET;
                break;
              }
            }
          }
        }
        if ((matchedMask & LABEL_SECRET) === 0) {
          for (const tok of s.split(/[\s"'`<>()[\]{},;=&?/:]+/)) {
            if (tok.length >= MIN_SECRET_LEN) {
              const mask = this.chunks.get(this.fingerprint(tok));
              if (mask !== undefined && (mask & LABEL_SECRET) !== 0) {
                matchedMask |= LABEL_SECRET;
                break;
              }
            }
          }
        }

        // 3. Untrusted chunk shingles and long standalone tokens.
        if ((matchedMask & LABEL_UNTRUSTED) === 0) {
          for (const chunk of extractUntrustedChunks(s)) {
            const mask = this.chunks.get(this.fingerprint(chunk));
            if (mask !== undefined) {
              matchedMask |= mask;
              if ((matchedMask & LABEL_UNTRUSTED) !== 0) break;
            }
          }
        }
      };

      for (const s of strings) {
        checkString(s);
        for (const paramVal of extractUrlParamValues(s)) {
          checkString(paramVal);
        }
        const decoded = maybeDecodeUri(s);
        if (decoded) checkString(decoded);
        if ((matchedMask & (LABEL_SECRET | LABEL_UNTRUSTED)) === (LABEL_SECRET | LABEL_UNTRUSTED)) {
          break;
        }
      }
    }

    const valueLabels: ValueLabel[] = [];
    if ((matchedMask & LABEL_SECRET) !== 0) valueLabels.push("secret");
    if ((matchedMask & LABEL_UNTRUSTED) !== 0) valueLabels.push("untrusted");

    return { canary, valueLabels };
  }
}
