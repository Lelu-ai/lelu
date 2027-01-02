import { afterEach, beforeEach, describe, expect, it } from "vitest";
import * as fs from "node:fs";
import * as http from "node:http";
import type { AddressInfo } from "node:net";
import * as os from "node:os";
import * as path from "node:path";
import { buildReport, reportOptionError, runReport, type InventoryReport } from "./report.js";
import { withLeluHook } from "./setup.js";

let root: string;
let home: string;
let cwd: string;
beforeEach(() => {
  root = fs.mkdtempSync(path.join(os.tmpdir(), "lelu-report-"));
  home = path.join(root, "home");
  cwd = path.join(home, "project");
  fs.mkdirSync(cwd, { recursive: true });
});
afterEach(() => fs.rmSync(root, { recursive: true, force: true }));

function write(file: string, content: unknown): void {
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, typeof content === "string" ? content : JSON.stringify(content));
}
const where = (over = {}) => ({ home, cwd, env: {}, platform: "linux" as const, ...over });
const build = (over = {}) => buildReport("laptop", where(over)).report;
const npx = (...args: string[]) => ({ command: "npx", args });
const proxied = npx("-y", "lelu-mcp", "proxy", "--", "npx", "-y", "@playwright/mcp@1.0.0", "--port", "1");
const cursor = (mcpServers: Record<string, unknown>, dir = home) => write(path.join(dir, ".cursor", "mcp.json"), { mcpServers });
const coverage = (r: InventoryReport) => Object.fromEntries(r.tools.map((t) => [t.name, t.coverage]));
const mode = (m: string) => write(path.join(home, ".lelu", "claude-plugin", "mode"), m);
const userHook = () => write(path.join(home, ".claude", "settings.json"), withLeluHook({}, "/x/lelu-hook.sh"));

describe("what is reported", () => {
  it("has each server and Skill of the user and the project, and what checks it", () => {
    cursor({ db: proxied });
    cursor({ db: npx("srv") }, cwd);
    write(path.join(home, ".claude.json"), { mcpServers: { gh: { url: "https://api.example.com/mcp/" } }, projects: { [cwd]: { mcpServers: { local: npx("srv") } } } });
    write(path.join(home, ".claude", "skills", "deploy", "SKILL.md"), "Deploy it.");
    write(path.join(cwd, ".claude", "skills", "release", "SKILL.md"), "Release it.");

    const report = build();
    expect(report).toMatchObject({ host: "laptop", project: "~/project", complete: true });
    expect(report.tools).toEqual([
      { agent: "claude-code", kind: "mcp_server", name: "gh", source: "~/.claude.json", in_project: false, launch: "https://api.example.com", coverage: "none" },
      { agent: "claude-code", kind: "mcp_server", name: "local", source: "~/.claude.json (~/project)", in_project: false, launch: "npx srv", coverage: "none" },
      { agent: "claude-code", kind: "skill", name: "deploy", source: "~/.claude/skills/deploy/SKILL.md", in_project: false, coverage: "none" },
      { agent: "claude-code", kind: "skill", name: "release", source: "~/project/.claude/skills/release/SKILL.md", in_project: true, coverage: "none" },
      { agent: "cursor", kind: "mcp_server", name: "db", source: "~/.cursor/mcp.json", in_project: false, launch: "npx @playwright/mcp", coverage: "proxy" },
      { agent: "cursor", kind: "mcp_server", name: "db", source: "~/project/.cursor/mcp.json", in_project: true, launch: "npx srv", coverage: "none" },
    ]);
  });

  it("counts the hook as enforcing only when it blocks", () => {
    userHook();
    write(path.join(home, ".claude.json"), { mcpServers: { gh: npx("srv") } });
    write(path.join(home, ".claude", "skills", "deploy", "SKILL.md"), "x");
    expect(coverage(build())).toEqual({ gh: "hook_shadow", deploy: "hook_shadow" });
    mode("enforce");
    expect(coverage(build())).toEqual({ gh: "hook", deploy: "hook" });
  });

  it("does not count a hook that is off, or only on in this project, for tools used elsewhere", () => {
    mode("enforce");
    const other = path.join(home, "other");
    write(path.join(home, ".claude.json"), { mcpServers: { gh: npx("srv") }, projects: { [other]: { mcpServers: { theirs: npx("srv") } } } });
    write(path.join(home, ".claude", "skills", "deploy", "SKILL.md"), "x");
    write(path.join(cwd, ".claude", "skills", "release", "SKILL.md"), "x");
    write(path.join(cwd, ".claude", "settings.json"), withLeluHook({}, "/x/lelu-hook.sh"));
    expect(coverage(build())).toEqual({ gh: "none", theirs: "none", deploy: "none", release: "hook" });

    fs.rmSync(path.join(cwd, ".claude", "settings.json"));
    userHook();
    write(path.join(other, ".claude", "settings.json"), { disableAllHooks: true });
    expect(coverage(build())).toEqual({ gh: "hook", theirs: "none", deploy: "hook", release: "hook" });
  });

  it("says when a config could not be read", () => {
    write(path.join(home, ".cursor", "mcp.json"), "{ nope");
    expect(build().complete).toBe(false);
  });

  it("makes odd names safe to send", () => {
    cursor({ ["a\u001b[2J" + "x".repeat(300)]: npx("srv"), " ": npx("srv") });
    const names = build().tools.map((t) => t.name);
    expect(names[0]).toHaveLength(255);
    expect(names[0]).not.toMatch(/\p{Cc}/u);
    expect(names[1]).toBe("(unnamed)");
  });

  it("holds no argument, environment value, header, URL path or Skill text", () => {
    const S = "s3cr3tV4lue9xQ7mZ2kL8";
    cursor({
      env: { ...npx("srv"), env: { TOKEN: S } },
      flag: npx("srv", "--access-token", S),
      inline: npx("srv", `--github-token=${S}`),
      docker: { command: "docker", args: ["run", `-eAPI_KEY=${S}`, "img"] },
      positional: npx("srv", `Server=db;Password=${S}`),
      path: { url: `https://mcp.example.test/s/${S}/mcp?k=${S}`, headers: { Authorization: `Bearer ${S}` } },
      userinfo: { url: `https://u:${S}@mcp.example.test/` },
      shell: { command: "sh", args: ["-c", `srv --db=1 postgres://u:${S}@db/x`] },
      line: { command: `curl -H "Authorization: Bearer ${S}" https://h.test` },
      proxied: npx("lelu-mcp", "proxy", "--", "npx", "srv", "--key", S),
      remote: npx("lelu-mcp", "proxy", "--url", `https://x.test/${S}`, "--header", `Authorization: ${S}`),
    });
    write(path.join(home, ".claude", "skills", "deploy", "SKILL.md"), S);
    const report = build();
    expect(report.tools).toHaveLength(12);
    expect(JSON.stringify(report)).not.toContain(S);
  });
});

describe("sending it", () => {
  let server: http.Server;
  let url: string;
  let seen: { auth?: string; path?: string; body?: string };
  let answer: { status: number; body: string };
  beforeEach(async () => {
    seen = {};
    answer = { status: 200, body: JSON.stringify({ host: "laptop", enforced: 1, unenforced: 1, removed: 3 }) };
    server = http.createServer((req, res) => {
      let body = "";
      req.on("data", (d) => (body += d));
      req.on("end", () => {
        seen = { auth: req.headers.authorization, path: `${req.method} ${req.url}`, body };
        res.writeHead(answer.status, { "content-type": "application/json" }).end(answer.body);
      });
    });
    await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
    url = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
    cursor({ db: proxied, gh: npx("srv") });
  });
  afterEach(() => new Promise((r) => server.close(r)));

  async function run(flags: Record<string, string>, env = {}) {
    const lines: string[] = [];
    const code = await runReport({ report: "true", ...flags }, { ...where({ env }), hostname: "laptop", log: (s) => lines.push(s), error: (s) => lines.push(s) });
    return { code, text: lines.join("\n") };
  }

  it("posts the report with the key and lists what is unenforced", async () => {
    const { code, text } = await run({ "engine-url": `${url}/`, "api-key": "admin" });
    expect(code).toBe(0);
    expect(seen).toMatchObject({ auth: "Bearer admin", path: "POST /v1/nhi/inventory" });
    expect(JSON.parse(seen.body!)).toEqual(build());
    expect(text).toContain("1 enforced, 1 unenforced, 3 no longer there");
    expect(text).toContain('Cursor: MCP server "gh" in ~/.cursor/mcp.json');
    expect(text).not.toContain('"db"');
  });

  it("takes the engine, key and host name from the environment and --host", async () => {
    expect((await run({ host: "ci-7" }, { LELU_ENGINE_URL: url, LELU_API_KEY: "k" })).code).toBe(0);
    expect(seen.auth).toBe("Bearer k");
    expect(JSON.parse(seen.body!).host).toBe("ci-7");
  });

  it("sends nothing with --dry-run", async () => {
    const { code, text } = await run({ "engine-url": url, "dry-run": "true" });
    expect(code).toBe(0);
    expect(JSON.parse(text)).toEqual(build());
    expect(seen.path).toBeUndefined();
  });

  it.each([
    [403, "{}", "admin key"],
    [405, "Method Not Allowed", "older"],
    [400, '{"error":"invalid inventory report: x"}', "invalid inventory report: x"],
    [200, "<html>", "did not record"],
  ])("fails on HTTP %i", async (status, body, message) => {
    answer = { status, body };
    const { code, text } = await run({ "engine-url": url });
    expect(code).toBe(1);
    expect(text).toContain(message);
  });

  it.each([301, 302, 307, 308])("does not follow an HTTP %i redirect or take its target's answer", async (status) => {
    const redirector = http.createServer((req, res) => {
      req.resume();
      res.writeHead(status, { location: `${url}/v1/nhi/inventory` }).end();
    });
    await new Promise<void>((r) => redirector.listen(0, "127.0.0.1", r));
    try {
      const { code, text } = await run({ "engine-url": `http://127.0.0.1:${(redirector.address() as AddressInfo).port}`, "api-key": "admin" });
      expect(code).toBe(1);
      expect(text).toContain(`redirects (HTTP ${status})`);
      expect(seen.path).toBeUndefined();
    } finally {
      redirector.closeAllConnections();
      await new Promise((r) => redirector.close(r));
    }
  });

  it("refuses to send without an engine, over plain http to a public host, or to the hosted cloud", async () => {
    expect((await run({})).text).toContain("--engine-url");
    expect((await run({ "engine-url": "http://engine.example.com" })).text).toContain("https://");
    expect((await run({ "engine-url": "https://lelu-ai.com" })).text).toContain("hosted cloud");
    expect((await run({ "engine-url": "http://127.0.0.1:1" })).text).toContain("could not be reached");
  });
});

it("says which options don't go together", () => {
  expect(reportOptionError({ json: "true" })).toBeUndefined();
  expect(reportOptionError({ report: "true", "engine-url": "http://x" })).toBeUndefined();
  expect(reportOptionError({ "engine-url": "http://x" })).toContain("only applies with --report");
  expect(reportOptionError({ report: "true", html: "true" })).toContain("--dry-run");
});
