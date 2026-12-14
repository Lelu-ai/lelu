/**
 * `lelu-mcp init` and `lelu-mcp doctor`:
 *
 * Discovers MCP client configurations across supported coding agents
 * (Claude Code, Cursor, Claude Desktop, Codex CLI, Gemini CLI, OpenCode,
 * VS Code / Copilot), plans or applies idempotent wrapping through
 * `lelu-mcp proxy`, maintains mode-preserving backups, unwraps entries on
 * `--undo` without clobbering unrelated changes, and reports enforcement
 * status in `doctor`.
 */

import * as fs from "node:fs";
import * as fsp from "node:fs/promises";
import * as os from "node:os";
import * as path from "node:path";
import {
  applyEdits as applyJsoncEdits,
  modify as modifyJsonc,
  parse as parseJsonc,
  printParseErrorCode,
  type ParseError,
} from "jsonc-parser";
import { parse as parseToml, stringify as stringifyToml } from "smol-toml";
import { engineIsHealthy, POLICY_PRESETS } from "./local-engine.js";

export type AgentKind =
  | "claude-code"
  | "cursor"
  | "claude-desktop"
  | "codex"
  | "gemini-cli"
  | "opencode"
  | "vscode";

export type ConfigFormat = "mcpServers" | "vscode-servers" | "opencode" | "codex-toml";

export interface DiscoveredConfig {
  agent: AgentKind;
  label: string;
  scope: "user" | "project";
  filePath: string;
  format: ConfigFormat;
}

export interface PlannedServer {
  name: string;
  transport: "stdio" | "remote" | "unknown";
  originalSummary: string;
  wrappedSummary: string;
  alreadyWrapped: boolean;
  skipped?: boolean;
  skipReason?: string;
  warnings?: string[];
}

export interface InitPlanItem {
  config: DiscoveredConfig;
  servers: PlannedServer[];
  /** True when at least one server needs wrapping. */
  needsWrite: boolean;
  parseError?: string;
}

export interface InitOptions {
  cwd?: string;
  homeDir?: string;
  platform?: NodeJS.Platform;
  appData?: string;
  preset?: string;
  engineUrl?: string;
  write?: boolean;
  undo?: boolean;
}

export interface InitApplyResult {
  plans: InitPlanItem[];
  writtenFiles: string[];
  backupFiles: string[];
  restoredFiles: string[];
}

const BACKUP_SUFFIX = ".lelu-backup";

export function discoverAgentConfigs(opts: {
  cwd?: string;
  homeDir?: string;
  platform?: NodeJS.Platform;
  appData?: string;
} = {}): DiscoveredConfig[] {
  const cwd = opts.cwd ?? process.cwd();
  const home = opts.homeDir ?? os.homedir();
  const platform = opts.platform ?? process.platform;
  const appData = opts.appData ?? process.env["APPDATA"] ?? path.join(home, "AppData", "Roaming");

  const candidates: DiscoveredConfig[] = [
    {
      agent: "claude-code",
      label: "Claude Code (user)",
      scope: "user",
      filePath: path.join(home, ".claude.json"),
      format: "mcpServers",
    },
    {
      agent: "claude-code",
      label: "Claude Code (project)",
      scope: "project",
      filePath: path.join(cwd, ".mcp.json"),
      format: "mcpServers",
    },
    {
      agent: "cursor",
      label: "Cursor (user)",
      scope: "user",
      filePath: path.join(home, ".cursor", "mcp.json"),
      format: "mcpServers",
    },
    {
      agent: "cursor",
      label: "Cursor (project)",
      scope: "project",
      filePath: path.join(cwd, ".cursor", "mcp.json"),
      format: "mcpServers",
    },
    {
      agent: "claude-desktop",
      label: "Claude Desktop",
      scope: "user",
      filePath:
        platform === "darwin"
          ? path.join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json")
          : platform === "win32"
            ? path.join(appData, "Claude", "claude_desktop_config.json")
            : path.join(home, ".config", "Claude", "claude_desktop_config.json"),
      format: "mcpServers",
    },
    {
      agent: "codex",
      label: "Codex CLI",
      scope: "user",
      filePath: path.join(home, ".codex", "config.toml"),
      format: "codex-toml",
    },
    {
      agent: "gemini-cli",
      label: "Gemini CLI (user)",
      scope: "user",
      filePath: path.join(home, ".gemini", "settings.json"),
      format: "mcpServers",
    },
    {
      agent: "gemini-cli",
      label: "Gemini CLI (project)",
      scope: "project",
      filePath: path.join(cwd, ".gemini", "settings.json"),
      format: "mcpServers",
    },
    {
      agent: "opencode",
      label: "OpenCode (user)",
      scope: "user",
      filePath: path.join(home, ".config", "opencode", "opencode.json"),
      format: "opencode",
    },
    {
      agent: "opencode",
      label: "OpenCode (project)",
      scope: "project",
      filePath: path.join(cwd, "opencode.json"),
      format: "opencode",
    },
    {
      agent: "vscode",
      label: "VS Code / Copilot (project)",
      scope: "project",
      filePath: path.join(cwd, ".vscode", "mcp.json"),
      format: "vscode-servers",
    },
    {
      agent: "vscode",
      label: "VS Code / Copilot (user)",
      scope: "user",
      filePath:
        platform === "darwin"
          ? path.join(home, "Library", "Application Support", "Code", "User", "mcp.json")
          : platform === "win32"
            ? path.join(appData, "Code", "User", "mcp.json")
            : path.join(home, ".config", "Code", "User", "mcp.json"),
      format: "vscode-servers",
    },
  ];

  return candidates.filter((c) => fs.existsSync(c.filePath));
}

function isLeluProxyCommandArgs(tokens: string[]): boolean {
  for (let i = 0; i < tokens.length; i++) {
    const t = tokens[i] ?? "";
    if (t === "lelu-mcp" || t.endsWith("/lelu-mcp") || t.endsWith("\\lelu-mcp")) {
      const next = tokens[i + 1];
      if (next === "proxy") return true;
    }
  }
  return false;
}

function isLeluStartOrProxyArgs(tokens: string[]): boolean {
  for (let i = 0; i < tokens.length; i++) {
    const t = tokens[i] ?? "";
    if (t === "lelu-mcp" || t.endsWith("/lelu-mcp") || t.endsWith("\\lelu-mcp")) {
      const next = tokens[i + 1];
      if (next === "proxy" || next === "start") return true;
    }
  }
  return false;
}

function extractEntryTokens(entry: Record<string, unknown>): string[] {
  if (typeof entry["command"] === "string") {
    const args = Array.isArray(entry["args"]) ? entry["args"].map(String) : [];
    return [entry["command"], ...args];
  }
  if (Array.isArray(entry["command"])) {
    return entry["command"].map(String);
  }
  return [];
}

export function isWrappedEntry(name: string, entry: Record<string, unknown>): boolean {
  if (name === "lelu") return true;
  return isLeluStartOrProxyArgs(extractEntryTokens(entry));
}

function isProxyWrappedEntry(name: string, entry: Record<string, unknown>): boolean {
  if (name === "lelu") return false;
  return isLeluProxyCommandArgs(extractEntryTokens(entry));
}

function remoteUrlInfo(entry: Record<string, unknown>): { key: "url" | "httpUrl" | "http_url"; url: string } | undefined {
  if (typeof entry["url"] === "string" && entry["url"].trim() !== "") return { key: "url", url: entry["url"] };
  if (typeof entry["httpUrl"] === "string" && entry["httpUrl"].trim() !== "") return { key: "httpUrl", url: entry["httpUrl"] };
  if (typeof entry["http_url"] === "string" && entry["http_url"].trim() !== "") return { key: "http_url", url: entry["http_url"] };
  return undefined;
}

function remoteUrlOf(entry: Record<string, unknown>): string | undefined {
  return remoteUrlInfo(entry)?.url;
}

function stdioTokensOf(entry: Record<string, unknown>): string[] | undefined {
  if (typeof entry["command"] === "string" && entry["command"].trim() !== "") {
    const rawArgs = Array.isArray(entry["args"]) ? entry["args"].map(String) : [];
    return [entry["command"], ...rawArgs];
  }
  if (Array.isArray(entry["command"]) && entry["command"].length > 0) {
    return entry["command"].map(String);
  }
  return undefined;
}

function buildProxyArgs(
  name: string,
  entry: Record<string, unknown>,
  opts: { preset?: string; engineUrl?: string },
): { args: string[]; transport: "stdio" | "remote"; originalSummary: string; urlKey?: "url" | "httpUrl" | "http_url"; warnings: string[] } | undefined {
  const base = ["-y", "lelu-mcp", "proxy", "--server-name", name];
  if (opts.preset) base.push("--preset", opts.preset);
  if (opts.engineUrl) base.push("--engine-url", opts.engineUrl);
  const warnings: string[] = [];

  const remote = remoteUrlInfo(entry);
  if (remote) {
    base.push("--url", remote.url);
    const headers = entry["headers"];
    if (headers && typeof headers === "object" && !Array.isArray(headers)) {
      for (const [k, v] of Object.entries(headers as Record<string, unknown>)) {
        if (typeof v === "string") {
          base.push("--header", `${k}: ${v}`);
          if (!/\$\{[A-Za-z_][A-Za-z0-9_]*\}/.test(v)) {
            warnings.push(`header "${k}" uses a literal value and will appear in proxy process args; prefer \${VAR} env expansion`);
          }
        }
      }
    }
    return { args: base, transport: "remote", originalSummary: remote.url, urlKey: remote.key, warnings };
  }

  const cmdTokens = stdioTokensOf(entry);
  if (cmdTokens) {
    base.push("--", ...cmdTokens);
    return { args: base, transport: "stdio", originalSummary: cmdTokens.join(" "), warnings };
  }

  return undefined;
}

function wrapJsonServerEntry(
  name: string,
  entry: Record<string, unknown>,
  format: ConfigFormat,
  opts: { preset?: string; engineUrl?: string },
): { wrapped: Record<string, unknown>; plan: PlannedServer; changed: boolean } {
  if (isWrappedEntry(name, entry)) {
    const summary = remoteUrlOf(entry) ?? extractEntryTokens(entry).join(" ");
    return {
      wrapped: entry,
      changed: false,
      plan: {
        name,
        transport: remoteUrlOf(entry) ? "remote" : "stdio",
        originalSummary: summary,
        wrappedSummary: summary,
        alreadyWrapped: true,
      },
    };
  }

  const built = buildProxyArgs(name, entry, opts);
  if (!built) {
    return {
      wrapped: entry,
      changed: false,
      plan: {
        name,
        transport: "unknown",
        originalSummary: "(unrecognized entry)",
        wrappedSummary: "",
        alreadyWrapped: false,
        skipped: true,
        skipReason: "no command, url, or httpUrl found",
      },
    };
  }

  const { args, transport, originalSummary, urlKey, warnings } = built;
  const wrappedSummary = `npx ${args.join(" ")}`;

  // Start from a shallow copy of the original entry so fields like
  // disabled, enabled, cwd, timeout, trust, envFile, env, etc. are preserved.
  const out: Record<string, unknown> = { ...entry };
  delete out["url"];
  delete out["httpUrl"];
  delete out["http_url"];
  delete out["headers"];

  const origType = typeof entry["type"] === "string" ? entry["type"] : undefined;
  if (transport === "remote") {
    const leluMeta: Record<string, string> = {};
    if (urlKey && urlKey !== "url") leluMeta["urlKey"] = urlKey;
    if (origType !== undefined) leluMeta["type"] = origType;
    if (Object.keys(leluMeta).length > 0) {
      out["_lelu"] = leluMeta;
    }
  }

  const plan: PlannedServer = {
    name,
    transport,
    originalSummary,
    wrappedSummary,
    alreadyWrapped: false,
    ...(warnings.length > 0 ? { warnings } : {}),
  };

  if (format === "opencode") {
    out["type"] = "local";
    out["command"] = ["npx", ...args];
    return { wrapped: out, changed: true, plan };
  }

  if (transport === "remote" && (format === "vscode-servers" || origType !== undefined)) {
    out["type"] = "stdio";
  }
  out["command"] = "npx";
  out["args"] = args;
  return { wrapped: out, changed: true, plan };
}

/** Reverses a `lelu-mcp proxy` wrap back to the original stdio or remote entry while keeping other fields. */
function unwrapJsonServerEntry(
  name: string,
  entry: Record<string, unknown>,
  format: ConfigFormat,
): { unwrapped: Record<string, unknown>; changed: boolean } {
  if (!isProxyWrappedEntry(name, entry)) {
    return { unwrapped: entry, changed: false };
  }
  const tokens = extractEntryTokens(entry);
  const proxyIdx = tokens.findIndex((t, i) => (t === "lelu-mcp" || t.endsWith("/lelu-mcp") || t.endsWith("\\lelu-mcp")) && tokens[i + 1] === "proxy");
  if (proxyIdx < 0) return { unwrapped: entry, changed: false };

  const proxyArgs = tokens.slice(proxyIdx + 2);
  const dashDash = proxyArgs.indexOf("--");
  const out: Record<string, unknown> = { ...entry };
  const leluMeta =
    entry["_lelu"] && typeof entry["_lelu"] === "object" && !Array.isArray(entry["_lelu"])
      ? (entry["_lelu"] as Record<string, unknown>)
      : undefined;
  delete out["_lelu"];

  if (dashDash >= 0) {
    const origCmd = proxyArgs.slice(dashDash + 1);
    if (origCmd.length === 0) return { unwrapped: entry, changed: false };
    if (format === "opencode") {
      out["type"] = "local";
      out["command"] = origCmd;
    } else {
      out["command"] = origCmd[0];
      if (origCmd.length > 1) {
        out["args"] = origCmd.slice(1);
      } else {
        delete out["args"];
      }
    }
    return { unwrapped: out, changed: true };
  }

  let origUrl: string | undefined;
  const headers: Record<string, string> = {};
  for (let i = 0; i < proxyArgs.length; i++) {
    if (proxyArgs[i] === "--url" && proxyArgs[i + 1]) {
      origUrl = proxyArgs[i + 1];
      i++;
    } else if (proxyArgs[i] === "--header" && proxyArgs[i + 1]) {
      const raw = proxyArgs[i + 1]!;
      const colon = raw.indexOf(":");
      if (colon > 0) {
        headers[raw.slice(0, colon).trim()] = raw.slice(colon + 1).trim();
      }
      i++;
    }
  }
  if (!origUrl) return { unwrapped: entry, changed: false };

  delete out["command"];
  delete out["args"];
  const urlKey = typeof leluMeta?.["urlKey"] === "string" ? leluMeta["urlKey"] : "url";
  out[urlKey] = origUrl;
  if (Object.keys(headers).length > 0) {
    out["headers"] = headers;
  }
  const origType = typeof leluMeta?.["type"] === "string" ? leluMeta["type"] : undefined;
  if (format === "opencode") {
    out["type"] = origType ?? "remote";
  } else if (origType !== undefined) {
    out["type"] = origType;
  } else if (format === "vscode-servers") {
    out["type"] = "http";
  } else {
    delete out["type"];
  }
  return { unwrapped: out, changed: true };
}

function getServerMaps(
  root: Record<string, unknown>,
  cfg: DiscoveredConfig,
  cwd: string,
): Array<{ labelSuffix: string; map: Record<string, unknown>; jsonPath: string[] }> {
  const maps: Array<{ labelSuffix: string; map: Record<string, unknown>; jsonPath: string[] }> = [];
  if (cfg.format === "vscode-servers") {
    const s = root["servers"];
    if (s && typeof s === "object" && !Array.isArray(s)) {
      maps.push({ labelSuffix: "", map: s as Record<string, unknown>, jsonPath: ["servers"] });
    }
    return maps;
  }
  if (cfg.format === "opencode") {
    const mcp = root["mcp"];
    if (!mcp || typeof mcp !== "object" || Array.isArray(mcp)) return maps;
    const m = mcp as Record<string, unknown>;
    // Real OpenCode format puts server entries directly under `mcp.<name>`;
    // also support legacy `mcp.servers.<name>` if `servers` is a container.
    const servers = m["servers"];
    if (
      servers &&
      typeof servers === "object" &&
      !Array.isArray(servers) &&
      typeof (servers as Record<string, unknown>)["type"] !== "string" &&
      (servers as Record<string, unknown>)["command"] === undefined &&
      (servers as Record<string, unknown>)["url"] === undefined
    ) {
      maps.push({ labelSuffix: "", map: servers as Record<string, unknown>, jsonPath: ["mcp", "servers"] });
    } else {
      maps.push({ labelSuffix: "", map: m, jsonPath: ["mcp"] });
    }
    return maps;
  }

  const ms = root["mcpServers"];
  if (ms && typeof ms === "object" && !Array.isArray(ms)) {
    maps.push({ labelSuffix: "", map: ms as Record<string, unknown>, jsonPath: ["mcpServers"] });
  }

  // Claude Code `claude mcp add` (local scope) stores servers in ~/.claude.json
  // under `projects[cwd].mcpServers`.
  if (cfg.agent === "claude-code" && cfg.scope === "user") {
    const projects = root["projects"];
    if (projects && typeof projects === "object" && !Array.isArray(projects)) {
      const projMap = projects as Record<string, unknown>;
      const resolvedCwd = path.resolve(cwd);
      for (const [projPath, projVal] of Object.entries(projMap)) {
        if (path.resolve(projPath) !== resolvedCwd) continue;
        if (projVal && typeof projVal === "object" && !Array.isArray(projVal)) {
          const pMcp = (projVal as Record<string, unknown>)["mcpServers"];
          if (pMcp && typeof pMcp === "object" && !Array.isArray(pMcp)) {
            maps.push({
              labelSuffix: ` (project ${projPath})`,
              map: pMcp as Record<string, unknown>,
              jsonPath: ["projects", projPath, "mcpServers"],
            });
          }
        }
      }
    }
  }
  return maps;
}

function parseJsoncRoot(raw: string): { root?: Record<string, unknown>; parseError?: string } {
  const errors: ParseError[] = [];
  const parsed = parseJsonc(raw, errors, { allowTrailingComma: true }) as unknown;
  if (errors.length > 0) {
    const first = errors[0]!;
    return { parseError: `${printParseErrorCode(first.error)} at offset ${first.offset}` };
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
    return { parseError: "expected top-level JSON object" };
  }
  return { root: parsed as Record<string, unknown> };
}

/** Codex TOML `[mcp_servers.<name>]` parser/rewriter backed by `smol-toml`. */
function processCodexToml(
  raw: string,
  opts: { preset?: string; engineUrl?: string; undo?: boolean },
): { updated: string; servers: PlannedServer[]; needsWrite: boolean; parseError?: string } {
  let root: Record<string, unknown>;
  try {
    root = parseToml(raw) as Record<string, unknown>;
  } catch (err) {
    return {
      updated: raw,
      servers: [],
      needsWrite: false,
      parseError: err instanceof Error ? err.message : String(err),
    };
  }

  const mcpServers = root["mcp_servers"];
  if (!mcpServers || typeof mcpServers !== "object" || Array.isArray(mcpServers)) {
    return { updated: raw, servers: [], needsWrite: false };
  }

  const map = mcpServers as Record<string, unknown>;
  const servers: PlannedServer[] = [];
  let needsWrite = false;

  for (const [serverName, val] of Object.entries(map)) {
    if (!val || typeof val !== "object" || Array.isArray(val)) continue;
    const entry = val as Record<string, unknown>;

    if (opts.undo) {
      const { unwrapped, changed } = unwrapJsonServerEntry(serverName, entry, "codex-toml");
      if (changed) {
        map[serverName] = unwrapped;
        needsWrite = true;
      }
      continue;
    }

    const { wrapped, plan, changed } = wrapJsonServerEntry(serverName, entry, "codex-toml", opts);
    servers.push(plan);
    if (changed) {
      map[serverName] = wrapped;
      needsWrite = true;
    }
  }

  const updated = needsWrite ? stringifyToml(root) : raw;
  return { updated, servers, needsWrite };
}

/** Writes content atomically via temp file + rename, preserving mode. */
async function writeFileAtomic(filePath: string, content: string, mode: number): Promise<void> {
  const tmpPath = `${filePath}.lelu-tmp-${process.pid}-${Date.now()}`;
  await fsp.writeFile(tmpPath, content, { encoding: "utf8", mode });
  await fsp.chmod(tmpPath, mode).catch(() => {});
  await fsp.rename(tmpPath, filePath);
}

/** Creates a backup (at most mode 0o600, or stricter if original was stricter) if one doesn't exist. */
async function ensureBackup(filePath: string, raw: string, origMode: number): Promise<string | undefined> {
  const backupPath = filePath + BACKUP_SUFFIX;
  if (fs.existsSync(backupPath)) return undefined;
  const safeMode = (origMode & 0o600) || 0o600;
  await fsp.writeFile(backupPath, raw, { encoding: "utf8", mode: safeMode });
  await fsp.chmod(backupPath, safeMode).catch(() => {});
  return backupPath;
}

export async function planAndApplyInit(opts: InitOptions = {}): Promise<InitApplyResult> {
  const cwd = opts.cwd ?? process.cwd();
  const preset = opts.preset ?? "coding-agent";
  if (!opts.undo && !(POLICY_PRESETS as readonly string[]).includes(preset)) {
    throw new Error(`Unknown policy preset "${preset}". Use one of: ${POLICY_PRESETS.join(", ")}.`);
  }

  const configs = discoverAgentConfigs({ ...opts, cwd });
  const wrapOpts = { preset, engineUrl: opts.engineUrl };

  if (opts.undo) {
    const restoredFiles: string[] = [];
    for (const cfg of configs) {
      const raw = await fsp.readFile(cfg.filePath, "utf8");
      const st = await fsp.stat(cfg.filePath);
      const origMode = st.mode & 0o777;

      if (cfg.format === "codex-toml") {
        const { updated, needsWrite } = processCodexToml(raw, { undo: true });
        if (needsWrite) {
          await writeFileAtomic(cfg.filePath, updated, origMode);
          restoredFiles.push(cfg.filePath);
        }
        continue;
      }

      const { root, parseError } = parseJsoncRoot(raw);
      if (parseError || !root) {
        continue;
      }
      const maps = getServerMaps(root, cfg, cwd);
      let changed = false;
      let updatedText = raw;
      for (const { map, jsonPath } of maps) {
        for (const [name, val] of Object.entries(map)) {
          if (!val || typeof val !== "object" || Array.isArray(val)) continue;
          const res = unwrapJsonServerEntry(name, val as Record<string, unknown>, cfg.format);
          if (res.changed) {
            const edits = modifyJsonc(updatedText, [...jsonPath, name], res.unwrapped, {
              formattingOptions: { insertSpaces: true, tabSize: 2 },
            });
            updatedText = applyJsoncEdits(updatedText, edits);
            changed = true;
          }
        }
      }
      if (changed) {
        await writeFileAtomic(cfg.filePath, updatedText.endsWith("\n") ? updatedText : updatedText + "\n", origMode);
        restoredFiles.push(cfg.filePath);
      }
    }
    return { plans: [], writtenFiles: [], backupFiles: [], restoredFiles };
  }

  const plans: InitPlanItem[] = [];
  const writtenFiles: string[] = [];
  const backupFiles: string[] = [];

  for (const cfg of configs) {
    const raw = await fsp.readFile(cfg.filePath, "utf8");
    const st = await fsp.stat(cfg.filePath);
    const origMode = st.mode & 0o777;

    if (cfg.format === "codex-toml") {
      const { updated, servers, needsWrite, parseError } = processCodexToml(raw, wrapOpts);
      plans.push({ config: cfg, servers, needsWrite, ...(parseError ? { parseError } : {}) });
      if (opts.write && needsWrite) {
        const bp = await ensureBackup(cfg.filePath, raw, origMode);
        if (bp) backupFiles.push(bp);
        await writeFileAtomic(cfg.filePath, updated, origMode);
        writtenFiles.push(cfg.filePath);
      }
      continue;
    }

    const { root, parseError } = parseJsoncRoot(raw);
    if (parseError || !root) {
      plans.push({
        config: cfg,
        servers: [],
        needsWrite: false,
        parseError: parseError ?? "invalid JSON",
      });
      continue;
    }

    const maps = getServerMaps(root, cfg, cwd);
    const servers: PlannedServer[] = [];
    let needsWrite = false;
    let updatedText = raw;

    for (const { map, jsonPath } of maps) {
      for (const [name, val] of Object.entries(map)) {
        if (!val || typeof val !== "object" || Array.isArray(val)) continue;
        const { wrapped, plan, changed } = wrapJsonServerEntry(name, val as Record<string, unknown>, cfg.format, wrapOpts);
        servers.push(plan);
        if (changed) {
          needsWrite = true;
          const edits = modifyJsonc(updatedText, [...jsonPath, name], wrapped, {
            formattingOptions: { insertSpaces: true, tabSize: 2 },
          });
          updatedText = applyJsoncEdits(updatedText, edits);
        }
      }
    }

    plans.push({ config: cfg, servers, needsWrite });

    if (opts.write && needsWrite) {
      const bp = await ensureBackup(cfg.filePath, raw, origMode);
      if (bp) backupFiles.push(bp);
      await writeFileAtomic(cfg.filePath, updatedText.endsWith("\n") ? updatedText : updatedText + "\n", origMode);
      writtenFiles.push(cfg.filePath);
    }
  }

  return { plans, writtenFiles, backupFiles, restoredFiles: [] };
}

export async function runInit(opts: InitOptions & { hasApiKey?: boolean } = {}): Promise<void> {
  const res = await planAndApplyInit(opts);
  if (opts.undo) {
    if (res.restoredFiles.length === 0) {
      console.log("No Lelu-wrapped MCP entries found to unwrap.");
      return;
    }
    for (const f of res.restoredFiles) {
      console.log(`Unwrapped Lelu proxy entries in ${f} (original backup kept at ${f}${BACKUP_SUFFIX} if present).`);
    }
    return;
  }

  if (res.plans.length === 0) {
    console.log("No supported agent MCP configs found.");
    return;
  }

  for (const item of res.plans) {
    console.log(`\n${item.config.label} (${item.config.filePath})`);
    if (item.parseError) {
      console.log(`  ! skipped (parse error: ${item.parseError})`);
      continue;
    }
    if (item.servers.length === 0) {
      console.log("  (no MCP servers configured)");
      continue;
    }
    for (const s of item.servers) {
      if (s.skipped) {
        console.log(`  ! ${s.name}: skipped (${s.skipReason})`);
      } else if (s.alreadyWrapped) {
        console.log(`  ✓ ${s.name}: already enforced`);
      } else {
        console.log(`  → ${s.name} (${s.transport}): ${s.originalSummary}`);
        console.log(`      wrap as: ${s.wrappedSummary}`);
        for (const w of s.warnings ?? []) {
          console.log(`      ! warning: ${w}`);
        }
      }
    }
  }

  if (!opts.write) {
    const pending = res.plans.filter((p) => p.needsWrite).length;
    if (pending > 0) {
      console.log(`\nDry run: ${pending} config file(s) would be updated. Re-run with --write to apply (backups saved as *${BACKUP_SUFFIX}).`);
    } else {
      console.log("\nAll discovered MCP servers are already enforced.");
    }
  } else {
    console.log(`\nUpdated ${res.writtenFiles.length} file(s); created ${res.backupFiles.length} backup(s). Run "npx lelu-mcp init --undo" to unwrap.`);
  }

  if (opts.hasApiKey) {
    console.log(`\nNote: set LELU_API_KEY in your environment so the proxy can authenticate to the engine (keys are never written into config files).`);
  }
}

export async function runDoctor(opts: {
  cwd?: string;
  homeDir?: string;
  platform?: NodeJS.Platform;
  appData?: string;
  engineUrl?: string;
} = {}): Promise<{ enforced: number; unenforced: number; engineReachable?: boolean }> {
  const explicitUrl = opts.engineUrl ?? process.env["LELU_ENGINE_URL"];
  let engineReachable: boolean | undefined;
  if (explicitUrl) {
    engineReachable = await engineIsHealthy(explicitUrl);
    console.log(`Lelu Engine (${explicitUrl}): ${engineReachable ? "reachable" : "not reachable"}`);
  } else {
    console.log("Lelu Engine: local auto-start mode (each proxy starts its own engine; pass --engine-url or set LELU_ENGINE_URL to check a remote engine)");
  }

  const { plans } = await planAndApplyInit({
    cwd: opts.cwd,
    homeDir: opts.homeDir,
    platform: opts.platform,
    appData: opts.appData,
    write: false,
  });

  let enforced = 0;
  let unenforced = 0;

  if (plans.length === 0) {
    console.log("No supported agent MCP configs found.");
    return { enforced, unenforced, ...(engineReachable !== undefined ? { engineReachable } : {}) };
  }

  for (const item of plans) {
    console.log(`\n${item.config.label} (${item.config.filePath})`);
    if (item.parseError) {
      console.log(`  ! parse error: ${item.parseError}`);
      continue;
    }
    for (const s of item.servers) {
      if (s.skipped) {
        console.log(`  [SKIPPED]    ${s.name} (${s.skipReason})`);
      } else if (s.alreadyWrapped) {
        enforced++;
        console.log(`  [ENFORCED]   ${s.name}`);
      } else {
        unenforced++;
        console.log(`  [UNENFORCED] ${s.name} (${s.originalSummary})`);
      }
    }
  }

  console.log(`\nSummary: ${enforced} enforced, ${unenforced} unenforced.`);
  if (unenforced > 0) {
    console.log(`Run "npx lelu-mcp init --write" to route unenforced servers through lelu-mcp proxy.`);
  }
  return { enforced, unenforced, ...(engineReachable !== undefined ? { engineReachable } : {}) };
}
