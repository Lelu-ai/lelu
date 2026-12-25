/**
 * `lelu-mcp setup` — installs the Lelu hook, which checks every tool call, into
 * the coding agents on this machine; `setup --uninstall` takes it out again.
 *
 * This differs from `lelu-mcp add`, which gives an agent MCP tools that the
 * model may choose to call. The hook runs outside the model.
 *
 * - Claude Code: through its own plugin commands (`claude plugin ...`), so
 *   Claude Code manages the files and later updates.
 * - Codex CLI: the checker from the plugin's GitHub release, verified against
 *   the release's checksums, in the Lelu data directory, plus one PreToolUse
 *   entry merged into Codex's hooks.json.
 *
 * Setup never changes the mode: a new install starts in shadow mode, which
 * records and blocks nothing, and someone already enforcing stays enforcing.
 */

import { execFile } from "node:child_process";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import { createInterface } from "node:readline/promises";
import { promisify } from "node:util";
import { gunzip } from "node:zlib";
import { downloadWithResume, findChecksum, sha256Hex } from "./local-engine.js";

const run = promisify(execFile);
const gunzipAsync = promisify(gunzip);

/**
 * The plugin release Codex gets, and the SHA-256 of its default policy. The
 * policy is not a release file, so it has no entry in SHA256SUMS.txt; pinning
 * it here means a changed file is refused. Update both together, once the
 * plugin release is published:
 *   git show plugin-claude-code-v<version>:plugin-claude-code/policies/defaults.json | sha256sum
 */
export const CHECKER_VERSION = "0.5.0";
export const POLICY_SHA256 = "ccb44141480072e644d3e66d3b673a1506389d7f5b35d2d03299ea659dc9a8ee";

const REPO = "Lelu-ai/lelu";
const PLUGIN = "lelu@lelu";
const MARKETPLACE = "lelu";
/** Seconds Codex waits for the hook, as in the plugin's hooks.json. */
const HOOK_TIMEOUT_S = 600;

export type Agent = "claude" | "codex";
const AGENT_NAMES: Record<Agent, string> = { claude: "Claude Code", codex: "Codex CLI" };

type Json = Record<string, unknown>;

function isObject(v: unknown): v is Json {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

// ─── Paths ────────────────────────────────────────────────────────────────────

/** The hook's data directory: ledger, mode and rules. Resolved as lelu-hook does. */
export function hookDataDir(env: NodeJS.ProcessEnv = process.env): string {
  return path.resolve(env["LELU_DATA_DIR"] || env["LELU_HOME"] || path.join(os.homedir(), ".lelu", "claude-plugin"));
}

/**
 * Where Codex's copy of the checker goes. The path has no version in it, so an
 * update leaves the hook entry as it is and Codex doesn't ask to trust it again.
 */
export function codexCheckerDir(env: NodeJS.ProcessEnv = process.env): string {
  return path.join(hookDataDir(env), "codex");
}

export function codexHooksFile(env: NodeJS.ProcessEnv = process.env): string {
  return path.join(env["CODEX_HOME"] || path.join(os.homedir(), ".codex"), "hooks.json");
}

// ─── Codex hooks.json ─────────────────────────────────────────────────────────

/** Quotes a path for the shell Codex runs the hook with, if it needs it. */
export function shellQuote(s: string): string {
  return /^[A-Za-z0-9_./-]+$/.test(s) ? s : `'${s.replace(/'/g, `'\\''`)}'`;
}

/** The hook command. A custom data directory is passed on, since Codex may be started without it. */
export function codexHookCommand(env: NodeJS.ProcessEnv = process.env): string {
  const hook = `${shellQuote(path.join(codexCheckerDir(env), "hooks", "lelu-hook"))} --codex`;
  return env["LELU_DATA_DIR"] || env["LELU_HOME"] ? `LELU_DATA_DIR=${shellQuote(hookDataDir(env))} ${hook}` : hook;
}

/** Whether a hook command runs Lelu's Codex hook: ours, or one added by hand from a checkout. */
function isLeluCommand(command: unknown): boolean {
  return typeof command === "string" && /(^|[/\s])lelu-hook'?\s+--codex\s*$/.test(command);
}

/**
 * Returns hooks.json with exactly one Lelu entry, running `command`, or with
 * none if `command` is null. Everything else stays as it was. Returns the same
 * object if there is nothing to change.
 */
export function withLeluHook(config: Json, command: string | null): Json {
  const hooks = config["hooks"] ?? {};
  if (!isObject(hooks)) throw new Error(`"hooks" is not an object`);
  const groups = hooks["PreToolUse"] ?? [];
  if (!Array.isArray(groups)) throw new Error(`"hooks.PreToolUse" is not an array`);

  let kept = false;
  let changed = false;
  const next: unknown[] = [];
  for (const group of groups) {
    if (!isObject(group) || !Array.isArray(group["hooks"])) {
      next.push(group);
      continue;
    }
    const entries: unknown[] = [];
    for (const entry of group["hooks"]) {
      if (!isObject(entry) || !isLeluCommand(entry["command"])) {
        entries.push(entry);
      } else if (command !== null && !kept && group["matcher"] === undefined) {
        // Update in place, keeping settings the user added, such as onFailure.
        kept = true;
        if (entry["command"] === command) {
          entries.push(entry);
        } else {
          entries.push({ ...entry, command });
          changed = true;
        }
      } else {
        changed = true; // uninstalling, a duplicate, or limited to some tools
      }
    }
    if (entries.length === group["hooks"].length) next.push(changed ? { ...group, hooks: entries } : group);
    else if (entries.length > 0) next.push({ ...group, hooks: entries });
  }
  if (command !== null && !kept) {
    next.push({ hooks: [{ type: "command", command, timeout: HOOK_TIMEOUT_S }] });
    changed = true;
  }
  if (!changed) return config;

  const outHooks: Json = { ...hooks, PreToolUse: next };
  if (next.length === 0) delete outHooks["PreToolUse"];
  const out: Json = { ...config, hooks: outHooks };
  if (Object.keys(outHooks).length === 0) delete out["hooks"];
  return out;
}

/** Reads a JSON object from `file`; {} if it is missing or empty. Throws rather than let a bad file be overwritten. */
function readConfig(file: string): Json {
  let raw: string;
  try {
    raw = fs.readFileSync(file, "utf8");
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code === "ENOENT") return {};
    throw err;
  }
  if (!raw.trim()) return {};
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch (err) {
    throw new Error(`${file} is not valid JSON (${(err as Error).message}); not changing it.`);
  }
  if (!isObject(parsed)) throw new Error(`${file} does not hold a JSON object; not changing it.`);
  return parsed;
}

/** Replaces `file` in one step, so a crash or a running agent never sees half of it. */
function replaceFile(file: string, data: string | Buffer, mode: number): void {
  fs.mkdirSync(path.dirname(file), { recursive: true });
  const tmp = `${file}.lelu-${process.pid}.tmp`;
  try {
    fs.writeFileSync(tmp, data, { mode });
    fs.chmodSync(tmp, mode); // the umask may have narrowed it
    fs.renameSync(tmp, file);
  } catch (err) {
    fs.rmSync(tmp, { force: true });
    throw err;
  }
}

/** Applies withLeluHook to the file. Returns whether it changed. */
export function updateCodexHooks(file: string, command: string | null): boolean {
  const config = readConfig(file);
  let next: Json;
  try {
    next = withLeluHook(config, command);
  } catch (err) {
    throw new Error(`${file}: ${(err as Error).message}; not changing it.`);
  }
  if (next === config) return false;
  // Follow a link (dotfile managers use them) instead of replacing it.
  let target = file;
  let mode = 0o600;
  try {
    target = fs.realpathSync(file);
    mode = fs.statSync(target).mode & 0o777;
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code !== "ENOENT") throw err;
  }
  replaceFile(target, `${JSON.stringify(next, null, 2)}\n`, mode);
  return true;
}

// ─── The checker, for Codex ───────────────────────────────────────────────────

/** The release file for this machine. Throws where there is none. */
export function checkerAsset(platform: string = process.platform, arch: string = process.arch): string {
  const osName = platform === "linux" || platform === "darwin" ? platform : undefined;
  const cpu = arch === "x64" ? "amd64" : arch === "arm64" ? "arm64" : undefined;
  if (!osName || !cpu) throw new Error(`Lelu has no hook for ${platform}/${arch} yet; it runs on Linux and macOS (x64 and arm64).`);
  return `lelu-${osName}-${cpu}.gz`;
}

export interface CheckerSource {
  /** Folder of the release files. */
  releaseUrl: string;
  policyUrl: string;
  policySha256: string;
}

export const checkerSource: CheckerSource = {
  releaseUrl: `https://github.com/${REPO}/releases/download/plugin-claude-code-v${CHECKER_VERSION}`,
  policyUrl: `https://raw.githubusercontent.com/${REPO}/plugin-claude-code-v${CHECKER_VERSION}/plugin-claude-code/policies/defaults.json`,
  policySha256: POLICY_SHA256,
};

/**
 * Installs the checker into `dir`, in the layout lelu-hook looks for: hooks/,
 * bin/ and policies/. Nothing is written until every file has been verified.
 * Returns false if this version is already there.
 */
export async function installChecker(dir: string, source: CheckerSource = checkerSource): Promise<boolean> {
  const asset = checkerAsset();
  const hook = path.join(dir, "hooks", "lelu-hook");
  const daemon = path.join(dir, "bin", "lelu-daemon");
  const policy = path.join(dir, "policies", "defaults.json");
  const record = path.join(dir, "version");
  if ([hook, daemon, policy, record].every((f) => fs.existsSync(f)) && fs.readFileSync(record, "utf8").trim() === CHECKER_VERSION) {
    return false;
  }

  const download = { attempts: 4 };
  const [sums, gz, policyData] = await Promise.all([
    downloadWithResume(`${source.releaseUrl}/SHA256SUMS.txt`, download),
    downloadWithResume(`${source.releaseUrl}/${asset}`, download),
    downloadWithResume(source.policyUrl, download),
  ]);
  const want = findChecksum(sums.toString("utf8"), asset);
  if (!want || sha256Hex(gz) !== want) throw new Error(`${asset} does not match the release's checksums; not installing it.`);
  if (sha256Hex(policyData) !== source.policySha256) throw new Error("The default policy does not match its expected checksum; not installing it.");
  const binary = await gunzipAsync(gz);

  // One program under two names; it acts as whichever it is called. Copies,
  // not links: lelu-hook finds bin/ from its own resolved path.
  replaceFile(policy, policyData, 0o644);
  replaceFile(daemon, binary, 0o755);
  replaceFile(hook, binary, 0o755);
  replaceFile(record, `${CHECKER_VERSION}\n`, 0o644); // last: it marks the install complete
  return true;
}

// ─── Claude Code ──────────────────────────────────────────────────────────────

/** Runs a command and returns its stdout. Throws with what it printed. */
export type Exec = (command: string, args: string[]) => Promise<string>;

const exec: Exec = async (command, args) => {
  try {
    return (await run(command, args, { timeout: 5 * 60_000, maxBuffer: 16 * 1024 * 1024 })).stdout;
  } catch (err) {
    const e = err as { stderr?: string; stdout?: string; message: string };
    const said = (e.stderr || e.stdout || e.message).trim();
    throw new Error(`"${[command, ...args].join(" ")}" failed: ${said}`);
  }
};

async function listed(sh: Exec, args: string[]): Promise<Json[]> {
  const parsed: unknown = JSON.parse(await sh("claude", args));
  return Array.isArray(parsed) ? parsed.filter(isObject) : [];
}

const userPlugin = async (sh: Exec) =>
  (await listed(sh, ["plugin", "list", "--json"])).find((p) => p["id"] === PLUGIN && p["scope"] === "user");
const hasMarketplace = async (sh: Exec) =>
  (await listed(sh, ["plugin", "marketplace", "list", "--json"])).some((m) => m["name"] === MARKETPLACE);

// Only the plugin's folders: the whole repository takes minutes to clone on a slow connection.
const addMarketplace = (sh: Exec) =>
  sh("claude", ["plugin", "marketplace", "add", REPO, "--sparse", ".claude-plugin", "plugin-claude-code"]);

/**
 * Updates an installed plugin and says what happened. A failure here, such as
 * no network, is reported but isn't an error: the installed version still works.
 */
async function updateClaude(sh: Exec, before: unknown): Promise<string> {
  try {
    // `plugin update` compares with Claude Code's copy of the marketplace, so refresh that first.
    if (await hasMarketplace(sh)) await sh("claude", ["plugin", "marketplace", "update", MARKETPLACE]);
    else await addMarketplace(sh);
    await sh("claude", ["plugin", "update", PLUGIN, "--scope", "user"]);
    const after = (await userPlugin(sh))?.["version"];
    return after === before ? `already up to date (${String(after)})` : `plugin updated from ${String(before)} to ${String(after)}`;
  } catch (err) {
    return `${String(before)} is installed, but checking for an update failed: ${(err as Error).message}`;
  }
}

async function installClaude(sh: Exec): Promise<string> {
  const plugin = await userPlugin(sh);
  if (plugin) {
    const off = plugin["enabled"] === false;
    if (off) await sh("claude", ["plugin", "enable", PLUGIN, "--scope", "user"]); // first, so it is on even if the update fails
    return (off ? "plugin turned back on; " : "") + (await updateClaude(sh, plugin["version"]));
  }
  if (!(await hasMarketplace(sh))) await addMarketplace(sh);
  await sh("claude", ["plugin", "install", PLUGIN, "--scope", "user"]);
  return "plugin installed";
}

async function uninstallClaude(sh: Exec): Promise<string> {
  const plugin = await userPlugin(sh);
  if (plugin) await sh("claude", ["plugin", "uninstall", PLUGIN, "--scope", "user"]);
  if (await hasMarketplace(sh)) await sh("claude", ["plugin", "marketplace", "remove", MARKETPLACE]);
  return plugin ? "plugin removed" : "not installed";
}

// ─── Codex ────────────────────────────────────────────────────────────────────

async function installCodex(env: NodeJS.ProcessEnv, source: CheckerSource): Promise<string> {
  const file = codexHooksFile(env);
  readConfig(file); // fail on a file we can't merge into before downloading
  const downloaded = await installChecker(codexCheckerDir(env), source);
  const changed = updateCodexHooks(file, codexHookCommand(env));
  if (changed) return `hook added to ${file}`;
  return downloaded ? `checker updated to ${CHECKER_VERSION}` : "already installed";
}

function uninstallCodex(env: NodeJS.ProcessEnv): string {
  const file = codexHooksFile(env);
  const changed = updateCodexHooks(file, null); // first, so Codex never points at a missing file
  const dir = codexCheckerDir(env);
  for (const f of ["hooks/lelu-hook", "bin/lelu-daemon", "policies/defaults.json", "version"]) fs.rmSync(path.join(dir, f), { force: true });
  for (const d of ["hooks", "bin", "policies", ""]) {
    try { fs.rmdirSync(path.join(dir, d)); } catch { /* missing, or holds something that isn't ours */ }
  }
  return changed ? `hook removed from ${file}` : "not installed";
}

// ─── The command ──────────────────────────────────────────────────────────────

/** Whether a program is on PATH. */
export function onPath(name: string, env: NodeJS.ProcessEnv = process.env): boolean {
  return (env["PATH"] ?? "").split(path.delimiter).some((dir) => {
    if (!dir) return false;
    const file = path.join(dir, name);
    try {
      fs.accessSync(file, fs.constants.X_OK);
      return fs.statSync(file).isFile();
    } catch {
      return false;
    }
  });
}

/** The agents to work on: the ones asked for, or every one found. */
export function pickAgents(flags: Record<string, string>, env: NodeJS.ProcessEnv = process.env): Agent[] {
  const agents: Agent[] = ["claude", "codex"];
  const asked = agents.filter((a) => flags[a] === "true");
  if (asked.length) {
    if (asked.includes("claude") && !onPath("claude", env)) throw new Error(`Claude Code's "claude" command is not on your PATH.`);
    return asked;
  }
  // Codex also comes as an app without the command; both read the same folder.
  return agents.filter((a) => onPath(a, env) || (a === "codex" && fs.existsSync(path.dirname(codexHooksFile(env)))));
}

function plan(agent: Agent, uninstall: boolean, env: NodeJS.ProcessEnv): string {
  if (agent === "claude") {
    return uninstall
      ? `remove the ${PLUGIN} plugin and its marketplace`
      : `install the ${PLUGIN} plugin for your user, or update it, from github.com/${REPO}`;
  }
  const file = codexHooksFile(env);
  return uninstall
    ? `remove Lelu's hook from ${file}, and ${codexCheckerDir(env)}`
    : `download the Lelu checker (1.5 MB) to ${codexCheckerDir(env)}, and add a hook to ${file}`;
}

function enforcing(env: NodeJS.ProcessEnv): boolean {
  try {
    return fs.readFileSync(path.join(hookDataDir(env), "mode"), "utf8").replace(/\s/g, "").toLowerCase() === "enforce";
  } catch {
    return false;
  }
}

function nextSteps(done: Agent[], env: NodeJS.ProcessEnv): string[] {
  const dir = shellQuote(hookDataDir(env));
  const lines = [""];
  if (enforcing(env)) {
    lines.push("Lelu is in enforce mode: it blocks or asks before risky actions.");
  } else {
    lines.push("Lelu is in shadow mode: it records what it would stop, and blocks nothing yet.");
  }
  lines.push("", "Next:");
  lines.push(`  1. Start a new session.${done.includes("codex") ? " Codex asks you to review and trust the Lelu hook: approve it." : ""}`);
  lines.push(`  2. Ask the agent to run: grep -c Host ~/.ssh/config`);
  lines.push(`  3. See what Lelu caught: ${done.includes("claude") ? "/lelu:status in Claude Code, or " : ""}tail -n 1 ${dir}/ledger.jsonl`);
  if (!enforcing(env)) {
    lines.push(`  4. Turn blocking on: ${done.includes("claude") ? "/lelu:enforce in Claude Code, or " : ""}echo enforce > ${dir}/mode`);
  }
  lines.push("", "To remove Lelu: npx lelu-mcp setup --uninstall");
  return lines;
}

export interface SetupDeps {
  env?: NodeJS.ProcessEnv;
  exec?: Exec;
  source?: CheckerSource;
  log?: (line: string) => void;
  /** Asks a yes/no question; undefined when nobody is there to answer. */
  confirm?: ((question: string) => Promise<boolean>) | undefined;
}

async function askTerminal(question: string): Promise<boolean> {
  const rl = createInterface({ input: process.stdin, output: process.stdout });
  try {
    return /^y(es)?$/i.test((await rl.question(`${question} [y/N] `)).trim());
  } finally {
    rl.close();
  }
}

/** Runs `lelu-mcp setup`. Returns the exit code. */
export async function runSetup(flags: Record<string, string>, deps: SetupDeps = {}): Promise<number> {
  const env = deps.env ?? process.env;
  const sh = deps.exec ?? exec;
  const log = deps.log ?? console.log;
  const confirm = "confirm" in deps ? deps.confirm : process.stdin.isTTY && process.stdout.isTTY ? askTerminal : undefined;
  const uninstall = flags["uninstall"] === "true";

  let agents: Agent[];
  try {
    if (!uninstall) checkerAsset(); // the hook has no Windows build
    agents = pickAgents(flags, env);
  } catch (err) {
    log((err as Error).message);
    return 1;
  }
  if (!agents.length) {
    log("Found neither Claude Code nor Codex CLI. Install one, or name it: npx lelu-mcp setup --codex");
    return 1;
  }

  log(uninstall ? "Lelu will:" : "Lelu checks each tool call these agents make, before it runs. Setup will:");
  for (const a of agents) log(`  ${AGENT_NAMES[a]}: ${plan(a, uninstall, env)}`);
  if (flags["dry-run"] === "true") return 0;
  if (flags["yes"] !== "true") {
    if (!confirm) {
      log("Nothing changed. Run it again with --yes to go ahead without a prompt.");
      return 1;
    }
    if (!(await confirm("Go ahead?"))) {
      log("Nothing changed.");
      return 1;
    }
  }

  // One agent failing doesn't stop the other.
  const done: Agent[] = [];
  for (const a of agents) {
    try {
      const result =
        a === "claude" ? await (uninstall ? uninstallClaude(sh) : installClaude(sh))
        : uninstall ? uninstallCodex(env)
        : await installCodex(env, deps.source ?? checkerSource);
      log(`✓ ${AGENT_NAMES[a]}: ${result}`);
      done.push(a);
    } catch (err) {
      log(`✗ ${AGENT_NAMES[a]}: ${(err as Error).message}`);
    }
  }
  if (uninstall) {
    if (done.length) log(`Your ledger, mode and rules are still in ${hookDataDir(env)}.`);
  } else if (done.length) {
    for (const line of nextSteps(done, env)) log(line);
  }
  return done.length === agents.length ? 0 : 1;
}
