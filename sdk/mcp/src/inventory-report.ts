/**
 * Local agent, MCP server, skill, and hook inventory discovery & reporting
 * (`lelu-mcp inventory [--report] [--json]`).
 *
 * SECURITY INVARIANT:
 * Environment variable values, HTTP header values, tokens, and URL credentials
 * (userinfo / query parameters) from local agent config files MUST NEVER be
 * included in any discovered entry or HTTP report payload sent to the engine.
 */

import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import { engineStatusError, nonJsonError, readEngineBody } from "./engine-http.js";

export type LocalToolKind = "mcp_server" | "skill" | "hook";
export type LocalToolStatus = "enforced" | "unenforced";

export interface LocalToolEntry {
  agent: string;
  kind: LocalToolKind;
  name: string;
  target: string;
  status: LocalToolStatus;
}

export interface LocalInventoryReport {
  host: string;
  tools: LocalToolEntry[];
}

export interface ReportSummary {
  host: string;
  tenant_id?: string;
  upserted: number;
  enforced: number;
  unenforced: number;
  reported_at?: string;
}

export interface DiscoverOptions {
  homeDir?: string;
  cwd?: string;
  env?: NodeJS.ProcessEnv;
  platform?: NodeJS.Platform;
  host?: string;
}

export interface ReportOptions {
  engineUrl: string;
  apiKey?: string;
  timeoutMs?: number;
  fetchImpl?: typeof fetch;
}

type JsonObject = Record<string, unknown>;

const MAX_TARGET_LENGTH = 512;

function isObject(v: unknown): v is JsonObject {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

// ─── Strict Sanitization ──────────────────────────────────────────────────────

const SENSITIVE_FLAGS = new Set([
  "--header",
  "--headers",
  "-e",
  "--env",
  "--token",
  "--api-key",
  "--apikey",
  "--auth",
  "--authorization",
  "--password",
  "--passwd",
  "--secret",
  "--bearer",
  "--key",
  "--proxy-api-key",
  "--client-secret",
]);

const URL_SCHEME_RE = /^(?:https?|wss?|sse|postgres(?:ql)?|mysql|redis|mongodb(?:\+srv)?|amqps?):\/\//i;
const ENV_ASSIGN_RE = /^[A-Z_][A-Z0-9_]*=/;
const SECRET_PREFIXES = [
  "bearer ",
  "basic ",
  "ghp_",
  "gho_",
  "ghu_",
  "ghs_",
  "ghr_",
  "github_pat_",
  "sk-",
  "sk_live_",
  "sk_test_",
  "xoxb-",
  "xoxp-",
  "xoxa-",
  "akia",
  "lelu_sk_",
  "lelu_live_",
  "lelu_test_",
];

function looksLikeSecret(token: string): boolean {
  const lower = token.toLowerCase();
  return SECRET_PREFIXES.some((p) => lower.startsWith(p));
}

/**
 * Strips username, password, query string, and fragment from a URL so only
 * scheme, host, port, and pathname remain.
 */
export function sanitizeUrl(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return "";
  try {
    const u = new URL(trimmed);
    const pathname = u.pathname === "/" && !trimmed.endsWith("/") ? "" : u.pathname;
    return `${u.protocol}//${u.host}${pathname}`.slice(0, MAX_TARGET_LENGTH);
  } catch {
    const noCreds = trimmed.replace(/:\/\/[^/@\s]+@/, "://");
    const noQuery = noCreds.split(/[?#]/)[0] ?? "";
    return noQuery.slice(0, MAX_TARGET_LENGTH);
  }
}

/**
 * Builds a sanitized command string with no environment values, no header
 * values, no credential flags, and no URL userinfo/query parameters.
 */
export function sanitizeCommand(command: string | readonly string[], args: readonly string[] = []): string {
  const rawTokens: string[] = [];
  if (Array.isArray(command)) {
    for (const part of command) {
      if (typeof part === "string" && part.trim()) rawTokens.push(...part.trim().split(/\s+/));
    }
  } else if (typeof command === "string" && command.trim()) {
    rawTokens.push(...command.trim().split(/\s+/));
  }
  for (const arg of args) {
    if (typeof arg === "string" && arg.trim()) rawTokens.push(arg.trim());
  }

  // Drop leading KEY=VALUE environment assignments before the command.
  let idx = 0;
  while (idx < rawTokens.length && ENV_ASSIGN_RE.test(rawTokens[idx]!)) {
    idx++;
  }

  const safe: string[] = [];
  let skipNext = false;
  for (let i = idx; i < rawTokens.length; i++) {
    const tok = rawTokens[i]!;
    if (skipNext) {
      skipNext = false;
      continue;
    }

    const lower = tok.toLowerCase();
    const eq = tok.indexOf("=");
    if (eq > 0 && tok.startsWith("-")) {
      const flag = lower.slice(0, eq);
      if (SENSITIVE_FLAGS.has(flag) || tok.startsWith("-H=")) continue;
      const val = tok.slice(eq + 1);
      if (URL_SCHEME_RE.test(val)) {
        safe.push(`${tok.slice(0, eq + 1)}${sanitizeUrl(val)}`);
        continue;
      }
      if (looksLikeSecret(val)) continue;
    }

    if (SENSITIVE_FLAGS.has(lower) || tok === "-H") {
      skipNext = true;
      continue;
    }

    if (ENV_ASSIGN_RE.test(tok)) continue;
    if (URL_SCHEME_RE.test(tok)) {
      safe.push(sanitizeUrl(tok));
      continue;
    }
    if (looksLikeSecret(tok)) continue;

    safe.push(tok);
  }

  return safe.join(" ").slice(0, MAX_TARGET_LENGTH);
}

// ─── Enforcement Classification ───────────────────────────────────────────────

/** True when an MCP server command runs through lelu-mcp (proxy/gateway/start). */
export function isLeluMcpCommand(command: string | readonly string[], args: readonly string[] = []): boolean {
  const tokens: string[] = [];
  if (Array.isArray(command)) {
    tokens.push(...command.filter((x): x is string => typeof x === "string"));
  } else if (typeof command === "string") {
    tokens.push(...command.split(/\s+/));
  }
  tokens.push(...args);

  return tokens.some((t) => {
    const base = path.basename(t).replace(/^['"]|['"]$/g, "");
    return base === "lelu-mcp" || base === "lelu-mcp.js" || t.includes("@lelu-ai/lelu-mcp");
  });
}

/** True when a hook command invokes lelu-hook. */
export function isLeluHookCommand(command: string): boolean {
  return /(^|[/\s'"\\])lelu-hook(['"\s]|$)/.test(command);
}

// ─── File Reading Helpers ─────────────────────────────────────────────────────

function readJsonFile(filePath: string): JsonObject | undefined {
  let raw: string;
  try {
    raw = fs.readFileSync(filePath, "utf8");
  } catch {
    return undefined;
  }
  if (!raw.trim()) return undefined;
  try {
    const parsed: unknown = JSON.parse(raw);
    return isObject(parsed) ? parsed : undefined;
  } catch {
    return undefined;
  }
}

function readTextFile(filePath: string): string | undefined {
  try {
    return fs.readFileSync(filePath, "utf8");
  } catch {
    return undefined;
  }
}

function extractMcpServers(
  agent: string,
  serversObj: unknown,
  out: LocalToolEntry[],
): void {
  if (!isObject(serversObj)) return;
  for (const [name, rawCfg] of Object.entries(serversObj)) {
    if (!name.trim() || !isObject(rawCfg)) continue;

    // Deliberately ignore env, environment, headers, http_headers, auth, etc.
    const rawUrl =
      typeof rawCfg["url"] === "string" ? rawCfg["url"]
      : typeof rawCfg["serverUrl"] === "string" ? rawCfg["serverUrl"]
      : typeof rawCfg["httpUrl"] === "string" ? rawCfg["httpUrl"]
      : undefined;

    const rawCmd = rawCfg["command"];
    const rawArgs = Array.isArray(rawCfg["args"])
      ? rawCfg["args"].filter((a): a is string => typeof a === "string")
      : [];

    let target = "";
    let enforced = false;

    if (typeof rawCmd === "string" || Array.isArray(rawCmd)) {
      const cmdVal = Array.isArray(rawCmd)
        ? rawCmd.filter((x): x is string => typeof x === "string")
        : rawCmd;
      target = sanitizeCommand(cmdVal, rawArgs);
      enforced = isLeluMcpCommand(cmdVal, rawArgs);
    } else if (rawUrl) {
      target = sanitizeUrl(rawUrl);
      enforced = false;
    }

    out.push({
      agent,
      kind: "mcp_server",
      name: name.trim(),
      target,
      status: enforced ? "enforced" : "unenforced",
    });
  }
}

function extractHooks(
  agent: string,
  hooksObj: unknown,
  out: LocalToolEntry[],
): boolean {
  if (!isObject(hooksObj)) return false;
  let hasLeluHook = false;

  for (const [eventName, groups] of Object.entries(hooksObj)) {
    if (!Array.isArray(groups)) continue;
    let idx = 0;
    for (const group of groups) {
      if (!isObject(group)) continue;
      const hookList = Array.isArray(group["hooks"]) ? group["hooks"] : [group];
      for (const hook of hookList) {
        if (!isObject(hook) || typeof hook["command"] !== "string") continue;
        const cmd = hook["command"].trim();
        if (!cmd) continue;
        idx++;
        const enforced = isLeluHookCommand(cmd);
        if (enforced) hasLeluHook = true;
        const matcher = typeof group["matcher"] === "string" && group["matcher"].trim()
          ? `:${group["matcher"].trim()}`
          : "";
        const hookName = enforced
          ? `lelu-hook:${eventName}`
          : `${eventName}${matcher}#${idx}`;
        out.push({
          agent,
          kind: "hook",
          name: hookName,
          target: sanitizeCommand(cmd),
          status: enforced ? "enforced" : "unenforced",
        });
      }
    }
  }
  return hasLeluHook;
}

/**
 * Minimal safe TOML extractor for Codex `[mcp_servers.<name>]` tables.
 * Only reads `command`, `args`, and `url` keys — never env or header tables.
 */
function extractCodexTomlMcpServers(rawToml: string, out: LocalToolEntry[]): void {
  let currentServer: string | undefined;
  let inSubtable = false;
  const servers = new Map<string, { command?: string; args?: string[]; url?: string }>();

  for (const rawLine of rawToml.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line || line.startsWith("#")) continue;

    const sectionMatch = /^\[([^\]]+)\]$/.exec(line);
    if (sectionMatch) {
      const section = sectionMatch[1]!.trim();
      const mcpMatch = /^mcp_servers\.([A-Za-z0-9_-]+|"[^"]+")$/.exec(section);
      if (mcpMatch) {
        currentServer = mcpMatch[1]!.replace(/^"|"$/g, "");
        inSubtable = false;
        if (!servers.has(currentServer)) servers.set(currentServer, {});
      } else if (section.startsWith("mcp_servers.")) {
        // Subtable such as [mcp_servers.foo.env] or [mcp_servers.foo.http_headers] — ignore!
        inSubtable = true;
      } else {
        currentServer = undefined;
        inSubtable = false;
      }
      continue;
    }

    if (!currentServer || inSubtable) continue;
    const entry = servers.get(currentServer)!;

    const cmdMatch = /^command\s*=\s*"([^"]*)"/.exec(line);
    if (cmdMatch) {
      entry.command = cmdMatch[1]!;
      continue;
    }
    const urlMatch = /^url\s*=\s*"([^"]*)"/.exec(line);
    if (urlMatch) {
      entry.url = urlMatch[1]!;
      continue;
    }
    const argsMatch = /^args\s*=\s*\[(.*)\]/.exec(line);
    if (argsMatch) {
      const inner = argsMatch[1]!;
      const parsedArgs: string[] = [];
      for (const m of inner.matchAll(/"([^"]*)"|'([^']*)'/g)) {
        parsedArgs.push(m[1] ?? m[2] ?? "");
      }
      entry.args = parsedArgs;
    }
  }

  for (const [name, cfg] of servers.entries()) {
    let target = "";
    let enforced = false;
    if (cfg.command) {
      target = sanitizeCommand(cfg.command, cfg.args ?? []);
      enforced = isLeluMcpCommand(cfg.command, cfg.args ?? []);
    } else if (cfg.url) {
      target = sanitizeUrl(cfg.url);
    }
    out.push({
      agent: "codex",
      kind: "mcp_server",
      name,
      target,
      status: enforced ? "enforced" : "unenforced",
    });
  }
}

function discoverSkillDir(
  agent: string,
  dir: string,
  displayPrefix: string,
  enforcedByHook: boolean,
  out: LocalToolEntry[],
): void {
  let entries: fs.Dirent[];
  try {
    entries = fs.readdirSync(dir, { withFileTypes: true });
  } catch {
    return;
  }

  for (const entry of entries) {
    if (entry.name.startsWith(".")) continue;
    if (entry.isDirectory()) {
      const skillFile = path.join(dir, entry.name, "SKILL.md");
      if (fs.existsSync(skillFile)) {
        const isLelu = entry.name === "lelu" || entry.name.startsWith("lelu:");
        out.push({
          agent,
          kind: "skill",
          name: entry.name,
          target: `${displayPrefix}/${entry.name}/SKILL.md`,
          status: isLelu || enforcedByHook ? "enforced" : "unenforced",
        });
      }
    } else if (entry.isFile() && entry.name.endsWith(".md")) {
      const name = entry.name.replace(/\.md$/i, "");
      const isLelu = name === "lelu" || name.startsWith("lelu:");
      out.push({
        agent,
        kind: "skill",
        name,
        target: `${displayPrefix}/${entry.name}`,
        status: isLelu || enforcedByHook ? "enforced" : "unenforced",
      });
    }
  }
}

function discoverClaudePlugins(
  homeDir: string,
  out: LocalToolEntry[],
): boolean {
  const file = path.join(homeDir, ".claude", "plugins", "installed_plugins.json");
  const data = readJsonFile(file);
  if (!data) return false;

  let hasLeluPlugin = false;
  const pluginsField = data["plugins"];

  if (isObject(pluginsField)) {
    for (const [pluginId, rawMeta] of Object.entries(pluginsField)) {
      const isLelu = pluginId === "lelu@lelu" || pluginId === "lelu";
      const enabled = isObject(rawMeta) ? rawMeta["enabled"] !== false : true;
      if (isLelu && enabled) hasLeluPlugin = true;
      out.push({
        agent: "claude-code",
        kind: "skill",
        name: pluginId,
        target: `~/.claude/plugins/${pluginId}`,
        status: isLelu && enabled ? "enforced" : "unenforced",
      });
    }
  } else if (Array.isArray(pluginsField)) {
    for (const item of pluginsField) {
      if (!isObject(item) || typeof item["id"] !== "string") continue;
      const pluginId = item["id"];
      const isLelu = pluginId === "lelu@lelu" || pluginId === "lelu";
      const enabled = item["enabled"] !== false;
      if (isLelu && enabled) hasLeluPlugin = true;
      out.push({
        agent: "claude-code",
        kind: "skill",
        name: pluginId,
        target: `~/.claude/plugins/${pluginId}`,
        status: isLelu && enabled ? "enforced" : "unenforced",
      });
    }
  }

  return hasLeluPlugin;
}

// ─── Main Discovery ───────────────────────────────────────────────────────────

/**
 * Discovers local AI agent configs, MCP servers, Skills, and hooks on this
 * machine and returns a strictly sanitized inventory report.
 */
export function discoverLocalInventory(opts: DiscoverOptions = {}): LocalInventoryReport {
  const homeDir = opts.homeDir ?? os.homedir();
  const cwd = opts.cwd ?? process.cwd();
  const env = opts.env ?? process.env;
  const platform = opts.platform ?? process.platform;
  const host = (opts.host ?? os.hostname()).trim() || "localhost";

  const discovered: LocalToolEntry[] = [];

  // 1. Claude Code
  const claudeJson = readJsonFile(path.join(homeDir, ".claude.json"));
  if (claudeJson) {
    extractMcpServers("claude-code", claudeJson["mcpServers"], discovered);
    if (isObject(claudeJson["projects"])) {
      const proj = claudeJson["projects"][cwd];
      if (isObject(proj)) {
        extractMcpServers("claude-code", proj["mcpServers"], discovered);
      }
    }
  }
  const projectMcpJson = readJsonFile(path.join(cwd, ".mcp.json"));
  if (projectMcpJson) {
    extractMcpServers("claude-code", projectMcpJson["mcpServers"], discovered);
  }

  let claudeHasLeluHook = false;
  const claudeSettingsPaths = [
    path.join(homeDir, ".claude", "settings.json"),
    path.join(homeDir, ".claude", "settings.local.json"),
    path.join(cwd, ".claude", "settings.json"),
    path.join(cwd, ".claude", "settings.local.json"),
  ];
  for (const p of claudeSettingsPaths) {
    const settings = readJsonFile(p);
    if (!settings) continue;
    if (extractHooks("claude-code", settings["hooks"], discovered)) {
      claudeHasLeluHook = true;
    }
    if (isObject(settings["enabledPlugins"]) && settings["enabledPlugins"]["lelu@lelu"] === true) {
      claudeHasLeluHook = true;
    }
  }
  if (discoverClaudePlugins(homeDir, discovered)) {
    claudeHasLeluHook = true;
  }

  discoverSkillDir("claude-code", path.join(homeDir, ".claude", "skills"), "~/.claude/skills", claudeHasLeluHook, discovered);
  discoverSkillDir("claude-code", path.join(cwd, ".claude", "skills"), ".claude/skills", claudeHasLeluHook, discovered);
  discoverSkillDir("claude-code", path.join(homeDir, ".claude", "commands"), "~/.claude/commands", claudeHasLeluHook, discovered);
  discoverSkillDir("claude-code", path.join(cwd, ".claude", "commands"), ".claude/commands", claudeHasLeluHook, discovered);

  // 2. Cursor
  for (const p of [path.join(homeDir, ".cursor", "mcp.json"), path.join(cwd, ".cursor", "mcp.json")]) {
    const cfg = readJsonFile(p);
    if (cfg) extractMcpServers("cursor", cfg["mcpServers"], discovered);
  }

  // 3. Claude Desktop
  const claudeDesktopPath =
    platform === "darwin"
      ? path.join(homeDir, "Library", "Application Support", "Claude", "claude_desktop_config.json")
      : platform === "win32"
        ? path.join(env["APPDATA"] || path.join(homeDir, "AppData", "Roaming"), "Claude", "claude_desktop_config.json")
        : path.join(homeDir, ".config", "Claude", "claude_desktop_config.json");
  const claudeDesktop = readJsonFile(claudeDesktopPath);
  if (claudeDesktop) {
    extractMcpServers("claude-desktop", claudeDesktop["mcpServers"], discovered);
  }

  // 4. Codex CLI
  const codexHome = env["CODEX_HOME"] || path.join(homeDir, ".codex");
  const codexHooks = readJsonFile(path.join(codexHome, "hooks.json"));
  if (codexHooks) {
    extractHooks("codex", codexHooks["hooks"], discovered);
  }
  const codexToml = readTextFile(path.join(codexHome, "config.toml"));
  if (codexToml) {
    extractCodexTomlMcpServers(codexToml, discovered);
  }

  // 5. Gemini CLI
  for (const p of [path.join(homeDir, ".gemini", "settings.json"), path.join(cwd, ".gemini", "settings.json")]) {
    const cfg = readJsonFile(p);
    if (cfg) extractMcpServers("gemini-cli", cfg["mcpServers"], discovered);
  }

  // 6. VS Code / Copilot
  const vscodeUserPath =
    platform === "darwin"
      ? path.join(homeDir, "Library", "Application Support", "Code", "User", "mcp.json")
      : platform === "win32"
        ? path.join(env["APPDATA"] || path.join(homeDir, "AppData", "Roaming"), "Code", "User", "mcp.json")
        : path.join(homeDir, ".config", "Code", "User", "mcp.json");
  for (const p of [vscodeUserPath, path.join(cwd, ".vscode", "mcp.json")]) {
    const cfg = readJsonFile(p);
    if (!cfg) continue;
    extractMcpServers("vscode", cfg["servers"], discovered);
    extractMcpServers("vscode", cfg["mcpServers"], discovered);
  }

  // Deduplicate by (agent, kind, name), preferring enforced over unenforced.
  const deduped = new Map<string, LocalToolEntry>();
  for (const item of discovered) {
    const key = `${item.agent}\0${item.kind}\0${item.name}`;
    const existing = deduped.get(key);
    if (!existing || (existing.status === "unenforced" && item.status === "enforced")) {
      deduped.set(key, item);
    }
  }

  const tools = Array.from(deduped.values()).sort((a, b) =>
    a.agent.localeCompare(b.agent) || a.kind.localeCompare(b.kind) || a.name.localeCompare(b.name),
  );

  return { host, tools };
}

// ─── Engine Reporting ─────────────────────────────────────────────────────────

/**
 * POSTs a sanitized LocalInventoryReport to the engine's POST /v1/nhi/inventory
 * endpoint.
 */
export async function reportInventory(
  report: LocalInventoryReport,
  opts: ReportOptions,
): Promise<ReportSummary> {
  const fetchFn = opts.fetchImpl ?? fetch;
  const endpointPath = "/v1/nhi/inventory";
  const url = `${opts.engineUrl.replace(/\/+$/, "")}${endpointPath}`;
  const headers: Record<string, string> = { "Content-Type": "application/json" };
  if (opts.apiKey) headers["Authorization"] = `Bearer ${opts.apiKey}`;

  // Construct payload with an explicit allowlist of fields so no extra fields
  // can ever be serialized.
  const payload = {
    host: report.host,
    tools: report.tools.map((t) => ({
      agent: t.agent,
      kind: t.kind,
      name: t.name,
      target: t.target,
      status: t.status,
    })),
  };

  const res = await fetchFn(url, {
    method: "POST",
    headers,
    body: JSON.stringify(payload),
    signal: AbortSignal.timeout(opts.timeoutMs ?? 10_000),
  });

  const body = await readEngineBody(res);
  if (!body.ok) {
    throw nonJsonError("POST", endpointPath, res.status, body);
  }
  if (!res.ok) {
    throw engineStatusError(
      "POST",
      endpointPath,
      res.status,
      body.json,
      (err) => `POST ${endpointPath} failed (HTTP ${res.status})${err ? `: ${err}` : ""}`,
    );
  }

  return {
    host: typeof body.json["host"] === "string" ? body.json["host"] : report.host,
    ...(typeof body.json["tenant_id"] === "string" ? { tenant_id: body.json["tenant_id"] } : {}),
    upserted: typeof body.json["upserted"] === "number" ? body.json["upserted"] : report.tools.length,
    enforced: typeof body.json["enforced"] === "number" ? body.json["enforced"] : report.tools.filter((t) => t.status === "enforced").length,
    unenforced: typeof body.json["unenforced"] === "number" ? body.json["unenforced"] : report.tools.filter((t) => t.status === "unenforced").length,
    ...(typeof body.json["reported_at"] === "string" ? { reported_at: body.json["reported_at"] } : {}),
  };
}

/** Formats a human-readable summary of the discovered local inventory. */
export function formatInventorySummary(report: LocalInventoryReport): string {
  const enforced = report.tools.filter((t) => t.status === "enforced").length;
  const unenforced = report.tools.length - enforced;
  const lines = [
    `Host: ${report.host}`,
    `Found ${report.tools.length} tool(s) (${enforced} enforced, ${unenforced} unenforced)`,
  ];
  if (report.tools.length === 0) return lines.join("\n");

  lines.push("");
  for (const t of report.tools) {
    const badge = t.status === "enforced" ? "enforced  " : "unenforced";
    lines.push(`  [${badge}] ${t.agent} / ${t.kind} / ${t.name}${t.target ? `  (${t.target})` : ""}`);
  }
  return lines.join("\n");
}
