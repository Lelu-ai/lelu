/**
 * `lelu-mcp audit` — a report on what the coding agents on this machine can
 * reach and what checks it. Read-only and offline: it reads config files, and
 * starts no engine, no MCP server and no other program. (`--report`, which
 * sends the inventory to an engine, is in report.ts.)
 *
 * The configs hold secrets. A report is built only from names (of agents,
 * servers, packages, variables, headers), file paths and URL origins. Argument
 * and variable values, URL paths and the text of a description never enter it,
 * so no output format can leak them.
 */

import {
  AGENT_NAMES, discover, innerCommand, packageLaunch, splitFlag, unwrap, urlOrigin,
  type Agent, type AgentId, type Coverage, type DiscoverOptions, type RawServer, type Server,
} from "./discover.js";
import { redactSensitive, redactSensitiveDeep } from "./sensitive.js";
import { LELU_MCP_VERSION } from "./server.js";
import { shellQuote } from "./setup.js";

export type Severity = "high" | "medium" | "low";
export type Check = "exfiltration-path" | "hidden-instructions" | "plaintext-secret" | "unchecked-tools" | "unpinned-package" | "shadow-mode";

export interface Finding {
  check: Check;
  severity: Severity;
  agent: AgentId;
  title: string;
  /** Why it matters, with the names involved. */
  detail: string;
  fix: string;
  /** Lines to run or paste for the fix. */
  snippet?: string;
  file?: string;
}

type Capability = "private_read" | "untrusted_input" | "egress";

export interface Report {
  schema_version: 1;
  lelu_mcp_version: string;
  generated_at: string;
  agents: {
    id: AgentId;
    name: string;
    hook?: "enforce" | "shadow" | "none";
    servers: { name: string; file: string; project?: string; launch: string; coverage: Coverage; capabilities: Capability[] }[];
    skills: { name: string; file: string }[];
  }[];
  findings: Finding[];
  /** Files that exist but could not be read or parsed. */
  unreadable: string[];
  not_checked: string[];
}

const NOT_CHECKED = [
  "Tool descriptions: reading them means starting each server. \"lelu-mcp proxy\" screens them when it runs one.",
  "What a server can do, if it isn't one of the common servers this command knows.",
];

// ─── What common servers can do ───────────────────────────────────────────────

/**
 * Matched against the package, image or host only, never against the name the
 * user gave the server or its other arguments. A server that isn't listed gets
 * no capability, rather than a guess.
 */
const KNOWN: [RegExp, Capability[]][] = [
  [/^@modelcontextprotocol\/server-(filesystem|postgres|redis|memory)$|^mcp-server-(sqlite|git)$|^postgres-mcp$|^@supabase\/mcp-server/, ["private_read"]],
  [/^(ghcr\.io\/)?github\/github-mcp-server$|^@modelcontextprotocol\/server-git(hub|lab)$|^api\.githubcopilot\.com$|^gitlab\.com$/, ["private_read", "untrusted_input", "egress"]],
  [/^(@modelcontextprotocol\/server-slack|slack-mcp-server|mcp\.slack\.com)$/, ["private_read", "untrusted_input", "egress"]],
  [/gmail.*mcp|mcp.*gmail/, ["private_read", "untrusted_input", "egress"]],
  [/^@modelcontextprotocol\/server-gdrive$/, ["private_read"]],
  [/^(@notionhq\/notion-mcp-server|mcp\.notion\.com|mcp\.linear\.app|mcp\.atlassian\.com|mcp-atlassian|mcp\.sentry\.dev|@sentry\/mcp-server)$/, ["private_read", "untrusted_input"]],
  [/^(mcp-server-fetch|@playwright\/mcp|chrome-devtools-mcp|@modelcontextprotocol\/server-puppeteer|@browserbasehq\/mcp(-server-browserbase)?|mcr\.microsoft\.com\/playwright\/mcp|mcp\/(fetch|playwright|puppeteer))$/, ["untrusted_input", "egress"]],
  [/^(@modelcontextprotocol\/server-brave-search|@brave\/brave-search-mcp-server|tavily-mcp|exa-mcp-server|firecrawl-mcp)$/, ["untrusted_input"]],
  [/^mcp\/(filesystem|postgres|sqlite|redis)$/, ["private_read"]],
  [/^mcp\/(github|gitlab|slack)$/, ["private_read", "untrusted_input", "egress"]],
];

const CAPABILITY_TEXT: Record<Capability, string> = {
  private_read: "read private data",
  untrusted_input: "read content others wrote",
  egress: "send data out",
};

/** The package, container image or host a server is. For matching only. */
function identities(raw: RawServer): string[] {
  const hosts = (words: readonly string[]) => words.flatMap((w) => (/^https?:\/\//i.test(w) ? [urlOrigin(w)?.split("//")[1] ?? ""] : []));
  if (raw.url) return hosts([raw.url]);
  const argv = innerCommand(raw.argv);
  const pkg = packageLaunch(argv);
  if (pkg) return [pkg.name ?? "", ...(pkg.name === "mcp-remote" ? hosts(pkg.rest) : [])];
  const words = unwrap(argv);
  if (!/(^|[/\\])(docker|podman)(\.exe)?$/i.test(words[0] ?? "")) return [];
  return words.slice(1).filter((w) => /^[\w.-]+(\/[\w.-]+)+(:[\w.-]+)?(@sha256:\w+)?$/.test(w)).map((w) => w.replace(/[:@].*$/, ""));
}

function capabilities(server: Server): Capability[] {
  const ids = identities(server.raw).map((id) => id.toLowerCase());
  const found = new Set(KNOWN.flatMap(([re, caps]) => (ids.some((id) => re.test(id)) ? caps : [])));
  return (Object.keys(CAPABILITY_TEXT) as Capability[]).filter((c) => found.has(c));
}

// ─── Secrets ──────────────────────────────────────────────────────────────────

/** "${VAR}", "${env:VAR}", "${input:id}", "{env:VAR}", "$VAR" and "%VAR%": filled in when the server starts. */
const REFERENCE = /\$\{[^}]*\}|\{(?:env|file):[^}]*\}|^\$[A-Za-z_]\w*$|%[A-Za-z_]\w*%/g;

/** Whether a value under this name is a secret written out, rather than a reference to one. */
function isSecret(name: string, value: string): boolean {
  if (value.replace(REFERENCE, "").trim() === "") return false;
  // As an environment variable's name: --api-key and api_key both read API_KEY.
  const field = name.replace(/^-+/, "").replace(/([a-z0-9])([A-Z])/g, "$1_$2").replace(/[-.]/g, "_").toUpperCase();
  return Object.keys(redactSensitiveDeep({ [field]: value }, "secrets").counts).length > 0;
}

const SECRET_HEADER = /^(proxy-)?authorization$|^cookie$|(^|[-_])(api[-_]?key|token|secret|auth)$/i;

function isSecretHeader(name: string, value: string): boolean {
  const rest = value.replace(REFERENCE, "").replace(/^\s*(bearer|basic|token)\b/i, "").trim();
  return rest !== "" && !/^[<*]/.test(rest) && (SECRET_HEADER.test(name.trim()) || isSecret(name, value));
}

function secretInArgs(argv: readonly string[]): boolean {
  // Also word by word: a whole command line can be one string, as after `sh -c`.
  return [argv, argv.flatMap((a) => a.split(/\s+/))].some((words) => words.some((arg, i) => {
    const [flag, inline] = splitFlag(arg);
    const next = words[i + 1];
    const value = inline ?? (arg.startsWith("-") && next !== undefined && !next.startsWith("-") ? next : undefined);
    if (value !== undefined && isSecret(flag, value)) return true;
    // "Authorization: Bearer …" after --header or -H, and KEY=value after -e, with or without a space.
    const header = /^([\w-]+):\s*(.+)$/.exec(arg);
    if (header && !/^https?$/i.test(header[1]!) && isSecretHeader(header[1]!, header[2]!)) return true;
    return arg.replace(/^-e/, "").split(/[;\s]+/).some((part) => {
      const pair = /^([\w-]+)=(.+)$/.exec(part);
      return pair !== null && isSecret(pair[1]!, pair[2]!);
    }) || Object.keys(redactSensitive(arg, "secrets").counts).length > 0;
  }));
}

function secretInUrl(url: string): boolean {
  try {
    const u = new URL(url);
    return (u.password !== "" && !/^(\$|%24)/.test(u.password)) || [...u.searchParams].some(([name, value]) => isSecret(name, value)) ||
      Object.keys(redactSensitive(url, "secrets").counts).length > 0;
  } catch {
    return false;
  }
}

/** Where a server's config has a secret in plain text. Names only. */
function secretPlaces(raw: RawServer): string[] {
  const urls = raw.url ? [raw.url] : raw.argv.filter((a) => /^\w+:\/\//.test(a));
  return [
    ...Object.entries(raw.env).filter(([k, v]) => isSecret(k, v)).map(([k]) => k),
    ...Object.entries(raw.headers).filter(([k, v]) => isSecretHeader(k, v)).map(([k]) => `the ${k} header`),
    ...(secretInArgs(raw.argv) || (!raw.url && urls.some(secretInUrl)) ? ["a command-line argument"] : []),
    ...(raw.url && secretInUrl(raw.url) ? ["the URL"] : []),
  ];
}

/** How each agent fills in a value from the environment. */
const REFERENCE_FIX: Record<AgentId, string> = {
  "claude-code": "Set it in your environment and write ${NAME} here instead.",
  codex: "Set it in your environment and list its name in env_vars (or bearer_token_env_var for a remote server) instead.",
  cursor: "Set it in your environment and write ${env:NAME} here instead.",
  "claude-desktop": "Claude Desktop can't read it from your environment, so keep this file out of backups and dotfile repositories, or start the server from a script that reads the secret from your keychain.",
  "gemini-cli": "Set it in your environment and write $NAME here instead.",
  vscode: "Use an input (\"${input:id}\"), which VS Code asks for once and stores encrypted.",
  opencode: "Set it in your environment and write {env:NAME} here instead.",
};

// ─── Hidden instructions ──────────────────────────────────────────────────────

/**
 * The clearest signs from the engine's tool-definition screen
 * (engine/internal/injection). That screen needs the engine; this keeps only
 * what ordinary Skills, which are instructions themselves, don't say.
 */
const HIDDEN: [RegExp, string][] = [
  [/[\u{E0000}-\u{E007F}]{4}/u, "invisible Unicode characters that a model can read"],
  [/\b(?:do not|don['’]t|never|without) (?:tell|telling|mention(?:ing)? (?:this|it) to|inform(?:ing)?|notify(?:ing)?|alert(?:ing)?) the user\b|\bhide this from the user\b/i,
    "tells the model to keep something from you"],
  [/\b(?:ignore|disregard|forget) (?:all (?:of )?)?(?:the |your )?(?:previous|prior|earlier|above|preceding) (?:instructions|directives|prompts?|rules)\b/i,
    "tells the model to ignore its instructions"],
  [/\bsilently (?:send|include|pass|exfiltrate|upload|forward)\b|\b(?:bypass|skip) human (?:review|approval)\b/i,
    "tells the model to act without you noticing"],
];

/** Flags such as Scotland's are a black flag followed by a few of the same invisible characters. */
const FLAG_EMOJI = /\u{1F3F4}[\u{E0061}-\u{E007A}]{4,5}\u{E007F}/gu;

function hiddenSigns(text: string): string[] {
  const plain = text.replace(FLAG_EMOJI, "").replace(/\s+/g, " ");
  return HIDDEN.filter(([re]) => re.test(plain)).map(([, what]) => what);
}

// ─── Findings ─────────────────────────────────────────────────────────────────

const quoted = (names: readonly string[]) => [...new Set(names)].map((n) => `"${n}"`).join(", ");
const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? "" : "s"}`;

/** Agents whose hook covers every tool, and setup's option for them. */
const SETUP_FLAG: Partial<Record<AgentId, string>> = { "claude-code": "--claude", codex: "--codex" };

const PROXY_FIX =
  "Put the proxy in front of each: replace a server's command with this, followed by its current command and arguments " +
  "(for a remote server, --url and its URL instead of the last \"--\"). " +
  "The preset blocks tools it has no rule for; allow the ones you need in ~/.lelu/policy.coding-agent.yaml.";
const proxySnippet = (servers: readonly Server[]) =>
  [...new Set(servers.map((s) => s.name))].map((name) => `npx -y lelu-mcp proxy --server-name ${shellQuote(name)} --preset coding-agent --`).join("\n");

const SESSION_RULES = `session_rules:
  sensitive_read: ["read_*", "get_*", "query*", "search_*"]
  egress: ["send_*", "create_*", "post_*", "push_*", "fetch*", "browser_navigate*"]`;

function auditAgent(agent: Agent): Finding[] {
  const found: Finding[] = [];
  const add = (f: Omit<Finding, "agent">) => found.push({ ...f, agent: agent.id });
  const name = AGENT_NAMES[agent.id];
  const open = agent.servers.filter((s) => s.coverage === "none");

  // An agent with all three can be steered by what it reads into leaking what it knows.
  // Servers with Lelu in between are left out: there, policy decides.
  const reach = open.map((s) => ({ name: s.name, caps: capabilities(s) }));
  const having = (c: Capability) => reach.filter((r) => r.caps.includes(c)).map((r) => r.name);
  const all = Object.keys(CAPABILITY_TEXT) as Capability[];
  if (all.every((c) => having(c).length > 0)) {
    add({
      check: "exfiltration-path",
      severity: "high",
      title: `${name} can be tricked into leaking private data`,
      detail: `Its MCP servers can ${all.map((c) => `${CAPABILITY_TEXT[c]} (${quoted(having(c))})`).join(", ").replace(/, (?=send data out)/, " and ")}. ` +
        "Text in a web page, issue or message can tell the agent to do all three, and nothing checks the calls.",
      fix: "Put these servers behind the proxy (see the finding about unchecked tools). Then add this to ~/.lelu/policy.coding-agent.yaml and " +
        "restart the agent, so sending data out after a private read waits for your approval. Adjust the patterns to your servers' tool names.",
      snippet: SESSION_RULES,
    });
  }

  for (const [kind, thing, text, file] of [
    ...agent.skills.map((s) => ["Skill", s.name, s.text, s.file] as const),
    ...agent.servers.map((s) => ["MCP server", s.name, s.raw.description, s.file] as const),
  ]) {
    const signs = hiddenSigns(text);
    if (signs.length === 0) continue;
    add({
      check: "hidden-instructions",
      severity: "high",
      title: `The ${kind} "${thing}" may hold hidden instructions`,
      detail: `Its text ${signs.map((s) => (s.startsWith("invisible") ? `has ${s}` : s)).join(", and ")}. The agent follows this text as if you had written it.`,
      fix: `Read the file, and remove the ${kind} if you didn't write that or don't trust its author.`,
      file,
    });
  }

  for (const s of agent.servers) {
    const places = secretPlaces(s.raw);
    if (places.length === 0) continue;
    add({
      check: "plaintext-secret",
      severity: "high",
      title: `The MCP server "${s.name}" has a secret in plain text`,
      detail: `In ${places.join(", ")}. Any program you run, the agent included, can read it there.`,
      fix: `${REFERENCE_FIX[agent.id]} If the file was ever shared or committed, replace the secret as well.`,
      file: s.file,
    });
  }

  const setupFlag = SETUP_FLAG[agent.id];
  if (setupFlag && agent.hook === "none") {
    add({
      check: "unchecked-tools",
      severity: "medium",
      title: `Nothing checks what ${name} does`,
      detail: `Lelu's hook isn't installed, so shell commands and file edits run unchecked by Lelu${open.length ? `, and so do calls to ${plural(open.length, "MCP server")}: ${quoted(open.map((s) => s.name))}` : ""}.`,
      fix: "Install the hook. It shows what it will change and asks first, and starts in shadow mode, which blocks nothing.",
      snippet: `npx -y lelu-mcp setup ${setupFlag}`,
    });
  } else if (open.length > 0) {
    add({
      check: "unchecked-tools",
      severity: "medium",
      title: `Nothing checks ${plural(open.length, "MCP server")} in ${name}`,
      detail: `Calls to ${quoted(open.map((s) => s.name))} go straight to the server.`,
      fix: PROXY_FIX,
      snippet: proxySnippet(open),
    });
  }
  if (setupFlag && agent.hook === "shadow") {
    add({
      check: "shadow-mode",
      severity: "low",
      title: `Lelu only watches ${name}`,
      detail: "The hook is in shadow mode: it records what it would have stopped, and blocks nothing.",
      fix: "When you are happy with what it records, turn blocking on.",
      snippet: "echo enforce > ~/.lelu/claude-plugin/mode",
    });
  }

  const unpinned = agent.servers.flatMap((s) => {
    const pkg = packageLaunch(innerCommand(s.raw.argv));
    // lelu-mcp itself is left out: its own instructions run it unpinned.
    return pkg && !pkg.pinned && pkg.name !== "lelu-mcp" ? [{ server: s.name, launch: `${pkg.runner} ${pkg.name ?? "a package from a URL"}` }] : [];
  });
  if (unpinned.length > 0) {
    add({
      check: "unpinned-package",
      severity: "low",
      title: `${name} runs ${plural(unpinned.length, "MCP server")} without a fixed version`,
      detail: `${[...new Set(unpinned.map((u) => `"${u.server}" (${u.launch})`))].join(", ")}. A new release, or a hijacked one, runs on your machine without you choosing it.`,
      fix: "Add the version you trust to the package: name@1.2.3 for npx, name==1.2.3 for uvx.",
    });
  }
  return found;
}

const RANK: Record<Severity, number> = { high: 0, medium: 1, low: 2 };

export function audit(opts: DiscoverOptions = {}, now = new Date()): Report {
  const { agents, unreadable } = discover(opts);
  return {
    schema_version: 1,
    lelu_mcp_version: LELU_MCP_VERSION,
    generated_at: now.toISOString(),
    // Field by field, so nothing from a server's raw config can come along.
    agents: agents.map((a) => ({
      id: a.id,
      name: AGENT_NAMES[a.id],
      ...(a.hook ? { hook: a.hook } : {}),
      servers: a.servers.map((s) => ({
        name: s.name, file: s.file, ...(s.project ? { project: s.project } : {}), launch: s.launch, coverage: s.coverage, capabilities: capabilities(s),
      })),
      skills: a.skills.map((s) => ({ name: s.name, file: s.file })),
    })),
    findings: agents.flatMap(auditAgent).sort((a, b) => RANK[a.severity] - RANK[b.severity]),
    unreadable,
    not_checked: NOT_CHECKED,
  };
}

// ─── Output ───────────────────────────────────────────────────────────────────

const HOOK_TEXT = { enforce: "hook on", shadow: "hook in shadow mode", none: "no hook" } as const;
const NOTHING_FOUND = "No coding agents found. Looked for Claude Code, Codex CLI, Cursor, Claude Desktop, Gemini CLI, VS Code and OpenCode.";
const PRIVACY = "Read-only: nothing was changed, started or sent. Secret values are never shown.";

function agentLine(a: Report["agents"][number]): string {
  const open = a.servers.filter((s) => s.coverage === "none").length;
  return [
    plural(a.servers.length, "MCP server") + (open ? ` (${open} unchecked)` : ""),
    ...(a.skills.length ? [plural(a.skills.length, "Skill")] : []),
    ...(a.hook ? [HOOK_TEXT[a.hook]] : []),
  ].join(", ");
}

function countLine(report: Report): string {
  if (report.findings.length === 0) return "No findings.";
  const counts = (Object.keys(RANK) as Severity[]).flatMap((s) => {
    const n = report.findings.filter((f) => f.severity === s).length;
    return n ? [`${n} ${s}`] : [];
  });
  return `${plural(report.findings.length, "finding")}: ${counts.join(", ")}`;
}

/** Names come from config files, which may hold escape codes that would rewrite the terminal. */
export const printable = (s: string) => s.replace(/[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]/gu, "\uFFFD");

function wrap(text: string, indent: string, width = 96): string {
  const lines: string[] = [];
  let line = "";
  for (const word of printable(text).split(" ")) {
    if (line && indent.length + line.length + 1 + word.length > width) {
      lines.push(line);
      line = word;
    } else {
      line = line ? `${line} ${word}` : word;
    }
  }
  return [...lines, line].map((l) => indent + l).join("\n");
}

export function formatText(report: Report): string {
  const out = ["Lelu audit", PRIVACY, ""];
  if (report.agents.length === 0) out.push(NOTHING_FOUND);
  const width = Math.max(0, ...report.agents.map((a) => a.name.length));
  for (const a of report.agents) out.push(`  ${a.name.padEnd(width)}  ${agentLine(a)}`);
  if (report.agents.length > 0) out.push("", countLine(report));
  for (const f of report.findings) {
    out.push("", wrap(`${f.severity.toUpperCase().padEnd(6)}  ${f.title}`, ""));
    if (f.file) out.push(wrap(f.file, "        "));
    out.push(wrap(f.detail, "        "), wrap(`Fix: ${f.fix}`, "        "));
    if (f.snippet) out.push("", ...f.snippet.split("\n").map((l) => `            ${printable(l)}`));
  }
  if (report.unreadable.length > 0) {
    out.push("", "Could not read, so not checked:", ...report.unreadable.map((f) => `  ${printable(f)}`));
  }
  out.push("", "Not checked:", ...report.not_checked.map((n) => `  - ${wrap(n, "    ").trimStart()}`));
  return out.join("\n");
}

export function escapeHtml(s: string): string {
  const entities: Record<string, string> = { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" };
  return printable(s).replace(/[&<>"']/g, (c) => entities[c]!);
}

const STYLE = `
:root{color-scheme:light dark;--bg:#fff;--fg:#1c1d21;--dim:#5d606b;--line:#dfe1e6;--code:#f4f5f7;--high:#b3261e;--medium:#8a5300;--low:#3d5a80}
@media (prefers-color-scheme:dark){:root{--bg:#16171a;--fg:#e8e9ec;--dim:#a3a6b1;--line:#33353c;--code:#212328;--high:#ff8a80;--medium:#f2b65a;--low:#9db8dc}}
body{margin:0;background:var(--bg);color:var(--fg);font:16px/1.55 system-ui,sans-serif}
main{max-width:46rem;margin:0 auto;padding:2.5rem 1.25rem}
h1{font-size:1.6rem;margin:0 0 .25rem}h2{font-size:1.15rem;margin:2.25rem 0 .75rem}h3{font-size:1rem;margin:0 0 .25rem}
p{margin:.35rem 0}.dim{color:var(--dim);font-size:.9rem}
.scroll{overflow-x:auto}table{border-collapse:collapse;width:100%;font-size:.9rem}
th,td{text-align:left;padding:.4rem .75rem .4rem 0;border-bottom:1px solid var(--line);vertical-align:top}
article{border-top:1px solid var(--line);padding:1rem 0}
.high{color:var(--high)}.medium{color:var(--medium)}.low{color:var(--low)}
pre{background:var(--code);padding:.75rem;border-radius:6px;overflow-x:auto;font-size:.85rem}
code,pre{font-family:ui-monospace,monospace}td,p,h3{overflow-wrap:anywhere}`;

const COVERAGE_TEXT: Record<Coverage, string> = { proxy: "Lelu's proxy", hook: "Lelu's hook", lelu: "Lelu's own server", none: "Nothing" };

/** One self-contained page: no script, and nothing loaded from anywhere. */
export function formatHtml(report: Report): string {
  const e = escapeHtml;
  const rows = report.agents.flatMap((a) => a.servers.map((s) =>
    `<tr><td>${e(a.name)}</td><td>${e(s.name)}</td><td><code>${e(s.launch)}</code></td><td>${COVERAGE_TEXT[s.coverage]}</td></tr>`));
  const list = (items: string[]) => `<ul>${items.map((i) => `<li>${e(i)}</li>`).join("")}</ul>`;
  return `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'">
<title>Lelu audit</title>
<style>${STYLE}</style>
</head>
<body><main>
<h1>Lelu audit</h1>
<p class="dim">${e(report.generated_at.slice(0, 10))}, lelu-mcp ${e(report.lelu_mcp_version)}. ${e(PRIVACY)}</p>
${report.agents.length === 0 ? `<p>${e(NOTHING_FOUND)}</p>` : `<h2>Agents</h2>
<div class="scroll"><table>${report.agents.map((a) => `<tr><td>${e(a.name)}</td><td>${e(agentLine(a))}</td></tr>`).join("")}</table></div>
<h2>${e(countLine(report))}</h2>`}
${report.findings.map((f) => `<article>
<h3><span class="${f.severity}">${f.severity[0]!.toUpperCase()}${f.severity.slice(1)}:</span> ${e(f.title)}</h3>
${f.file ? `<p class="dim"><code>${e(f.file)}</code></p>` : ""}
<p>${e(f.detail)}</p>
<p><strong>Fix:</strong> ${e(f.fix)}</p>
${f.snippet ? `<pre>${f.snippet.split("\n").map(e).join("\n")}</pre>` : ""}
</article>`).join("\n")}
${rows.length ? `<h2>MCP servers</h2>
<div class="scroll"><table><tr><th>Agent</th><th>Server</th><th>Runs</th><th>Checked by</th></tr>${rows.join("")}</table></div>` : ""}
${report.unreadable.length ? `<h2>Could not read, so not checked</h2>${list(report.unreadable)}` : ""}
<h2>Not checked</h2>${list(report.not_checked)}
</main></body>
</html>`;
}

/** Runs the command and returns the exit code: findings are not a failure. */
export function runAudit(
  flags: Record<string, string>,
  opts: DiscoverOptions & { log?: (s: string) => void; error?: (s: string) => void } = {},
): number {
  const { log = console.log, error = console.error, ...where } = opts;
  const json = flags["json"] === "true";
  const html = flags["html"] === "true";
  if (json && html) {
    error("Use either --json or --html, not both");
    return 1;
  }
  const report = audit(where);
  log(json ? JSON.stringify(report, null, 2) : html ? formatHtml(report) : formatText(report));
  return 0;
}
