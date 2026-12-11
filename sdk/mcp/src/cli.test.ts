import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { execSync, spawn } from "node:child_process";
import * as fs from "node:fs";
import * as http from "node:http";
import * as os from "node:os";
import * as path from "node:path";
import { fileURLToPath } from "node:url";

// Runs the real CLI entry point (through vite-node, so no build is needed).
const pkgDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const viteNode = path.join(pkgDir, "node_modules", ".bin", process.platform === "win32" ? "vite-node.cmd" : "vite-node");

function runCli(args: string[], env: Record<string, string>, cwd = pkgDir) {
  return new Promise<{ code: number | null; stdout: string; stderr: string }>((resolve) => {
    const base = { ...process.env };
    delete base["LELU_ENGINE_URL"];
    delete base["LELU_API_KEY"];
    const child = spawn(viteNode, ["--root", pkgDir, path.join(pkgDir, "src", "cli.ts"), ...args], {
      cwd,
      env: { ...base, ...env },
      stdio: ["pipe", "pipe", "pipe"],
    });
    child.stdin.end(); // a stdio server that did start exits on end of input
    let stdout = "";
    let stderr = "";
    child.stdout.on("data", (c: Buffer) => { stdout += c; });
    child.stderr.on("data", (c: Buffer) => { stderr += c; });
    child.on("close", (code) => resolve({ code, stdout, stderr }));
  });
}

let dir: string;
beforeEach(() => { dir = fs.mkdtempSync(path.join(os.tmpdir(), "lelu-mcp-cli-")); });
afterEach(() => fs.rmSync(dir, { recursive: true, force: true }));

describe("lelu-mcp start", () => {
  it("exits with the reason when the local engine can't start, instead of using another engine", async () => {
    const res = await runCli(["start"], {
      LELU_HOME: dir,
      LELU_ENGINE_BINARY: path.join(dir, "missing-engine"),
    });
    expect(res.code).toBe(1);
    expect(res.stderr).toMatch(/Could not start a local engine: LELU_ENGINE_BINARY points to a missing file/);
    expect(res.stderr).toMatch(/--engine-url/);
    expect(res.stderr).not.toMatch(/Using the engine already running/);
    expect(res.stderr).not.toMatch(/Starting MCP server/);
  }, 60_000);

  it("does not fall back to an engine that happens to answer on localhost:8082", async () => {
    let hits = 0;
    const server = http.createServer((_req, res) => {
      hits++;
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end('{"status":"ok"}');
    });
    const listening = await new Promise<boolean>((resolve) => {
      server.once("error", () => resolve(false));
      server.listen(8082, "::", () => resolve(true)); // dual-stack: answers 127.0.0.1 and ::1
    });
    if (!listening) return; // port taken on this machine; the test above still covers the exit
    try {
      const res = await runCli(["start"], {
        LELU_HOME: dir,
        LELU_ENGINE_BINARY: path.join(dir, "missing-engine"),
      });
      expect(res.code).toBe(1);
      expect(res.stderr).not.toMatch(/Starting MCP server/);
      expect(hits).toBe(0);
    } finally {
      server.closeAllConnections();
      await new Promise((r) => server.close(r));
    }
  }, 60_000);
});

describe("lelu-mcp start with the local engine", () => {
  // A stand-in engine binary: answers /healthz on LISTEN_ADDR like the real one.
  function fakeEngineBinary(): string {
    const bin = path.join(dir, "fake-engine");
    fs.writeFileSync(
      bin,
      `#!${process.execPath}\n` +
        `const [host, port] = process.env.LISTEN_ADDR.split(":");\n` +
        `require("http").createServer((req, res) => {\n` +
        `  res.writeHead(200, { "Content-Type": "application/json" });\n` +
        `  res.end(JSON.stringify({ status: "ok", version: "test" }));\n` +
        `}).listen(Number(port), host);\n`,
      { mode: 0o755 },
    );
    return bin;
  }

  it("uses the local engine's key, not LELU_API_KEY, and says so once without the key", async () => {
    const res = await runCli(["start"], {
      LELU_HOME: dir,
      LELU_ENGINE_BINARY: fakeEngineBinary(),
      LELU_API_KEY: "lelu_sk_from_dashboard_env_WXYZ",
    });
    expect(res.stderr).toMatch(/Starting MCP server/);
    const notices = res.stderr.split("\n").filter((l) => l.includes("LELU_API_KEY is set but ignored"));
    expect(notices).toHaveLength(1);
    expect(res.stderr).not.toContain("lelu_sk_from_dashboard_env");
    expect(res.stderr).not.toContain("WXYZ");
    // The key line shows the end of the key in use: the generated local key.
    const localKey = fs.readFileSync(path.join(dir, "engine.key"), "utf8").trim();
    expect(res.stderr).toContain(`API key    : ***${localKey.slice(-4)}`);
  }, 60_000);
});

describe("lelu-mcp --audit-file", () => {
  // A stand-in engine that reports `version` and records the audit setting it
  // was started with, and its pid, in LELU_HOME.
  function recordingEngineBinary(version: string): string {
    const bin = path.join(dir, `engine-${version}`);
    fs.writeFileSync(
      bin,
      `#!${process.execPath}\n` +
        `const fs = require("fs"), path = require("path");\n` +
        `fs.writeFileSync(path.join(process.env.LELU_HOME, "seen.json"), JSON.stringify({\n` +
        `  auditLogPath: process.env.LELU_AUDIT_LOG_PATH ?? null, pid: process.pid }));\n` +
        `const [host, port] = process.env.LISTEN_ADDR.split(":");\n` +
        `require("http").createServer((req, res) => {\n` +
        `  res.writeHead(200, { "Content-Type": "application/json" });\n` +
        `  res.end(JSON.stringify({ status: "ok", version: ${JSON.stringify(version)} }));\n` +
        `}).listen(Number(port), host);\n`,
      { mode: 0o755 },
    );
    return bin;
  }
  const seen = () => JSON.parse(fs.readFileSync(path.join(dir, "seen.json"), "utf8")) as { auditLogPath: string | null; pid: number };
  const alive = (pid: number) => { try { process.kill(pid, 0); return true; } catch { return false; } };

  it("passes the file to the engine as an absolute path, resolved against the current directory", async () => {
    const cwd = fs.mkdtempSync(path.join(os.tmpdir(), "lelu-mcp-cwd-"));
    try {
      const res = await runCli(["start", "--audit-file", "logs/audit.jsonl"], {
        LELU_HOME: dir,
        LELU_ENGINE_BINARY: recordingEngineBinary("0.4.4"),
      }, cwd);
      expect(res.code).toBe(0);
      // The engine gets an absolute path under the directory lelu-mcp ran in.
      const got = seen().auditLogPath!;
      expect(path.isAbsolute(got)).toBe(true);
      expect(path.relative(fs.realpathSync(cwd), got)).toBe(path.join("logs", "audit.jsonl"));
      expect(res.stderr).toContain(`Audit log     : ${got}`);
    } finally {
      fs.rmSync(cwd, { recursive: true, force: true });
    }
  }, 60_000);

  // What an MCP host's JSON config passes: "~" as written, and a working
  // directory that is not the user's.
  it("expands a leading ~ in the flag and in the variable to the home directory", async () => {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), "lelu-mcp-home-"));
    const cwd = fs.mkdtempSync(path.join(os.tmpdir(), "lelu-mcp-cwd-"));
    try {
      const env = { LELU_HOME: dir, LELU_ENGINE_BINARY: recordingEngineBinary("0.4.4"), HOME: home, USERPROFILE: home };
      const flag = await runCli(["start", "--audit-file", "~/.lelu/audit.jsonl"], env, cwd);
      expect(flag.code).toBe(0);
      expect(seen().auditLogPath).toBe(path.join(home, ".lelu", "audit.jsonl"));

      const variable = await runCli(["start"], { ...env, LELU_AUDIT_LOG_PATH: "~/from-env.jsonl" }, cwd);
      expect(variable.code).toBe(0);
      expect(seen().auditLogPath).toBe(path.join(home, "from-env.jsonl"));
    } finally {
      fs.rmSync(home, { recursive: true, force: true });
      fs.rmSync(cwd, { recursive: true, force: true });
    }
  }, 120_000);

  it("the flag wins over LELU_AUDIT_LOG_PATH, and the variable alone also works", async () => {
    const env = { LELU_HOME: dir, LELU_ENGINE_BINARY: recordingEngineBinary("dev"), LELU_AUDIT_LOG_PATH: path.join(dir, "from-env.jsonl") };
    const both = await runCli(["start", `--audit-file=${path.join(dir, "from-flag.jsonl")}`], env);
    expect(both.code).toBe(0);
    expect(seen().auditLogPath).toBe(path.join(dir, "from-flag.jsonl"));

    const envOnly = await runCli(["start"], env);
    expect(envOnly.code).toBe(0);
    expect(seen().auditLogPath).toBe(path.join(dir, "from-env.jsonl"));
  }, 120_000);

  it("sets nothing when the flag and the variable are absent", async () => {
    const res = await runCli(["start"], { LELU_HOME: dir, LELU_ENGINE_BINARY: recordingEngineBinary("0.4.4") });
    expect(res.code).toBe(0);
    expect(seen().auditLogPath).toBeNull();
    expect(res.stderr).not.toContain("Audit log");
  }, 60_000);

  it("exits, and stops the engine, when the engine is too old to know the setting", async () => {
    for (const args of [["start", "--audit-file", path.join(dir, "a.jsonl")], ["start"]]) {
      const res = await runCli(args, {
        LELU_HOME: dir,
        LELU_ENGINE_BINARY: recordingEngineBinary("0.4.3"),
        ...(args.length === 1 ? { LELU_AUDIT_LOG_PATH: path.join(dir, "a.jsonl") } : {}),
      });
      expect(res.code).toBe(1);
      expect(res.stderr).toMatch(/Could not start a local engine: The engine does not support --audit-file/);
      expect(res.stderr).toContain("reports version 0.4.3");
      expect(res.stderr).toContain("needs engine 0.4.4 or newer");
      expect(res.stderr).not.toMatch(/Starting MCP server/);
      expect(alive(seen().pid)).toBe(false);
      expect(fs.existsSync(path.join(dir, "engine.json"))).toBe(false);
    }
  }, 120_000);

  it("is an error when no local engine is started, before anything else happens", async () => {
    const cases: Array<[string[], Record<string, string>, RegExp]> = [
      [["start", "--audit-file", "a.jsonl", "--engine-url", "http://127.0.0.1:9"], {}, /--engine-url tells it not to start one/],
      [["start", "--audit-file", "a.jsonl"], { LELU_ENGINE_URL: "http://127.0.0.1:9" }, /LELU_ENGINE_URL tells it not to start one/],
      [["start", "--audit-file", "a.jsonl", "--no-local"], {}, /--no-local tells it not to start one/],
      [["proxy", "--audit-file", "a.jsonl", "--engine-url", "http://127.0.0.1:9", "--url", "https://mcp.example.com/mcp"], {}, /--engine-url tells it not to start one/],
    ];
    for (const [args, env, message] of cases) {
      const res = await runCli(args, { LELU_HOME: dir, ...env });
      expect(res.code).toBe(1);
      expect(res.stderr).toMatch(message);
      expect(res.stderr).toContain("Set LELU_AUDIT_LOG_PATH on the engine you run instead");
      expect(res.stderr).not.toMatch(/Starting/);
      expect(fs.readdirSync(dir)).toEqual([]);
    }
  }, 120_000);

  it("needs a value", async () => {
    const res = await runCli(["start", "--audit-file"], { LELU_HOME: dir, LELU_ENGINE_BINARY: path.join(dir, "missing-engine") });
    expect(res.code).toBe(1);
    expect(res.stderr).toMatch(/--audit-file needs a file path/);
    expect(res.stderr).not.toMatch(/Could not start a local engine/);
  }, 60_000);
});

describe("lelu-mcp shutdown waits for the engine's last audit events", () => {
  const EVENTS = 2000;
  // Like the real engine: on SIGTERM it drains its audit buffer to stdout,
  // here over about half a second, and only then exits.
  function drainingEngineBinary(): string {
    const bin = path.join(dir, "draining-engine");
    fs.writeFileSync(
      bin,
      `#!${process.execPath}\n` +
        `const [host, port] = process.env.LISTEN_ADDR.split(":");\n` +
        `const srv = require("http").createServer((req, res) => {\n` +
        `  res.writeHead(200, { "Content-Type": "application/json" });\n` +
        `  res.end(JSON.stringify({ status: "ok", version: "test" }));\n` +
        `}).listen(Number(port), host);\n` +
        `process.on("SIGINT", () => {});\n` +
        `process.on("SIGTERM", () => {\n` +
        `  srv.close();\n` +
        `  let i = 0;\n` +
        `  const step = () => {\n` +
        `    for (let n = 0; n < 200 && i < ${EVENTS}; n++, i++) process.stdout.write(JSON.stringify({ seq: i + 1 }) + "\\n");\n` +
        `    if (i < ${EVENTS}) setTimeout(step, 50);\n` +
        `    // Exit only once the last write has left the process: writes to a\n` +
        `    // pipe are asynchronous, and exiting straight after one drops it.\n` +
        `    else process.stdout.write("", () => process.exit(0));\n` +
        `  };\n` +
        `  setTimeout(step, 50);\n` +
        `});\n`,
      { mode: 0o755 },
    );
    return bin;
  }

  function relayedSeqs(stderr: string): number[] {
    return stderr.split("\n")
      .filter((l) => l.startsWith("[engine] {"))
      .map((l) => (JSON.parse(l.slice("[engine] ".length)) as { seq: number }).seq);
  }

  it("relays every event when the client closes stdin", async () => {
    const res = await runCli(["start"], { LELU_HOME: dir, LELU_ENGINE_BINARY: drainingEngineBinary() });
    expect(res.code).toBe(0);
    const seqs = relayedSeqs(res.stderr);
    expect(seqs).toHaveLength(EVENTS);
    expect(seqs[EVENTS - 1]).toBe(EVENTS);
  }, 60_000);

  it("relays every event when lelu-mcp gets SIGTERM", async () => {
    const base = { ...process.env };
    delete base["LELU_ENGINE_URL"];
    delete base["LELU_API_KEY"];
    const child = spawn(viteNode, ["--root", pkgDir, path.join(pkgDir, "src", "cli.ts"), "start"], {
      cwd: pkgDir,
      env: { ...base, LELU_HOME: dir, LELU_ENGINE_BINARY: drainingEngineBinary() },
      stdio: ["pipe", "pipe", "pipe"],
    });
    let stderr = "";
    const closed = new Promise<number | null>((resolve) => child.on("close", (code) => resolve(code)));
    await new Promise<void>((resolve) => {
      child.stderr.on("data", (c: Buffer) => {
        stderr += c;
        if (stderr.includes("Listening on stdio")) resolve();
      });
    });
    // Signal the CLI process itself, not the vite-node wrapper.
    const runtime = JSON.parse(fs.readFileSync(path.join(dir, "engine.json"), "utf8")) as { pid: number };
    expect(runtime.pid).toBeGreaterThan(0);
    const cliPid = Number(execSync(`ps -o ppid= -p ${runtime.pid}`).toString().trim());
    process.kill(cliPid, "SIGTERM");
    const code = await closed;
    expect(code).toBe(143);
    const seqs = relayedSeqs(stderr);
    expect(seqs).toHaveLength(EVENTS);
    expect(seqs[EVENTS - 1]).toBe(EVENTS);
  }, 60_000);
});

describe("lelu-mcp proxy --url", () => {
  const noEngine = () => ({ LELU_HOME: dir, LELU_ENGINE_BINARY: path.join(dir, "missing-engine") });

  it("refuses plain http to a host that isn't loopback, before starting an engine", async () => {
    const res = await runCli(["proxy", "--url", "http://mcp.example.com/mcp"], noEngine());
    expect(res.code).toBe(1);
    expect(res.stderr).toMatch(/--url must use https:\/\/.*--allow-insecure-http/);
    expect(res.stderr).not.toMatch(/Could not start a local engine/);
  }, 60_000);

  // (vite-node swallows a "--" on its command line, so only the "neither" case
  // can be run from here.)
  it("needs exactly one of --url and -- <command>", async () => {
    const res = await runCli(["proxy", "--server-name", "x"], noEngine());
    expect(res.code).toBe(1);
    expect(res.stderr).toMatch(/Give exactly one of --url and "-- <command>"/);
  }, 60_000);
});

describe("lelu-mcp add", () => {
  it("--cursor prints the stdio config with the coding-agent preset and says where it goes", async () => {
    const res = await runCli(["add", "--cursor"], {}, dir);
    expect(res.code).toBe(0);
    expect(JSON.parse(res.stdout)).toEqual({
      mcpServers: {
        lelu: { command: "npx", args: ["-y", "lelu-mcp", "start", "--transport", "stdio", "--preset", "coding-agent"] },
      },
    });
    expect(res.stderr).toMatch(/\.cursor\/mcp\.json/);
    expect(fs.existsSync(path.join(dir, ".cursor"))).toBe(false);
  }, 60_000);

  it("--open-code --write creates ./opencode.json", async () => {
    const res = await runCli(["add", "--open-code", "--write"], {}, dir);
    expect(res.code).toBe(0);
    const written = JSON.parse(fs.readFileSync(path.join(dir, "opencode.json"), "utf8"));
    expect(written.mcp.servers.lelu.command).toContain("coding-agent");
  }, 60_000);

  it("exits 1 on a bad --mode", async () => {
    const res = await runCli(["add", "--cursor", "--mode", "http"], {}, dir);
    expect(res.code).toBe(1);
    expect(res.stderr).toMatch(/--mode must be 'stdio' or 'sse'/);
  }, 60_000);
});
