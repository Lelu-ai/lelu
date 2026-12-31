/**
 * Finds the coding agents on this machine and what they are set up to run: MCP
 * servers, Skills and Lelu's own hook. It only reads files. It starts nothing
 * and makes no network request.
 *
 * The configs hold secrets, so the result is split in two. `raw` is what the
 * file says, for checks to look at. Everything else is safe to show: names,
 * places, and a description of the launch that leaves out arguments, URL paths
 * and values. Never print or serialize `raw`.
 */

import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import { parse as parseToml } from "smol-toml";

export type AgentId = "claude-code" | "codex" | "cursor" | "claude-desktop" | "gemini-cli" | "vscode" | "opencode";

export const AGENT_NAMES: Record<AgentId, string> = {
  "claude-code": "Claude Code",
  codex: "Codex CLI",
  cursor: "Cursor",
  "claude-desktop": "Claude Desktop",
  "gemini-cli": "Gemini CLI",
  vscode: "VS Code",
  opencode: "OpenCode",
};

/**
 * What stands between the agent and the server. "proxy": every call is checked
 * by policy. "hook": Lelu's hook sees the call, but lets MCP calls through
 * unless the session has read a secret. "lelu": the server is Lelu's own.
 */
export type Coverage = "proxy" | "hook" | "lelu" | "none";

/** A server as its config file has it. May hold secrets: never output it. */
export interface RawServer {
  /** The command and its arguments, or empty for a remote server. */
  argv: string[];
  url?: string;
  env: Record<string, string>;
  headers: Record<string, string>;
  description: string;
}

export interface Server {
  name: string;
  /** The config file, with the home directory as "~". */
  file: string;
  /** The project a server in ~/.claude.json belongs to, if it isn't for all of them. */
  project?: string;
  coverage: Coverage;
  /** What is launched, without arguments: "npx @playwright/mcp", "docker", "https://mcp.example.com". */
  launch: string;
  /** Found only because of the current directory: a run elsewhere doesn't see it. */
  here: boolean;
  raw: RawServer;
}

export interface Skill {
  name: string;
  file: string;
  /** The Skill's instructions. Not for output. */
  text: string;
  /** As for a server. */
  here: boolean;
  /** Whether Lelu's hook sees the tool calls the agent makes when it follows the Skill. */
  hook: boolean;
}

export interface Agent {
  id: AgentId;
  servers: Server[];
  skills: Skill[];
  /** Whether Lelu's hook checks this agent's tool calls. Absent for agents it can't be installed in. */
  hook?: "enforce" | "shadow" | "none";
}

export interface Discovery {
  /** The current directory, with the home directory as "~". */
  project: string;
  agents: Agent[];
  /** Files that exist but could not be read or parsed, so nothing in them was checked. */
  unreadable: string[];
}

export interface DiscoverOptions {
  home?: string;
  cwd?: string;
  env?: NodeJS.ProcessEnv;
  platform?: NodeJS.Platform;
}

type Json = Record<string, unknown>;

const isObject = (v: unknown): v is Json => typeof v === "object" && v !== null && !Array.isArray(v);
const str = (v: unknown): string | undefined => (typeof v === "string" && v !== "" ? v : undefined);
const objects = (v: unknown): Json[] => (Array.isArray(v) ? v.filter(isObject) : []);

function strings(v: unknown): Record<string, string> {
  if (!isObject(v)) return {};
  return Object.fromEntries(
    Object.entries(v).filter(([, x]) => ["string", "number", "boolean"].includes(typeof x)).map(([k, x]) => [k, String(x)]),
  );
}

// ─── Launch commands ──────────────────────────────────────────────────────────

export interface PackageLaunch {
  runner: string;
  /** The package without its version, or undefined if it is a URL or something else that isn't a plain name. */
  name: string | undefined;
  /** True when the config always gets the same version. */
  pinned: boolean;
  /** What follows the package: the server's own arguments. */
  rest: string[];
}

/** Options of the package runners that take the next word as their value. */
const NPM_VALUE_FLAGS = new Set(["-p", "--package", "-c", "--call", "-w", "--workspace", "--registry", "--cache", "--userconfig", "--prefix"]);
const PY_VALUE_FLAGS = new Set([
  "--from", "--with", "--with-editable", "--with-requirements", "-p", "--python", "--index", "--index-url", "-i", "--extra-index-url",
  "--default-index", "--find-links", "-f", "--directory", "--project", "--cache-dir", "--config-file", "--env-file", "--refresh-package",
  "--spec", "--pip-args",
]);

const baseName = (command: string) => (command.split(/[/\\]/).pop() ?? "").replace(/\.(exe|cmd|bat|ps1)$/i, "").toLowerCase();

/** The command that really runs: without `env A=b`, `cmd /c` or leading assignments, and split if it is one string. */
export function unwrap(argv: readonly string[]): string[] {
  let out = argv.length === 1 && /\s/.test(argv[0]!.trim()) && !fs.existsSync(argv[0]!) ? argv[0]!.trim().split(/\s+/) : [...argv];
  for (;;) {
    const base = baseName(out[0] ?? "");
    if (base === "cmd" && /^\/c$/i.test(out[1] ?? "")) out = out.slice(2);
    else if (base === "env" && out.length > 1 && !out[1]!.startsWith("-")) out = out.slice(1);
    else if (/^[A-Za-z_][A-Za-z0-9_]*=/.test(out[0] ?? "")) out = out.slice(1);
    else return out;
  }
}

/** Reads `npx -y pkg@1.2.3 …`, `uvx pkg …` and their relatives. Undefined for any other command. */
export function packageLaunch(argv: readonly string[]): PackageLaunch | undefined {
  const words = unwrap(argv);
  const base = baseName(words[0] ?? "");
  const sub = words[1];
  let runner: string;
  let args: string[];
  if (base === "npx" || base === "bunx" || base === "uvx") [runner, args] = [base, words.slice(1)];
  else if (base === "npm" && (sub === "exec" || sub === "x")) [runner, args] = ["npm exec", words.slice(2)];
  else if ((base === "pnpm" || base === "yarn") && sub === "dlx") [runner, args] = [`${base} dlx`, words.slice(2)];
  else if (base === "bun" && sub === "x") [runner, args] = ["bun x", words.slice(2)];
  else if (base === "uv" && sub === "tool" && words[2] === "run") [runner, args] = ["uv tool run", words.slice(3)];
  else if (base === "pipx" && sub === "run") [runner, args] = ["pipx run", words.slice(2)];
  else return undefined;

  const python = runner === "uvx" || runner === "uv tool run" || runner === "pipx run";
  const valueFlags = python ? PY_VALUE_FLAGS : NPM_VALUE_FLAGS;
  const packageFlags = python ? ["--from", "--spec"] : ["-p", "--package"];
  let spec: string | undefined;
  let i = 0;
  for (; i < args.length && args[i]!.startsWith("-"); i++) {
    if (args[i] === "--") {
      i++;
      break;
    }
    const [flag, inline] = splitFlag(args[i]!);
    const value = inline ?? (valueFlags.has(flag) ? args[++i] : undefined);
    if (packageFlags.includes(flag)) spec ??= value;
  }
  // With --package or --from, the first word is the program to run from it.
  spec ??= args[i];
  if (spec === undefined || /^(\.{0,2}[/\\]|file:|~|[A-Za-z]:\\)/.test(spec)) return undefined; // a local path
  return { runner, ...(python ? pythonSpec(spec) : npmSpec(spec)), rest: args.slice(i + 1) };
}

export function splitFlag(arg: string): [string, string | undefined] {
  const eq = arg.startsWith("-") ? arg.indexOf("=") : -1;
  return eq > 0 ? [arg.slice(0, eq), arg.slice(eq + 1)] : [arg, undefined];
}

/** A git or tarball URL is pinned only by a full commit hash. */
const pinnedUrl = (spec: string) => /[#@][0-9a-f]{40}$/i.test(spec);

function npmSpec(spec: string): { name: string | undefined; pinned: boolean } {
  const m = /^((?:@[a-z0-9~][\w.~-]*\/)?[a-z0-9~][\w.~-]*)(?:@([^@/]*))?$/i.exec(spec);
  if (!m) return { name: undefined, pinned: pinnedUrl(spec) };
  return { name: m[1]!, pinned: /^=?v?\d+\.\d+\.\d+(?:[-+][\w.+-]+)?$/.test(m[2] ?? "") };
}

function pythonSpec(spec: string): { name: string | undefined; pinned: boolean } {
  const m = /^([a-z0-9][\w.-]*)(?:\[[\w,. -]*\])?\s*(?:(?:===?|@)\s*(\d[\w.!+-]*))?(.*)$/i.exec(spec);
  if (!m || /:\/\/|^git\+/.test(spec)) return { name: undefined, pinned: pinnedUrl(spec) };
  return { name: m[1]!, pinned: m[2] !== undefined && m[3] === "" };
}

/** The lelu-mcp command a server runs, with what follows it, or undefined if it isn't lelu-mcp. */
export function leluCommand(argv: readonly string[]): { command: string; rest: string[] } | undefined {
  const pkg = packageLaunch(argv);
  let args: string[] | undefined;
  if (pkg) {
    if (pkg.name === "lelu-mcp") args = pkg.rest;
  } else {
    const words = unwrap(argv);
    // Installed, or run from a checkout: `node …/sdk/mcp/dist/cli.js proxy`.
    if (baseName(words[0] ?? "") === "lelu-mcp") args = words.slice(1);
    else if (baseName(words[0] ?? "") === "node" && /(?:lelu-mcp|sdk[/\\]mcp)[/\\]dist[/\\]cli\.js$/.test(words[1] ?? "")) args = words.slice(2);
  }
  return args && { command: args[0] ?? "", rest: args.slice(1) };
}

/** The server a `lelu-mcp proxy -- <command>` starts, or argv itself if it is no proxy. */
export function innerCommand(argv: readonly string[]): string[] {
  const lelu = leluCommand(argv);
  if (lelu?.command !== "proxy") return [...argv];
  const dashes = lelu.rest.indexOf("--");
  return dashes >= 0 ? lelu.rest.slice(dashes + 1) : [];
}

export function urlOrigin(url: string): string | undefined {
  try {
    const u = new URL(url);
    return u.host ? `${u.protocol}//${u.host}` : undefined;
  } catch {
    return undefined;
  }
}

/** What to call a launch in output. Arguments, URL paths and anything of an unexpected shape are left out. */
export function describeLaunch(raw: Pick<RawServer, "argv" | "url">): string {
  if (raw.argv.length === 0) return (raw.url && urlOrigin(raw.url)) ?? "a remote server";
  const pkg = packageLaunch(raw.argv);
  if (pkg) return `${pkg.runner} ${pkg.name ?? "a package from a URL"}`;
  const base = baseName(unwrap(raw.argv)[0] ?? "");
  return /^[\w.+-]{1,64}$/.test(base) ? base : "a local command";
}

// ─── Reading files ────────────────────────────────────────────────────────────

/** Removes comments and trailing commas, which VS Code, Cursor and OpenCode accept, leaving strings alone. */
export function stripJsonComments(text: string): string {
  return text
    .replace(/("(?:[^"\\]|\\.)*")|\/\/[^\n]*|\/\*[\s\S]*?\*\//g, (_, quoted?: string) => quoted ?? " ")
    .replace(/("(?:[^"\\]|\\.)*")|,(?=\s*[}\]])/g, (_, quoted?: string) => quoted ?? "");
}

const MAX_FILE = 32 * 1024 * 1024;
const MAX_SKILL = 512 * 1024;

class Reader {
  readonly unreadable: string[] = [];
  private readonly seen = new Set<string>();

  constructor(private readonly home: string) {}

  /** A path for output: "~" for the home directory, which also keeps the user's name out of a shared report. */
  show(file: string): string {
    const rel = path.relative(this.home, file);
    if (rel === "") return "~";
    return rel.startsWith("..") || path.isAbsolute(rel) ? file : `~/${rel.split(path.sep).join("/")}`;
  }

  /** The object in a JSON or TOML file; undefined if there is no such file. The reason for a failure would quote the file, so it isn't kept. */
  object(file: string): Json | undefined {
    let text: string;
    try {
      if (fs.statSync(file).size > MAX_FILE) throw new Error("too large");
      text = fs.readFileSync(file, "utf8").replace(/^\uFEFF/, "");
    } catch (err) {
      const code = (err as NodeJS.ErrnoException).code;
      if (code !== "ENOENT" && code !== "ENOTDIR") this.fail(file);
      return undefined;
    }
    if (!text.trim()) return {};
    try {
      const parsed: unknown = file.endsWith(".toml") ? parseToml(text) : parseJson(text);
      if (isObject(parsed)) return parsed;
    } catch { /* reported below */ }
    this.fail(file);
    return undefined;
  }

  private fail(file: string): void {
    const shown = this.show(file);
    if (!this.unreadable.includes(shown)) this.unreadable.push(shown);
  }

  /** False the second time, so a file reached both as the user's and as the project's is read once. */
  first(file: string): boolean {
    let real = file;
    try { real = fs.realpathSync(file); } catch { /* missing */ }
    if (this.seen.has(real)) return false;
    this.seen.add(real);
    return true;
  }

  skills(dir: string, from: { here: boolean; hook: boolean }, prefix = ""): Skill[] {
    let names: string[];
    try { names = fs.readdirSync(dir).sort(); } catch { return []; }
    return names.flatMap((name) => {
      const file = path.join(dir, name, "SKILL.md");
      if (!fs.existsSync(file) || !this.first(file)) return [];
      try {
        return [{ name: prefix + name, file: this.show(file), text: fs.readFileSync(file, "utf8").slice(0, MAX_SKILL), ...from }];
      } catch {
        this.fail(file);
        return [];
      }
    });
  }
}

function parseJson(text: string): unknown {
  try { return JSON.parse(text); } catch { return JSON.parse(stripJsonComments(text)); }
}

// ─── Servers ──────────────────────────────────────────────────────────────────

/** Reads one entry, in any of the agents' formats. Undefined for one that is turned off or isn't a server. */
function readServer(entry: unknown): RawServer | undefined {
  if (!isObject(entry) || entry["disabled"] === true || entry["enabled"] === false) return undefined;
  const list = (v: unknown) => (Array.isArray(v) ? v.filter((x) => typeof x === "string" || typeof x === "number").map(String) : []);
  const command = entry["command"];
  const argv = Array.isArray(command) ? list(command) : str(command) ? [command as string, ...list(entry["args"])] : [];
  const url = str(entry["url"]) ?? str(entry["httpUrl"]) ?? str(entry["serverUrl"]);
  if (argv.length === 0 && !url) return undefined;
  return {
    argv,
    ...(url && argv.length === 0 ? { url } : {}),
    env: { ...strings(entry["env"]), ...strings(entry["environment"]) },
    headers: { ...strings(entry["headers"]), ...strings(entry["http_headers"]) },
    description: [entry["description"], entry["instructions"]].filter((x) => typeof x === "string").join("\n"),
  };
}

function readServers(map: unknown, file: string, from: { here: boolean; hook: boolean }, project?: string): Server[] {
  if (!isObject(map)) return [];
  return Object.entries(map).flatMap(([name, entry]) => {
    const raw = readServer(entry);
    if (!raw) return [];
    const lelu = leluCommand(raw.argv);
    const coverage: Coverage =
      lelu?.command === "proxy" || lelu?.command === "gateway" ? "proxy"
      : lelu ? "lelu"
      : from.hook ? "hook"
      : "none";
    return [{ name, file, ...(project ? { project } : {}), coverage, launch: describeLaunch(raw), here: from.here, raw }];
  });
}

// ─── Lelu's hook ──────────────────────────────────────────────────────────────

/** Whether these hooks run Lelu's before every tool call, not only for some tools. */
function hasLeluHook(hooks: unknown): boolean {
  if (!isObject(hooks)) return false;
  return objects(hooks["PreToolUse"]).some((group) => {
    const matcher = group["matcher"];
    return (matcher === undefined || matcher === "" || matcher === "*" || matcher === ".*") &&
      objects(group["hooks"]).some((h) => /(^|[/\\\s"'])lelu-hook(\.sh)?["']?(\s+--codex)?\s*$/.test(str(h["command"]) ?? ""));
  });
}

/** The hook's mode, read as the hook does: anything but "enforce" records without blocking. */
function hookMode(env: NodeJS.ProcessEnv, home: string): "enforce" | "shadow" {
  const dir = env["LELU_DATA_DIR"] || env["LELU_HOME"] || path.join(home, ".lelu", "claude-plugin");
  try {
    return fs.readFileSync(path.join(dir, "mode"), "utf8").trim().toLowerCase() === "enforce" ? "enforce" : "shadow";
  } catch {
    return "shadow";
  }
}

// ─── Agents ───────────────────────────────────────────────────────────────────

const LELU_PLUGIN = "lelu@lelu";

export function discover(opts: DiscoverOptions = {}): Discovery {
  const home = opts.home ?? os.homedir();
  const cwd = opts.cwd ?? process.cwd();
  const env = opts.env ?? process.env;
  const platform = opts.platform ?? process.platform;
  const reader = new Reader(home);
  const mode = hookMode(env, home);
  const agents: Agent[] = [];

  /** Where desktop apps keep their settings. */
  const appData =
    platform === "darwin" ? path.join(home, "Library", "Application Support")
    : platform === "win32" ? env["APPDATA"] || path.join(home, "AppData", "Roaming")
    : env["XDG_CONFIG_HOME"] || path.join(home, ".config");

  /** The servers under `key` in each file that exists: the user's, then the project's. */
  const fromFiles = (files: string[], ...keys: string[]) => {
    let found = false;
    const servers = files.flatMap((file, i) => {
      if (!reader.first(file)) return [];
      const config = reader.object(file);
      if (!config) return [];
      found = true;
      return keys.flatMap((key) => readServers(config[key], reader.show(file), { here: i > 0, hook: false }));
    });
    return { found, servers };
  };

  const add = (agent: Agent, found: boolean) => {
    if (found || agent.servers.length > 0 || agent.skills.length > 0) agents.push(agent);
  };

  // Claude Code
  {
    const dir = env["CLAUDE_CONFIG_DIR"] || path.join(home, ".claude");
    const mainFile = env["CLAUDE_CONFIG_DIR"] ? path.join(dir, ".claude.json") : path.join(home, ".claude.json");
    const main = reader.object(mainFile);
    const userSettings = reader.object(path.join(dir, "settings.json"));
    const settingsIn = (project: string) => [
      userSettings,
      // In the home directory, the project's settings file is the user's.
      ...(path.resolve(project) !== path.resolve(home) ? [reader.object(path.join(project, ".claude", "settings.json"))] : []),
      reader.object(path.join(project, ".claude", "settings.local.json")),
    ];
    const settings = settingsIn(cwd);

    const pluginsOn = (from: (Json | undefined)[]) =>
      Object.assign({}, ...from.map((s) => (isObject(s?.["enabledPlugins"]) ? s["enabledPlugins"] : {}))) as Json;
    const installed = reader.object(path.join(dir, "plugins", "installed_plugins.json"))?.["plugins"];
    const hookIn = (from: (Json | undefined)[]) =>
      !from.some((s) => s?.["disableAllHooks"] === true) &&
      ((pluginsOn(from)[LELU_PLUGIN] === true && isObject(installed) && installed[LELU_PLUGIN] !== undefined) ||
        from.some((s) => hasLeluHook(s?.["hooks"])));
    // The user's own hook covers every project; a project's settings can add it or turn it off here.
    const hookHere = hookIn(settings);
    const user = { here: false, hook: hookHere && hookIn([userSettings]) };
    const project = { here: true, hook: hookHere };

    const shownMain = reader.show(mainFile);
    const servers = readServers(main?.["mcpServers"], shownMain, user);
    for (const [dir, config] of Object.entries(isObject(main?.["projects"]) ? main["projects"] : {})) {
      const map = isObject(config) ? config["mcpServers"] : undefined;
      if (!isObject(map) || Object.keys(map).length === 0) continue;
      // This file is read from every directory, so these aren't "here", even the current project's.
      servers.push(...readServers(map, shownMain, { here: false, hook: hookIn(settingsIn(dir)) }, reader.show(dir)));
    }
    const projectFile = path.join(cwd, ".mcp.json");
    servers.push(...readServers(reader.object(projectFile)?.["mcpServers"], reader.show(projectFile), project));

    const skills = [...reader.skills(path.join(dir, "skills"), user), ...reader.skills(path.join(cwd, ".claude", "skills"), project)];
    // Plugins bring servers and Skills of their own.
    for (const [id, on] of Object.entries(pluginsOn(settings))) {
      if (on !== true || id === LELU_PLUGIN || !isObject(installed)) continue;
      const plugin = id.split("@")[0]!;
      const from = pluginsOn([userSettings])[id] === true ? user : project;
      for (const root of new Set(objects(installed[id]).map((p) => str(p["installPath"])).filter((p) => p !== undefined))) {
        const mcpFile = path.join(root, ".mcp.json");
        const mcp = reader.object(mcpFile);
        const manifestFile = path.join(root, ".claude-plugin", "plugin.json");
        const manifest = reader.object(manifestFile);
        servers.push(
          ...[
            ...readServers(mcp?.["mcpServers"] ?? mcp, reader.show(mcpFile), from),
            ...readServers(manifest?.["mcpServers"], reader.show(manifestFile), from),
          ].map((s) => ({ ...s, name: `${plugin}:${s.name}` })),
        );
        skills.push(...reader.skills(path.join(root, "skills"), from, `${plugin}:`));
      }
    }
    add(
      { id: "claude-code", servers, skills, hook: hookHere ? mode : "none" },
      main !== undefined || settings.some((s) => s !== undefined),
    );
  }

  // Codex CLI
  {
    const dir = env["CODEX_HOME"] || path.join(home, ".codex");
    const dirs = [dir, path.join(cwd, ".codex")];
    const layers = dirs.flatMap((d) => {
      const file = path.join(d, "config.toml");
      if (!reader.first(file)) return [];
      return [{ user: d === dir, file, config: reader.object(file), hooks: reader.object(path.join(d, "hooks.json")) }];
    });
    const covered = (l: (typeof layers)[number]) => hasLeluHook(l.hooks?.["hooks"]) || hasLeluHook(l.config?.["hooks"]);
    const hookUser = layers.some((l) => l.user && covered(l));
    const hookHere = layers.some(covered);
    const user = { here: false, hook: hookUser };
    const project = { here: true, hook: hookHere };
    add(
      {
        id: "codex",
        servers: layers.flatMap((l) => readServers(l.config?.["mcp_servers"], reader.show(l.file), l.user ? user : project)),
        skills: [
          ...reader.skills(path.join(dir, "skills"), user),
          ...reader.skills(path.join(home, ".agents", "skills"), user),
          ...reader.skills(path.join(cwd, ".agents", "skills"), project),
        ],
        hook: hookHere ? mode : "none",
      },
      layers.some((l) => l.config !== undefined || l.hooks !== undefined),
    );
  }

  const others: [AgentId, string[], ...string[]][] = [
    ["cursor", [path.join(home, ".cursor", "mcp.json"), path.join(cwd, ".cursor", "mcp.json")], "mcpServers"],
    ["claude-desktop", [path.join(appData, "Claude", "claude_desktop_config.json")], "mcpServers"],
    ["gemini-cli", [path.join(home, ".gemini", "settings.json"), path.join(cwd, ".gemini", "settings.json")], "mcpServers"],
    ["vscode", [path.join(appData, "Code", "User", "mcp.json"), path.join(cwd, ".vscode", "mcp.json")], "servers"],
  ];
  for (const [id, files, ...keys] of others) {
    const { found, servers } = fromFiles(files, ...keys);
    add({ id, servers, skills: [] }, found);
  }

  // OpenCode has its servers right under "mcp"; `lelu-mcp add` writes them under "mcp.servers".
  {
    const config = env["XDG_CONFIG_HOME"] || path.join(home, ".config");
    const files = [path.join(config, "opencode"), cwd].flatMap((d, i) =>
      ["opencode.json", "opencode.jsonc"].map((name) => ({ file: path.join(d, name), from: { here: i > 0, hook: false } })));
    let found = false;
    const servers = files.flatMap(({ file, from }) => {
      const mcp = reader.first(file) ? reader.object(file)?.["mcp"] : undefined;
      if (!isObject(mcp)) return [];
      found = true;
      const { servers: nested, ...direct } = mcp;
      return [...readServers(direct, reader.show(file), from), ...readServers(nested, reader.show(file), from)];
    });
    add({ id: "opencode", servers, skills: [] }, found);
  }

  return { project: reader.show(cwd), agents, unreadable: reader.unreadable };
}
