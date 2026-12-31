// Runs the starter policies this build writes in real engine releases, and
// checks what they decide. Run before publishing (release-please.yml), after
// `npm run build`:
//
//   node scripts/check-starter-policy.mjs [version ...]
//
// With no versions it uses the oldest engine the starter policy supports
// (STARTER_POLICY_MIN_ENGINE_VERSION), the one lelu-mcp runs by default
// (ENGINE_VERSION) and the newest release. It needs the
// network: lelu-mcp downloads each engine. LELU_ENGINE_BINARY, when set, is
// checked instead of any release.
import { spawn } from "node:child_process";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import { fileURLToPath } from "node:url";

const pkg = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const cli = path.join(pkg, "dist", "cli.js");
const source = fs.readFileSync(path.join(pkg, "src", "local-engine.ts"), "utf8");
const minimum = /STARTER_POLICY_MIN_ENGINE_VERSION = "([^"]+)"/.exec(source)?.[1];
if (!minimum) throw new Error("STARTER_POLICY_MIN_ENGINE_VERSION not found in src/local-engine.ts");

// The starter column of the shared table, plus calls only `when:` tells apart.
const table = JSON.parse(fs.readFileSync(path.join(pkg, "..", "..", "config", "default-decisions.json"), "utf8"));
const argumentCases = [
  { action: "read_file", args: { path: "/app/README.md" }, want: "allow" },
  { action: "read_file", args: { path: "/app/.env" }, want: "human_review" },
];
// GitHub's MCP tools: commits and new repositories wait for a person, and
// reading issues, pull requests and releases does not.
const githubCases = [
  ...["create_or_update_file", "create_repository", "create_gist", "create_release", "gist:create", "push_files", "merge_pull_request"]
    .map((action) => ({ action, want: "human_review" })),
  ...["create_branch", "create_pull_request", "create_file", "create_directory", "issue_read", "pull_request_read",
    "list_releases", "get_latest_release", "get_release_by_tag", "get_file_contents"]
    .map((action) => ({ action, want: "allow" })),
  ...["delete_file", "issue_write"].map((action) => ({ action, want: "deny" })),
];
const CASES = {
  general: [...table.actions.map((row) => ({ action: row.action, want: row.starter })), ...argumentCases],
  "coding-agent": [...argumentCases, ...githubCases],
};

function decisionOf(body) {
  if (body.requires_human_review) return "human_review";
  if (body.redirect || body.compute) return "compute";
  return body.allowed ? "allow" : "deny";
}

/** Starts `lelu-mcp` on `version` in `home` and returns how many calls were decided wrong. */
async function check(home, version, preset) {
  const env = { ...process.env, LELU_HOME: home };
  for (const k of ["LELU_ENGINE_URL", "LELU_API_KEY", "LELU_POLICY_PATH", "LELU_POLICY_PRESET", "LELU_ENGINE_VERSION"]) delete env[k];
  if (version) env.LELU_ENGINE_VERSION = version;
  const child = spawn(process.execPath, [cli, "start", "--transport", "stdio", "--preset", preset], { env, stdio: ["pipe", "ignore", "pipe"] });
  let log = "";
  child.stderr.on("data", (c) => { log += c; });
  const exited = new Promise((resolve) => child.once("exit", resolve));
  try {
    const runtime = path.join(home, "engine.json");
    for (const end = Date.now() + 300_000; !fs.existsSync(runtime) || !log.includes("Policy        :");) {
      if (child.exitCode !== null || Date.now() > end) throw new Error(`the engine did not start:\n${log}`);
      await new Promise((r) => setTimeout(r, 200));
    }
    const { url } = JSON.parse(fs.readFileSync(runtime, "utf8"));
    const key = fs.readFileSync(path.join(home, "engine.key"), "utf8").trim();
    const running = /Local Lelu engine (\S+) ready/.exec(log)?.[1] ?? "unknown";
    const failures = [];
    if (/Warning: The policy uses "when:" conditions/.test(log)) failures.push("lelu-mcp warns that this engine is too old for the starter policy");
    for (const { action, args, want } of CASES[preset]) {
      const res = await fetch(`${url}/v1/agent/authorize`, {
        method: "POST",
        headers: { Authorization: `Bearer ${key}`, "Content-Type": "application/json" },
        body: JSON.stringify({ actor: "release-check", action, confidence: table.confidence, ...(args ? { args } : {}) }),
      });
      const body = await res.json();
      const got = res.ok ? decisionOf(body) : `HTTP ${res.status}`;
      if (got !== want) failures.push(`${action}${args ? ` ${JSON.stringify(args)}` : ""}: got ${got}, want ${want} (${body.reason ?? body.error})`);
    }
    console.log(`${failures.length ? "FAIL" : "PASS"}  engine ${running}, ${preset} policy (${CASES[preset].length} calls)`);
    for (const f of failures) console.error(`      ${f}`);
    return failures.length;
  } finally {
    child.stdin.end();
    await exited;
  }
}

// "" is lelu-mcp's own default.
const requested = process.argv.slice(2);
const versions = process.env.LELU_ENGINE_BINARY ? [""] : requested.length ? requested : [minimum, "", "latest"];
let failed = 0;
for (const version of versions) {
  // One home for both presets, so the engine is downloaded once.
  const home = fs.mkdtempSync(path.join(os.tmpdir(), "lelu-starter-"));
  try {
    for (const preset of Object.keys(CASES)) failed += await check(home, version, preset);
  } finally {
    fs.rmSync(home, { recursive: true, force: true });
  }
}
process.exit(failed ? 1 : 0);
