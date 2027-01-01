/**
 * Finds secrets and personal data in text that came from an upstream MCP
 * server and replaces them with a typed placeholder, "[lelu-redacted:TYPE]",
 * before the model (or the engine's injection scan) sees the text.
 *
 * It runs in the proxy, not the engine, so it still works when the engine
 * can't be reached and with engines that know nothing about it.
 *
 * Matching is by shape: formats with a fixed prefix, values under a name that
 * says they are secret (DB_PASSWORD=…, "client_secret": "…"), and numbers with
 * a checksum. A secret with no telltale shape or name is not found, nor is one
 * the server encodes (base64, a blob, an image).
 *
 * Every pattern has to stay linear on hostile input: runs are bounded, or can
 * only start where the character before them is outside the run.
 */

/** off: nothing. secrets: credentials. all: credentials and personal data. */
export type RedactMode = "off" | "secrets" | "all";

export const REDACT_MODES: readonly RedactMode[] = ["off", "secrets", "all"];

/** How many of each type were replaced. */
export type RedactionCounts = Record<string, number>;

const MARKER = "[lelu-redacted:";

function placeholder(type: string): string {
  return `${MARKER}${type}]`;
}

/** True when any string in `value`, keys included, holds a placeholder. */
export function containsPlaceholder(value: unknown): boolean {
  if (typeof value === "string") return value.includes(MARKER);
  if (Array.isArray(value)) return value.some(containsPlaceholder);
  if (value && typeof value === "object") {
    return Object.entries(value).some(([k, v]) => k.includes(MARKER) || containsPlaceholder(v));
  }
  return false;
}

// ─── Building blocks ─────────────────────────────────────────────────────────

// Where a token may start. A plain \b is not enough: tool output is often JSON
// inside a string, where a line break is the two characters "\n" and the token
// follows an "n", or terminal output, where it follows a color code's "m".
// Starting right after a backslash is refused, so a match never eats the "n".
const AFTER_ESCAPE = String.raw`(?<=\\[nrt])|(?<=\[[0-9;]{0,12}m)`;
const START = String.raw`(?:(?<![A-Za-z0-9\\])|${AFTER_ESCAPE})`;
/** The same for tokens that may hold "_", "-" or ".", so a run has one start. */
const START_WORD = String.raw`(?:(?<![A-Za-z0-9_.%+\-\\])|${AFTER_ESCAPE})`;
const END = String.raw`(?![A-Za-z0-9])`;

/** A quote, escaped when the text is JSON inside a string. */
const QUOTE = String.raw`\\?["']`;

const SECRET_NAME =
  "PASSWORD|PASSWD|PASSPHRASE|SECRET|TOKEN|API_?KEY|ACCESS_?KEY|SECRET_?KEY|PRIVATE_?KEY|ENCRYPTION_?KEY|SIGNING_?KEY|AUTH_?KEY|VAULT_?KEY|CREDENTIALS?";

// Names in JSON are lower case or camelCase, where a bare "token" or "secret"
// is as often a cursor or a label, so these are the unambiguous ones.
const SECRET_JSON_NAME =
  "password|passwd|passphrase|client_?secret|secret_?key|api_?key|access_?token|refresh_?token|auth_?token|id_?token|private_?key|signing_?key|encryption_?key";
const SECRET_FIELD_RE = new RegExp(`(?:^|[_\\-.]|[a-z0-9](?=[A-Z]))(?:${SECRET_JSON_NAME})$`, "i");

const NOT_A_SECRET = new Set([
  "password", "passwd", "secret", "token", "string", "number", "boolean", "object", "null", "none", "undefined",
  "optional", "required", "redacted", "[redacted]", "changeme", "pass", "user", "username",
]);

/** True for what stands where a secret would: templates, docs, code and masks. */
function isStandIn(value: string): boolean {
  const v = value.trim().replace(/[;,]+$/, "");
  return v.includes(MARKER) ||
    NOT_A_SECRET.has(v.toLowerCase()) ||
    /^(?:\$|<|\{\{|%[A-Z_]+%|\*{3})/.test(v) ||
    /^(.)\1*$/.test(v) ||
    /^(?:your|(?:change|example|placeholder|replace|insert)(?:[-_ ]|$))/i.test(v) ||
    /^!*(?:process\.env|import\.meta|os\.|env\.|secrets\.)/.test(v);
}

/** True when a value repeats its name: USE_CREDENTIALS = 'use-credentials'. */
function isSameWord(name: string, value: string): boolean {
  const word = (s: string) => s.replace(/[^A-Za-z0-9]/g, "").toLowerCase();
  return word(name) === word(value);
}

/** True for an unquoted value that is source code or a path, not a value. */
function isCode(value: string): boolean {
  return /^[A-Za-z_][\w.]*[([]/.test(value) ||
    /^[A-Za-z_]+(?:\.[A-Za-z_]+)+[;,)]*$/.test(value) ||
    /^(?:~|\.{1,2})?(?:\/[\w.\-]+){2,}$/.test(value);
}

const hasLetterAndDigit = (s: string): boolean => /[A-Za-z]/.test(s) && /[0-9]/.test(s);

interface Rule {
  type: string;
  re: RegExp;
  /**
   * What to put in place of a match, or undefined to leave it. `hide` takes
   * the sensitive part of the match and makes the placeholder. Default: hide
   * the whole match.
   */
  replace?: (m: string[], hide: (value: string) => string) => string | undefined;
}

/**
 * `prefix`, where a token may start. The prefix is matched first and what comes
 * before it checked after: looking behind at every character is 20 times slower.
 */
function at(start: string, prefix: string): string {
  return `(?:${prefix})(?<=${start}(?:${prefix}))`;
}

/** A format whose prefix is enough to know it. */
function token(type: string, prefix: string, body: string): Rule {
  return { type, re: new RegExp(at(START, prefix) + body, "g") };
}

// ─── Secrets ─────────────────────────────────────────────────────────────────

const SECRET_RULES: Rule[] = [
  token("aws_access_key_id", "AKIA|ASIA", `[0-9A-Z]{16}${END}`),
  {
    type: "aws_secret_key",
    re: new RegExp(`((?:secret_?access_?key|session_?token)(?:${QUOTE})?\\s{0,3}[=:]\\s{0,3}(?:${QUOTE})?)([A-Za-z0-9/+=]{40,4096})`, "gi"),
    replace: (m, hide) => m[1] + hide(m[2]!),
  },
  token("github_token", "gh[pousr]_", "[A-Za-z0-9]{36,255}"),
  token("github_token", "github_pat_", "[A-Za-z0-9_]{40,255}"),
  token("gitlab_token", "glpat-", String.raw`[A-Za-z0-9_\-]{20,255}`),
  token("slack_token", "xox[abeprs]-|xapp-", String.raw`[A-Za-z0-9\-]{10,255}`),
  token("slack_webhook", String.raw`https://hooks\.slack\.com/(?:services|workflows)/`, String.raw`[A-Za-z0-9/_\-]{20,255}`),
  token("google_api_key", "AIza", String.raw`[A-Za-z0-9_\-]{35}`),
  token("google_client_secret", "GOCSPX-", String.raw`[A-Za-z0-9_\-]{28}`),
  token("google_oauth_token", String.raw`ya29\.`, String.raw`[A-Za-z0-9_\-]{20,2048}`),
  token("stripe_key", "[rs]k_(?:live|test)_", "[A-Za-z0-9]{16,255}"),
  token("stripe_key", "whsec_", "[A-Za-z0-9+/=]{24,255}"),
  token("npm_token", "npm_", `[A-Za-z0-9]{36}${END}`),
  token("pypi_token", "pypi-AgE", String.raw`[A-Za-z0-9_\-]{50,1024}`),
  token("huggingface_token", "hf_", `[A-Za-z0-9]{30,64}${END}`),
  token("sendgrid_key", String.raw`SG\.`, String.raw`[A-Za-z0-9_\-]{16,64}\.[A-Za-z0-9_\-]{32,128}`),
  token("digitalocean_token", "do[opr]_v1_", `[a-f0-9]{64}${END}`),
  token("lelu_key", "lelu_sk_", String.raw`[A-Za-z0-9_\-]{16,255}`),
  token("lelu_key", "lelu_(?:local|review)_", String.raw`[A-Za-z0-9_\-]{32,255}`),
  {
    // OpenAI, Anthropic and others. The prefix is short enough to be a CSS
    // class ("sk-loading-indicator-container"), so a digit is needed too.
    type: "api_key",
    re: new RegExp(at(START_WORD, "sk-") + String.raw`[A-Za-z0-9_\-]{20,512}`, "g"),
    replace: (m, hide) => (hasLetterAndDigit(m[0]!.slice(3)) ? hide(m[0]!) : undefined),
  },
  {
    type: "jwt",
    re: new RegExp(at(START_WORD, "eyJ") + String.raw`[A-Za-z0-9_\-]{10,4096}\.eyJ[A-Za-z0-9_\-]{10,16384}\.[A-Za-z0-9_\-]{10,2048}`, "g"),
  },
  {
    type: "auth_header",
    re: new RegExp(`(authorization(?:${QUOTE})?\\s{0,3}[:=]\\s{0,3}(?:${QUOTE})?(?:basic|token|bearer)[ \\t]{1,3})([^\\s"'\\\\]{8,8192})`, "gi"),
    replace: (m, hide) => (isStandIn(m[2]!) ? undefined : m[1] + hide(m[2]!)),
  },
  {
    type: "bearer_token",
    re: new RegExp(`(${at(START, "bearer")}[ \\t]{1,3})([A-Za-z0-9._~+/=\\-]{20,8192})`, "gi"),
    replace: (m, hide) => (hasLetterAndDigit(m[2]!) ? m[1] + hide(m[2]!) : undefined),
  },
  {
    type: "url_password",
    re: /((?<=[a-z0-9]):\/\/[^\s/:@"'\\]{0,128}:)([^\s/@"'\\]{3,256})(?=@)/gi,
    replace: (m, hide) => (isStandIn(m[2]!) ? undefined : m[1] + hide(m[2]!)),
  },
  {
    // DB_PASSWORD=…, export API_KEY="…", POSTGRES_PASSWORD: …
    type: "secret_value",
    re: new RegExp(
      `(${START_WORD}(?:[A-Z][A-Z0-9_]{0,60}_)?(?:${SECRET_NAME})(?:${QUOTE})?)([ \\t]{0,3}[=:][ \\t]{0,3})` +
      `(?:(${QUOTE})([^"'\\\\\\r\\n]{6,2048})\\3|([^\\s"'\\\\]{6,2048}))`, "g"),
    replace: (m, hide) => {
      const [, name, sep, quote, quoted, bare] = m;
      const value = quoted ?? bare!;
      // ${API_KEY:-default} in a shell or Compose file.
      if (isStandIn(value) || isSameWord(name!, value) || (sep === ":" && /^[-?+=]/.test(value))) return undefined;
      // `TOKEN = SomeName` with spaces is code; `TOKEN=SomeName` is an env file.
      if (bare !== undefined && (isCode(bare) || (/\s/.test(sep!) && /^[A-Za-z_]+[;,]?$/.test(bare) && sep!.includes("=")))) return undefined;
      return `${name}${sep}${quote ?? ""}${hide(value)}${quote ?? ""}`;
    },
  },
  {
    // "client_secret": "…". A value with a space is a label, not a secret.
    type: "secret_value",
    re: new RegExp(`(\\\\?"[A-Za-z0-9_.\\-]{1,64}\\\\?"\\s{0,3}:\\s{0,3}\\\\?")([^"\\\\\\s]{6,8192})(?=\\\\?")`, "g"),
    replace: (m, hide) => {
      const field = /"([^"\\]+)/.exec(m[1]!)![1]!;
      return SECRET_FIELD_RE.test(field) && !isStandIn(m[2]!) ? m[1] + hide(m[2]!) : undefined;
    },
  },
];

const PEM_BEGIN_RE = /-----BEGIN [A-Z0-9 ]{0,40}PRIVATE KEY(?: BLOCK)?-----/g;
const PEM_END_RE = /-----END [A-Z0-9 ]{0,40}PRIVATE KEY(?: BLOCK)?-----/g;
// The start of a key body with no END line: base64 lines, line breaks escaped or not.
const PEM_BODY_RE = /(?:(?:\s|\\[nr]){0,8}[A-Za-z0-9+/=]{40,})+(?:(?:\r?\n|(?:\\r)?\\n)[A-Za-z0-9+/=]{4,})?/y;
const MAX_PEM = 64 * 1024;

/**
 * Private key blocks, by hand rather than by one pattern: a lazy match to an
 * END line that never comes would rescan the text for every BEGIN. A BEGIN
 * line with no key after it (source code, docs) is left alone.
 */
function redactPrivateKeys(text: string, hide: (type: string, value: string) => string): string {
  let out = "";
  let pos = 0;
  let nextEnd: { at: number; after: number } | undefined;
  PEM_BEGIN_RE.lastIndex = 0;
  for (let m = PEM_BEGIN_RE.exec(text); m; m = PEM_BEGIN_RE.exec(text)) {
    const body = m.index + m[0].length;
    if (!nextEnd || nextEnd.at < body) {
      PEM_END_RE.lastIndex = body;
      const e = PEM_END_RE.exec(text);
      nextEnd = e ? { at: e.index, after: e.index + e[0].length } : { at: Infinity, after: Infinity };
    }
    let stop: number;
    if (nextEnd.at - body <= MAX_PEM && /[A-Za-z0-9+/=]{40}/.test(text.slice(body, nextEnd.at))) {
      stop = nextEnd.after;
    } else {
      PEM_BODY_RE.lastIndex = body;
      const b = PEM_BODY_RE.exec(text);
      if (!b) continue;
      stop = body + b[0].length;
    }
    out += text.slice(pos, m.index) + hide("private_key", text.slice(m.index, stop));
    pos = stop;
    PEM_BEGIN_RE.lastIndex = stop;
  }
  return pos === 0 ? text : out + text.slice(pos);
}

// ─── Personal data ───────────────────────────────────────────────────────────

function luhn(digits: string): boolean {
  let sum = 0;
  for (let i = 0; i < digits.length; i++) {
    let d = digits.charCodeAt(digits.length - 1 - i) - 48;
    if (i % 2 === 1) d = d * 2 > 9 ? d * 2 - 9 : d * 2;
    sum += d;
  }
  return sum % 10 === 0;
}

function isCard(s: string): boolean {
  const d = s.replace(/[ -]/g, "");
  if (d.length < 13) return false;
  return (/^4(?:\d{12}|\d{15}|\d{18})$/.test(d) || /^(?:5[1-5]|2[2-7])\d{14}$/.test(d) ||
    /^3[47]\d{13}$/.test(d) || /^6(?:011|5\d\d)\d{12}$/.test(d)) && !/^(\d)\1*$/.test(d) && luhn(d);
}

function isIban(s: string): boolean {
  const v = s.replace(/ /g, "");
  if (v.length < 15 || v.length > 34) return false;
  let rest = 0;
  for (const ch of v.slice(4) + v.slice(0, 4)) {
    const n = parseInt(ch, 36);
    rest = (rest * (n > 9 ? 100 : 10) + n) % 97;
  }
  return rest === 1;
}

/**
 * Hides the longest leading part of a match that `valid` accepts, cutting at
 * separators: the number after a card number can look like part of it.
 */
function longest(minLength: number, valid: (s: string) => boolean): Rule["replace"] {
  return (m, hide) => {
    let s = m[0]!;
    while (s.length >= minLength) {
      if (valid(s)) return hide(s) + m[0]!.slice(s.length);
      s = s.slice(0, Math.max(s.lastIndexOf(" "), s.lastIndexOf("-"), 0));
    }
    return undefined;
  };
}

const PII_RULES: Rule[] = [
  { type: "credit_card", re: new RegExp(`${START_WORD}(?:\\d[ \\-]?){12,18}\\d(?!\\d)`, "g"), replace: longest(13, isCard) },
  { type: "iban", re: new RegExp(`${START_WORD}[A-Z]{2}\\d{2}(?: ?[A-Z0-9]{4}){2,7}(?: ?[A-Z0-9]{1,4})?${END}`, "g"), replace: longest(15, isIban) },
  { type: "us_ssn", re: new RegExp(`${START_WORD}(?!000|666|9)\\d{3}-(?!00)\\d{2}-(?!0000)\\d{4}(?![\\d\\-])`, "g") },
  { type: "email", re: new RegExp(`${START_WORD}[A-Za-z0-9._%+\\-]{1,64}@(?:[A-Za-z0-9\\-]{1,63}\\.){1,8}[A-Za-z]{2,24}${END}`, "g") },
  {
    type: "phone",
    re: new RegExp(
      `(?:(?<![\\w+\\\\])|${AFTER_ESCAPE})(?:\\+[1-9]\\d{0,2}(?:[ .\\-]?\\(?\\d{1,4}\\)?){2,6}|\\(\\d{3}\\) ?\\d{3}[\\-. ]\\d{4}|\\d{3}[\\-.]\\d{3}[\\-.]\\d{4})(?![\\w\\-])`, "g"),
    replace: (m, hide) => {
      const n = m[0]!.replace(/\D/g, "").length;
      return n >= 8 && n <= 15 ? hide(m[0]!) : undefined;
    },
  },
];

// ─── Entry points ────────────────────────────────────────────────────────────

/** Called with each value as it is replaced. */
type OnFound = (value: string) => void;

function redact(text: string, mode: RedactMode, counts: RedactionCounts, found?: OnFound): string {
  if (mode === "off" || text === "") return text;
  const hide = (type: string, value: string): string => {
    counts[type] = (counts[type] ?? 0) + 1;
    found?.(value);
    return placeholder(type);
  };
  let out = redactPrivateKeys(text, hide);
  for (const rule of mode === "all" ? [...SECRET_RULES, ...PII_RULES] : SECRET_RULES) {
    out = out.replace(rule.re, (...m: string[]) =>
      (rule.replace ? rule.replace(m, (value) => hide(rule.type, value)) : hide(rule.type, m[0]!)) ?? m[0]!);
  }
  return out;
}

/** Replaces secrets (and, in "all" mode, personal data) in `text`. */
export function redactSensitive(text: string, mode: RedactMode): { text: string; counts: RedactionCounts } {
  const counts: RedactionCounts = {};
  return { text: redact(text, mode, counts), counts };
}

/** The same for every string in a JSON value. A field's name counts too: {"password": "…"}. */
export function redactSensitiveDeep(
  value: unknown, mode: RedactMode, found?: OnFound,
): { value: unknown; counts: RedactionCounts } {
  const counts: RedactionCounts = {};
  const walk = (v: unknown, field?: string): unknown => {
    if (typeof v === "string") {
      if (field !== undefined && v.length >= 6 && !/\s/.test(v) && !isStandIn(v) &&
          (SECRET_FIELD_RE.test(field) || new RegExp(`^(?:[A-Z][A-Z0-9_]*_)?(?:${SECRET_NAME})$`).test(field))) {
        counts["secret_value"] = (counts["secret_value"] ?? 0) + 1;
        found?.(v);
        return placeholder("secret_value");
      }
      return redact(v, mode, counts, found);
    }
    if (Array.isArray(v)) return v.map((item) => walk(item));
    if (v && typeof v === "object") {
      return Object.fromEntries(Object.entries(v).map(([k, item]) => [k, walk(item, k)]));
    }
    return v;
  };
  return { value: mode === "off" ? value : walk(value), counts };
}

/** The secrets "secrets" mode would replace in `text`, whatever mode is in use. */
export function findSecrets(text: string): string[] {
  const out: string[] = [];
  redact(text, "secrets", {}, (value) => out.push(value));
  return out;
}

/** The same for a JSON value. */
export function findSecretsDeep(value: unknown): string[] {
  const out: string[] = [];
  redactSensitiveDeep(value, "secrets", (v) => out.push(v));
  return out;
}

/** "3 values (email ×2, jwt)", or undefined when nothing was replaced. */
export function describeRedactions(counts: RedactionCounts): string | undefined {
  const entries = Object.entries(counts).sort(([a], [b]) => a.localeCompare(b));
  if (entries.length === 0) return undefined;
  const total = entries.reduce((n, [, c]) => n + c, 0);
  return `${total} value${total === 1 ? "" : "s"} (${entries.map(([t, c]) => (c > 1 ? `${t} ×${c}` : t)).join(", ")})`;
}
