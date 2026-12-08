/**
 * `lelu-mcp init` and `lelu-mcp doctor`:
 *
 * Discovers MCP client configurations across supported coding agents
 * (Claude Code, Cursor, Claude Desktop, Codex CLI, Gemini CLI, OpenCode,
 * VS Code / Copilot), plans or applies idempotent wrapping through
 * `lelu-mcp proxy`, maintains backups for `--undo`, and reports enforcement
 * status in `doctor`.
 */

import * as fs from "node:fs";
import * as fsp from "node:fs/promises";
import * as os from "node:os";
import * as path from "node:path";
import { engineIsHealthy } from "./local-engine.js";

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
  transport: "stdio" | "remote";
  originalSummary: string;
  wrappedSummary: string;
  alreadyWrapped: boolean;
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
  apiKey?: string;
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

function isLeluCommandArgs(tokens: string[]): boolean {
  for (let i = 0; i < tokens.length; i++) {
    const t = tokens[i] ?? "";
    if (t === "lelu-mcp" || t.endsWith("/lelu-mcp") || t.endsWith("\\lelu-mcp")) {
      const next = tokens[i + 1];
      if (next === "proxy" || next === "start") return true;
    }
  }
  return false;
}

export function isWrappedEntry(name: string, entry: Record<string, unknown>): boolean {
  if (name === "lelu") return true;
  if (typeof entry["command"] === "string") {
    const args = Array.isArray(entry["args"]) ? entry["args"].map(String) : [];
    return isLeluCommandArgs([entry["command"], ...args]);
  }
  if (Array.isArray(entry["command"])) {
    return isLeluCommandArgs(entry["command"].map(String));
  }
  return false;
}

function buildProxyArgs(
  name: string,
  entry: Record<string, unknown>,
  opts: { preset?: string; engineUrl?: string },
): { args: string[]; transport: "stdio" | "remote"; originalSummary: string } {
  const base = ["-y", "lelu-mcp", "proxy", "--server-name", name];
  if (opts.preset) base.push("--preset", opts.preset);
  if (opts.engineUrl) base.push("--engine-url", opts.engineUrl);

  const url = typeof entry["url"] === "string" ? entry["url"] : undefined;
  if (url) {
    base.push("--url", url);
    const headers = entry["headers"];
    if (headers && typeof headers === "object" && !Array.isArray(headers)) {
      for (const [k, v] of Object.entries(headers as Record<string, unknown>)) {
        if (typeof v === "string") {
          base.push("--header", `${k}: ${v}`);
        }
      }
    }
    return { args: base, transport: "remote", originalSummary: url };
  }

  let cmdTokens: string[] = [];
  if (typeof entry["command"] === "string") {
    const rawArgs = Array.isArray(entry["args"]) ? entry["args"].map(String) : [];
    cmdTokens = [entry["command"], ...rawArgs];
  } else if (Array.isArray(entry["command"])) {
    cmdTokens = entry["command"].map(String);
  }
  base.push("--", ...cmdTokens);
  return { args: base, transport: "stdio", originalSummary: cmdTokens.join(" ") };
}

function wrapJsonServerEntry(
  name: string,
  entry: Record<string, unknown>,
  format: ConfigFormat,
  opts: { preset?: string; engineUrl?: string; apiKey?: string },
): { wrapped: Record<string, unknown>; plan: PlannedServer } {
  if (isWrappedEntry(name, entry)) {
    const summary =
      typeof entry["url"] === "string"
        ? entry["url"]
        : Array.isArray(entry["command"])
          ? entry["command"].map(String).join(" ")
          : [entry["command"], ...(Array.isArray(entry["args"]) ? entry["args"].map(String) : [])].join(" ");
    return {
      wrapped: entry,
      plan: {
        name,
        transport: typeof entry["url"] === "string" ? "remote" : "stdio",
        originalSummary: summary,
        wrappedSummary: summary,
        alreadyWrapped: true,
      },
    };
  }

  const { args, transport, originalSummary } = buildProxyArgs(name, entry, opts);
  const existingEnv =
    (entry["env"] && typeof entry["env"] === "object" && !Array.isArray(entry["env"])
      ? { ...(entry["env"] as Record<string, string>) }
      : entry["environment"] && typeof entry["environment"] === "object" && !Array.isArray(entry["environment"])
        ? { ...(entry["environment"] as Record<string, string>) }
        : undefined) ?? {};
  if (opts.apiKey && !existingEnv["LELU_API_KEY"]) {
    existingEnv["LELU_API_KEY"] = opts.apiKey;
  }

  const wrappedSummary = `npx ${args.join(" ")}`;
  if (format === "opencode") {
    const out: Record<string, unknown> = {
      type: "local",
      command: ["npx", ...args],
      ...(Object.keys(existingEnv).length > 0 ? { environment: existingEnv } : {}),
    };
    return {
      wrapped: out,
      plan: { name, transport, originalSummary, wrappedSummary, alreadyWrapped: false },
    };
  }

  const out: Record<string, unknown> = {
    command: "npx",
    args,
    ...(Object.keys(existingEnv).length > 0 ? { env: existingEnv } : {}),
  };
  return {
    wrapped: out,
    plan: { name, transport, originalSummary, wrappedSummary, alreadyWrapped: false },
  };
}

function getServerMap(root: Record<string, unknown>, format: ConfigFormat): Record<string, unknown> | undefined {
  if (format === "vscode-servers") {
    const s = root["servers"];
    return s && typeof s === "object" && !Array.isArray(s) ? (s as Record<string, unknown>) : undefined;
  }
  if (format === "opencode") {
    const mcp = root["mcp"];
    if (!mcp || typeof mcp !== "object" || Array.isArray(mcp)) return undefined;
    const m = mcp as Record<string, unknown>;
    const servers = m["servers"];
    if (servers && typeof servers === "object" && !Array.isArray(servers)) {
      return servers as Record<string, unknown>;
    }
    return undefined;
  }
  const ms = root["mcpServers"];
  return ms && typeof ms === "object" && !Array.isArray(ms) ? (ms as Record<string, unknown>) : undefined;
}

/** Minimal Codex TOML `[mcp_servers.<name>]` parser/rewriter. */
function processCodexToml(
  raw: string,
  opts: { preset?: string; engineUrl?: string },
): { updated: string; servers: PlannedServer[]; needsWrite: boolean } {
  const lines = raw.split(/\r?\n/);
  const servers: PlannedServer[] = [];
  const outLines: string[] = [];
  let needsWrite = false;

  let i = 0;
  while (i < lines.length) {
    const line = lines[i]!;
    const secMatch = /^\s*\[mcp_servers\.([^\]]+)\]\s*$/.exec(line);
    if (!secMatch) {
      outLines.push(line);
      i++;
      continue;
    }

    const serverName = secMatch[1]!.trim().replace(/^["']|["']$/g, "");
    const blockLines: string[] = [];
    i++;
    while (i < lines.length && !/^\s*\[/.test(lines[i]!)) {
      blockLines.push(lines[i]!);
      i++;
    }

    const blockText = blockLines.join("\n");
    const cmdMatch = /^\s*command\s*=\s*"([^"]*)"/m.exec(blockText);
    const urlMatch = /^\s*url\s*=\s*"([^"]*)"/m.exec(blockText);
    const argsMatch = /^\s*args\s*=\s*\[([^\]]*)\]/m.exec(blockText);
    const parsedArgs = argsMatch
      ? argsMatch[1]!
          .split(",")
          .map((s) => s.trim().replace(/^["']|["']$/g, ""))
          .filter(Boolean)
      : [];

    const entry: Record<string, unknown> = {
      ...(cmdMatch ? { command: cmdMatch[1] } : {}),
      ...(argsMatch ? { args: parsedArgs } : {}),
      ...(urlMatch ? { url: urlMatch[1] } : {}),
    };

    if (isWrappedEntry(serverName, entry)) {
      const summary = urlMatch ? urlMatch[1]! : [cmdMatch?.[1] ?? "", ...parsedArgs].join(" ").trim();
      servers.push({
        name: serverName,
        transport: urlMatch ? "remote" : "stdio",
        originalSummary: summary,
        wrappedSummary: summary,
        alreadyWrapped: true,
      });
      outLines.push(line, ...blockLines);
      continue;
    }

    if (!cmdMatch && !urlMatch) {
      outLines.push(line, ...blockLines);
      continue;
    }

    needsWrite = true;
    const { args, transport, originalSummary } = buildProxyArgs(serverName, entry, opts);
    servers.push({
      name: serverName,
      transport,
      originalSummary,
      wrappedSummary: `npx ${args.join(" ")}`,
      alreadyWrapped: false,
    });

    const tomlArgs = `[${args.map((a) => JSON.stringify(a)).join(", ")}]`;
    const keptOther = blockLines.filter(
      (bl) => !/^\s*(command|args|url)\s*=/.test(bl),
    );
    outLines.push(line, `command = "npx"`, `args = ${tomlArgs}`, ...keptOther);
  }

  return { updated: outLines.join("\n"), servers, needsWrite };
}

export async function planAndApplyInit(opts: InitOptions = {}): Promise<InitApplyResult> {
  const configs = discoverAgentConfigs(opts);
  const preset = opts.preset ?? "coding-agent";
  const wrapOpts = { preset, engineUrl: opts.engineUrl, apiKey: opts.apiKey };

  if (opts.undo) {
    const restoredFiles: string[] = [];
    for (const cfg of configs) {
      const backupPath = cfg.filePath + BACKUP_SUFFIX;
      if (fs.existsSync(backupPath)) {
        const content = await fsp.readFile(backupPath, "utf8");
        await fsp.writeFile(cfg.filePath, content, "utf8");
        await fsp.unlink(backupPath);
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
    if (cfg.format === "codex-toml") {
      const { updated, servers, needsWrite } = processCodexToml(raw, wrapOpts);
      plans.push({ config: cfg, servers, needsWrite });
      if (opts.write && needsWrite) {
        const backupPath = cfg.filePath + BACKUP_SUFFIX;
        if (!fs.existsSync(backupPath)) {
          await fsp.writeFile(backupPath, raw, "utf8");
          backupFiles.push(backupPath);
        }
        await fsp.writeFile(cfg.filePath, updated, "utf8");
        writtenFiles.push(cfg.filePath);
      }
      continue;
    }

    let root: Record<string, unknown>;
    try {
      root = JSON.parse(raw) as Record<string, unknown>;
    } catch (err) {
      plans.push({
        config: cfg,
        servers: [],
        needsWrite: false,
        parseError: err instanceof Error ? err.message : String(err),
      });
      continue;
    }

    const serverMap = getServerMap(root, cfg.format);
    if (!serverMap) {
      plans.push({ config: cfg, servers: [], needsWrite: false });
      continue;
    }

    const servers: PlannedServer[] = [];
    let needsWrite = false;
    for (const [name, val] of Object.entries(serverMap)) {
      if (!val || typeof val !== "object" || Array.isArray(val)) continue;
      const { wrapped, plan } = wrapJsonServerEntry(name, val as Record<string, unknown>, cfg.format, wrapOpts);
      servers.push(plan);
      if (!plan.alreadyWrapped) {
        needsWrite = true;
        serverMap[name] = wrapped;
      }
    }

    plans.push({ config: cfg, servers, needsWrite });

    if (opts.write && needsWrite) {
      const backupPath = cfg.filePath + BACKUP_SUFFIX;
      if (!fs.existsSync(backupPath)) {
        await fsp.writeFile(backupPath, raw, "utf8");
        backupFiles.push(backupPath);
      }
      await fsp.writeFile(cfg.filePath, JSON.stringify(root, null, 2) + "\n", "utf8");
      writtenFiles.push(cfg.filePath);
    }
  }

  return { plans, writtenFiles, backupFiles, restoredFiles: [] };
}

export async function runInit(opts: InitOptions = {}): Promise<void> {
  const res = await planAndApplyInit(opts);
  if (opts.undo) {
    if (res.restoredFiles.length === 0) {
      console.log("No Lelu backups found to restore.");
      return;
    }
    for (const f of res.restoredFiles) {
      console.log(`Restored ${f} from backup.`);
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
      console.log(`  ! skipped (invalid JSON: ${item.parseError})`);
      continue;
    }
    if (item.servers.length === 0) {
      console.log("  (no MCP servers configured)");
      continue;
    }
    for (const s of item.servers) {
      if (s.alreadyWrapped) {
        console.log(`  ✓ ${s.name}: already enforced`);
      } else {
        console.log(`  → ${s.name} (${s.transport}): ${s.originalSummary}`);
        console.log(`      wrap as: ${s.wrappedSummary}`);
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
    console.log(`\nUpdated ${res.writtenFiles.length} file(s); created ${res.backupFiles.length} backup(s). Run "npx lelu-mcp init --undo" to restore.`);
  }
}

export async function runDoctor(opts: {
  cwd?: string;
  homeDir?: string;
  platform?: NodeJS.Platform;
  appData?: string;
  engineUrl?: string;
} = {}): Promise<{ enforced: number; unenforced: number; engineReachable: boolean }> {
  const engineUrl = opts.engineUrl ?? process.env["LELU_ENGINE_URL"] ?? "http://localhost:8082";
  const engineReachable = await engineIsHealthy(engineUrl);
  const { plans } = await planAndApplyInit({
    cwd: opts.cwd,
    homeDir: opts.homeDir,
    platform: opts.platform,
    appData: opts.appData,
    write: false,
  });

  let enforced = 0;
  let unenforced = 0;

  console.log(`Lelu Engine (${engineUrl}): ${engineReachable ? "reachable" : "not reachable (start with lelu-mcp start or docker compose up)"}`);
  if (plans.length === 0) {
    console.log("No supported agent MCP configs found.");
    return { enforced, unenforced, engineReachable };
  }

  for (const item of plans) {
    console.log(`\n${item.config.label} (${item.config.filePath})`);
    if (item.parseError) {
      console.log(`  ! parse error: ${item.parseError}`);
      continue;
    }
    for (const s of item.servers) {
      if (s.alreadyWrapped) {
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
  return { enforced, unenforced, engineReachable };
}
