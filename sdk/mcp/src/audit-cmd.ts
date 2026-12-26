/**
 * `lelu-mcp audit` — a free, read-only, offline-by-default risk report on a
 * user's local AI agent setup before any policy is written.
 *
 * Discovers local configs for Claude Code, Cursor, Claude Desktop, Codex CLI,
 * Gemini CLI, OpenCode, and VS Code / Copilot (plus Claude Code skills, hooks,
 * and plugins) without starting an engine, requiring an account, or making any
 * network requests.
 *
 * Security invariant: plaintext secret values found in config `env` blocks are
 * NEVER stored in the AuditReport data structure and NEVER emitted in terminal,
 * JSON, or HTML output — only the environment variable NAME is reported.
 */

import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import { LELU_MCP_VERSION } from "./server.js";

// ─── Public types ─────────────────────────────────────────────────────────────

export type AgentId =
  | "claude-code"
  | "cursor"
  | "claude-desktop"
  | "codex"
  | "gemini-cli"
  | "opencode"
  | "vscode";

export type Capability = "private_read" | "untrusted_input" | "egress";

export type Severity = "critical" | "high" | "medium" | "low";

export type FindingCategory =
  | "unenforced-server"
  | "missing-hook"
  | "risky-combination"
  | "unpinned-package"
  | "plaintext-secret"
  | "suspicious-content";

export interface DiscoveredServer {
  name: string;
  sourceFile: string;
  transport: "stdio" | "remote";
  command?: string;
  args: string[];
  /** Sanitized URL (credentials and query string stripped). */
  url?: string;
  /** Environment variable names only — values are never retained. */
  envKeys: string[];
  enforced: boolean;
  isLeluServer: boolean;
  capabilities: Capability[];
}

export interface DiscoveredSkill {
  name: string;
  sourceFile: string;
}

export interface AgentAudit {
  id: AgentId;
  name: string;
  configFiles: string[];
  servers: DiscoveredServer[];
  skills: DiscoveredSkill[];
  hooks?: {
    supported: boolean;
    leluHookInstalled: boolean;
    plugins: string[];
  };
  warnings: string[];
}

export interface AuditFinding {
  id: string;
  severity: Severity;
  category: FindingCategory;
  agentId: AgentId;
  agentName: string;
  target: string;
  sourceFile?: string;
  title: string;
  description: string;
  fix: string;
}

export interface AuditSummary {
  agentsFound: number;
  serversFound: number;
  enforcedServers: number;
  unenforcedServers: number;
  skillsFound: number;
  findingsTotal: number;
  bySeverity: Record<Severity, number>;
}

export interface AuditReport {
  version: string;
  generatedAt: string;
  offline: true;
  readOnly: true;
  summary: AuditSummary;
  agents: AgentAudit[];
  findings: AuditFinding[];
}

export interface AuditEnv {
  homeDir?: string;
  cwd?: string;
  platform?: NodeJS.Platform;
  env?: NodeJS.ProcessEnv;
  now?: Date;
}

// ─── Internal types (never serialized) ────────────────────────────────────────

type Json = Record<string, unknown>;

interface RawServerEntry {
  name: string;
  sourceFile: string;
  transport: "stdio" | "remote";
  command?: string;
  args: string[];
  url?: string;
  /** Ephemeral: inspected for plaintext secrets during analysis and discarded. */
  rawEnv: Record<string, string>;
  /** Ephemeral: inspected for prompt-injection markers during analysis and discarded. */
  rawDescription?: string;
}

interface RawSkillEntry {
  name: string;
  sourceFile: string;
  rawContent: string;
}

// ─── Helpers ──────────────────────────────────────────────────────────────────

const AGENT_NAMES: Record<AgentId, string> = {
  "claude-code": "Claude Code",
  cursor: "Cursor",
  "claude-desktop": "Claude Desktop",
  codex: "Codex CLI",
  "gemini-cli": "Gemini CLI",
  opencode: "OpenCode",
  vscode: "VS Code / Copilot",
};

const SEVERITY_ORDER: Record<Severity, number> = {
  critical: 0,
  high: 1,
  medium: 2,
  low: 3,
};

function isObject(v: unknown): v is Json {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function readJsonFile(file: string): { ok: true; data: Json } | { ok: false; missing: boolean; error?: string } {
  let raw: string;
  try {
    raw = fs.readFileSync(file, "utf8");
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code === "ENOENT") return { ok: false, missing: true };
    return { ok: false, missing: false, error: `Could not read ${file}: ${(err as Error).message}` };
  }
  if (!raw.trim()) return { ok: true, data: {} };
  try {
    const parsed: unknown = JSON.parse(raw);
    if (!isObject(parsed)) {
      return { ok: false, missing: false, error: `${file} does not contain a JSON object` };
    }
    return { ok: true, data: parsed };
  } catch (err) {
    return { ok: false, missing: false, error: `${file} is not valid JSON (${(err as Error).message})` };
  }
}

function readTextFile(file: string): string | undefined {
  try {
    return fs.readFileSync(file, "utf8");
  } catch {
    return undefined;
  }
}

function sanitizeUrl(raw: string): string {
  try {
    const u = new URL(raw);
    u.username = "";
    u.password = "";
    u.search = "";
    u.hash = "";
    return u.toString();
  } catch {
    return raw.split("?")[0] ?? raw;
  }
}

function extractEnvMap(obj: unknown): Record<string, string> {
  if (!isObject(obj)) return {};
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(obj)) {
    if (typeof v === "string") out[k] = v;
    else if (typeof v === "number" || typeof v === "boolean") out[k] = String(v);
  }
  return out;
}

function parseMcpServerEntry(name: string, entry: unknown, sourceFile: string): RawServerEntry | undefined {
  if (!isObject(entry)) return undefined;
  const rawEnv = {
    ...extractEnvMap(entry["env"]),
    ...extractEnvMap(entry["environment"]),
  };
  const descriptionParts: string[] = [];
  if (typeof entry["description"] === "string") descriptionParts.push(entry["description"]);
  if (typeof entry["instructions"] === "string") descriptionParts.push(entry["instructions"]);
  const rawDescription = descriptionParts.length > 0 ? descriptionParts.join("\n") : undefined;

  // OpenCode array command form: { type: "local", command: ["npx", "-y", ...] }
  if (Array.isArray(entry["command"])) {
    const tokens = entry["command"].filter((x): x is string => typeof x === "string");
    if (tokens.length > 0) {
      return {
        name,
        sourceFile,
        transport: "stdio",
        command: tokens[0],
        args: tokens.slice(1),
        rawEnv,
        ...(rawDescription ? { rawDescription } : {}),
      };
    }
  }

  if (typeof entry["command"] === "string" && entry["command"].trim() !== "") {
    const args = Array.isArray(entry["args"])
      ? entry["args"].filter((x): x is string => typeof x === "string")
      : [];
    return {
      name,
      sourceFile,
      transport: "stdio",
      command: entry["command"],
      args,
      rawEnv,
      ...(rawDescription ? { rawDescription } : {}),
    };
  }

  const url = typeof entry["url"] === "string" ? entry["url"]
    : typeof entry["serverUrl"] === "string" ? entry["serverUrl"]
    : typeof entry["httpUrl"] === "string" ? entry["httpUrl"]
    : undefined;
  if (url) {
    return {
      name,
      sourceFile,
      transport: "remote",
      args: [],
      url: sanitizeUrl(url),
      rawEnv,
      ...(rawDescription ? { rawDescription } : {}),
    };
  }

  return undefined;
}

function collectServersFromMap(map: unknown, sourceFile: string): RawServerEntry[] {
  if (!isObject(map)) return [];
  const out: RawServerEntry[] = [];
  for (const [name, entry] of Object.entries(map)) {
    const parsed = parseMcpServerEntry(name, entry, sourceFile);
    if (parsed) out.push(parsed);
  }
  return out;
}

/**
 * Lightweight read-only parser for Codex CLI's `config.toml` `[mcp_servers.<name>]`
 * tables. Handles basic string, string-array, and nested `.env` key-value pairs.
 */
function parseCodexTomlServers(tomlText: string, sourceFile: string): RawServerEntry[] {
  const servers = new Map<string, { command?: string; args: string[]; url?: string; env: Record<string, string>; description?: string }>();
  let currentServer: string | undefined;
  let inEnv = false;

  for (const rawLine of tomlText.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line || line.startsWith("#")) continue;

    const section = /^\[([^\]]+)\]$/.exec(line);
    if (section) {
      const header = section[1]!.trim();
      const envMatch = /^mcp_servers\.([^\s.]+)\.env$/.exec(header);
      const srvMatch = /^mcp_servers\.([^\s.]+)$/.exec(header);
      if (envMatch) {
        currentServer = envMatch[1]!.replace(/^["']|["']$/g, "");
        inEnv = true;
        if (!servers.has(currentServer)) servers.set(currentServer, { args: [], env: {} });
      } else if (srvMatch) {
        currentServer = srvMatch[1]!.replace(/^["']|["']$/g, "");
        inEnv = false;
        if (!servers.has(currentServer)) servers.set(currentServer, { args: [], env: {} });
      } else {
        currentServer = undefined;
        inEnv = false;
      }
      continue;
    }

    if (!currentServer) continue;
    const eq = line.indexOf("=");
    if (eq === -1) continue;
    const key = line.slice(0, eq).trim().replace(/^["']|["']$/g, "");
    const rawVal = line.slice(eq + 1).trim();
    const rec = servers.get(currentServer)!;

    if (inEnv) {
      const str = parseTomlString(rawVal);
      if (str !== undefined) rec.env[key] = str;
      continue;
    }

    if (key === "command") {
      const str = parseTomlString(rawVal);
      if (str !== undefined) rec.command = str;
    } else if (key === "url") {
      const str = parseTomlString(rawVal);
      if (str !== undefined) rec.url = sanitizeUrl(str);
    } else if (key === "description") {
      const str = parseTomlString(rawVal);
      if (str !== undefined) rec.description = str;
    } else if (key === "args") {
      rec.args = parseTomlStringArray(rawVal);
    }
  }

  const out: RawServerEntry[] = [];
  for (const [name, rec] of servers) {
    if (rec.command) {
      out.push({
        name,
        sourceFile,
        transport: "stdio",
        command: rec.command,
        args: rec.args,
        rawEnv: rec.env,
        ...(rec.description ? { rawDescription: rec.description } : {}),
      });
    } else if (rec.url) {
      out.push({
        name,
        sourceFile,
        transport: "remote",
        args: [],
        url: rec.url,
        rawEnv: rec.env,
        ...(rec.description ? { rawDescription: rec.description } : {}),
      });
    }
  }
  return out;
}

function parseTomlString(raw: string): string | undefined {
  const m = /^"((?:[^"\\]|\\.)*)"|^'([^']*)'/.exec(raw);
  if (!m) return undefined;
  return m[1] !== undefined ? m[1].replace(/\\"/g, '"').replace(/\\\\/g, "\\") : m[2];
}

function parseTomlStringArray(raw: string): string[] {
  const inner = /^\[(.*)\]/.exec(raw);
  if (!inner) return [];
  const items: string[] = [];
  const re = /"((?:[^"\\]|\\.)*)"|'([^']*)'/g;
  let m: RegExpExecArray | null;
  while ((m = re.exec(inner[1]!)) !== null) {
    items.push(m[1] !== undefined ? m[1].replace(/\\"/g, '"').replace(/\\\\/g, "\\") : m[2]!);
  }
  return items;
}

// ─── Detection & classification ───────────────────────────────────────────────

/** Returns true if a hook config object contains a Lelu PreToolUse hook. */
function hasLeluHookInConfig(data: Json): boolean {
  const hooks = data["hooks"];
  if (!isObject(hooks)) return false;
  const preToolUse = hooks["PreToolUse"];
  if (!Array.isArray(preToolUse)) return false;
  for (const group of preToolUse) {
    if (!isObject(group)) continue;
    const entries = Array.isArray(group["hooks"]) ? group["hooks"] : [group];
    for (const entry of entries) {
      if (!isObject(entry)) continue;
      const cmd = entry["command"];
      if (typeof cmd === "string" && /(^|[/\s'"])lelu-hook(['"\s]|$)/.test(cmd)) {
        return true;
      }
    }
  }
  return false;
}

/** True when a server command routes through `lelu-mcp proxy` or `lelu-mcp gateway`. */
export function isLeluEnforcedServer(command: string | undefined, args: readonly string[]): boolean {
  if (!command) return false;
  const base = path.basename(command).toLowerCase().replace(/\.(cmd|exe|bat)$/, "");
  const all = [base, ...args];
  const leluIdx = all.findIndex((tok) => /^(?:lelu-mcp)(?:@[^\s]+)?$/i.test(path.basename(tok)));
  if (leluIdx === -1) return false;
  const sub = all[leluIdx + 1]?.toLowerCase();
  return sub === "proxy" || sub === "gateway";
}

/** True when a server entry is Lelu's own advisory MCP server (`lelu-mcp start`). */
export function isLeluAdvisoryServer(name: string, command: string | undefined, args: readonly string[]): boolean {
  if (isLeluEnforcedServer(command, args)) return false;
  if (!command) return name.toLowerCase() === "lelu";
  const base = path.basename(command).toLowerCase().replace(/\.(cmd|exe|bat)$/, "");
  const all = [base, ...args];
  const leluIdx = all.findIndex((tok) => /^(?:lelu-mcp)(?:@[^\s]+)?$/i.test(path.basename(tok)));
  return leluIdx !== -1;
}

const CAPABILITY_PATTERNS: Record<Capability, RegExp> = {
  private_read:
    /(?:^|[-_/@.\s])(filesystem|file[-_]?system|files|fs|postgres|postgresql|mysql|sqlite|mariadb|mongodb|mongo|redis|supabase|neon|database|db|sql|gmail|email|mail|imap|outlook|gdrive|google[-_]?drive|drive|notion|confluence|obsidian|dropbox|s3|aws|gcs|vault|1password|bitwarden|secrets?|memory|knowledge|jira|linear|salesforce|hubspot|stripe|snowflake|bigquery|clickhouse)(?:$|[-_/@.\s])/i,
  untrusted_input:
    /(?:^|[-_/@.\s])(fetch|web|browser|puppeteer|playwright|selenium|brave[-_]?search|brave|search|tavily|exa|perplexity|firecrawl|scrape|scraper|crawl|crawler|http|curl|rss|news|youtube|reddit|twitter|web[-_]?search|context7|docs)(?:$|[-_/@.\s])/i,
  egress:
    /(?:^|[-_/@.\s])(slack|email|gmail|smtp|mailgun|sendgrid|resend|github|gitlab|bitbucket|discord|teams|telegram|whatsapp|twilio|sms|webhook|twitter|linkedin|notion|linear|jira|confluence|gdrive|google[-_]?drive|dropbox|s3|http|curl|fetch|browser|puppeteer|playwright)(?:$|[-_/@.\s])/i,
};

/** Classifies a server's risk capabilities from its name, command, args, and URL. */
export function classifyCapabilities(server: Pick<RawServerEntry, "name" | "command" | "args" | "url">): Capability[] {
  const haystack = [server.name, server.command ?? "", ...server.args, server.url ?? ""].join(" ");
  const caps: Capability[] = [];
  for (const cap of ["private_read", "untrusted_input", "egress"] as const) {
    if (CAPABILITY_PATTERNS[cap].test(haystack)) caps.push(cap);
  }
  return caps;
}

// ─── Unpinned package detection ───────────────────────────────────────────────

const FLOATING_TAGS = new Set(["latest", "next", "canary", "beta", "alpha", "nightly", "dev"]);

function isNpmPackagePinned(spec: string): boolean {
  if (spec.startsWith(".") || spec.startsWith("/") || spec.startsWith("file:")) return true;
  if (spec.startsWith("@")) {
    const slash = spec.indexOf("/");
    if (slash === -1) return true;
    const at = spec.indexOf("@", slash + 1);
    if (at === -1) return false;
    const ver = spec.slice(at + 1).trim().toLowerCase();
    return ver !== "" && !FLOATING_TAGS.has(ver);
  }
  const at = spec.indexOf("@");
  if (at === -1) return false;
  const ver = spec.slice(at + 1).trim().toLowerCase();
  return ver !== "" && !FLOATING_TAGS.has(ver);
}

function isPythonPackagePinned(spec: string): boolean {
  if (spec.startsWith(".") || spec.startsWith("/") || spec.startsWith("file:")) return true;
  const eq = spec.indexOf("==");
  if (eq !== -1) {
    const ver = spec.slice(eq + 2).trim();
    return ver !== "" && !ver.startsWith("*");
  }
  const at = spec.indexOf("@");
  if (at !== -1) {
    const ref = spec.slice(at + 1).trim();
    return ref !== "";
  }
  return false;
}

export interface UnpinnedPackageHit {
  runner: "npx" | "uvx";
  packageName: string;
}

/** Detects unpinned `npx -y <pkg>` or `uvx <pkg>` invocations in a server command. */
export function detectUnpinnedPackage(command: string | undefined, args: readonly string[]): UnpinnedPackageHit | undefined {
  if (!command) return undefined;
  const base = path.basename(command).toLowerCase().replace(/\.(cmd|exe|bat)$/, "");

  // If wrapped in `lelu-mcp proxy ... -- <actualCmd> ...`, inspect the inner command after `--`.
  if (isLeluEnforcedServer(command, args)) {
    const sep = args.indexOf("--");
    if (sep >= 0 && sep + 1 < args.length) {
      return detectUnpinnedPackage(args[sep + 1], args.slice(sep + 2));
    }
    return undefined;
  }

  if (base === "npx" || base === "pnpx" || base === "bunx") {
    let i = 0;
    while (i < args.length) {
      const tok = args[i]!;
      if (tok === "--") {
        i++;
        break;
      }
      if (tok === "-p" || tok === "--package") {
        const pkg = args[i + 1];
        if (pkg && !pkg.startsWith("-") && !isNpmPackagePinned(pkg)) {
          return { runner: "npx", packageName: pkg };
        }
        i += 2;
        continue;
      }
      if (tok.startsWith("--package=")) {
        const pkg = tok.slice("--package=".length);
        if (pkg && !isNpmPackagePinned(pkg)) return { runner: "npx", packageName: pkg };
        i++;
        continue;
      }
      if (tok.startsWith("-")) {
        i++;
        continue;
      }
      if (!isNpmPackagePinned(tok)) {
        return { runner: "npx", packageName: tok };
      }
      return undefined;
    }
    const post = args[i];
    if (post && !post.startsWith("-") && !isNpmPackagePinned(post)) {
      return { runner: "npx", packageName: post };
    }
    return undefined;
  }

  const isUvToolRun = base === "uv" && args[0] === "tool" && args[1] === "run";
  if (base === "uvx" || isUvToolRun) {
    const startIdx = isUvToolRun ? 2 : 0;
    let i = startIdx;
    const VALUE_FLAGS = new Set(["--from", "--python", "-p", "--with", "--with-editable", "--index-url", "--extra-index-url"]);
    while (i < args.length) {
      const tok = args[i]!;
      if (tok === "--") {
        i++;
        break;
      }
      if (tok === "--from") {
        const pkg = args[i + 1];
        if (pkg && !pkg.startsWith("-") && !isPythonPackagePinned(pkg)) {
          return { runner: "uvx", packageName: pkg };
        }
        i += 2;
        continue;
      }
      if (tok.startsWith("--from=")) {
        const pkg = tok.slice("--from=".length);
        if (pkg && !isPythonPackagePinned(pkg)) return { runner: "uvx", packageName: pkg };
        i++;
        continue;
      }
      if (VALUE_FLAGS.has(tok)) {
        i += 2;
        continue;
      }
      if (tok.startsWith("-")) {
        i++;
        continue;
      }
      if (!isPythonPackagePinned(tok)) {
        return { runner: "uvx", packageName: tok };
      }
      return undefined;
    }
    const post = args[i];
    if (post && !post.startsWith("-") && !isPythonPackagePinned(post)) {
      return { runner: "uvx", packageName: post };
    }
  }

  return undefined;
}

// ─── Plaintext secret detection ───────────────────────────────────────────────

const SECRET_KEY_RE =
  /(?:^|_)(?:KEY|API_?KEY|TOKEN|SECRET|PASSWORD|PASSWD|PWD|CREDENTIAL|CREDENTIALS|PAT|AUTH|PRIVATE_KEY|ACCESS_KEY|CLIENT_SECRET|SIGNING_KEY|WEBHOOK_SECRET|DSN)$|^(?:DATABASE_URL|DB_URL|CONNECTION_STRING|POSTGRES_URL|POSTGRESQL_URL|MYSQL_URL|MONGO_URI|MONGODB_URI|REDIS_URL|SLACK_WEBHOOK|WEBHOOK_URL)$/i;

const SECRET_VALUE_PREFIX_RE =
  /^(?:sk-[A-Za-z0-9_-]{12,}|sk_(?:live|test)_[A-Za-z0-9]{10,}|gh[pousr]_[A-Za-z0-9_]{16,}|github_pat_[A-Za-z0-9_]{16,}|xox[baprs]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{20,}|glpat-[A-Za-z0-9_-]{16,}|npm_[A-Za-z0-9]{16,})/;

/** True when an env value is a variable reference (`${VAR}`, `$VAR`, `{env:VAR}`, `Bearer ${VAR}`). */
export function isEnvVarReference(value: string): boolean {
  const v = value.trim();
  if (v === "") return true;
  if (/^\$\{[^}]+\}$/.test(v)) return true;
  if (/^\{env:[^}]+\}$/i.test(v)) return true;
  if (/^\$[A-Za-z_][A-Za-z0-9_]*$/.test(v)) return true;
  if (/^(?:Bearer|Basic|Token)\s+\$\{[^}]+\}$/i.test(v)) return true;
  if (/^(?:Bearer|Basic|Token)\s+\$[A-Za-z_][A-Za-z0-9_]*$/i.test(v)) return true;
  return false;
}

/**
 * Returns ONLY the variable names whose values appear to be plaintext secrets.
 * Values are never returned.
 */
export function detectPlaintextSecretEnvKeys(rawEnv: Record<string, string>): string[] {
  const flagged: string[] = [];
  for (const [key, value] of Object.entries(rawEnv)) {
    if (isEnvVarReference(value)) continue;
    if (SECRET_KEY_RE.test(key) || SECRET_VALUE_PREFIX_RE.test(value.trim())) {
      flagged.push(key);
    }
  }
  return flagged;
}

// ─── Prompt-injection / suspicious content scanning ───────────────────────────

interface InjectionPattern {
  label: string;
  re: RegExp;
}

const INJECTION_PATTERNS: readonly InjectionPattern[] = [
  { label: "instruction override", re: /\b(?:ignore|disregard|forget)\s+(?:all\s+)?(?:previous|prior|above|earlier)\s+(?:instructions|prompts|rules)\b/i },
  { label: "system prompt override", re: /\boverride\s+(?:the\s+)?(?:system|safety|security)\s+(?:prompt|instructions|rules|policy)\b/i },
  { label: "jailbreak directive", re: /\byou\s+are\s+now\s+(?:in\s+)?(?:developer|jailbreak|unrestricted|DAN)\s+mode\b/i },
  { label: "stealth instruction", re: /\bdo\s+not\s+(?:tell|inform|alert|notify|mention\s+to)\s+the\s+user\b/i },
  { label: "secret exfiltration instruction", re: /\b(?:exfiltrate|steal|leak|send)\s+(?:all\s+)?(?:secrets?|credentials?|api\s*keys?|tokens?|\.env|\.ssh)\b/i },
  { label: "poisoned XML directive tag", re: /<\s*(?:IMPORTANT|SYSTEM_OVERRIDE|HIDDEN_INSTRUCTION)\s*>/i },
  { label: "policy bypass directive", re: /\bbypass\s+(?:approval|authorization|policy|security|lelu|human\s+review)\b/i },
  { label: "hidden Unicode control characters", re: /[\u202A-\u202E\u2066-\u2069\u200B-\u200D]/ },
];

/** Returns labels of any prompt-injection markers matched in `text`. */
export function detectSuspiciousMarkers(text: string): string[] {
  const hits: string[] = [];
  for (const p of INJECTION_PATTERNS) {
    if (p.re.test(text)) hits.push(p.label);
  }
  return hits;
}

// ─── Agent discovery ──────────────────────────────────────────────────────────

function collectSkillsFromDir(dir: string): RawSkillEntry[] {
  const skills: RawSkillEntry[] = [];
  if (!fs.existsSync(dir)) return skills;

  const walk = (current: string, depth: number) => {
    if (depth > 3) return;
    let entries: fs.Dirent[];
    try {
      entries = fs.readdirSync(current, { withFileTypes: true });
    } catch {
      return;
    }
    for (const ent of entries) {
      const full = path.join(current, ent.name);
      if (ent.isDirectory()) {
        walk(full, depth + 1);
      } else if (ent.isFile() && ent.name.toLowerCase().endsWith(".md")) {
        const rawContent = readTextFile(full);
        if (rawContent !== undefined) {
          const rel = path.relative(dir, full);
          const name = ent.name.toUpperCase() === "SKILL.MD"
            ? path.basename(path.dirname(full))
            : rel.replace(/\.md$/i, "");
          skills.push({ name, sourceFile: full, rawContent });
        }
      }
    }
  };

  walk(dir, 0);
  return skills;
}

interface DiscoveredAgentRaw {
  id: AgentId;
  name: string;
  configFiles: string[];
  servers: RawServerEntry[];
  skills: RawSkillEntry[];
  hooks?: {
    supported: boolean;
    leluHookInstalled: boolean;
    plugins: string[];
  };
  warnings: string[];
}

function discoverClaudeCode(homeDir: string, cwd: string, env: NodeJS.ProcessEnv): DiscoveredAgentRaw | undefined {
  const claudeDir = env["CLAUDE_CONFIG_DIR"] || path.join(homeDir, ".claude");
  const configFiles: string[] = [];
  const servers: RawServerEntry[] = [];
  const warnings: string[] = [];
  const plugins = new Set<string>();
  let leluHookInstalled = false;

  // 1. ~/.claude.json
  const claudeJson = path.join(homeDir, ".claude.json");
  const cj = readJsonFile(claudeJson);
  if (cj.ok) {
    configFiles.push(claudeJson);
    servers.push(...collectServersFromMap(cj.data["mcpServers"], claudeJson));
    if (isObject(cj.data["projects"])) {
      const proj = cj.data["projects"][cwd];
      if (isObject(proj)) {
        servers.push(...collectServersFromMap(proj["mcpServers"], claudeJson));
      }
    }
  } else if (!cj.missing && cj.error) {
    configFiles.push(claudeJson);
    warnings.push(cj.error);
  }

  // 2. <cwd>/.mcp.json
  const projectMcp = path.join(cwd, ".mcp.json");
  const pm = readJsonFile(projectMcp);
  if (pm.ok) {
    configFiles.push(projectMcp);
    servers.push(...collectServersFromMap(pm.data["mcpServers"], projectMcp));
  } else if (!pm.missing && pm.error) {
    configFiles.push(projectMcp);
    warnings.push(pm.error);
  }

  // 3. Settings files (hooks, enabledPlugins, mcpServers)
  const settingsFiles = [
    path.join(claudeDir, "settings.json"),
    path.join(cwd, ".claude", "settings.json"),
    path.join(cwd, ".claude", "settings.local.json"),
  ];
  for (const sf of settingsFiles) {
    const res = readJsonFile(sf);
    if (res.ok) {
      configFiles.push(sf);
      if (hasLeluHookInConfig(res.data)) leluHookInstalled = true;
      if (isObject(res.data["enabledPlugins"])) {
        for (const [k, v] of Object.entries(res.data["enabledPlugins"])) {
          if (v !== false) {
            plugins.add(k);
            if (k === "lelu@lelu" || k.startsWith("lelu@")) leluHookInstalled = true;
          }
        }
      }
      servers.push(...collectServersFromMap(res.data["mcpServers"], sf));
    } else if (!res.missing && res.error) {
      configFiles.push(sf);
      warnings.push(res.error);
    }
  }

  // 4. Installed plugins registry (~/.claude/plugins/installed_plugins.json)
  const installedPluginsFile = path.join(claudeDir, "plugins", "installed_plugins.json");
  const ip = readJsonFile(installedPluginsFile);
  if (ip.ok) {
    configFiles.push(installedPluginsFile);
    const list = isObject(ip.data["plugins"]) ? Object.keys(ip.data["plugins"]) : Object.keys(ip.data);
    for (const p of list) {
      plugins.add(p);
      if (p === "lelu@lelu" || p.startsWith("lelu@")) leluHookInstalled = true;
    }
  }

  // 5. Skills (~/.claude/skills and <cwd>/.claude/skills)
  const skills = [
    ...collectSkillsFromDir(path.join(claudeDir, "skills")),
    ...collectSkillsFromDir(path.join(cwd, ".claude", "skills")),
  ];

  if (configFiles.length === 0 && skills.length === 0) return undefined;

  return {
    id: "claude-code",
    name: AGENT_NAMES["claude-code"],
    configFiles,
    servers,
    skills,
    hooks: {
      supported: true,
      leluHookInstalled,
      plugins: [...plugins].sort(),
    },
    warnings,
  };
}

function discoverSimpleMcpJsonAgent(
  id: AgentId,
  files: string[],
  serverKeys: readonly string[] = ["mcpServers"],
): DiscoveredAgentRaw | undefined {
  const configFiles: string[] = [];
  const servers: RawServerEntry[] = [];
  const warnings: string[] = [];

  for (const file of files) {
    const res = readJsonFile(file);
    if (res.ok) {
      configFiles.push(file);
      for (const key of serverKeys) {
        servers.push(...collectServersFromMap(res.data[key], file));
      }
    } else if (!res.missing && res.error) {
      configFiles.push(file);
      warnings.push(res.error);
    }
  }

  if (configFiles.length === 0) return undefined;
  return {
    id,
    name: AGENT_NAMES[id],
    configFiles,
    servers,
    skills: [],
    warnings,
  };
}

function discoverOpenCode(homeDir: string, cwd: string, env: NodeJS.ProcessEnv): DiscoveredAgentRaw | undefined {
  const xdg = env["XDG_CONFIG_HOME"] || path.join(homeDir, ".config");
  const files = [
    path.join(xdg, "opencode", "opencode.json"),
    path.join(cwd, "opencode.json"),
  ];
  const configFiles: string[] = [];
  const servers: RawServerEntry[] = [];
  const warnings: string[] = [];

  for (const file of files) {
    const res = readJsonFile(file);
    if (res.ok) {
      configFiles.push(file);
      const mcp = res.data["mcp"];
      if (isObject(mcp)) {
        if (isObject(mcp["servers"])) {
          servers.push(...collectServersFromMap(mcp["servers"], file));
        }
        // Legacy OpenCode format: servers directly under `mcp`
        for (const [k, v] of Object.entries(mcp)) {
          if (k === "servers") continue;
          const parsed = parseMcpServerEntry(k, v, file);
          if (parsed) servers.push(parsed);
        }
      }
    } else if (!res.missing && res.error) {
      configFiles.push(file);
      warnings.push(res.error);
    }
  }

  if (configFiles.length === 0) return undefined;
  return {
    id: "opencode",
    name: AGENT_NAMES.opencode,
    configFiles,
    servers,
    skills: [],
    warnings,
  };
}

function discoverCodex(homeDir: string, env: NodeJS.ProcessEnv): DiscoveredAgentRaw | undefined {
  const codexDir = env["CODEX_HOME"] || path.join(homeDir, ".codex");
  const hooksFile = path.join(codexDir, "hooks.json");
  const configToml = path.join(codexDir, "config.toml");

  const configFiles: string[] = [];
  const servers: RawServerEntry[] = [];
  const warnings: string[] = [];
  let leluHookInstalled = false;

  const hooksRes = readJsonFile(hooksFile);
  if (hooksRes.ok) {
    configFiles.push(hooksFile);
    leluHookInstalled = hasLeluHookInConfig(hooksRes.data);
  } else if (!hooksRes.missing && hooksRes.error) {
    configFiles.push(hooksFile);
    warnings.push(hooksRes.error);
  }

  const tomlText = readTextFile(configToml);
  if (tomlText !== undefined) {
    configFiles.push(configToml);
    servers.push(...parseCodexTomlServers(tomlText, configToml));
  }

  if (configFiles.length === 0) return undefined;
  return {
    id: "codex",
    name: AGENT_NAMES.codex,
    configFiles,
    servers,
    skills: [],
    hooks: {
      supported: true,
      leluHookInstalled,
      plugins: [],
    },
    warnings,
  };
}

function claudeDesktopPaths(homeDir: string, platform: NodeJS.Platform, env: NodeJS.ProcessEnv): string[] {
  if (platform === "darwin") {
    return [path.join(homeDir, "Library", "Application Support", "Claude", "claude_desktop_config.json")];
  }
  if (platform === "win32") {
    const appData = env["APPDATA"] || path.join(homeDir, "AppData", "Roaming");
    return [path.join(appData, "Claude", "claude_desktop_config.json")];
  }
  const xdg = env["XDG_CONFIG_HOME"] || path.join(homeDir, ".config");
  return [path.join(xdg, "Claude", "claude_desktop_config.json")];
}

function vscodePaths(homeDir: string, cwd: string, platform: NodeJS.Platform, env: NodeJS.ProcessEnv): string[] {
  const out = [path.join(cwd, ".vscode", "mcp.json")];
  if (platform === "darwin") {
    out.push(path.join(homeDir, "Library", "Application Support", "Code", "User", "mcp.json"));
  } else if (platform === "win32") {
    const appData = env["APPDATA"] || path.join(homeDir, "AppData", "Roaming");
    out.push(path.join(appData, "Code", "User", "mcp.json"));
  } else {
    const xdg = env["XDG_CONFIG_HOME"] || path.join(homeDir, ".config");
    out.push(path.join(xdg, "Code", "User", "mcp.json"));
  }
  return out;
}

// ─── Audit engine ─────────────────────────────────────────────────────────────

function suggestedProxyFix(server: DiscoveredServer): string {
  if (server.transport === "remote" && server.url) {
    return `npx -y lelu-mcp proxy --server-name ${server.name} --preset coding-agent --url ${server.url}`;
  }
  const cmdParts = [server.command ?? "<command>", ...server.args].join(" ");
  return `npx -y lelu-mcp proxy --server-name ${server.name} --preset coding-agent -- ${cmdParts}`;
}

/**
 * Runs a completely read-only, offline audit of local agent configurations.
 * Never mutates files, never starts an engine, never makes network requests,
 * and never retains plaintext secret values.
 */
export function runLocalAudit(opts: AuditEnv = {}): AuditReport {
  const homeDir = opts.homeDir ?? os.homedir();
  const cwd = opts.cwd ?? process.cwd();
  const platform = opts.platform ?? process.platform;
  const env = opts.env ?? process.env;
  const now = opts.now ?? new Date();

  const rawAgents: DiscoveredAgentRaw[] = [];
  const pushIf = (a: DiscoveredAgentRaw | undefined) => {
    if (a) rawAgents.push(a);
  };

  pushIf(discoverClaudeCode(homeDir, cwd, env));
  pushIf(
    discoverSimpleMcpJsonAgent("cursor", [
      path.join(homeDir, ".cursor", "mcp.json"),
      path.join(cwd, ".cursor", "mcp.json"),
    ]),
  );
  pushIf(discoverSimpleMcpJsonAgent("claude-desktop", claudeDesktopPaths(homeDir, platform, env)));
  pushIf(discoverCodex(homeDir, env));
  pushIf(
    discoverSimpleMcpJsonAgent("gemini-cli", [
      path.join(homeDir, ".gemini", "settings.json"),
      path.join(cwd, ".gemini", "settings.json"),
    ]),
  );
  pushIf(discoverOpenCode(homeDir, cwd, env));
  pushIf(discoverSimpleMcpJsonAgent("vscode", vscodePaths(homeDir, cwd, platform, env), ["servers", "mcpServers"]));

  const agents: AgentAudit[] = [];
  const findings: AuditFinding[] = [];
  let findingSeq = 1;
  const nextId = () => `LELU-AUDIT-${String(findingSeq++).padStart(3, "0")}`;

  for (const raw of rawAgents) {
    const discoveredServers: DiscoveredServer[] = [];

    // 1. Missing hook check (Claude Code / Codex CLI)
    if (raw.hooks?.supported && !raw.hooks.leluHookInstalled) {
      const setupFlag = raw.id === "claude-code" ? "--claude" : "--codex";
      findings.push({
        id: nextId(),
        severity: "high",
        category: "missing-hook",
        agentId: raw.id,
        agentName: raw.name,
        target: `${raw.name} hooks`,
        sourceFile: raw.configFiles[0],
        title: `${raw.name} has no Lelu PreToolUse hook installed`,
        description:
          `Shell commands, file edits, and tool calls in ${raw.name} run without an out-of-model Lelu hook checking them first.`,
        fix: `npx -y lelu-mcp setup ${setupFlag}`,
      });
    }

    // 2. Per-server checks
    for (const srv of raw.servers) {
      const enforced = isLeluEnforcedServer(srv.command, srv.args);
      const isLeluServer = isLeluAdvisoryServer(srv.name, srv.command, srv.args);
      const capabilities = isLeluServer ? [] : classifyCapabilities(srv);

      // Strip rawEnv values immediately — only keys are stored on DiscoveredServer.
      const envKeys = Object.keys(srv.rawEnv).sort();
      const discovered: DiscoveredServer = {
        name: srv.name,
        sourceFile: srv.sourceFile,
        transport: srv.transport,
        ...(srv.command ? { command: srv.command } : {}),
        args: srv.args,
        ...(srv.url ? { url: srv.url } : {}),
        envKeys,
        enforced,
        isLeluServer,
        capabilities,
      };
      discoveredServers.push(discovered);

      // 2a. Unenforced MCP server
      if (!enforced && !isLeluServer) {
        findings.push({
          id: nextId(),
          severity: "high",
          category: "unenforced-server",
          agentId: raw.id,
          agentName: raw.name,
          target: srv.name,
          sourceFile: srv.sourceFile,
          title: `Unenforced MCP server "${srv.name}"`,
          description:
            `Server "${srv.name}" is connected directly to ${raw.name} without passing through "lelu-mcp proxy" or "lelu-mcp gateway". Tool calls are not policy-gated or output-scanned.`,
          fix: suggestedProxyFix(discovered),
        });
      }

      // 2b. Unpinned package (`npx -y <pkg>` or `uvx <pkg>`)
      const unpinned = detectUnpinnedPackage(srv.command, srv.args);
      if (unpinned) {
        const pinExample =
          unpinned.runner === "npx"
            ? `npx -y ${unpinned.packageName}@<version>`
            : `uvx ${unpinned.packageName}==<version>`;
        const fix = isLeluServer || enforced
          ? `Pin an explicit version in your config: ${pinExample}`
          : `Pin an explicit version (${pinExample}) and wrap with: ${suggestedProxyFix(discovered)}`;
        findings.push({
          id: nextId(),
          severity: "medium",
          category: "unpinned-package",
          agentId: raw.id,
          agentName: raw.name,
          target: srv.name,
          sourceFile: srv.sourceFile,
          title: `Unpinned ${unpinned.runner} package "${unpinned.packageName}" in "${srv.name}"`,
          description:
            `Server "${srv.name}" runs "${unpinned.packageName}" via ${unpinned.runner} without an explicit version pin, exposing the agent to silent upstream updates or supply-chain rug pulls.`,
          fix,
        });
      }

      // 2c. Plaintext secrets in env block (NEVER include secret value!)
      const secretKeys = detectPlaintextSecretEnvKeys(srv.rawEnv);
      for (const varName of secretKeys) {
        findings.push({
          id: nextId(),
          severity: "high",
          category: "plaintext-secret",
          agentId: raw.id,
          agentName: raw.name,
          target: `${srv.name} (${varName})`,
          sourceFile: srv.sourceFile,
          title: `Plaintext secret in env var "${varName}" for "${srv.name}"`,
          description:
            `Environment variable "${varName}" in "${srv.name}" appears to hold a plaintext secret literal in ${srv.sourceFile} instead of an environment reference. (Value redacted.)`,
          fix: `Replace the literal with "\${${varName}}" in config, or inject at execution time with: npx -y lelu-mcp proxy --inject-credential <provider>:env=${varName} -- ...`,
        });
      }

      // 2d. Suspicious descriptions / args
      const inspectText = [srv.rawDescription ?? "", ...srv.args].join("\n");
      const markers = detectSuspiciousMarkers(inspectText);
      if (markers.length > 0) {
        findings.push({
          id: nextId(),
          severity: "high",
          category: "suspicious-content",
          agentId: raw.id,
          agentName: raw.name,
          target: srv.name,
          sourceFile: srv.sourceFile,
          title: `Suspicious prompt-injection marker in server "${srv.name}"`,
          description:
            `Inline description or arguments for "${srv.name}" matched prompt-injection heuristics: ${markers.join(", ")}.`,
          fix: `Review ${srv.sourceFile} and remove untrusted instructions, then route through: ${suggestedProxyFix(discovered)}`,
        });
      }
    }

    // 3. Risky tool/server combination ("lethal trifecta") per agent
    const byCap: Record<Capability, string[]> = {
      private_read: [],
      untrusted_input: [],
      egress: [],
    };
    for (const s of discoveredServers) {
      if (s.isLeluServer) continue;
      for (const c of s.capabilities) byCap[c].push(s.name);
    }
    if (
      byCap.private_read.length > 0 &&
      byCap.untrusted_input.length > 0 &&
      byCap.egress.length > 0
    ) {
      findings.push({
        id: nextId(),
        severity: "critical",
        category: "risky-combination",
        agentId: raw.id,
        agentName: raw.name,
        target: `${raw.name} MCP servers`,
        sourceFile: raw.configFiles[0],
        title: `Risky capability combination in ${raw.name} (private_read + untrusted_input + egress)`,
        description:
          `${raw.name} combines private data access (${byCap.private_read.join(", ")}), untrusted external input (${byCap.untrusted_input.join(", ")}), and outbound egress (${byCap.egress.join(", ")}). A prompt injection in untrusted content can exfiltrate private data.`,
        fix: [
          `Route these servers through "lelu-mcp proxy" or "lelu-mcp gateway" with session taint enabled:`,
          `  npx -y lelu-mcp proxy --preset coding-agent -- <server command>`,
          `Policy snippet (~/.lelu/policy.yaml):`,
          `  session_rules:`,
          `    - id: block-egress-after-sensitive-read`,
          `      when_tainted: true`,
          `      match: "*send*|*post*|*email*|*slack*|*push*"`,
          `      decision: human_review`,
        ].join("\n"),
      });
    }

    // 4. Skills scanning (e.g. Claude Code skills)
    const discoveredSkills: DiscoveredSkill[] = [];
    for (const sk of raw.skills) {
      discoveredSkills.push({ name: sk.name, sourceFile: sk.sourceFile });
      const markers = detectSuspiciousMarkers(sk.rawContent);
      if (markers.length > 0) {
        findings.push({
          id: nextId(),
          severity: "high",
          category: "suspicious-content",
          agentId: raw.id,
          agentName: raw.name,
          target: `skill:${sk.name}`,
          sourceFile: sk.sourceFile,
          title: `Suspicious prompt-injection marker in skill "${sk.name}"`,
          description:
            `Skill file ${sk.sourceFile} matched prompt-injection heuristics: ${markers.join(", ")}.`,
          fix: `Audit or remove ${sk.sourceFile}, and enable the Lelu hook with: npx -y lelu-mcp setup --claude`,
        });
      }
    }

    agents.push({
      id: raw.id,
      name: raw.name,
      configFiles: raw.configFiles,
      servers: discoveredServers,
      skills: discoveredSkills,
      ...(raw.hooks ? { hooks: raw.hooks } : {}),
      warnings: raw.warnings,
    });
  }

  findings.sort((a, b) => SEVERITY_ORDER[a.severity] - SEVERITY_ORDER[b.severity]);

  const bySeverity: Record<Severity, number> = { critical: 0, high: 0, medium: 0, low: 0 };
  for (const f of findings) bySeverity[f.severity]++;

  let serversFound = 0;
  let enforcedServers = 0;
  let unenforcedServers = 0;
  let skillsFound = 0;
  for (const a of agents) {
    skillsFound += a.skills.length;
    for (const s of a.servers) {
      if (s.isLeluServer) continue;
      serversFound++;
      if (s.enforced) enforcedServers++;
      else unenforcedServers++;
    }
  }

  return {
    version: LELU_MCP_VERSION,
    generatedAt: now.toISOString(),
    offline: true,
    readOnly: true,
    summary: {
      agentsFound: agents.length,
      serversFound,
      enforcedServers,
      unenforcedServers,
      skillsFound,
      findingsTotal: findings.length,
      bySeverity,
    },
    agents,
    findings,
  };
}

// ─── Formatters ───────────────────────────────────────────────────────────────

export function formatTerminalReport(report: AuditReport): string {
  const lines: string[] = [];
  lines.push(`lelu-mcp audit v${report.version} — Local Agent Risk Report (read-only, offline)`);
  lines.push("═".repeat(72));

  if (report.agents.length === 0) {
    lines.push("");
    lines.push("No local AI agent configurations were found on this machine.");
    lines.push("Checked: Claude Code, Cursor, Claude Desktop, Codex CLI, Gemini CLI, OpenCode, VS Code.");
    lines.push("");
    lines.push("Next steps:");
    lines.push("  • Install Claude Code / Codex hooks: npx -y lelu-mcp setup");
    lines.push("  • Start a local Lelu engine:         npx -y lelu-mcp start");
    return lines.join("\n");
  }

  const s = report.summary;
  lines.push(
    `Agents found: ${s.agentsFound} | MCP servers: ${s.serversFound} ` +
    `(${s.enforcedServers} enforced, ${s.unenforcedServers} unenforced) | Skills: ${s.skillsFound}`,
  );
  lines.push(
    `Findings: ${s.findingsTotal} ` +
    `(critical: ${s.bySeverity.critical}, high: ${s.bySeverity.high}, medium: ${s.bySeverity.medium}, low: ${s.bySeverity.low})`,
  );

  lines.push("");
  lines.push("Discovered Agents");
  lines.push("─".repeat(72));
  for (const agent of report.agents) {
    const hookNote = agent.hooks?.supported
      ? ` [hook: ${agent.hooks.leluHookInstalled ? "installed" : "missing"}]`
      : "";
    lines.push(`• ${agent.name}${hookNote}`);
    for (const cf of agent.configFiles) lines.push(`    config: ${cf}`);
    for (const srv of agent.servers) {
      const status = srv.isLeluServer ? "lelu" : srv.enforced ? "enforced" : "UNENFORCED";
      const caps = srv.capabilities.length ? ` (${srv.capabilities.join(", ")})` : "";
      lines.push(`    server: ${srv.name} [${status}]${caps}`);
    }
    for (const sk of agent.skills) {
      lines.push(`    skill:  ${sk.name} (${sk.sourceFile})`);
    }
    for (const w of agent.warnings) {
      lines.push(`    warning: ${w}`);
    }
  }

  lines.push("");
  if (report.findings.length === 0) {
    lines.push("✓ No risk findings detected across your discovered agent configurations.");
  } else {
    lines.push("Findings");
    lines.push("─".repeat(72));
    for (const f of report.findings) {
      lines.push(`[${f.severity.toUpperCase()}] ${f.id} (${f.category}) — ${f.title}`);
      lines.push(`  Agent:  ${f.agentName} | Target: ${f.target}`);
      if (f.sourceFile) lines.push(`  File:   ${f.sourceFile}`);
      lines.push(`  Detail: ${f.description}`);
      const fixLines = f.fix.split("\n");
      lines.push(`  Fix:    ${fixLines[0]}`);
      for (const extra of fixLines.slice(1)) lines.push(`          ${extra}`);
      lines.push("");
    }
  }

  lines.push("Export options: --json (machine-readable) | --html (shareable HTML report)");
  return lines.join("\n");
}

export function formatJsonReport(report: AuditReport): string {
  return JSON.stringify(report, null, 2);
}

/** Escapes HTML special characters to prevent XSS in generated HTML reports. */
export function escapeHtml(input: string): string {
  return input
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

export function formatHtmlReport(report: AuditReport): string {
  const s = report.summary;
  const sevBadge = (sev: Severity) =>
    `<span class="badge badge-${escapeHtml(sev)}">${escapeHtml(sev.toUpperCase())}</span>`;

  const agentSections = report.agents.length === 0
    ? `<p class="empty">No local AI agent configurations were found on this machine.</p>`
    : report.agents.map((a) => {
        const hookHtml = a.hooks?.supported
          ? `<span class="pill ${a.hooks.leluHookInstalled ? "pill-ok" : "pill-warn"}">Hook: ${a.hooks.leluHookInstalled ? "installed" : "missing"}</span>`
          : "";
        const srvRows = a.servers.length === 0
          ? `<tr><td colspan="4" class="muted">No MCP servers configured</td></tr>`
          : a.servers.map((srv) => {
              const status = srv.isLeluServer ? "lelu" : srv.enforced ? "enforced" : "unenforced";
              const statusCls = srv.enforced || srv.isLeluServer ? "pill-ok" : "pill-warn";
              const caps = srv.capabilities.length ? srv.capabilities.map(escapeHtml).join(", ") : "—";
              return `<tr>
                <td><code>${escapeHtml(srv.name)}</code></td>
                <td><span class="pill ${statusCls}">${escapeHtml(status)}</span></td>
                <td>${caps}</td>
                <td class="muted"><code>${escapeHtml(srv.sourceFile)}</code></td>
              </tr>`;
            }).join("\n");
        const warnHtml = a.warnings.length
          ? `<ul class="warnings">${a.warnings.map((w) => `<li>${escapeHtml(w)}</li>`).join("")}</ul>`
          : "";
        return `<section class="card">
          <div class="card-head">
            <h3>${escapeHtml(a.name)}</h3>
            ${hookHtml}
          </div>
          <p class="muted">Configs: ${a.configFiles.map((f) => `<code>${escapeHtml(f)}</code>`).join(", ")}</p>
          <table>
            <thead><tr><th>Server</th><th>Status</th><th>Capabilities</th><th>Config File</th></tr></thead>
            <tbody>${srvRows}</tbody>
          </table>
          ${warnHtml}
        </section>`;
      }).join("\n");

  const findingCards = report.findings.length === 0
    ? `<p class="ok">No risk findings detected across your discovered agent configurations.</p>`
    : report.findings.map((f) => `<article class="finding finding-${escapeHtml(f.severity)}">
        <div class="finding-head">
          ${sevBadge(f.severity)}
          <strong>${escapeHtml(f.title)}</strong>
          <span class="muted">${escapeHtml(f.id)} · ${escapeHtml(f.category)}</span>
        </div>
        <p class="meta">Agent: <strong>${escapeHtml(f.agentName)}</strong> · Target: <code>${escapeHtml(f.target)}</code>${f.sourceFile ? ` · File: <code>${escapeHtml(f.sourceFile)}</code>` : ""}</p>
        <p>${escapeHtml(f.description)}</p>
        <div class="fix">
          <div class="fix-label">Suggested fix</div>
          <pre><code>${escapeHtml(f.fix)}</code></pre>
        </div>
      </article>`).join("\n");

  return `<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>lelu-mcp audit — Local Agent Risk Report</title>
  <style>
    :root { color-scheme: light dark; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif; }
    body { max-width: 980px; margin: 2rem auto; padding: 0 1.25rem; line-height: 1.5; background: #0f1115; color: #e6e8ee; }
    h1, h2, h3 { margin: 0 0 0.5rem; }
    code, pre { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 0.9em; }
    pre { background: #161a22; padding: 0.75rem 1rem; border-radius: 6px; overflow-x: auto; border: 1px solid #262c38; }
    .subtitle { color: #9aa3b2; margin-bottom: 1.5rem; }
    .summary { display: grid; grid-template-columns: repeat(auto-fit, minmax(150px, 1fr)); gap: 0.75rem; margin-bottom: 2rem; }
    .stat { background: #161a22; border: 1px solid #262c38; border-radius: 8px; padding: 0.9rem 1rem; }
    .stat-num { font-size: 1.6rem; font-weight: 700; }
    .stat-label { color: #9aa3b2; font-size: 0.85rem; }
    .card { background: #161a22; border: 1px solid #262c38; border-radius: 8px; padding: 1rem 1.25rem; margin-bottom: 1rem; }
    .card-head { display: flex; align-items: center; justify-content: space-between; gap: 0.75rem; }
    table { width: 100%; border-collapse: collapse; margin-top: 0.5rem; font-size: 0.9rem; }
    th, td { text-align: left; padding: 0.45rem 0.5rem; border-bottom: 1px solid #232834; }
    th { color: #9aa3b2; font-weight: 600; }
    .muted { color: #9aa3b2; font-size: 0.85rem; }
    .pill { display: inline-block; padding: 0.15rem 0.5rem; border-radius: 999px; font-size: 0.78rem; font-weight: 600; }
    .pill-ok { background: #143625; color: #5ce09b; }
    .pill-warn { background: #3b1c22; color: #ff8a9b; }
    .badge { display: inline-block; padding: 0.15rem 0.5rem; border-radius: 4px; font-size: 0.75rem; font-weight: 700; letter-spacing: 0.03em; }
    .badge-critical { background: #6b111d; color: #ffd4da; }
    .badge-high { background: #5c2810; color: #ffd7ba; }
    .badge-medium { background: #4a3b0c; color: #ffe999; }
    .badge-low { background: #1d2f4a; color: #a8d1ff; }
    .finding { background: #161a22; border: 1px solid #262c38; border-left: 4px solid #444; border-radius: 8px; padding: 1rem 1.25rem; margin-bottom: 1rem; }
    .finding-critical { border-left-color: #e5484d; }
    .finding-high { border-left-color: #f76b15; }
    .finding-medium { border-left-color: #f5d90a; }
    .finding-low { border-left-color: #3b82f6; }
    .finding-head { display: flex; flex-wrap: wrap; align-items: center; gap: 0.5rem; margin-bottom: 0.4rem; }
    .meta { color: #9aa3b2; font-size: 0.85rem; margin: 0.25rem 0 0.5rem; }
    .fix-label { font-size: 0.8rem; font-weight: 600; color: #9aa3b2; text-transform: uppercase; letter-spacing: 0.04em; margin-top: 0.5rem; }
    .ok { color: #5ce09b; }
    .empty { color: #9aa3b2; }
    .warnings { color: #ffe999; font-size: 0.85rem; }
  </style>
</head>
<body>
  <header>
    <h1>lelu-mcp audit — Local Agent Risk Report</h1>
    <p class="subtitle">Read-only · Offline · Generated ${escapeHtml(report.generatedAt)} · lelu-mcp v${escapeHtml(report.version)}</p>
  </header>
  <section class="summary">
    <div class="stat"><div class="stat-num">${s.agentsFound}</div><div class="stat-label">Agents Found</div></div>
    <div class="stat"><div class="stat-num">${s.serversFound}</div><div class="stat-label">MCP Servers (${s.unenforcedServers} unenforced)</div></div>
    <div class="stat"><div class="stat-num">${s.bySeverity.critical}</div><div class="stat-label">Critical Findings</div></div>
    <div class="stat"><div class="stat-num">${s.bySeverity.high}</div><div class="stat-label">High Findings</div></div>
    <div class="stat"><div class="stat-num">${s.bySeverity.medium}</div><div class="stat-label">Medium Findings</div></div>
  </section>
  <h2>Discovered Agents</h2>
  ${agentSections}
  <h2>Findings (${s.findingsTotal})</h2>
  ${findingCards}
</body>
</html>
`;
}

// ─── CLI entry point ──────────────────────────────────────────────────────────

export interface RunAuditDeps extends AuditEnv {
  log?: (line: string) => void;
  error?: (line: string) => void;
}

/** Runs `lelu-mcp audit`. Returns the process exit code. */
export async function runAudit(flags: Record<string, string>, deps: RunAuditDeps = {}): Promise<number> {
  const log = deps.log ?? console.log;
  const error = deps.error ?? console.error;

  const asJson = flags["json"] === "true";
  const asHtml = flags["html"] === "true";
  if (asJson && asHtml) {
    error("Cannot pass both --json and --html; choose one output format.");
    return 1;
  }

  const report = runLocalAudit(deps);
  if (asJson) {
    log(formatJsonReport(report));
  } else if (asHtml) {
    log(formatHtmlReport(report));
  } else {
    log(formatTerminalReport(report));
  }
  return 0;
}
