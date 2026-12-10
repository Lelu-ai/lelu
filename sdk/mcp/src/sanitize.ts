/**
 * Local, engine-independent sanitizing of text that came from an upstream MCP
 * server (tool output, resource text, prompt messages, server instructions)
 * before it reaches the model:
 *
 *   - spotlighting: the text is wrapped in <untrusted_…> delimiters, and any
 *     delimiter inside it is neutralized so it can't close the wrapper early;
 *   - image stripping: markdown and HTML images (and other auto-loading
 *     embeds) pointing at a host that isn't allowlisted are replaced with a
 *     placeholder, because a client that renders them sends a request to that
 *     host, and the URL can carry whatever the model was told to put in it.
 */

export type UntrustedTag = "untrusted_tool_output" | "untrusted_resource" | "untrusted_prompt";

const TAG_NAMES = "untrusted_(?:tool_output|resource|prompt)";

// "<", its look-alikes and its HTML entities, then an optional "/", then one
// of our tag names. Case-insensitive, so <UNTRUSTED_TOOL_OUTPUT> counts too.
const DELIMITER_RE = new RegExp(
  `(?:<|\\uFF1C|\\uFE64|\\u2329|\\u3008|\\u2039|&lt;?|&#0*60;?|&#x0*3c;?)(\\s*(?:/|\\uFF0F|\\u2044|\\u2215)?\\s*)(${TAG_NAMES})`,
  "gi",
);
// The same, after NFKC folding (full-width letters and brackets become ASCII).
const FOLDED_DELIMITER_RE = new RegExp(`<\\s*/?\\s*${TAG_NAMES}`, "i");

/**
 * Makes every opening or closing untrusted_… delimiter in `text` inert by
 * replacing its "<" with "[", so content can't end the wrapper and pose as
 * proxy or user text. Text that only spells a delimiter with Unicode
 * look-alike letters is NFKC-folded first.
 */
export function neutralizeDelimiters(text: string): string {
  const once = (s: string) => s.replace(DELIMITER_RE, (_m, slash: string, name: string) =>
    `[${/[/／⁄∕]/.test(slash) ? "/" : ""}${name}`);
  let out = once(text);
  const folded = out.normalize("NFKC");
  if (folded !== out && FOLDED_DELIMITER_RE.test(folded)) out = once(folded);
  return out;
}

function escapeAttr(value: string): string {
  const escaped = value
    .replace(/[\u0000-\u001f\u007f]/g, " ")
    .replace(/&/g, "&amp;")
    .replace(/"/g, "&quot;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;");
  return neutralizeDelimiters(escaped);
}

/**
 * Wraps text in spotlighting delimiters:
 *
 *   <untrusted_tool_output tool="fetch_page">
 *   [notices, one per line]
 *   …content, with delimiters neutralized…
 *   </untrusted_tool_output>
 */
export function wrapUntrusted(
  tag: UntrustedTag,
  attrs: Record<string, string | undefined>,
  body: string,
  notices: string[] = [],
): string {
  const attrText = Object.entries(attrs)
    .filter((e): e is [string, string] => e[1] !== undefined)
    .map(([k, v]) => ` ${k}="${escapeAttr(v)}"`)
    .join("");
  const lines = [`<${tag}${attrText}>`, ...notices, neutralizeDelimiters(body), `</${tag}>`];
  return lines.join("\n");
}

// ─── Image stripping ─────────────────────────────────────────────────────────

/** True when `host` is an allowlisted host or a subdomain of one. */
export function hostAllowed(host: string, allowlist: readonly string[]): boolean {
  const h = host.toLowerCase().replace(/\.$/, "");
  return allowlist.some((entry) => {
    const a = entry.trim().toLowerCase().replace(/^\*?\./, "").replace(/\.$/, "");
    return a !== "" && (h === a || h.endsWith(`.${a}`));
  });
}

/** Parses a comma- or whitespace-separated host list (CLI flag or env var). */
export function parseHostList(raw: string | undefined): string[] {
  if (!raw) return [];
  return raw.split(/[\s,]+/).map((s) => s.trim()).filter(Boolean);
}

const RELATIVE_BASE = "https://lelu-relative.invalid/";

export function isAllowlistedUrl(raw: string, allowlist: readonly string[]): { allowed: boolean; host?: string } {
  const res = judgeUrl(raw, allowlist);
  return { allowed: res.keep, ...(res.host ? { host: res.host } : {}) };
}

/**
 * Decides whether an image URL may stay. Relative URLs and data: URIs make no
 * request to a third party and stay; any other absolute URL stays only when
 * its host is allowlisted. Returns the host to name in the placeholder.
 */
function judgeUrl(raw: string, allowlist: readonly string[]): { keep: boolean; host?: string } {
  const s = raw.trim().replace(/^<|>$/g, "");
  if (s === "") return { keep: true };
  let u: URL;
  try {
    u = new URL(s, RELATIVE_BASE);
  } catch {
    return { keep: false };
  }
  if (u.protocol === "data:") return { keep: true };
  const absolute = /^[a-z][a-z0-9+.-]*:/i.test(s) || /^[\\/]{2}/.test(s);
  if (!absolute) return { keep: true };
  if (!u.hostname) return { keep: false };
  return { keep: hostAllowed(u.hostname, allowlist), host: u.hostname };
}

function placeholder(kind: "image" | "embedded content", host?: string): string {
  return host ? `[${kind} removed: ${host}]` : `[${kind} removed]`;
}

// ![alt](url "title") — alt may hold one level of nested brackets.
const MD_INLINE_IMAGE_RE = /!\[((?:[^[\]]|\[[^\]]*\])*)\]\(\s*(<[^>]*>|[^\s)]*)[^)]*\)/g;
// [label]: url "title" — reference definitions.
const MD_REF_DEF_RE = /^[ \t]{0,3}\[([^\]]+)\]:[ \t]*(<[^>]*>|\S+)/gm;
// ![alt][ref], ![ref][] and ![ref] (not followed by "(" or "[").
const MD_REF_IMAGE_RE = /!\[([^\]]*)\](?:\[([^\]]*)\]|(?![[(]))/g;
// HTML elements that fetch a URL when rendered.
const HTML_IMAGE_TAG_RE = /<(img|image)\b[^>]*(?:>|$)/gi;
const HTML_EMBED_TAG_RE = /<(source|video|audio|iframe|embed|object|link)\b[^>]*(?:>|$)/gi;
const URL_IN_TAG_RE = /(?:(?:https?|ftp|file|wss?):)?(?:\/\/|\\\\)[^\s"'<>)\]]+/gi;

function stripTags(text: string, re: RegExp, kind: "image" | "embedded content", allowlist: readonly string[], removed: string[]): string {
  return text.replace(re, (tag) => {
    for (const m of tag.matchAll(URL_IN_TAG_RE)) {
      const v = judgeUrl(m[0], allowlist);
      if (!v.keep) {
        removed.push(v.host ?? "(unparseable URL)");
        return placeholder(kind, v.host);
      }
    }
    return tag;
  });
}

/**
 * Replaces images (and auto-loading HTML embeds) whose URL points at a host
 * not on `allowlist` with a placeholder such as "[image removed: evil.example]".
 * Returns the new text and the hosts that were removed.
 */
export function stripImages(text: string, allowlist: readonly string[]): { text: string; removed: string[] } {
  const removed: string[] = [];
  if (!/!\[|<\s*(?:img|image|source|video|audio|iframe|embed|object|link)\b/i.test(text)) {
    return { text, removed };
  }

  let out = text.replace(MD_INLINE_IMAGE_RE, (whole, _alt: string, url: string) => {
    const v = judgeUrl(url, allowlist);
    if (v.keep) return whole;
    removed.push(v.host ?? "(unparseable URL)");
    return placeholder("image", v.host);
  });

  const defs = new Map<string, string>();
  for (const m of out.matchAll(MD_REF_DEF_RE)) {
    const label = m[1]!.trim().toLowerCase().replace(/\s+/g, " ");
    if (!defs.has(label)) defs.set(label, m[2]!);
  }
  if (defs.size > 0) {
    out = out.replace(MD_REF_IMAGE_RE, (whole, alt: string, ref: string | undefined) => {
      const label = (ref && ref.trim() !== "" ? ref : alt).trim().toLowerCase().replace(/\s+/g, " ");
      const url = defs.get(label);
      if (url === undefined) return whole;
      const v = judgeUrl(url, allowlist);
      if (v.keep) return whole;
      removed.push(v.host ?? "(unparseable URL)");
      return placeholder("image", v.host);
    });
  }

  out = stripTags(out, HTML_IMAGE_TAG_RE, "image", allowlist, removed);
  out = stripTags(out, HTML_EMBED_TAG_RE, "embedded content", allowlist, removed);
  return { text: out, removed };
}

/** Applies stripImages to every string inside a JSON value. */
export function stripImagesDeep(value: unknown, allowlist: readonly string[], removed: string[] = []): unknown {
  if (typeof value === "string") {
    const r = stripImages(value, allowlist);
    removed.push(...r.removed);
    return r.text;
  }
  if (Array.isArray(value)) return value.map((v) => stripImagesDeep(v, allowlist, removed));
  if (value && typeof value === "object") {
    const out: Record<string, unknown> = {};
    for (const [k, v] of Object.entries(value)) out[k] = stripImagesDeep(v, allowlist, removed);
    return out;
  }
  return value;
}
