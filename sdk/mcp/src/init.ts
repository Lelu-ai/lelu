/**
 * `lelu-mcp init` and `lelu-mcp doctor`
 *
 * Discovers existing MCP client configs on this machine and in the current
 * project, previews (by default, read-only) or writes wrapped `lelu-mcp proxy`
 * entries so every tool call goes through the Lelu engine, supports clean
 * `--undo` restoration from backups (or `_lelu` metadata), and diagnoses
 * enforcement + engine health with `lelu-mcp doctor`.
 */

import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import { runningEngines } from "./engine-registry.js";
import { leluHome, POLICY_PRESETS } from "./local-engine.js";

// ─── Types ────────────────────────────────────────────────────────────────────

export type AgentKind =
  | "claude-code"
  | "cursor"
  | "claude-desktop"
  | "codex"
  | "gemini"
  | "opencode"
  | "vscode";

export type ConfigFormat = "json" | "jsonc" | "toml" | "opencode";

export interface ConfigTarget {
  agent: AgentKind;
  agentName: string;
  scope: "user" | "project";
  path: string;
  format: ConfigFormat;
  containerKey: string;
}

export type ServerStatus = "to_wrap" | "already_wrapped" | "skipped_lelu" | "unsupported";

export interface DiscoveredServer {
  name: string;
  transport: "stdio" | "remote" | "unknown";
  status: ServerStatus;
  reason?: string;
  warnings: string[];
  original: Record<string, unknown>;
  wrapped?: Record<string, unknown>;
}

export interface InspectedConfig {
  target: ConfigTarget;
  exists: boolean;
  hasBackup: boolean;
  error?: string;
  servers: DiscoveredServer[];
  raw?: string;
  parsed?: Record<string, unknown>;
}

export interface WrapOptions {
  preset?: string;
  engineUrl?: string;
}

export interface DiscoverOptions {
  home?: string;
  cwd?: string;
  platform?: NodeJS.Platform;
  env?: NodeJS.ProcessEnv;
  agent?: string;
}

export interface InitDeps extends DiscoverOptions {
  log?: (line: string) => void;
}

export interface DoctorDeps extends DiscoverOptions {
  log?: (line: string) => void;
  fetchFn?: typeof fetch;
}

export interface DoctorResult {
  engineUrl: string;
  engineReachable: boolean;
  engineDetail: string;
  enforced: number;
  unenforced: number;
  skipped: number;
  errors: number;
  configs: InspectedConfig[];
}

export const ALL_AGENTS: readonly AgentKind[] = [
  "claude-code",
  "cursor",
  "claude-desktop",
  "codex",
  "gemini",
  "opencode",
  "vscode",
];

const URL_KEYS = ["url", "httpUrl", "http_url", "serverUrl"] as const;
type UrlKey = (typeof URL_KEYS)[number];

const REMOTE_TYPES = new Set(["http", "sse", "streamable-http", "streamableHttp"]);

const ENV_VAR_REF = /\$\{[A-Za-z_][A-Za-z0-9_]*\}/;

function isObject(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

// ─── Backup & Atomic File I/O ─────────────────────────────────────────────────

export function backupPath(filePath: string): string {
  return `${filePath}.lelu-backup`;
}

/**
 * Atomically replaces `file` using a temporary file in the same directory +
 * rename, so an interrupted write never corrupts a user's config. Follows
 * symlinks and preserves file permissions.
 */
export function atomicWriteFile(file: string, content: string, fallbackMode = 0o600): void {
  let target = file;
  let mode = fallbackMode;
  try {
    target = fs.realpathSync(file);
    mode = fs.statSync(target).mode & 0o777;
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code !== "ENOENT") throw err;
  }
  fs.mkdirSync(path.dirname(target), { recursive: true });
  const tmp = `${target}.lelu-${process.pid}-${Date.now()}-${Math.random().toString(16).slice(2, 8)}.tmp`;
  try {
    fs.writeFileSync(tmp, content, { mode });
    fs.chmodSync(tmp, mode);
    fs.renameSync(tmp, target);
  } catch (err) {
    fs.rmSync(tmp, { force: true });
    throw err;
  }
}

// ─── JSONC Parser ─────────────────────────────────────────────────────────────

/**
 * Strips `//` line comments, `/* ... *\/` block comments, and trailing commas
 * outside string literals, then parses JSON. Never corrupts URLs or comment-like
 * sequences inside strings.
 */
export function parseJsonc(raw: string): unknown {
  // Pass 1: strip comments outside strings, preserving newlines for diagnostics.
  let noComments = "";
  let inString = false;
  let escaped = false;
  for (let i = 0; i < raw.length; i++) {
    const ch = raw[i]!;
    const next = raw[i + 1];
    if (inString) {
      noComments += ch;
      if (escaped) {
        escaped = false;
      } else if (ch === "\\") {
        escaped = true;
      } else if (ch === '"') {
        inString = false;
      }
      continue;
    }
    if (ch === '"') {
      inString = true;
      noComments += ch;
      continue;
    }
    if (ch === "/" && next === "/") {
      i += 2;
      while (i < raw.length && raw[i] !== "\n") i++;
      if (i < raw.length && raw[i] === "\n") noComments += "\n";
      continue;
    }
    if (ch === "/" && next === "*") {
      i += 2;
      let closed = false;
      while (i < raw.length) {
        if (raw[i] === "*" && raw[i + 1] === "/") {
          i++;
          closed = true;
          break;
        }
        if (raw[i] === "\n") noComments += "\n";
        i++;
      }
      if (!closed) throw new SyntaxError("Unterminated block comment in JSONC");
      continue;
    }
    noComments += ch;
  }

  // Pass 2: strip trailing commas before `}` or `]` outside strings.
  let cleaned = "";
  inString = false;
  escaped = false;
  for (let i = 0; i < noComments.length; i++) {
    const ch = noComments[i]!;
    if (inString) {
      cleaned += ch;
      if (escaped) {
        escaped = false;
      } else if (ch === "\\") {
        escaped = true;
      } else if (ch === '"') {
        inString = false;
      }
      continue;
    }
    if (ch === '"') {
      inString = true;
      cleaned += ch;
      continue;
    }
    if (ch === ",") {
      let j = i + 1;
      while (j < noComments.length && /\s/.test(noComments[j]!)) j++;
      if (noComments[j] === "}" || noComments[j] === "]") continue;
    }
    cleaned += ch;
  }

  return JSON.parse(cleaned);
}

// ─── TOML Parser & Section-Preserving Updater ─────────────────────────────────

interface TomlSectionSpan {
  path: string[];
  isArrayTable: boolean;
  start: number;
  end: number;
}

interface ParsedToml {
  data: Record<string, unknown>;
  sections: TomlSectionSpan[];
}

/**
 * Recursive-descent TOML parser supporting multi-line arrays, commas/quotes
 * inside strings, basic/literal/multi-line strings, inline tables, dotted &
 * quoted keys, tables, array-of-tables, and comments. Also records section
 * byte offsets so Codex `config.toml` updates preserve all unrelated sections
 * and comments verbatim.
 */
export function parseTomlWithSpans(src: string): ParsedToml {
  const len = src.length;
  let pos = 0;
  let line = 1;

  function error(msg: string): never {
    throw new Error(`Invalid TOML at line ${line}: ${msg}`);
  }

  const peek = (offset = 0): string | undefined => src[pos + offset];

  const advance = (): string => {
    const ch = src[pos++]!;
    if (ch === "\n") line++;
    return ch;
  };

  const skipSpaces = () => {
    while (pos < len && (src[pos] === " " || src[pos] === "\t")) pos++;
  };

  const skipComment = () => {
    if (src[pos] === "#") {
      while (pos < len && src[pos] !== "\n") pos++;
    }
  };

  const skipWsAndComments = () => {
    while (pos < len) {
      const ch = src[pos]!;
      if (ch === " " || ch === "\t" || ch === "\r") {
        pos++;
      } else if (ch === "\n") {
        pos++;
        line++;
      } else if (ch === "#") {
        skipComment();
      } else {
        break;
      }
    }
  };

  const expectEndOfLine = () => {
    skipSpaces();
    skipComment();
    if (pos >= len) return;
    if (src[pos] === "\r" && src[pos + 1] === "\n") {
      pos += 2;
      line++;
      return;
    }
    if (src[pos] === "\n") {
      pos++;
      line++;
      return;
    }
    error(`unexpected character ${JSON.stringify(src[pos])}`);
  };

  const parseEscape = (): string => {
    if (pos >= len) error("unterminated escape sequence");
    const esc = advance();
    switch (esc) {
      case "b": return "\b";
      case "t": return "\t";
      case "n": return "\n";
      case "f": return "\f";
      case "r": return "\r";
      case '"': return '"';
      case "\\": return "\\";
      case "u": {
        const hex = src.slice(pos, pos + 4);
        if (!/^[0-9a-fA-F]{4}$/.test(hex)) error("invalid \\u escape");
        pos += 4;
        return String.fromCodePoint(parseInt(hex, 16));
      }
      case "U": {
        const hex = src.slice(pos, pos + 8);
        if (!/^[0-9a-fA-F]{8}$/.test(hex)) error("invalid \\U escape");
        pos += 8;
        return String.fromCodePoint(parseInt(hex, 16));
      }
      default:
        error(`unknown escape \\${esc}`);
    }
  };

  const parseBasicString = (): string => {
    advance(); // opening "
    if (src[pos] === '"' && src[pos + 1] === '"') {
      // Multi-line basic string """..."""
      pos += 2;
      if (src[pos] === "\r" && src[pos + 1] === "\n") {
        pos += 2;
        line++;
      } else if (src[pos] === "\n") {
        pos++;
        line++;
      }
      let out = "";
      while (pos < len) {
        if (src[pos] === '"' && src[pos + 1] === '"' && src[pos + 2] === '"') {
          pos += 3;
          // Up to two extra quotes allowed at the end
          while (src[pos] === '"' && out.length >= 0) {
            if (src[pos] === '"' && src[pos + 1] === '"' && src[pos + 2] === '"') break;
            out += '"';
            pos++;
          }
          return out;
        }
        const ch = advance();
        if (ch === "\\") {
          // Line-ending backslash trims following whitespace and newlines
          if (src[pos] === " " || src[pos] === "\t" || src[pos] === "\r" || src[pos] === "\n") {
            let sawNewline = false;
            while (pos < len && (src[pos] === " " || src[pos] === "\t" || src[pos] === "\r" || src[pos] === "\n")) {
              if (src[pos] === "\n") sawNewline = true;
              advance();
            }
            if (!sawNewline) error("invalid backslash whitespace escape");
            continue;
          }
          out += parseEscape();
        } else {
          out += ch;
        }
      }
      error("unterminated multi-line basic string");
    }

    let out = "";
    while (pos < len) {
      const ch = advance();
      if (ch === '"') return out;
      if (ch === "\n") error("unterminated basic string");
      if (ch === "\\") out += parseEscape();
      else out += ch;
    }
    error("unterminated basic string");
  };

  const parseLiteralString = (): string => {
    advance(); // opening '
    if (src[pos] === "'" && src[pos + 1] === "'") {
      pos += 2;
      if (src[pos] === "\r" && src[pos + 1] === "\n") {
        pos += 2;
        line++;
      } else if (src[pos] === "\n") {
        pos++;
        line++;
      }
      let out = "";
      while (pos < len) {
        if (src[pos] === "'" && src[pos + 1] === "'" && src[pos + 2] === "'") {
          pos += 3;
          return out;
        }
        out += advance();
      }
      error("unterminated multi-line literal string");
    }
    let out = "";
    while (pos < len) {
      const ch = advance();
      if (ch === "'") return out;
      if (ch === "\n") error("unterminated literal string");
      out += ch;
    }
    error("unterminated literal string");
  };

  const parseKeySegment = (): string => {
    skipSpaces();
    const ch = peek();
    if (ch === '"') return parseBasicString();
    if (ch === "'") return parseLiteralString();
    const start = pos;
    while (pos < len && /[A-Za-z0-9_-]/.test(src[pos]!)) pos++;
    if (pos === start) error(`expected key, got ${JSON.stringify(ch ?? "EOF")}`);
    return src.slice(start, pos);
  };

  const parseKeyPath = (): string[] => {
    const parts = [parseKeySegment()];
    while (true) {
      skipSpaces();
      if (src[pos] === ".") {
        pos++;
        parts.push(parseKeySegment());
      } else {
        break;
      }
    }
    return parts;
  };

  const parseArray = (): unknown[] => {
    advance(); // [
    const items: unknown[] = [];
    while (true) {
      skipWsAndComments();
      if (pos >= len) error("unterminated array");
      if (src[pos] === "]") {
        pos++;
        return items;
      }
      items.push(parseValue());
      skipWsAndComments();
      if (src[pos] === ",") {
        pos++;
        continue;
      }
      if (src[pos] === "]") {
        pos++;
        return items;
      }
      error(`expected ',' or ']' in array, got ${JSON.stringify(src[pos] ?? "EOF")}`);
    }
  };

  const parseInlineTable = (): Record<string, unknown> => {
    advance(); // {
    const obj: Record<string, unknown> = {};
    skipSpaces();
    if (src[pos] === "}") {
      pos++;
      return obj;
    }
    while (true) {
      skipSpaces();
      if (pos >= len) error("unterminated inline table");
      const keyPath = parseKeyPath();
      skipSpaces();
      if (src[pos] !== "=") error(`expected '=' in inline table, got ${JSON.stringify(src[pos] ?? "EOF")}`);
      pos++;
      skipSpaces();
      const val = parseValue();
      setNestedValue(obj, keyPath, val);
      skipSpaces();
      if (src[pos] === ",") {
        pos++;
        skipSpaces();
        if (src[pos] === "}") {
          pos++;
          return obj;
        }
        continue;
      }
      if (src[pos] === "}") {
        pos++;
        return obj;
      }
      error(`expected ',' or '}' in inline table, got ${JSON.stringify(src[pos] ?? "EOF")}`);
    }
  };

  const parseValue = (): unknown => {
    skipSpaces();
    if (pos >= len) error("expected value, got EOF");
    const ch = src[pos]!;
    if (ch === '"') return parseBasicString();
    if (ch === "'") return parseLiteralString();
    if (ch === "[") return parseArray();
    if (ch === "{") return parseInlineTable();

    // Bare scalar: boolean, number, or date/time
    const start = pos;
    while (pos < len && !/[\s,#\]}\r\n]/.test(src[pos]!)) pos++;
    const token = src.slice(start, pos);
    if (!token) error(`unexpected character ${JSON.stringify(ch)}`);
    if (token === "true") return true;
    if (token === "false") return false;
    if (/^[+-]?(?:0x[0-9a-fA-F_]+|0o[0-7_]+|0b[01_]+|[0-9][0-9_]*)$/.test(token)) {
      const cleaned = token.replace(/_/g, "");
      return Number(cleaned);
    }
    if (/^[+-]?(?:inf|nan|[0-9][0-9_]*(?:\.[0-9][0-9_]*)?(?:[eE][+-]?[0-9][0-9_]*)?)$/.test(token)) {
      const cleaned = token.replace(/_/g, "");
      if (cleaned === "inf" || cleaned === "+inf") return Infinity;
      if (cleaned === "-inf") return -Infinity;
      if (cleaned === "nan" || cleaned === "+nan" || cleaned === "-nan") return NaN;
      return Number(cleaned);
    }
    // ISO-like date/time literal
    if (/^\d{4}-\d{2}-\d{2}/.test(token) || /^\d{2}:\d{2}:\d{2}/.test(token)) {
      return token;
    }
    error(`invalid value ${JSON.stringify(token)}`);
  };

  const setNestedValue = (target: Record<string, unknown>, keyPath: string[], value: unknown) => {
    let cur = target;
    for (let i = 0; i < keyPath.length - 1; i++) {
      const k = keyPath[i]!;
      const existing = cur[k];
      if (existing === undefined) {
        const next: Record<string, unknown> = {};
        cur[k] = next;
        cur = next;
      } else if (isObject(existing)) {
        cur = existing;
      } else {
        error(`cannot assign dotted key "${keyPath.join(".")}" through non-table`);
      }
    }
    const last = keyPath[keyPath.length - 1]!;
    cur[last] = value;
  };

  const root: Record<string, unknown> = {};
  let currentTable: Record<string, unknown> = root;
  const sections: TomlSectionSpan[] = [];
  let activeSection: TomlSectionSpan | undefined;

  while (pos < len) {
    skipWsAndComments();
    if (pos >= len) break;

    const lineStart = pos;
    if (src[pos] === "[") {
      if (activeSection) activeSection.end = lineStart;
      const isArrayTable = src[pos + 1] === "[";
      pos += isArrayTable ? 2 : 1;
      const headerPath = parseKeyPath();
      skipSpaces();
      if (isArrayTable) {
        if (src[pos] !== "]" || src[pos + 1] !== "]") error("expected ']]' to close array-of-tables header");
        pos += 2;
      } else {
        if (src[pos] !== "]") error("expected ']' to close table header");
        pos += 1;
      }
      expectEndOfLine();

      activeSection = { path: headerPath, isArrayTable, start: lineStart, end: len };
      sections.push(activeSection);

      if (isArrayTable) {
        let cur = root;
        for (let i = 0; i < headerPath.length - 1; i++) {
          const k = headerPath[i]!;
          if (!isObject(cur[k])) cur[k] = {};
          cur = cur[k] as Record<string, unknown>;
        }
        const last = headerPath[headerPath.length - 1]!;
        if (!Array.isArray(cur[last])) cur[last] = [];
        const entry: Record<string, unknown> = {};
        (cur[last] as unknown[]).push(entry);
        currentTable = entry;
      } else {
        let cur = root;
        for (const k of headerPath) {
          const existing = cur[k];
          if (existing === undefined) {
            const next: Record<string, unknown> = {};
            cur[k] = next;
            cur = next;
          } else if (Array.isArray(existing) && existing.length > 0 && isObject(existing[existing.length - 1])) {
            cur = existing[existing.length - 1] as Record<string, unknown>;
          } else if (isObject(existing)) {
            cur = existing;
          } else {
            error(`cannot define table [${headerPath.join(".")}] over non-table`);
          }
        }
        currentTable = cur;
      }
      continue;
    }

    const keyPath = parseKeyPath();
    skipSpaces();
    if (src[pos] !== "=") error(`expected '=' after key "${keyPath.join(".")}"`);
    pos++;
    const value = parseValue();
    expectEndOfLine();
    setNestedValue(currentTable, keyPath, value);
  }

  if (activeSection) activeSection.end = len;
  return { data: root, sections };
}

export function parseToml(src: string): Record<string, unknown> {
  return parseTomlWithSpans(src).data;
}

function tomlKey(k: string): string {
  return /^[A-Za-z0-9_-]+$/.test(k) ? k : tomlString(k);
}

function tomlString(s: string): string {
  let out = '"';
  for (const ch of s) {
    switch (ch) {
      case "\\": out += "\\\\"; break;
      case '"': out += '\\"'; break;
      case "\b": out += "\\b"; break;
      case "\f": out += "\\f"; break;
      case "\n": out += "\\n"; break;
      case "\r": out += "\\r"; break;
      case "\t": out += "\\t"; break;
      default: {
        const code = ch.codePointAt(0)!;
        if (code < 0x20 || code === 0x7f) {
          out += `\\u${code.toString(16).padStart(4, "0")}`;
        } else {
          out += ch;
        }
      }
    }
  }
  return `${out}"`;
}

function tomlValue(v: unknown): string {
  if (typeof v === "string") return tomlString(v);
  if (typeof v === "boolean") return v ? "true" : "false";
  if (typeof v === "number") return String(v);
  if (Array.isArray(v)) return `[${v.map(tomlValue).join(", ")}]`;
  if (isObject(v)) {
    const entries = Object.entries(v).map(([k, val]) => `${tomlKey(k)} = ${tomlValue(val)}`);
    return `{ ${entries.join(", ")} }`;
  }
  return tomlString(String(v));
}

function serializeTomlServer(name: string, entry: Record<string, unknown>): string {
  const lines: string[] = [`[mcp_servers.${tomlKey(name)}]`];
  const subtables: Array<[string, Record<string, unknown>]> = [];
  for (const [k, v] of Object.entries(entry)) {
    if (v === undefined) continue;
    if (isObject(v)) {
      // Keep `_lelu` as a compact inline table; serialize larger maps like env/http_headers as subtables.
      if (k === "_lelu") {
        lines.push(`${tomlKey(k)} = ${tomlValue(v)}`);
      } else {
        subtables.push([k, v]);
      }
    } else {
      lines.push(`${tomlKey(k)} = ${tomlValue(v)}`);
    }
  }
  for (const [subKey, subObj] of subtables) {
    lines.push("");
    lines.push(`[mcp_servers.${tomlKey(name)}.${tomlKey(subKey)}]`);
    for (const [k, v] of Object.entries(subObj)) {
      if (v === undefined) continue;
      lines.push(`${tomlKey(k)} = ${tomlValue(v)}`);
    }
  }
  return `${lines.join("\n")}\n`;
}

/**
 * Updates only the specified `[mcp_servers.<name>]` sections in a Codex
 * `config.toml` file, leaving all other sections and comments intact.
 */
export function updateCodexToml(raw: string, updatedServers: Record<string, Record<string, unknown>>): string {
  const { sections } = parseTomlWithSpans(raw);
  const targetNames = new Set(Object.keys(updatedServers));
  if (targetNames.size === 0) return raw;

  // Group spans by server name (including subtables like [mcp_servers.<name>.env]).
  const replacements: Array<{ start: number; end: number; text: string }> = [];
  const handled = new Set<string>();

  for (const span of sections) {
    if (span.path.length < 2 || span.path[0] !== "mcp_servers") continue;
    const serverName = span.path[1]!;
    if (!targetNames.has(serverName)) continue;

    if (!handled.has(serverName)) {
      handled.add(serverName);
      const serialized = serializeTomlServer(serverName, updatedServers[serverName]!);
      // Preserve a trailing blank line if there's another section after this span.
      const suffix = span.end < raw.length ? "\n" : "";
      replacements.push({ start: span.start, end: span.end, text: serialized + suffix });
    } else {
      // Subtable belonging to the same server: already emitted in serializeTomlServer.
      replacements.push({ start: span.start, end: span.end, text: "" });
    }
  }

  // Apply replacements from end to start so offsets stay valid.
  replacements.sort((a, b) => b.start - a.start);
  let out = raw;
  for (const r of replacements) {
    out = out.slice(0, r.start) + r.text + out.slice(r.end);
  }

  // Verify the resulting TOML parses cleanly.
  parseTomlWithSpans(out);
  return out;
}

// ─── Config Discovery ─────────────────────────────────────────────────────────

/**
 * Returns every candidate agent config file for the given platform, home, cwd,
 * and env, deduplicated by resolved path.
 */
export function discoverConfigTargets(opts: DiscoverOptions = {}): ConfigTarget[] {
  const home = opts.home ?? os.homedir();
  const cwd = opts.cwd ?? process.cwd();
  const platform = opts.platform ?? process.platform;
  const env = opts.env ?? process.env;

  if (opts.agent && !(ALL_AGENTS as readonly string[]).includes(opts.agent)) {
    throw new Error(`Unknown agent "${opts.agent}". Use one of: ${ALL_AGENTS.join(", ")}.`);
  }

  const claudeDesktopPath =
    platform === "darwin"
      ? path.join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json")
      : platform === "win32"
        ? path.join(env["APPDATA"] || path.join(home, "AppData", "Roaming"), "Claude", "claude_desktop_config.json")
        : path.join(env["XDG_CONFIG_HOME"] || path.join(home, ".config"), "Claude", "claude_desktop_config.json");

  const vscodeUserPath =
    platform === "darwin"
      ? path.join(home, "Library", "Application Support", "Code", "User", "mcp.json")
      : platform === "win32"
        ? path.join(env["APPDATA"] || path.join(home, "AppData", "Roaming"), "Code", "User", "mcp.json")
        : path.join(env["XDG_CONFIG_HOME"] || path.join(home, ".config"), "Code", "User", "mcp.json");

  const codexDir = env["CODEX_HOME"] || path.join(home, ".codex");
  const claudeDir = env["CLAUDE_CONFIG_DIR"] || home;
  const xdgConfig = env["XDG_CONFIG_HOME"] || path.join(home, ".config");

  const candidates: ConfigTarget[] = [
    {
      agent: "claude-code",
      agentName: "Claude Code",
      scope: "user",
      path: path.join(claudeDir, ".claude.json"),
      format: "json",
      containerKey: "mcpServers",
    },
    {
      agent: "claude-code",
      agentName: "Claude Code",
      scope: "project",
      path: path.join(cwd, ".mcp.json"),
      format: "json",
      containerKey: "mcpServers",
    },
    {
      agent: "cursor",
      agentName: "Cursor",
      scope: "user",
      path: path.join(home, ".cursor", "mcp.json"),
      format: "json",
      containerKey: "mcpServers",
    },
    {
      agent: "cursor",
      agentName: "Cursor",
      scope: "project",
      path: path.join(cwd, ".cursor", "mcp.json"),
      format: "json",
      containerKey: "mcpServers",
    },
    {
      agent: "claude-desktop",
      agentName: "Claude Desktop",
      scope: "user",
      path: claudeDesktopPath,
      format: "json",
      containerKey: "mcpServers",
    },
    {
      agent: "codex",
      agentName: "Codex CLI",
      scope: "user",
      path: path.join(codexDir, "config.toml"),
      format: "toml",
      containerKey: "mcp_servers",
    },
    {
      agent: "gemini",
      agentName: "Gemini CLI",
      scope: "user",
      path: path.join(home, ".gemini", "settings.json"),
      format: "json",
      containerKey: "mcpServers",
    },
    {
      agent: "gemini",
      agentName: "Gemini CLI",
      scope: "project",
      path: path.join(cwd, ".gemini", "settings.json"),
      format: "json",
      containerKey: "mcpServers",
    },
    {
      agent: "opencode",
      agentName: "OpenCode",
      scope: "user",
      path: path.join(xdgConfig, "opencode", "opencode.json"),
      format: "opencode",
      containerKey: "mcp",
    },
    {
      agent: "opencode",
      agentName: "OpenCode",
      scope: "project",
      path: path.join(cwd, "opencode.json"),
      format: "opencode",
      containerKey: "mcp",
    },
    {
      agent: "vscode",
      agentName: "VS Code / Copilot",
      scope: "user",
      path: vscodeUserPath,
      format: "jsonc",
      containerKey: "servers",
    },
    {
      agent: "vscode",
      agentName: "VS Code / Copilot",
      scope: "project",
      path: path.join(cwd, ".vscode", "mcp.json"),
      format: "jsonc",
      containerKey: "servers",
    },
  ];

  const seen = new Set<string>();
  const out: ConfigTarget[] = [];
  for (const c of candidates) {
    if (opts.agent && c.agent !== opts.agent) continue;
    const resolved = path.resolve(c.path);
    if (seen.has(resolved)) continue;
    seen.add(resolved);
    out.push({ ...c, path: resolved });
  }
  return out;
}

// ─── Server Classification, Wrapping & Unwrapping ─────────────────────────────

function commandTokens(entry: Record<string, unknown>, format: ConfigFormat): string[] | undefined {
  if (format === "opencode") {
    if (Array.isArray(entry["command"]) && entry["command"].every((x) => typeof x === "string") && entry["command"].length > 0) {
      return entry["command"] as string[];
    }
    return undefined;
  }
  if (typeof entry["command"] !== "string" || !entry["command"].trim()) return undefined;
  const rawArgs = entry["args"];
  const args = Array.isArray(rawArgs) ? rawArgs.filter((x): x is string => typeof x === "string") : [];
  return [entry["command"], ...args];
}

function isLeluBinaryToken(token: string): boolean {
  const base = path.basename(token);
  return base === "lelu-mcp" || base.startsWith("lelu-mcp@");
}

/** True when a command/args invocation runs `lelu-mcp proxy`. */
export function isWrappedWithProxy(entry: Record<string, unknown>, format: ConfigFormat): boolean {
  const tokens = commandTokens(entry, format);
  if (!tokens) return false;
  for (let i = 0; i < tokens.length - 1; i++) {
    if (isLeluBinaryToken(tokens[i]!) && tokens[i + 1] === "proxy") return true;
  }
  return false;
}

/** True when a server entry is Lelu's own MCP server (not an upstream to wrap). */
export function isLeluSelfServer(name: string, entry: Record<string, unknown>, format: ConfigFormat): boolean {
  const lower = name.trim().toLowerCase();
  if (lower === "lelu" || lower === "lelu-mcp") return true;
  const tokens = commandTokens(entry, format);
  if (!tokens) return false;
  for (let i = 0; i < tokens.length - 1; i++) {
    if (isLeluBinaryToken(tokens[i]!) && (tokens[i + 1] === "start" || tokens[i + 1] === "gateway")) {
      return true;
    }
  }
  return false;
}

function findUrlKey(entry: Record<string, unknown>): UrlKey | undefined {
  for (const key of URL_KEYS) {
    if (typeof entry[key] === "string" && entry[key].trim() !== "") return key;
  }
  return undefined;
}

interface ExtractedHeader {
  name: string;
  value: string;
  isLiteral: boolean;
}

function extractRemoteHeaders(entry: Record<string, unknown>, format: ConfigFormat): {
  headers: ExtractedHeader[];
  headersKey?: string;
} {
  const headers: ExtractedHeader[] = [];
  let headersKey: string | undefined;

  const rawHeaders = isObject(entry["headers"])
    ? (headersKey = "headers", entry["headers"])
    : format === "toml" && isObject(entry["http_headers"])
      ? (headersKey = "http_headers", entry["http_headers"])
      : undefined;

  if (rawHeaders) {
    for (const [k, v] of Object.entries(rawHeaders)) {
      if (typeof v !== "string") continue;
      headers.push({ name: k, value: v, isLiteral: !ENV_VAR_REF.test(v) });
    }
  }

  // Codex CLI supports `env_http_headers = { "Authorization" = "MY_TOKEN" }` and `bearer_token_env_var = "MY_TOKEN"`.
  if (format === "toml" && isObject(entry["env_http_headers"])) {
    for (const [k, v] of Object.entries(entry["env_http_headers"])) {
      if (typeof v !== "string" || !v.trim()) continue;
      headers.push({ name: k, value: `\${${v.trim()}}`, isLiteral: false });
    }
  }
  if (format === "toml" && typeof entry["bearer_token_env_var"] === "string" && entry["bearer_token_env_var"].trim()) {
    const varName = entry["bearer_token_env_var"].trim();
    headers.push({ name: "Authorization", value: `Bearer \${${varName}}`, isLiteral: false });
  }

  return { headers, headersKey };
}

function buildProxyPrefixArgs(serverName: string, opts: WrapOptions): string[] {
  const args = ["-y", "lelu-mcp", "proxy", "--server-name", serverName];
  if (opts.preset) args.push("--preset", opts.preset);
  if (opts.engineUrl) args.push("--engine-url", opts.engineUrl);
  return args;
}

/**
 * Wraps a single MCP server entry to route through `lelu-mcp proxy`.
 * Preserves env vars, headers, `${VAR}` references, and stores minimal `_lelu`
 * metadata on remote servers so `--undo` can restore the exact original
 * transport key (`url`/`httpUrl`/`http_url`) and `type`.
 */
export function wrapServerEntry(
  serverName: string,
  entry: Record<string, unknown>,
  format: ConfigFormat,
  opts: WrapOptions = {},
  configPathForWarning = "",
): { wrapped: Record<string, unknown>; transport: "stdio" | "remote"; warnings: string[] } | undefined {
  const warnings: string[] = [];
  const urlKey = findUrlKey(entry);
  const tokens = commandTokens(entry, format);

  if (urlKey) {
    const url = (entry[urlKey] as string).trim();
    const { headers, headersKey } = extractRemoteHeaders(entry, format);
    const proxyArgs = [...buildProxyPrefixArgs(serverName, opts), "--url", url];

    for (const h of headers) {
      proxyArgs.push("--header", `${h.name}: ${h.value}`);
      if (h.isLiteral) {
        const where = configPathForWarning ? ` in ${configPathForWarning}` : "";
        warnings.push(
          `Warning: server "${serverName}"${where} has a literal value in header "${h.name}"; ` +
          `use \${VAR} with an env var instead so secrets stay out of proxy args.`,
        );
      }
    }

    const out: Record<string, unknown> = { ...entry };
    delete out[urlKey];
    delete out["headers"];
    if (format === "toml") {
      delete out["http_headers"];
      delete out["env_http_headers"];
      delete out["bearer_token_env_var"];
    }

    const origType = typeof entry["type"] === "string" ? entry["type"] : undefined;
    const meta: Record<string, unknown> = { urlKey };
    if (origType) meta["type"] = origType;
    if (headersKey && headersKey !== "headers") meta["headersKey"] = headersKey;

    if (format === "opencode") {
      out["type"] = "local";
      out["command"] = ["npx", ...proxyArgs];
      out["_lelu"] = meta;
    } else {
      if (origType && REMOTE_TYPES.has(origType)) {
        out["type"] = "stdio";
      }
      out["command"] = "npx";
      out["args"] = proxyArgs;
      out["_lelu"] = meta;
    }
    return { wrapped: out, transport: "remote", warnings };
  }

  if (tokens) {
    const proxyArgs = [...buildProxyPrefixArgs(serverName, opts), "--", ...tokens];
    const out: Record<string, unknown> = { ...entry };
    if (format === "opencode") {
      out["type"] = "local";
      out["command"] = ["npx", ...proxyArgs];
    } else {
      out["command"] = "npx";
      out["args"] = proxyArgs;
    }
    return { wrapped: out, transport: "stdio", warnings };
  }

  return undefined;
}

/**
 * Unwraps a `lelu-mcp proxy`-wrapped server entry back to its original config
 * using proxy flags and `_lelu` metadata, removing `_lelu` cleanly.
 * Returns undefined if the entry is not wrapped.
 */
export function unwrapServerEntry(
  entry: Record<string, unknown>,
  format: ConfigFormat,
): Record<string, unknown> | undefined {
  if (!isWrappedWithProxy(entry, format)) return undefined;
  const tokens = commandTokens(entry, format)!;
  const proxyIdx = tokens.findIndex((t, i) => i < tokens.length - 1 && isLeluBinaryToken(t) && tokens[i + 1] === "proxy");
  if (proxyIdx < 0) return undefined;
  const proxyArgs = tokens.slice(proxyIdx + 2);

  const meta = isObject(entry["_lelu"]) ? entry["_lelu"] : undefined;
  const out: Record<string, unknown> = { ...entry };
  delete out["_lelu"];

  const dashDash = proxyArgs.indexOf("--");
  if (dashDash >= 0 && dashDash < proxyArgs.length - 1) {
    const orig = proxyArgs.slice(dashDash + 1);
    if (format === "opencode") {
      out["command"] = orig;
    } else {
      out["command"] = orig[0]!;
      if (orig.length > 1) out["args"] = orig.slice(1);
      else delete out["args"];
    }
    return out;
  }

  // Remote server wrapped with --url
  let url: string | undefined;
  const headers: Record<string, string> = {};
  for (let i = 0; i < proxyArgs.length; i++) {
    if (proxyArgs[i] === "--url" && i + 1 < proxyArgs.length) {
      url = proxyArgs[++i]!;
    } else if (proxyArgs[i] === "--header" && i + 1 < proxyArgs.length) {
      const raw = proxyArgs[++i]!;
      const colon = raw.indexOf(":");
      if (colon > 0) {
        headers[raw.slice(0, colon).trim()] = raw.slice(colon + 1).trim();
      }
    }
  }
  if (!url) return undefined;

  delete out["command"];
  delete out["args"];

  const urlKey = typeof meta?.["urlKey"] === "string" ? meta["urlKey"] : "url";
  const origType = typeof meta?.["type"] === "string" ? meta["type"] : undefined;
  const headersKey = typeof meta?.["headersKey"] === "string" ? meta["headersKey"] : "headers";

  if (origType) {
    out["type"] = origType;
  } else if (out["type"] === "stdio" && meta) {
    delete out["type"];
  }
  out[urlKey] = url;
  if (Object.keys(headers).length > 0) {
    out[headersKey] = headers;
  }
  return out;
}

// ─── Inspecting Config Files ──────────────────────────────────────────────────

function extractServersMap(
  parsed: Record<string, unknown>,
  target: ConfigTarget,
): { servers: Record<string, unknown>; openCodeLegacy?: boolean } | undefined {
  if (target.format === "opencode") {
    const mcp = parsed["mcp"];
    if (!isObject(mcp)) return undefined;
    if (isObject(mcp["servers"])) return { servers: mcp["servers"], openCodeLegacy: false };
    // Legacy OpenCode layout puts server entries directly under `mcp`
    const legacy: Record<string, unknown> = {};
    for (const [k, v] of Object.entries(mcp)) {
      if (isObject(v)) legacy[k] = v;
    }
    return Object.keys(legacy).length > 0 ? { servers: legacy, openCodeLegacy: true } : undefined;
  }
  const container = parsed[target.containerKey];
  if (!isObject(container)) return undefined;
  return { servers: container };
}

export function inspectConfigTarget(target: ConfigTarget, wrapOpts: WrapOptions = {}): InspectedConfig {
  const hasBackup = fs.existsSync(backupPath(target.path));
  let raw: string;
  try {
    raw = fs.readFileSync(target.path, "utf8");
  } catch (err) {
    const code = (err as NodeJS.ErrnoException).code;
    if (code === "ENOENT") {
      return { target, exists: false, hasBackup, servers: [] };
    }
    return {
      target,
      exists: true,
      hasBackup,
      error: `Cannot read ${target.path}: ${(err as Error).message}`,
      servers: [],
    };
  }

  if (!raw.trim()) {
    return { target, exists: true, hasBackup, raw, parsed: {}, servers: [] };
  }

  let parsedUnknown: unknown;
  try {
    if (target.format === "toml") {
      parsedUnknown = parseToml(raw);
    } else if (target.format === "jsonc") {
      parsedUnknown = parseJsonc(raw);
    } else {
      parsedUnknown = JSON.parse(raw);
    }
  } catch (err) {
    return {
      target,
      exists: true,
      hasBackup,
      raw,
      error: `Failed to parse ${target.path}: ${(err as Error).message}`,
      servers: [],
    };
  }

  if (!isObject(parsedUnknown)) {
    return {
      target,
      exists: true,
      hasBackup,
      raw,
      error: `${target.path} does not contain a top-level object`,
      servers: [],
    };
  }

  const extracted = extractServersMap(parsedUnknown, target);
  if (!extracted) {
    return { target, exists: true, hasBackup, raw, parsed: parsedUnknown, servers: [] };
  }

  const servers: DiscoveredServer[] = [];
  for (const [name, value] of Object.entries(extracted.servers)) {
    if (!isObject(value)) continue;
    if (isLeluSelfServer(name, value, target.format)) {
      servers.push({
        name,
        transport: findUrlKey(value) ? "remote" : "stdio",
        status: "skipped_lelu",
        reason: "Lelu server itself",
        warnings: [],
        original: value,
      });
      continue;
    }
    if (isWrappedWithProxy(value, target.format)) {
      const tokens = commandTokens(value, target.format) ?? [];
      servers.push({
        name,
        transport: tokens.includes("--url") ? "remote" : "stdio",
        status: "already_wrapped",
        reason: "Already wrapped with lelu-mcp proxy",
        warnings: [],
        original: value,
      });
      continue;
    }
    const result = wrapServerEntry(name, value, target.format, wrapOpts, target.path);
    if (!result) {
      servers.push({
        name,
        transport: "unknown",
        status: "unsupported",
        reason: "No command or remote URL found",
        warnings: [],
        original: value,
      });
      continue;
    }
    servers.push({
      name,
      transport: result.transport,
      status: "to_wrap",
      warnings: result.warnings,
      original: value,
      wrapped: result.wrapped,
    });
  }

  return { target, exists: true, hasBackup, raw, parsed: parsedUnknown, servers };
}

export function discoverConfigs(opts: DiscoverOptions = {}, wrapOpts: WrapOptions = {}): InspectedConfig[] {
  return discoverConfigTargets(opts)
    .map((t) => inspectConfigTarget(t, wrapOpts))
    .filter((c) => c.exists || c.hasBackup);
}

// ─── Applying Writes & Undo ───────────────────────────────────────────────────

function applyServerUpdatesToContent(
  config: InspectedConfig,
  updates: Record<string, Record<string, unknown>>,
): string {
  if (config.target.format === "toml") {
    return updateCodexToml(config.raw ?? "", updates);
  }
  const parsed = config.parsed ?? {};
  const next: Record<string, unknown> = { ...parsed };

  if (config.target.format === "opencode") {
    const mcp = isObject(next["mcp"]) ? { ...next["mcp"] } : {};
    if (isObject(mcp["servers"])) {
      mcp["servers"] = { ...mcp["servers"], ...updates };
    } else {
      Object.assign(mcp, updates);
    }
    next["mcp"] = mcp;
  } else {
    const container = isObject(next[config.target.containerKey])
      ? { ...(next[config.target.containerKey] as Record<string, unknown>) }
      : {};
    Object.assign(container, updates);
    next[config.target.containerKey] = container;
  }

  return `${JSON.stringify(next, null, 2)}\n`;
}

export interface WriteFileResult {
  path: string;
  wrappedCount: number;
  backupCreated: boolean;
  error?: string;
}

export function writeWrappedConfig(config: InspectedConfig): WriteFileResult {
  const toWrap = config.servers.filter((s) => s.status === "to_wrap" && s.wrapped);
  if (toWrap.length === 0) {
    return { path: config.target.path, wrappedCount: 0, backupCreated: false };
  }

  const updates: Record<string, Record<string, unknown>> = {};
  for (const s of toWrap) updates[s.name] = s.wrapped!;

  try {
    const updatedContent = applyServerUpdatesToContent(config, updates);
    const bkp = backupPath(config.target.path);
    let backupCreated = false;
    if (!fs.existsSync(bkp) && config.raw !== undefined) {
      atomicWriteFile(bkp, config.raw);
      backupCreated = true;
    }
    atomicWriteFile(config.target.path, updatedContent);
    return { path: config.target.path, wrappedCount: toWrap.length, backupCreated };
  } catch (err) {
    return {
      path: config.target.path,
      wrappedCount: 0,
      backupCreated: false,
      error: (err as Error).message,
    };
  }
}

export interface UndoFileResult {
  path: string;
  restored: boolean;
  method?: "backup" | "unwrap";
  error?: string;
}

export function undoConfig(config: InspectedConfig): UndoFileResult {
  const bkp = backupPath(config.target.path);
  try {
    if (fs.existsSync(bkp)) {
      const originalRaw = fs.readFileSync(bkp, "utf8");
      atomicWriteFile(config.target.path, originalRaw);
      fs.rmSync(bkp, { force: true });
      return { path: config.target.path, restored: true, method: "backup" };
    }

    // Fallback: unwrap wrapped entries in-place using `_lelu` metadata if no backup exists.
    const updates: Record<string, Record<string, unknown>> = {};
    for (const s of config.servers) {
      if (s.status !== "already_wrapped") continue;
      const unwrapped = unwrapServerEntry(s.original, config.target.format);
      if (unwrapped) updates[s.name] = unwrapped;
    }
    if (Object.keys(updates).length === 0) {
      return { path: config.target.path, restored: false };
    }
    const updatedContent = applyServerUpdatesToContent(config, updates);
    atomicWriteFile(config.target.path, updatedContent);
    return { path: config.target.path, restored: true, method: "unwrap" };
  } catch (err) {
    return { path: config.target.path, restored: false, error: (err as Error).message };
  }
}

// ─── CLI Entry Points ─────────────────────────────────────────────────────────

/** Runs `lelu-mcp init`. Returns the exit code. */
export async function runInit(flags: Record<string, string>, deps: InitDeps = {}): Promise<number> {
  const log = deps.log ?? console.log;
  const writeMode = flags["write"] === "true";
  const undoMode = flags["undo"] === "true";

  if (writeMode && undoMode) {
    log("Cannot combine --write and --undo.");
    return 1;
  }

  if (flags["preset"] && !(POLICY_PRESETS as readonly string[]).includes(flags["preset"])) {
    log(`Unknown policy preset "${flags["preset"]}". Use one of: ${POLICY_PRESETS.join(", ")}.`);
    return 1;
  }

  const wrapOpts: WrapOptions = {
    ...(flags["preset"] ? { preset: flags["preset"] } : {}),
    ...(flags["engine-url"] ? { engineUrl: flags["engine-url"] } : {}),
  };

  let configs: InspectedConfig[];
  try {
    configs = discoverConfigs(
      {
        home: deps.home,
        cwd: deps.cwd,
        platform: deps.platform,
        env: deps.env,
        agent: flags["agent"] ?? deps.agent,
      },
      wrapOpts,
    );
  } catch (err) {
    log((err as Error).message);
    return 1;
  }

  if (undoMode) {
    let restoredCount = 0;
    let errorCount = 0;
    for (const c of configs) {
      const res = undoConfig(c);
      if (res.error) {
        errorCount++;
        log(`✗ ${c.target.agentName} (${c.target.path}): ${res.error}`);
      } else if (res.restored) {
        restoredCount++;
        const how = res.method === "backup" ? "restored from backup" : "unwrapped";
        log(`✓ ${c.target.agentName} (${c.target.path}): ${how}`);
      }
    }
    if (restoredCount === 0 && errorCount === 0) {
      log("Nothing to undo: no backups or lelu-wrapped servers found.");
    }
    return errorCount > 0 ? 1 : 0;
  }

  if (configs.length === 0) {
    log("No MCP agent configuration files found.");
    return 0;
  }

  let totalToWrap = 0;
  let totalAlreadyWrapped = 0;
  let totalErrors = 0;

  for (const c of configs) {
    log(`${c.target.agentName} (${c.target.scope}): ${c.target.path}`);
    if (c.error) {
      totalErrors++;
      log(`  ! ${c.error}`);
      continue;
    }
    if (c.servers.length === 0) {
      log("  (no MCP servers configured)");
      continue;
    }
    for (const s of c.servers) {
      if (s.status === "to_wrap") {
        totalToWrap++;
        log(`  + [WRAP] ${s.name} (${s.transport})`);
        if (!writeMode && s.wrapped) {
          const preview = JSON.stringify(s.wrapped);
          log(`      -> ${preview}`);
        }
        for (const w of s.warnings) log(`    ! ${w}`);
      } else if (s.status === "already_wrapped") {
        totalAlreadyWrapped++;
        log(`  ✓ [ALREADY ENFORCED] ${s.name} (${s.transport})`);
      } else if (s.status === "skipped_lelu") {
        log(`  - [SKIP] ${s.name} (${s.reason})`);
      } else {
        log(`  ? [UNSUPPORTED] ${s.name} (${s.reason})`);
      }
    }
  }

  if (!writeMode) {
    log("");
    if (totalToWrap > 0) {
      log(`Dry run: ${totalToWrap} server(s) would be wrapped (${totalAlreadyWrapped} already enforced).`);
      log('Run "npx lelu-mcp init --write" to apply these changes (backups are created automatically).');
    } else {
      log(`Dry run: nothing to change (${totalAlreadyWrapped} server(s) already enforced).`);
    }
    return totalErrors > 0 ? 1 : 0;
  }

  log("");
  let writtenFiles = 0;
  let wrappedServers = 0;
  for (const c of configs) {
    if (c.error) continue;
    const res = writeWrappedConfig(c);
    if (res.error) {
      totalErrors++;
      log(`✗ Failed to write ${res.path}: ${res.error}`);
    } else if (res.wrappedCount > 0) {
      writtenFiles++;
      wrappedServers += res.wrappedCount;
      const bkpNote = res.backupCreated ? ` (backup: ${backupPath(res.path)})` : "";
      log(`✓ Updated ${res.path}: wrapped ${res.wrappedCount} server(s)${bkpNote}`);
    }
  }

  if (writtenFiles === 0 && totalErrors === 0) {
    log("No files changed (all discovered servers are already wrapped or skipped).");
  } else if (writtenFiles > 0) {
    log(`Done: wrapped ${wrappedServers} server(s) across ${writtenFiles} file(s). Run "npx lelu-mcp init --undo" to revert.`);
  }
  return totalErrors > 0 ? 1 : 0;
}

/** Resolves which engine URL `doctor` should check. */
export function resolveDoctorEngineUrl(flags: Record<string, string>, env: NodeJS.ProcessEnv = process.env): string {
  const explicit = flags["engine-url"] || env["LELU_ENGINE_URL"];
  if (explicit) return explicit.replace(/\/+$/, "");
  const homeDir = env["LELU_HOME"] || leluHome();
  const running = runningEngines(homeDir);
  if (running.length > 0) return running[0]!.url.replace(/\/+$/, "");
  return "http://localhost:8082";
}

/** Checks engine health and inspects all discovered MCP configs. */
export async function diagnose(flags: Record<string, string>, deps: DoctorDeps = {}): Promise<DoctorResult> {
  const env = deps.env ?? process.env;
  const fetchFn = deps.fetchFn ?? fetch;
  const timeoutMs = flags["timeout"] ? parseInt(flags["timeout"], 10) : 3_000;
  const engineUrl = resolveDoctorEngineUrl(flags, env);

  let engineReachable = false;
  let engineDetail = "";
  try {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), timeoutMs);
    try {
      const headers: Record<string, string> = {};
      const apiKey = flags["api-key"] ?? env["LELU_API_KEY"];
      if (apiKey) headers["Authorization"] = `Bearer ${apiKey}`;
      const res = await fetchFn(`${engineUrl}/healthz`, { method: "GET", headers, signal: controller.signal });
      if (res.ok) {
        engineReachable = true;
        engineDetail = `HTTP ${res.status}`;
      } else {
        engineDetail = `HTTP ${res.status}`;
      }
    } finally {
      clearTimeout(timer);
    }
  } catch (err) {
    engineDetail = err instanceof Error ? err.message : String(err);
  }

  const configs = discoverConfigs({
    home: deps.home,
    cwd: deps.cwd,
    platform: deps.platform,
    env,
  });

  let enforced = 0;
  let unenforced = 0;
  let skipped = 0;
  let errors = 0;

  for (const c of configs) {
    if (c.error) {
      errors++;
      continue;
    }
    for (const s of c.servers) {
      if (s.status === "already_wrapped") enforced++;
      else if (s.status === "skipped_lelu") skipped++;
      else unenforced++;
    }
  }

  return { engineUrl, engineReachable, engineDetail, enforced, unenforced, skipped, errors, configs };
}

/** Runs `lelu-mcp doctor`. Returns 0 when engine is reachable and all servers are enforced. */
export async function runDoctor(flags: Record<string, string>, deps: DoctorDeps = {}): Promise<number> {
  const log = deps.log ?? console.log;
  const result = await diagnose(flags, deps);

  log(`Engine: ${result.engineReachable ? "reachable" : "unreachable"} (${result.engineUrl}/healthz — ${result.engineDetail})`);
  log("");

  if (result.configs.length === 0) {
    log("No MCP agent configuration files found.");
  } else {
    for (const c of result.configs) {
      log(`${c.target.agentName} (${c.target.scope}): ${c.target.path}`);
      if (c.error) {
        log(`  [ERROR] ${c.error}`);
        continue;
      }
      if (c.servers.length === 0) {
        log("  (no MCP servers configured)");
        continue;
      }
      for (const s of c.servers) {
        if (s.status === "already_wrapped") {
          log(`  [ENFORCED]   ${s.name} (${s.transport})`);
        } else if (s.status === "skipped_lelu") {
          log(`  [LELU]       ${s.name} (${s.transport})`);
        } else {
          log(`  [UNENFORCED] ${s.name} (${s.transport})`);
        }
      }
    }
  }

  log("");
  log(
    `Summary: ${result.enforced} enforced, ${result.unenforced} unenforced` +
    (result.errors > 0 ? `, ${result.errors} config error(s)` : "") +
    ` across ${result.configs.length} config file(s).`,
  );
  if (result.unenforced > 0) {
    log('Run "npx lelu-mcp init" to preview wrapping unenforced servers, or "npx lelu-mcp init --write" to apply.');
  }

  return result.engineReachable && result.unenforced === 0 && result.errors === 0 ? 0 : 1;
}
