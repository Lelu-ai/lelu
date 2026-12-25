import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { createHash } from "node:crypto";
import * as fs from "node:fs";
import * as http from "node:http";
import type { AddressInfo } from "node:net";
import * as os from "node:os";
import * as path from "node:path";
import { gzipSync } from "node:zlib";
import {
  CHECKER_VERSION, checkerAsset, codexHookCommand, pickAgents, runSetup, shellQuote, updateCodexHooks, withLeluHook,
  type CheckerSource, type Exec,
} from "./setup.js";

const CMD = "/home/a/.lelu/claude-plugin/codex/hooks/lelu-hook --codex";
const ours = { hooks: [{ type: "command", command: CMD, timeout: 600 }] };
const theirs = { matcher: "Bash", hooks: [{ type: "command", command: "/usr/local/bin/my-check --codex" }] };
const sha256 = (b: Buffer) => createHash("sha256").update(b).digest("hex");

let dir: string;
let env: NodeJS.ProcessEnv;
let hooksFile: string;
beforeEach(() => {
  dir = fs.mkdtempSync(path.join(os.tmpdir(), "lelu mcp setup-")); // a space, to exercise quoting
  env = { PATH: path.join(dir, "path"), CODEX_HOME: path.join(dir, "codex"), LELU_DATA_DIR: path.join(dir, "data") };
  hooksFile = path.join(dir, "codex", "hooks.json");
  fs.mkdirSync(path.join(dir, "path"));
});
afterEach(() => fs.rmSync(dir, { recursive: true, force: true }));

const program = (name: string) => fs.writeFileSync(path.join(dir, "path", name), "#!/bin/sh\n", { mode: 0o755 });
const writeHooks = (v: unknown) => {
  fs.mkdirSync(path.dirname(hooksFile), { recursive: true });
  fs.writeFileSync(hooksFile, typeof v === "string" ? v : JSON.stringify(v));
};
const readHooks = () => JSON.parse(fs.readFileSync(hooksFile, "utf8"));

describe("withLeluHook", () => {
  it("adds one entry after the user's own hooks, and is a no-op the second time", () => {
    const config = { description: "mine", hooks: { PreToolUse: [theirs], Stop: [theirs] } };
    const once = withLeluHook(config, CMD);
    expect(once).toEqual({ description: "mine", hooks: { PreToolUse: [theirs, ours], Stop: [theirs] } });
    expect(withLeluHook(once, CMD)).toBe(once);
  });

  it("uninstall gives back exactly what was there", () => {
    for (const config of [{}, { hooks: { PreToolUse: [theirs] } }, { hooks: { Stop: [theirs] } }]) {
      expect(withLeluHook(withLeluHook(config, CMD), null)).toEqual(config);
      expect(withLeluHook(config, null)).toBe(config);
    }
  });

  it("removes only Lelu's entry from a group it shares", () => {
    const shared = { hooks: [...theirs.hooks, ...ours.hooks] };
    expect(withLeluHook({ hooks: { PreToolUse: [shared] } }, null)).toEqual({ hooks: { PreToolUse: [{ hooks: theirs.hooks }] } });
  });

  it("replaces a hook added by hand from a checkout, keeping its settings, and drops duplicates", () => {
    const manual = { hooks: [{ type: "command", command: "/src/lelu/plugin-claude-code/hooks/lelu-hook --codex", timeout: 60, onFailure: "block" }] };
    expect(withLeluHook({ hooks: { PreToolUse: [manual, ours] } }, CMD)).toEqual({
      hooks: { PreToolUse: [{ hooks: [{ type: "command", command: CMD, timeout: 60, onFailure: "block" }] }] },
    });
  });

  it("does not count an entry limited to some tools as checking every call", () => {
    const limited = { matcher: "Bash", ...ours };
    expect(withLeluHook({ hooks: { PreToolUse: [limited] } }, CMD)).toEqual({ hooks: { PreToolUse: [ours] } });
  });

  it("refuses a shape it does not know", () => {
    expect(() => withLeluHook({ hooks: [] }, CMD)).toThrow(/not an object/);
    expect(() => withLeluHook({ hooks: { PreToolUse: {} } }, CMD)).toThrow(/not an array/);
  });

  it("recognizes its own command with a quoted path", () => {
    const command = codexHookCommand(env);
    expect(command).toMatch(/^LELU_DATA_DIR='.*' '.*\/hooks\/lelu-hook' --codex$/);
    const once = withLeluHook({}, command);
    expect(withLeluHook(once, command)).toBe(once);
    expect(withLeluHook(once, null)).toEqual({});
  });
});

describe("updateCodexHooks", () => {
  it("leaves a file it can't parse alone", () => {
    writeHooks("{ // comment\n}");
    expect(() => updateCodexHooks(hooksFile, CMD)).toThrow(/not valid JSON/);
    expect(fs.readFileSync(hooksFile, "utf8")).toBe("{ // comment\n}");
  });

  it("writes through a symlink and keeps the file's mode", () => {
    const real = path.join(dir, "dotfiles.json");
    fs.writeFileSync(real, "{}", { mode: 0o640 });
    fs.mkdirSync(path.dirname(hooksFile));
    fs.symlinkSync(real, hooksFile);
    expect(updateCodexHooks(hooksFile, CMD)).toBe(true);
    expect(fs.lstatSync(hooksFile).isSymbolicLink()).toBe(true);
    expect(JSON.parse(fs.readFileSync(real, "utf8"))).toEqual({ hooks: { PreToolUse: [ours] } });
    expect(fs.statSync(real).mode & 0o777).toBe(0o640);
  });
});

describe("small helpers", () => {
  it("quotes for the shell only when needed", () => {
    expect(shellQuote("/a/b-c.d")).toBe("/a/b-c.d");
    expect(shellQuote("/a b/it's")).toBe(`'/a b/it'\\''s'`);
  });

  it("names the release file, and says where there is none", () => {
    expect(checkerAsset("darwin", "arm64")).toBe("lelu-darwin-arm64.gz");
    expect(checkerAsset("linux", "x64")).toBe("lelu-linux-amd64.gz");
    expect(() => checkerAsset("win32", "x64")).toThrow(/Linux and macOS/);
  });

  it("finds agents on PATH, and Codex by its folder", () => {
    expect(pickAgents({}, env)).toEqual([]);
    fs.mkdirSync(path.join(dir, "codex"));
    expect(pickAgents({}, env)).toEqual(["codex"]);
    program("claude");
    expect(pickAgents({}, env)).toEqual(["claude", "codex"]);
    expect(pickAgents({ codex: "true" }, env)).toEqual(["codex"]);
  });
});

describe.skipIf(process.platform === "win32")("runSetup", () => {
  const binary = Buffer.from("#!/bin/sh\necho checker\n");
  const policy = Buffer.from('{"version":1}');
  let server: http.Server;
  let source: CheckerSource;
  let files: Record<string, Buffer>;
  let requests: number;
  let out: string[];
  const log = (l: string) => out.push(l);
  const noClaude: Exec = async () => { throw new Error("should not run"); };

  beforeEach(async () => {
    const gz = gzipSync(binary);
    files = {
      "/SHA256SUMS.txt": Buffer.from(`${sha256(gz)}  ${checkerAsset()}\n`),
      [`/${checkerAsset()}`]: gz,
      "/policy.json": policy,
    };
    requests = 0;
    out = [];
    server = http.createServer((req, res) => {
      requests++;
      const body = files[req.url!];
      if (!body) return void res.writeHead(404).end();
      // Compress when the client allows it, as raw.githubusercontent.com does.
      const gzip = /gzip/.test(String(req.headers["accept-encoding"]));
      const sent = gzip ? gzipSync(body) : body;
      res.writeHead(200, { "content-length": sent.length, ...(gzip ? { "content-encoding": "gzip" } : {}) }).end(sent);
    });
    await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
    const base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
    source = { releaseUrl: base, policyUrl: `${base}/policy.json`, policySha256: sha256(policy) };
  });
  afterEach(() => new Promise((r) => server.close(r)));

  const codex = (flags: Record<string, string> = {}) =>
    runSetup({ codex: "true", yes: "true", ...flags }, { env, exec: noClaude, source, log });

  it("installs Codex's hook, does nothing the second time, and uninstalls without touching other hooks or data", async () => {
    writeHooks({ hooks: { PreToolUse: [theirs] } });
    expect(await codex()).toBe(0);
    const root = path.join(dir, "data", "codex");
    expect(readHooks().hooks.PreToolUse).toEqual([theirs, { hooks: [{ type: "command", command: codexHookCommand(env), timeout: 600 }] }]);
    for (const f of ["hooks/lelu-hook", "bin/lelu-daemon"]) {
      expect(fs.readFileSync(path.join(root, f))).toEqual(binary);
      expect(fs.statSync(path.join(root, f)).mode & 0o777).toBe(0o755);
    }
    expect(fs.readFileSync(path.join(root, "policies/defaults.json"))).toEqual(policy);
    expect(out.join("\n")).toMatch(/shadow mode/);

    const before = fs.readFileSync(hooksFile, "utf8");
    const downloads = requests;
    expect(await codex()).toBe(0);
    expect(requests).toBe(downloads);
    expect(fs.readFileSync(hooksFile, "utf8")).toBe(before);
    expect(out.join("\n")).toMatch(/already installed/);

    fs.writeFileSync(path.join(dir, "data", "mode"), "enforce");
    expect(await codex({ uninstall: "true" })).toBe(0);
    expect(readHooks()).toEqual({ hooks: { PreToolUse: [theirs] } });
    expect(fs.existsSync(root)).toBe(false);
    expect(fs.readFileSync(path.join(dir, "data", "mode"), "utf8")).toBe("enforce");
  });

  it("updates the checker without changing the hook entry", async () => {
    await codex();
    const before = fs.readFileSync(hooksFile, "utf8");
    fs.writeFileSync(path.join(dir, "data/codex/version"), "0.0.1\n");
    expect(await codex()).toBe(0);
    expect(fs.readFileSync(path.join(dir, "data/codex/version"), "utf8").trim()).toBe(CHECKER_VERSION);
    expect(fs.readFileSync(hooksFile, "utf8")).toBe(before);
  });

  it.each([`/${checkerAsset()}`, "/policy.json"])("installs nothing when %s does not match its checksum", async (name) => {
    files[name] = Buffer.from("tampered");
    expect(await codex()).toBe(1);
    expect(out.join("\n")).toMatch(/does not match/);
    expect(fs.existsSync(path.join(dir, "data"))).toBe(false);
    expect(fs.existsSync(hooksFile)).toBe(false);
  });

  it("changes nothing on --dry-run, on no, or with nobody to ask", async () => {
    const base = { env, exec: noClaude, source, log };
    expect(await codex({ "dry-run": "true" })).toBe(0);
    expect(await runSetup({ codex: "true" }, { ...base, confirm: async () => false })).toBe(1);
    expect(await runSetup({ codex: "true" }, { ...base, confirm: undefined })).toBe(1);
    expect(requests).toBe(0);
    expect(fs.existsSync(path.join(dir, "data"))).toBe(false);
  });

  it("says so when no agent is found", async () => {
    expect(await runSetup({ yes: "true" }, { env, exec: noClaude, source, log })).toBe(1);
    expect(out.join("\n")).toMatch(/Found neither/);
  });

  describe("Claude Code", () => {
    let calls: string[];
    let plugins: unknown[];
    let markets: unknown[];
    const claude: Exec = async (cmd, args) => {
      const line = [cmd, ...args].join(" ");
      if (line === "claude plugin list --json") return JSON.stringify(plugins);
      if (line === "claude plugin marketplace list --json") return JSON.stringify(markets);
      calls.push(line);
      return "";
    };
    const go = (flags: Record<string, string> = {}, sh = claude) =>
      runSetup({ claude: "true", yes: "true", ...flags }, { env, exec: sh, source, log });
    beforeEach(() => { program("claude"); calls = []; plugins = []; markets = []; });

    it("adds the marketplace without cloning the whole repository, then the plugin", async () => {
      expect(await go()).toBe(0);
      expect(calls).toEqual([
        "claude plugin marketplace add Lelu-ai/lelu --sparse .claude-plugin plugin-claude-code",
        "claude plugin install lelu@lelu --scope user",
      ]);
    });

    const update = ["claude plugin marketplace update lelu", "claude plugin update lelu@lelu --scope user"];
    const installed = (version: string, enabled = true) => [
      { id: "lelu@lelu", scope: "project", version: "0.1.0", enabled: true }, // not ours to change
      { id: "lelu@lelu", scope: "user", version, enabled },
    ];
    /** Claude Code with 0.5.0 in its marketplace. */
    const updating: Exec = async (cmd, args) => {
      if (args[1] === "update") plugins = installed("0.5.0");
      return claude(cmd, args);
    };

    it("updates an outdated plugin, refreshing the marketplace first", async () => {
      markets = [{ name: "lelu" }];
      plugins = installed("0.4.1");
      expect(await go({}, updating)).toBe(0);
      expect(calls).toEqual(update);
      expect(out.join("\n")).toMatch(/✓ Claude Code: plugin updated from 0\.4\.1 to 0\.5\.0/);
    });

    it("says when the plugin is already up to date", async () => {
      markets = [{ name: "lelu" }];
      plugins = installed("0.5.0");
      expect(await go({}, updating)).toBe(0);
      expect(out.join("\n")).toMatch(/✓ Claude Code: already up to date \(0\.5\.0\)/);
    });

    it("turns a disabled plugin back on before updating it", async () => {
      markets = [{ name: "lelu" }];
      plugins = installed("0.4.1", false);
      expect(await go({}, updating)).toBe(0);
      expect(calls).toEqual(["claude plugin enable lelu@lelu --scope user", ...update]);
      expect(out.join("\n")).toMatch(/turned back on; plugin updated from 0\.4\.1 to 0\.5\.0/);
    });

    it("adds the marketplace again if it was removed", async () => {
      plugins = installed("0.4.1");
      expect(await go({}, updating)).toBe(0);
      expect(calls).toEqual(["claude plugin marketplace add Lelu-ai/lelu --sparse .claude-plugin plugin-claude-code", update[1]]);
    });

    it("keeps the installed plugin, and says so, when the update check fails", async () => {
      markets = [{ name: "lelu" }];
      plugins = installed("0.4.1");
      const offline: Exec = async (cmd, args) => {
        if (args.includes("update")) throw new Error("no network");
        return claude(cmd, args);
      };
      expect(await go({}, offline)).toBe(0);
      expect(calls).toEqual([]);
      expect(out.join("\n")).toMatch(/0\.4\.1 is installed, but checking for an update failed: no network/);
    });

    it("uninstalls the plugin and its marketplace", async () => {
      markets = [{ name: "lelu" }];
      plugins = [{ id: "lelu@lelu", scope: "user", enabled: true }];
      expect(await go({ uninstall: "true" })).toBe(0);
      expect(calls).toEqual(["claude plugin uninstall lelu@lelu --scope user", "claude plugin marketplace remove lelu"]);
    });

    it("still sets up Codex when Claude Code fails, and exits 1", async () => {
      const failing: Exec = async () => { throw new Error("no network"); };
      expect(await go({ codex: "true" }, failing)).toBe(1);
      expect(out.join("\n")).toMatch(/✗ Claude Code: no network/);
      expect(out.join("\n")).toMatch(/✓ Codex CLI/);
    });
  });
});
