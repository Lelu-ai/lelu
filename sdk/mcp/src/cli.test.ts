import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { execSync, spawn } from "node:child_process";
import * as fs from "node:fs";
import * as http from "node:http";
import * as net from "node:net";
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

describe("lelu-mcp start keeps the engine's public keys", () => {
  // Answers /healthz, and /.well-known/jwks.json with `jwks`.
  function engineWithJwks(jwks: string): string {
    const bin = path.join(dir, "jwks-engine");
    fs.writeFileSync(
      bin,
      `#!${process.execPath}\n` +
        `const [host, port] = process.env.LISTEN_ADDR.split(":");\n` +
        `require("http").createServer((req, res) => {\n` +
        `  res.writeHead(200, { "Content-Type": "application/json" });\n` +
        `  res.end(req.url === "/.well-known/jwks.json" ? ${JSON.stringify(jwks)} : JSON.stringify({ status: "ok", version: "test" }));\n` +
        `}).listen(Number(port), host);\n`,
      { mode: 0o755 },
    );
    return bin;
  }

  it("saves jwks.json, which outlives the engine", async () => {
    const keys = { keys: [{ kty: "RSA", kid: "k1", n: "AQAB", e: "AQAB" }] };
    const res = await runCli(["start"], { LELU_HOME: dir, LELU_ENGINE_BINARY: engineWithJwks(JSON.stringify(keys)) });
    expect(res.stderr).toContain(`Public keys   : ${path.join(dir, "jwks.json")}`);
    expect(fs.existsSync(path.join(dir, "engine.json"))).toBe(false);
    expect(JSON.parse(fs.readFileSync(path.join(dir, "jwks.json"), "utf8"))).toEqual(keys);
  }, 60_000);

  it("keeps the earlier copy, and still starts, when the engine publishes no keys", async () => {
    fs.writeFileSync(path.join(dir, "jwks.json"), "earlier");
    const res = await runCli(["start"], { LELU_HOME: dir, LELU_ENGINE_BINARY: engineWithJwks('{"keys":[]}') });
    expect(res.stderr).toMatch(/Could not save the engine's public keys/);
    expect(res.stderr).toMatch(/Starting MCP server/);
    expect(fs.readFileSync(path.join(dir, "jwks.json"), "utf8")).toBe("earlier");
  }, 60_000);
});

// ─── A client talking to a running CLI ───────────────────────────────────────

/** Starts the CLI and speaks MCP to it over stdio. */
function startSession(env: Record<string, string>, args: string[] = []) {
  const base = { ...process.env };
  for (const k of ["LELU_ENGINE_URL", "LELU_API_KEY", "LELU_ENGINE_VERSION", "NO_PROXY", "no_proxy"]) delete base[k];
  // "node vite-node.mjs" directly, so child.pid is the CLI itself and can be killed.
  const child = spawn(process.execPath,
    [path.join(pkgDir, "node_modules", "vite-node", "vite-node.mjs"), "--root", pkgDir, path.join(pkgDir, "src", "cli.ts"), "start", ...args],
    { cwd: dir, env: { ...base, ...env }, stdio: ["pipe", "pipe", "pipe"] });
  let stdout = "";
  let stderr = "";
  child.stdout.on("data", (c: Buffer) => { stdout += c; });
  child.stderr.on("data", (c: Buffer) => { stderr += c; });
  const exited = new Promise<number | null>((resolve) => child.on("exit", (code) => resolve(code)));
  const until = async <T>(what: string, get: () => T | undefined): Promise<T> => {
    for (const end = Date.now() + 25_000; Date.now() < end; await new Promise((r) => setTimeout(r, 25))) {
      const v = get();
      if (v !== undefined) return v;
    }
    throw new Error(`timed out waiting for ${what}\nstderr: ${stderr}`);
  };
  let id = 0;
  const request = async (method: string, params: object) => {
    const mine = ++id;
    child.stdin.write(JSON.stringify({ jsonrpc: "2.0", id: mine, method, params }) + "\n");
    return until(`${method} response`, () => stdout.split("\n").slice(0, -1).map((l) => JSON.parse(l)).find((m) => m.id === mine)?.result);
  };
  return {
    child, exited, until,
    stderr: () => stderr,
    initialize: () => request("initialize", { protocolVersion: "2025-06-18", capabilities: {}, clientInfo: { name: "t", version: "1" } }),
    health: async () => {
      const r = await request("tools/call", { name: "lelu_health", arguments: {} });
      return { isError: r.isError === true, text: r.content[0].text as string };
    },
    enginePid: () => until("engine.json", () => {
      try { return (JSON.parse(fs.readFileSync(path.join(dir, "engine.json"), "utf8")) as { pid: number }).pid; } catch { return undefined; }
    }),
  };
}

/** A stand-in engine. `before` runs first; it answers /healthz after `delayMs`. */
function standInEngine(opts: { delayMs?: number; before?: string } = {}): string {
  const bin = path.join(dir, "stand-in-engine");
  fs.writeFileSync(bin,
    `#!${process.execPath}\n${opts.before ?? ""}\n` +
    `const [host, port] = process.env.LISTEN_ADDR.split(":");\n` +
    `setTimeout(() => require("http").createServer((req, res) => {\n` +
    `  res.writeHead(200, { "Content-Type": "application/json" });\n` +
    `  res.end(JSON.stringify({ status: "ok", version: "test" }));\n` +
    `}).listen(Number(port), host), ${opts.delayMs ?? 0});\n`,
    { mode: 0o755 });
  return bin;
}

const currentPid = () => {
  try { return (JSON.parse(fs.readFileSync(path.join(dir, "engine.json"), "utf8")) as { pid: number }).pid; } catch { return undefined; }
};
const isAlive = (pid: number) => { try { process.kill(pid, 0); return true; } catch { return false; } };

describe("lelu-mcp start answers the client before the engine is ready", () => {
  it("initializes during a stalled download, and fails tool calls without a decision", async () => {
    // A proxy that accepts connections and never answers: GitHub, stalled.
    const stalled = net.createServer(() => {});
    await new Promise<void>((r) => stalled.listen(0, "127.0.0.1", r));
    const proxy = `http://127.0.0.1:${(stalled.address() as net.AddressInfo).port}`;
    const s = startSession({ LELU_HOME: dir, LELU_ENGINE_BINARY: "", HTTPS_PROXY: proxy, HTTP_PROXY: proxy }, ["--timeout", "300"]);
    try {
      expect((await s.initialize()).serverInfo.name).toBe("lelu");
      const call = await s.health();
      expect(call.isError).toBe(true);
      expect(call.text).toMatch(/engine is not ready yet \(getting the engine\)\. No decision was made/);
      // The client leaves: exit at once instead of carrying on with nobody to serve.
      s.child.stdin.end();
      expect(await s.exited).toBe(0);
      expect(s.stderr()).toMatch(/client left before the engine was ready/);
    } finally {
      s.child.kill("SIGKILL");
      stalled.close();
    }
  }, 60_000);

  it("holds a tool call until an engine that is slow to start answers", async () => {
    const s = startSession({ LELU_HOME: dir, LELU_ENGINE_BINARY: standInEngine({ delayMs: 1500 }) });
    try {
      await s.initialize();
      expect(s.stderr()).not.toMatch(/Local Lelu engine .* ready/);
      const call = await s.health();
      expect(call.isError).toBe(false);
      expect(JSON.parse(call.text).healthy).toBe(true);
    } finally {
      s.child.stdin.end();
      await s.exited;
    }
  }, 60_000);

  it("gives a waiting call the reason when the engine can't start, then exits 1", async () => {
    const s = startSession({ LELU_HOME: dir, LELU_ENGINE_BINARY: standInEngine({ before: "setTimeout(() => process.exit(3), 1500); return;" }) });
    await s.initialize();
    const call = await s.health();
    expect(call.isError).toBe(true);
    expect(call.text).toMatch(/exited during startup/);
    expect(await s.exited).toBe(1);
    expect(s.stderr()).toMatch(/Could not start a local engine/);
  }, 60_000);
});

describe("several lelu-mcp processes with one LELU_HOME", () => {
  it("keeps each engine on record, and engine.json on one that is running", async () => {
    const env = { LELU_HOME: dir, LELU_ENGINE_BINARY: standInEngine() };
    const recorded = () => { try { return fs.readdirSync(path.join(dir, "engines")).filter((f) => f.endsWith(".json")); } catch { return []; } };
    const first = startSession(env);
    const firstPid = await first.enginePid();
    const second = startSession(env);
    try {
      await second.until("both engines on record", () => (recorded().length === 2 ? true : undefined));
      await second.until("the second to be current", () => (currentPid() !== firstPid ? true : undefined));
      await second.initialize();
      second.child.stdin.end();
      expect(await second.exited).toBe(0);
      expect(currentPid()).toBe(firstPid);
      expect(recorded()).toEqual([`${firstPid}.json`]);
      await first.initialize();
      first.child.stdin.end();
      expect(await first.exited).toBe(0);
      expect(currentPid()).toBeUndefined();
      expect(recorded()).toEqual([]);
    } finally {
      first.child.kill("SIGKILL");
      second.child.kill("SIGKILL");
    }
  }, 60_000);
});

describe("lelu-mcp approve and deny", () => {
  it("refuse to run without a terminal", async () => {
    for (const verb of ["approve", "deny"]) {
      const res = await runCli([verb, "some-review"], { LELU_HOME: dir });
      expect(res.code).toBe(1);
      expect(res.stderr).toMatch(/for a person to run in their own terminal.*Nothing was answered/);
      expect(res.stdout).toBe("");
    }
  }, 60_000);
});

describe("lelu-mcp start when processes die", () => {
  it("restarts an engine that died, on the same URL", async () => {
    const s = startSession({ LELU_HOME: dir, LELU_ENGINE_BINARY: standInEngine() });
    try {
      await s.initialize();
      expect((await s.health()).isError).toBe(false);
      const before = await s.enginePid();
      process.kill(before, "SIGKILL");
      await s.until("the crash to be noticed", () => (s.stderr().includes("stopped unexpectedly (signal SIGKILL)") ? true : undefined));
      expect((await s.health()).isError).toBe(false);
      const after = await s.enginePid();
      expect(after).not.toBe(before);
      s.child.stdin.end();
      expect(await s.exited).toBe(0);
      expect(isAlive(after)).toBe(false);
    } finally {
      s.child.kill("SIGKILL");
    }
  }, 60_000);

  it("closes the engine's stdin when lelu-mcp is killed, and asks the engine to act on it", async () => {
    const before =
      `if (process.env.LELU_EXIT_ON_STDIN_CLOSE !== "true") process.exit(9);\n` +
      `process.stdin.on("end", () => process.exit(0)).resume();`;
    const s = startSession({ LELU_HOME: dir, LELU_ENGINE_BINARY: standInEngine({ before }) });
    await s.initialize();
    expect((await s.health()).isError).toBe(false);
    const engine = await s.enginePid();
    s.child.kill("SIGKILL");
    await s.until("the engine to exit", () => (isAlive(engine) ? undefined : true));
  }, 60_000);

  it.skipIf(process.platform === "win32")("says why an engine file can't be run, without waiting", async () => {
    const bin = path.join(dir, "not-executable");
    fs.writeFileSync(bin, "x", { mode: 0o644 });
    const res = await runCli(["start"], { LELU_HOME: dir, LELU_ENGINE_BINARY: bin });
    expect(res.code).toBe(1);
    expect(res.stderr).toMatch(/Could not run the Lelu engine at .*EACCES.*chmod \+x/);
    expect(res.stderr).not.toMatch(/did not become healthy/);
  }, 60_000);
});

describe("lelu-mcp start with an empty LELU_HOME", () => {
  it("uses ~/.lelu, and writes no secrets to the current directory", async () => {
    const home = path.join(dir, "home");
    const cwd = path.join(dir, "cwd");
    fs.mkdirSync(home);
    fs.mkdirSync(cwd);
    const res = await runCli(["start"], {
      LELU_HOME: "", LELU_POLICY_PATH: "", HOME: home, USERPROFILE: home, LELU_ENGINE_BINARY: standInEngine(),
    }, cwd);
    expect(res.code).toBe(0);
    expect(fs.readdirSync(cwd)).toEqual([]);
    expect(fs.existsSync(path.join(home, ".lelu", "engine.key"))).toBe(true);
  }, 60_000);
});

describe("lelu-mcp options", () => {
  it("refuses a mistyped option before doing anything", async () => {
    const res = await runCli(["start", "--prest", "coding-agent"], { LELU_HOME: dir });
    expect(res.code).toBe(1);
    expect(res.stderr).toMatch(/Did you mean --preset\?/);
    expect(fs.readdirSync(dir)).toEqual([]);
  }, 60_000);

  it("prints help for start --help and the version for --version", async () => {
    const help = await runCli(["start", "--help"], { LELU_HOME: dir });
    expect(help.code).toBe(0);
    expect(help.stderr).toMatch(/Usage:/);
    expect(fs.readdirSync(dir)).toEqual([]);
    const pkg = JSON.parse(fs.readFileSync(path.join(pkgDir, "package.json"), "utf8")) as { version: string };
    const version = await runCli(["version"], {}); // vite-node keeps "--version" for itself
    expect(version.code).toBe(0);
    expect(version.stdout.trim()).toBe(pkg.version);
  }, 60_000);

  it("refuses an engine URL that isn't one", async () => {
    const res = await runCli(["start"], { LELU_HOME: dir, LELU_ENGINE_URL: "localhost:8082" });
    expect(res.code).toBe(1);
    expect(res.stderr).toMatch(/LELU_ENGINE_URL must be an http/);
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

describe("lelu-mcp gateway", () => {
  const noEngine = () => ({ LELU_HOME: dir, LELU_ENGINE_BINARY: path.join(dir, "missing-engine") });
  const writeConfig = (cfg: unknown) => {
    const file = path.join(dir, "gateway.json");
    fs.writeFileSync(file, JSON.stringify(cfg));
    return file;
  };

  it("needs a config", async () => {
    const res = await runCli(["gateway"], noEngine());
    expect(res.code).toBe(1);
    expect(res.stderr).toMatch(/--config gateway.json/);
  }, 60_000);

  it("refuses a bad config before starting an engine", async () => {
    const file = writeConfig({ servers: { "a__b": { command: "x" } } });
    const res = await runCli(["gateway", "--config", file], noEngine());
    expect(res.code).toBe(1);
    expect(res.stderr).toMatch(/server name/);
    expect(res.stderr).not.toMatch(/Could not start a local engine/);
  }, 60_000);

  it("refuses to listen beyond loopback without client tokens", async () => {
    const file = writeConfig({ servers: { a: { command: "x" } } });
    const res = await runCli(["gateway", "--config", file, "--transport", "http", "--host", "0.0.0.0"], noEngine());
    expect(res.code).toBe(1);
    expect(res.stderr).toMatch(/refusing to listen on 0\.0\.0\.0 without client authentication/);
    expect(res.stderr).not.toMatch(/Could not start a local engine/);
  }, 60_000);

  it("refuses an unknown --redact-output or LELU_REDACT_OUTPUT, so a typo can't turn redaction off", async () => {
    const args = ["gateway", "--config", writeConfig({ servers: { a: { command: "x" } } }), "--engine-url", "http://127.0.0.1:9"];
    const [flag, env] = await Promise.all([
      runCli([...args, "--redact-output", "secret"], noEngine()), runCli(args, { ...noEngine(), LELU_REDACT_OUTPUT: "none" }),
    ]);
    expect([flag.code, env.code]).toEqual([1, 1]);
    expect(flag.stderr).toMatch(/--redact-output must be one of off, secrets, all; got: secret/);
    expect(env.stderr).toMatch(/LELU_REDACT_OUTPUT must be one of off, secrets, all; got: none/);
  }, 60_000);

  it("refuses --approve-in-chat over HTTP", async () => {
    const file = writeConfig({ servers: { a: { command: "x" } } });
    const res = await runCli(["gateway", "--config", file, "--transport", "http", "--approve-in-chat"], noEngine());
    expect(res.code).toBe(1);
    expect(res.stderr).toMatch(/--approve-in-chat only works with the stdio transport/);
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

  it("--vscode --write creates .vscode/mcp.json", async () => {
    const res = await runCli(["add", "--vscode", "--write"], {}, dir);
    expect(res.code).toBe(0);
    const written = JSON.parse(fs.readFileSync(path.join(dir, ".vscode", "mcp.json"), "utf8"));
    expect(written.servers.lelu).toMatchObject({ type: "stdio", command: "npx" });
  }, 60_000);

  it("exits 1 on a bad --mode", async () => {
    const res = await runCli(["add", "--cursor", "--mode", "http"], {}, dir);
    expect(res.code).toBe(1);
    expect(res.stderr).toMatch(/--mode must be 'stdio' or 'sse'/);
  }, 60_000);
});

describe("lelu-mcp audit", () => {
  it("prints a report without an engine, and leaves the machine as it was", async () => {
    fs.mkdirSync(path.join(dir, ".cursor"));
    fs.writeFileSync(path.join(dir, ".cursor", "mcp.json"), JSON.stringify({ mcpServers: { x: { command: "npx", args: ["srv"] } } }));
    const leluHome = path.join(dir, "lelu-home");
    const res = await runCli(["audit", "--json"], { HOME: dir, USERPROFILE: dir, LELU_HOME: leluHome }, dir);
    expect(res).toMatchObject({ code: 0, stderr: "" });
    const report = JSON.parse(res.stdout) as { findings: { check: string }[] };
    expect(report.findings.map((f) => f.check)).toEqual(["unchecked-tools", "unpinned-package"]);
    expect(fs.readdirSync(dir)).toEqual([".cursor"]);
  }, 60_000);
});

describe("lelu-mcp proxy against the hosted cloud", () => {
  it("exits with the reason, before contacting it or starting the server", async () => {
    const res = await runCli(["proxy", "--url", "https://mcp.example.com/mcp"], { LELU_HOME: dir, LELU_ENGINE_URL: "https://lelu-ai.com" });
    expect(res.code).toBe(1);
    expect(res.stderr).toMatch(/"lelu-mcp proxy" does not work with the hosted cloud/);
    expect(res.stderr).not.toMatch(/Starting enforcing proxy/);
  }, 20_000);
});
