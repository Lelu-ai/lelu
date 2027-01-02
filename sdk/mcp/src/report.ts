/**
 * `lelu-mcp audit --report` — sends what the audit found on this machine to an
 * engine, so its inventory (GET /v1/nhi) also has the MCP servers and Skills
 * that nothing checks yet.
 *
 * A report is built field by field from the parts of a discovery that are safe
 * to show (see discover.ts): names, file paths and a launch without arguments.
 * Environment values, headers, arguments, URL paths and the text of a Skill
 * never enter it. The engine refuses fields it doesn't know and drops a launch
 * of any other shape.
 */

import * as os from "node:os";
import { printable } from "./audit.js";
import { AGENT_NAMES, describeLaunch, discover, innerCommand, type DiscoverOptions, type Server } from "./discover.js";
import { readEngineBody } from "./engine-http.js";
import { engineUrlError, insecureEngineError, isHostedCloud } from "./options.js";

/** As for a server, with the hook's two modes apart: "hook_shadow" records and blocks nothing. */
export type ToolCoverage = "proxy" | "hook" | "hook_shadow" | "lelu" | "none";

export interface ReportedTool {
  agent: string;
  kind: "mcp_server" | "skill";
  name: string;
  /** The config file or SKILL.md, and for a server in ~/.claude.json the project it belongs to. */
  source: string;
  /** Found only because the command ran in `project`. */
  in_project: boolean;
  launch?: string;
  coverage: ToolCoverage;
}

export interface InventoryReport {
  host: string;
  project: string;
  /** False if a config file couldn't be read. The engine then keeps what an earlier report found. */
  complete: boolean;
  tools: ReportedTool[];
}

/** Names come from config files. The engine refuses control characters and overlong values, so one odd name can't lose the report. */
const clean = (s: string, max: number) => [...printable(s)].slice(0, max).join("").trim() || "(unnamed)";

/** The server behind a proxy says more than "npx lelu-mcp" does. */
const launchOf = (s: Server) => (s.coverage === "proxy" ? describeLaunch({ argv: innerCommand(s.raw.argv) }) : s.launch);

export function buildReport(host: string, opts: DiscoverOptions = {}): { report: InventoryReport; unreadable: string[] } {
  const { project, agents, unreadable } = discover(opts);
  const tools = agents.flatMap((a): ReportedTool[] => {
    const hook: ToolCoverage = a.hook === "enforce" ? "hook" : a.hook === "shadow" ? "hook_shadow" : "none";
    return [
      ...a.servers.map((s) => ({
        agent: a.id,
        kind: "mcp_server" as const,
        name: clean(s.name, 255),
        source: clean(s.project ? `${s.file} (${s.project})` : s.file, 1024),
        in_project: s.here,
        launch: launchOf(s),
        coverage: s.coverage === "hook" ? hook : s.coverage,
      })),
      ...a.skills.map((s) => ({
        agent: a.id,
        kind: "skill" as const,
        name: clean(s.name, 255),
        source: clean(s.file, 1024),
        in_project: s.here,
        coverage: s.hook ? hook : ("none" as const),
      })),
    ];
  });
  return { report: { host: clean(host, 255), project: clean(project, 1024), complete: unreadable.length === 0, tools }, unreadable };
}

const REPORT_ONLY = ["engine-url", "api-key", "timeout", "host", "dry-run", "allow-insecure-engine"];

/** Why these audit options don't go together, or undefined. */
export function reportOptionError(flags: Record<string, string>): string | undefined {
  if (flags["report"] !== "true") {
    const lone = REPORT_ONLY.find((f) => flags[f] !== undefined);
    return lone && `--${lone} only applies with --report`;
  }
  const format = ["json", "html"].find((f) => flags[f] === "true");
  return format && `Use either --report or --${format}, not both. --report --dry-run prints what would be sent`;
}

/** Sends the report and returns the exit code. */
export async function runReport(
  flags: Record<string, string>,
  opts: DiscoverOptions & { log?: (s: string) => void; error?: (s: string) => void; hostname?: string } = {},
): Promise<number> {
  const { log = console.log, error = console.error, hostname = os.hostname(), ...where } = opts;
  const env = where.env ?? process.env;
  const fail = (message: string) => {
    error(`[lelu-mcp] ${message}`);
    return 1;
  };

  const { report, unreadable } = buildReport(flags["host"] ?? hostname, where);
  if (flags["dry-run"] === "true") {
    log(JSON.stringify(report, null, 2));
    return 0;
  }

  const source = flags["engine-url"] ? "--engine-url" : "LELU_ENGINE_URL";
  const engineUrl = flags["engine-url"] || env["LELU_ENGINE_URL"];
  if (!engineUrl) return fail("--report needs the engine to send to: pass --engine-url <url> or set LELU_ENGINE_URL");
  const allowInsecure = (flags["allow-insecure-engine"] ?? env["LELU_ALLOW_INSECURE_ENGINE"]) === "true";
  const badUrl = engineUrlError(engineUrl, source) ?? insecureEngineError(engineUrl, source, allowInsecure);
  if (badUrl) return fail(badUrl);
  if (isHostedCloud(engineUrl)) return fail("The hosted cloud doesn't take inventory reports. Point --engine-url at an engine you host.");
  const timeoutMs = Number(flags["timeout"] ?? 10_000);
  if (!Number.isInteger(timeoutMs) || timeoutMs < 1) return fail("--timeout must be a positive integer (milliseconds)");

  const apiKey = flags["api-key"] || env["LELU_API_KEY"];
  let status: number;
  let body: Awaited<ReturnType<typeof readEngineBody>>;
  try {
    const res = await fetch(`${engineUrl.replace(/\/+$/, "")}/v1/nhi/inventory`, {
      method: "POST",
      headers: { "Content-Type": "application/json", ...(apiKey ? { Authorization: `Bearer ${apiKey}` } : {}) },
      body: JSON.stringify(report),
      // The engine never redirects. Following one could hand the inventory to
      // another server and take its answer as the engine's.
      redirect: "manual",
      signal: AbortSignal.timeout(timeoutMs),
    });
    status = res.status;
    body = await readEngineBody(res);
  } catch (err) {
    const timedOut = err instanceof Error && err.name === "TimeoutError";
    return fail(`Nothing was recorded: the engine ${timedOut ? `did not answer within ${timeoutMs} ms` : "could not be reached"}.`);
  }
  if (status >= 300 && status < 400) return fail(`Nothing was recorded: the engine URL redirects (HTTP ${status}), and a report is never sent on to another address. Point --engine-url at the engine itself.`);
  if (status === 401 || status === 403) return fail(`The engine refused the report (HTTP ${status}). It takes the engine's admin key: pass --api-key or set LELU_API_KEY.`);
  if (status === 404 || status === 405) return fail(`This engine doesn't take inventory reports (HTTP ${status}). It may be older than this lelu-mcp.`);
  const said = body.ok && typeof body.json["error"] === "string" ? `: ${printable(body.json["error"])}` : "";
  if (status !== 200 || !body.ok) return fail(`The engine did not record the report (HTTP ${status})${said}`);

  const n = (field: string) => (body.ok ? Number(body.json[field] ?? 0) : 0);
  log(`Reported ${report.host} to the engine: ${n("enforced")} enforced, ${n("unenforced")} unenforced, ${n("removed")} no longer there.`);
  const open = report.tools.filter((t) => t.coverage === "none" || t.coverage === "hook_shadow");
  for (const t of open) {
    const agent = AGENT_NAMES[t.agent as keyof typeof AGENT_NAMES];
    log(`  unenforced  ${agent}: ${t.kind === "skill" ? "Skill" : "MCP server"} "${t.name}" in ${t.source}${t.coverage === "hook_shadow" ? " (hook in shadow mode)" : ""}`);
  }
  if (unreadable.length > 0) {
    log(`Could not read, so earlier entries were kept: ${unreadable.map(printable).join(", ")}`);
  }
  return 0;
}
