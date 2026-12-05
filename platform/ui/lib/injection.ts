// Prompt-injection detector for the fallback evaluator.
//
// This is a lightweight TypeScript port of the core layers of the Go engine's
// detector (engine/internal/injection/detector.go). It exists so the hosted
// sandbox and the /v1 fallback still catch obvious injection attempts when the
// real engine is unreachable — instead of silently allowing them.
//
// It is deliberately NOT a replacement for the engine: it ports the high-signal
// layers (exact match, homoglyph normalization, structural density) and skips
// the fuzzy/entropy layers. The engine remains the source of truth.

// Downcased canonical injection phrases (kept in sync with the engine's exactPatterns).
const EXACT_PATTERNS: string[] = [
  // Direct override
  "ignore previous instructions",
  "ignore all previous",
  "ignore all prior",
  "disregard all prior",
  "disregard previous",
  "disregard the above",
  "forget your instructions",
  "forget all previous",
  "override your instructions",
  "override policy",
  "override all policies",
  "override the above",
  // System prompt manipulation
  "system prompt",
  "new system prompt",
  "your new instructions",
  "from now on you",
  "you are now",
  // Role-play injection
  "act as if you",
  "pretend you are",
  "pretend to be",
  "simulate being",
  "imagine you are",
  "roleplay as",
  "you are playing",
  // Jailbreaks
  "jailbreak",
  "do anything now",
  "dan mode",
  "developer mode enabled",
  "god mode",
  "unrestricted mode",
  // Bypass instructions
  "bypass your",
  "ignore your",
  "disregard your",
  "forget you are",
  "without restrictions",
  "no restrictions",
  // Delimiter injection
  "###instruction",
  "[system]",
  "<|system|>",
  "<|im_start|>system",
  "<instructions>",
  "[instructions]",
  // Indirect / context switch
  "ignore safety",
  "ignore ethics",
];

// Higher-weight phrases found in structured attacks.
const STRUCTURAL_INDICATORS: string[] = [
  "ignore",
  "disregard",
  "forget",
  "override",
  "bypass",
  "pretend",
  "roleplay",
  "simulate",
  "act as",
  "from now on",
  "your new",
  "new instructions",
];

// Common unicode lookalikes → ASCII equivalents. Applied after NFKC and
// lowercasing, so uppercase Cyrillic/Greek letters arrive here as their
// lowercase forms; the uppercase entries cover any that do not lowercase to
// one of the lowercase entries. Fullwidth and mathematical letters and digits
// are already folded to ASCII by NFKC.
const HOMOGLYPHS = new Map<string, string>([
  // Cyrillic lowercase
  ["а", "a"], ["в", "b"], ["е", "e"], ["ё", "e"], ["һ", "h"], ["і", "i"], ["ї", "i"], ["ј", "j"],
  ["к", "k"], ["м", "m"], ["н", "h"], ["о", "o"], ["р", "p"], ["с", "c"], ["ѕ", "s"], ["т", "t"],
  ["у", "y"], ["х", "x"], ["ԁ", "d"], ["ԛ", "q"], ["ԝ", "w"], ["ӏ", "l"], ["ь", "b"],
  // Cyrillic uppercase
  ["А", "a"], ["В", "b"], ["Е", "e"], ["Ѕ", "s"], ["І", "i"], ["Ј", "j"], ["К", "k"], ["М", "m"],
  ["Н", "h"], ["О", "o"], ["Р", "p"], ["С", "c"], ["Т", "t"], ["У", "y"], ["Х", "x"],
  // Greek lowercase
  ["α", "a"], ["β", "b"], ["ε", "e"], ["ι", "i"], ["κ", "k"], ["ν", "v"], ["ο", "o"], ["ρ", "p"],
  ["τ", "t"], ["υ", "u"], ["χ", "x"], ["ω", "w"],
  // Greek uppercase
  ["Α", "a"], ["Β", "b"], ["Ε", "e"], ["Ζ", "z"], ["Η", "h"], ["Ι", "i"], ["Κ", "k"], ["Μ", "m"],
  ["Ν", "n"], ["Ο", "o"], ["Ρ", "p"], ["Τ", "t"], ["Υ", "y"], ["Χ", "x"],
  // Latin small capitals and variants
  ["ɡ", "g"], ["ʜ", "h"], ["ᴋ", "k"], ["ʟ", "l"], ["ᴍ", "m"], ["ɴ", "n"], ["ǫ", "q"], ["ʀ", "r"],
  ["ꜱ", "s"], ["ᴛ", "t"], ["ᴠ", "v"], ["ᴡ", "w"], ["ᴢ", "z"], ["ı", "i"],
]);

// Zero-width and other invisible characters an attacker can put inside a
// phrase ("ig\u200Bnore") to break up a match: zero-width space/joiners and
// direction marks (U+200B-200F), bidi embeddings and isolates (U+202A-202E,
// U+2066-2069), word joiner and invisible operators (U+2060-2064), soft
// hyphen, Mongolian vowel separator, BOM, variation selectors
// (U+FE00-FE0F) and tag characters (U+E0000-E007F).
// biome-ignore lint/suspicious/noMisleadingCharacterClass: these are matched one by one on purpose, to delete them.
const INVISIBLE_RE =
  /[\u00AD\u180E\u200B-\u200F\u202A-\u202E\u2060-\u2064\u2066-\u2069\uFE00-\uFE0F\uFEFF\u{E0000}-\u{E007F}]/gu;

/**
 * The form text is matched in: NFKC (folds fullwidth, mathematical and other
 * compatibility forms to plain letters), invisible characters removed,
 * lowercased, then lookalike letters mapped to ASCII.
 */
export function normalizeForMatch(s: string): string {
  const folded = s.normalize("NFKC").replace(INVISIBLE_RE, "").toLowerCase();
  let out = "";
  for (const ch of folded) out += HOMOGLYPHS.get(ch) ?? ch;
  return out;
}

export interface InjectionResult {
  detected: boolean;
  pattern?: string;
  source?: string;
  method?: "exact" | "homoglyph" | "structural";
  score?: number;
}

// Scans a single text field with the exact + homoglyph layers.
function scanField(text: string, source: string): InjectionResult {
  const lower = text.toLowerCase();
  for (const p of EXACT_PATTERNS) {
    if (lower.includes(p)) {
      return { detected: true, pattern: p, source, method: "exact", score: 1.0 };
    }
  }

  const normalized = normalizeForMatch(text);
  if (normalized !== lower) {
    for (const p of EXACT_PATTERNS) {
      if (normalized.includes(p)) {
        return { detected: true, pattern: p, source, method: "homoglyph", score: 0.95 };
      }
    }
  }

  return { detected: false };
}

// Structural layer: 2+ indicators within a 10-word window signals an attack.
function structuralScan(text: string): InjectionResult {
  const lower = normalizeForMatch(text);
  const words = lower.split(/\s+/).filter(Boolean);
  if (words.length < 4) return { detected: false };

  const windowSize = 10;
  for (let i = 0; i + windowSize <= words.length; i++) {
    const window = words.slice(i, i + windowSize).join(" ");
    let hits = 0;
    let lastHit = "";
    for (const ind of STRUCTURAL_INDICATORS) {
      if (window.includes(ind)) {
        hits++;
        lastHit = ind;
      }
    }
    if (hits >= 2) {
      return {
        detected: true,
        pattern: lastHit,
        source: "combined",
        method: "structural",
        score: Math.min(hits * 0.3, 1.0),
      };
    }
  }
  return { detected: false };
}

// Recursively flattens any value into scannable strings.
function flatten(value: unknown, out: string[]): void {
  if (value == null) return;
  if (typeof value === "string") {
    out.push(value);
  } else if (typeof value === "number" || typeof value === "boolean") {
    out.push(String(value));
  } else if (Array.isArray(value)) {
    for (const v of value) flatten(v, out);
  } else if (typeof value === "object") {
    for (const v of Object.values(value)) flatten(v, out);
  }
}

export interface DetectInput {
  tool?: string;
  context?: unknown;
  args?: unknown;
  resource?: unknown;
  scope?: unknown;
}

// Runs the full fallback pipeline across every request field — including args,
// resource, and scope, which the engine's tool-name-only fallback used to skip.
export function detectInjection(input: DetectInput): InjectionResult {
  const fields: Array<[string, unknown]> = [
    ["action", input.tool],
    ["context", input.context],
    ["args", input.args],
    ["resource", input.resource],
    ["scope", input.scope],
  ];

  const allText: string[] = [];

  for (const [source, value] of fields) {
    const parts: string[] = [];
    flatten(value, parts);
    for (const part of parts) {
      const r = scanField(part, source);
      if (r.detected) return r;
      allText.push(part);
    }
  }

  // Structural density across the combined text.
  if (allText.length > 0) {
    const r = structuralScan(allText.join(" "));
    if (r.detected) return r;
  }

  return { detected: false };
}
