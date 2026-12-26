import { afterEach, beforeEach, describe, expect, it } from "vitest";
import * as fs from "node:fs";
import * as http from "node:http";
import * as os from "node:os";
import * as path from "node:path";
import {
  backupPath,
  diagnose,
  discoverConfigTargets,
  parseJsonc,
  parseToml,
  resolveDoctorEngineUrl,
  runDoctor,
  runInit,
  unwrapServerEntry,
  updateCodexToml,
  wrapServerEntry,
} from "./init.js";

function writeFile(filePath: string, content: string): void {
  fs.mkdirSync(path.dirname(filePath), { recursive: true });
  fs.writeFileSync(filePath, content, "utf8");
}

let tmpDir: string;
let homeDir: string;
let projectDir: string;

beforeEach(() => {
  tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "lelu-mcp-init-"));
  homeDir = path.join(tmpDir, "home");
  projectDir = path.join(tmpDir, "project");
  fs.mkdirSync(homeDir, { recursive: true });
  fs.mkdirSync(projectDir, { recursive: true });
});

afterEach(() => {
  // Restore permissions in case a permission test changed them before cleanup.
  const restorePerms = (dir: string) => {
    try {
      for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
        const full = path.join(dir, entry.name);
        if (entry.isDirectory()) restorePerms(full);
        else try { fs.chmodSync(full, 0o600); } catch { /* ignore */ }
      }
    } catch { /* ignore */ }
  };
  restorePerms(tmpDir);
  fs.rmSync(tmpDir, { recursive: true, force: true });
});

// ─── JSONC & TOML parsers ─────────────────────────────────────────────────────

describe("parseJsonc", () => {
  it("strips line comments, block comments, and trailing commas while preserving URLs in strings", () => {
    const raw = `{
      // VS Code MCP config
      /* multi-line
         block comment */
      "servers": {
        "remote": {
          "type": "sse",
          "url": "https://mcp.example.com/sse", // inline comment
          "note": "keep /* not a comment */ and // too",
        },
      },
    }`;
    const parsed = parseJsonc(raw) as Record<string, unknown>;
    const servers = parsed["servers"] as Record<string, Record<string, unknown>>;
    expect(servers["remote"]?.["url"]).toBe("https://mcp.example.com/sse");
    expect(servers["remote"]?.["note"]).toBe("keep /* not a comment */ and // too");
  });

  it("throws on unterminated block comments", () => {
    expect(() => parseJsonc(`{ /* unclosed "a": 1 }`)).toThrow(/Unterminated block comment/);
  });
});

describe("parseToml & updateCodexToml", () => {
  it("parses multi-line arrays with commas inside strings, escapes, comments, and inline tables", () => {
    const raw = `# Codex config
model = "o4-mini"

[mcp_servers.complex]
command = "node"
args = [
  "server.js", # inline comment
  "--tags=a,b,c",
  "--quote=\\"hello, world\\"",
  '--literal=foo,bar',
]
env = { NODE_ENV = "production", EXTRA = "x,y=z" }
`;
    const parsed = parseToml(raw);
    expect(parsed["model"]).toBe("o4-mini");
    const mcp = parsed["mcp_servers"] as Record<string, Record<string, unknown>>;
    expect(mcp["complex"]?.["command"]).toBe("node");
    expect(mcp["complex"]?.["args"]).toEqual([
      "server.js",
      "--tags=a,b,c",
      '--quote="hello, world"',
      "--literal=foo,bar",
    ]);
    expect(mcp["complex"]?.["env"]).toEqual({ NODE_ENV: "production", EXTRA: "x,y=z" });
  });

  it("rejects malformed TOML cleanly", () => {
    expect(() => parseToml(`[mcp_servers.bad\ncommand = "x"\n`)).toThrow(/Invalid TOML/);
    expect(() => parseToml(`[mcp_servers.bad]\nargs = ["unterminated\n`)).toThrow(/Invalid TOML/);
    expect(() => parseToml(`[mcp_servers.bad]\nargs = ["a", "b"\n`)).toThrow(/Invalid TOML/);
    expect(() => parseToml(`[mcp_servers.bad]\nno_equals_here\n`)).toThrow(/Invalid TOML/);
  });

  it("preserves unrelated sections and comments when updating an MCP server", () => {
    const raw = `# Top comment
model = "o4-mini"

[profiles.fast]
approval_policy = "never"

[mcp_servers.fs]
command = "npx"
args = [
  "-y",
  "@modelcontextprotocol/server-filesystem",
  "/tmp/a,b",
]

[mcp_servers.fs.env]
LOG_LEVEL = "debug"

[other]
keep = true
`;
    const updated = updateCodexToml(raw, {
      fs: {
        command: "npx",
        args: ["-y", "lelu-mcp", "proxy", "--server-name", "fs", "--", "npx", "-y", "@modelcontextprotocol/server-filesystem", "/tmp/a,b"],
        env: { LOG_LEVEL: "debug" },
      },
    });
    expect(updated).toContain("# Top comment");
    expect(updated).toContain('model = "o4-mini"');
    expect(updated).toContain("[profiles.fast]");
    expect(updated).toContain("[other]");
    expect(updated).toContain("keep = true");
    const reparsed = parseToml(updated);
    const fsServer = (reparsed["mcp_servers"] as Record<string, Record<string, unknown>>)["fs"]!;
    expect(fsServer["args"]).toEqual([
      "-y", "lelu-mcp", "proxy", "--server-name", "fs", "--",
      "npx", "-y", "@modelcontextprotocol/server-filesystem", "/tmp/a,b",
    ]);
    expect(fsServer["env"]).toEqual({ LOG_LEVEL: "debug" });
  });
});

// ─── Platform-specific discovery ──────────────────────────────────────────────

describe("discoverConfigTargets", () => {
  it("resolves macOS, Windows, and Linux platform paths accurately", () => {
    const macTargets = discoverConfigTargets({ home: "/Users/alice", cwd: "/work", platform: "darwin", env: {} });
    expect(macTargets.find((t) => t.agent === "claude-desktop")?.path).toBe(
      path.resolve("/Users/alice/Library/Application Support/Claude/claude_desktop_config.json"),
    );
    expect(macTargets.find((t) => t.agent === "vscode" && t.scope === "user")?.path).toBe(
      path.resolve("/Users/alice/Library/Application Support/Code/User/mcp.json"),
    );

    const winTargets = discoverConfigTargets({
      home: "/Users/alice",
      cwd: "/work",
      platform: "win32",
      env: { APPDATA: "/Users/alice/AppData/Roaming" },
    });
    expect(winTargets.find((t) => t.agent === "claude-desktop")?.path).toBe(
      path.resolve("/Users/alice/AppData/Roaming/Claude/claude_desktop_config.json"),
    );
    expect(winTargets.find((t) => t.agent === "vscode" && t.scope === "user")?.path).toBe(
      path.resolve("/Users/alice/AppData/Roaming/Code/User/mcp.json"),
    );

    const linuxTargets = discoverConfigTargets({
      home: "/home/alice",
      cwd: "/work",
      platform: "linux",
      env: { XDG_CONFIG_HOME: "/home/alice/.xdg", CODEX_HOME: "/custom/codex", CLAUDE_CONFIG_DIR: "/custom/claude" },
    });
    expect(linuxTargets.find((t) => t.agent === "claude-desktop")?.path).toBe(
      path.resolve("/home/alice/.xdg/Claude/claude_desktop_config.json"),
    );
    expect(linuxTargets.find((t) => t.agent === "vscode" && t.scope === "user")?.path).toBe(
      path.resolve("/home/alice/.xdg/Code/User/mcp.json"),
    );
    expect(linuxTargets.find((t) => t.agent === "codex")?.path).toBe(path.resolve("/custom/codex/config.toml"));
    expect(linuxTargets.find((t) => t.agent === "claude-code" && t.scope === "user")?.path).toBe(
      path.resolve("/custom/claude/.claude.json"),
    );
  });

  it("deduplicates user and project paths when cwd equals home", () => {
    const targets = discoverConfigTargets({ home: homeDir, cwd: homeDir, platform: "linux", env: {} });
    const paths = targets.map((t) => t.path);
    expect(new Set(paths).size).toBe(paths.length);
  });
});

// ─── Wrapping, warnings, and metadata restoration ─────────────────────────────

describe("wrapServerEntry & unwrapServerEntry", () => {
  it("warns on literal secret headers without leaking the secret, and does not warn on ${VAR}", () => {
    const secret = "sk-live-super-secret-value-999";
    const literal = wrapServerEntry(
      "github",
      {
        type: "http",
        url: "https://api.githubcopilot.com/mcp/",
        headers: { Authorization: `Bearer ${secret}` },
      },
      "json",
      {},
      "~/.claude.json",
    )!;
    expect(literal.warnings).toHaveLength(1);
    expect(literal.warnings[0]).toContain("Authorization");
    expect(literal.warnings[0]).toContain("github");
    expect(literal.warnings[0]).toContain("${VAR}");
    expect(literal.warnings[0]).not.toContain(secret);

    const envRef = wrapServerEntry(
      "github",
      {
        type: "http",
        url: "https://api.githubcopilot.com/mcp/",
        headers: { Authorization: "Bearer ${GITHUB_TOKEN}" },
      },
      "json",
    )!;
    expect(envRef.warnings).toHaveLength(0);
  });

  it("preserves exact transport key and type in _lelu and restores them cleanly on unwrap", () => {
    // Claude Code: type "http" + url
    const claudeOrig = {
      type: "http",
      url: "https://mcp.example.com/v1",
      headers: { Authorization: "Bearer ${API_TOKEN}" },
      env: { API_TOKEN: "abc" },
    };
    const claudeWrapped = wrapServerEntry("example", claudeOrig, "json")!.wrapped;
    expect(claudeWrapped["type"]).toBe("stdio");
    expect(claudeWrapped["command"]).toBe("npx");
    expect(claudeWrapped["url"]).toBeUndefined();
    expect(claudeWrapped["headers"]).toBeUndefined();
    expect(claudeWrapped["env"]).toEqual({ API_TOKEN: "abc" });
    expect(claudeWrapped["_lelu"]).toEqual({ urlKey: "url", type: "http" });
    expect(unwrapServerEntry(claudeWrapped, "json")).toEqual(claudeOrig);

    // Gemini CLI: httpUrl (no type)
    const geminiOrig = {
      httpUrl: "https://gemini-mcp.example.com/mcp",
      headers: { "X-Api-Key": "${GEMINI_MCP_KEY}" },
    };
    const geminiWrapped = wrapServerEntry("gem", geminiOrig, "json")!.wrapped;
    expect(geminiWrapped["type"]).toBeUndefined();
    expect(geminiWrapped["httpUrl"]).toBeUndefined();
    expect(geminiWrapped["_lelu"]).toEqual({ urlKey: "httpUrl" });
    expect(unwrapServerEntry(geminiWrapped, "json")).toEqual(geminiOrig);

    // VS Code: type "sse" + url
    const vscodeOrig = {
      type: "sse",
      url: "https://copilot.example.com/sse",
      headers: { Authorization: "Bearer ${TOKEN}" },
    };
    const vscodeWrapped = wrapServerEntry("cop", vscodeOrig, "jsonc")!.wrapped;
    expect(vscodeWrapped["type"]).toBe("stdio");
    expect(vscodeWrapped["_lelu"]).toEqual({ urlKey: "url", type: "sse" });
    expect(unwrapServerEntry(vscodeWrapped, "jsonc")).toEqual(vscodeOrig);

    // OpenCode: type "remote" + url
    const openCodeOrig = {
      type: "remote",
      url: "https://open.example.com/mcp",
      headers: { Authorization: "Bearer ${OC_TOKEN}" },
    };
    const openCodeWrapped = wrapServerEntry("oc", openCodeOrig, "opencode")!.wrapped;
    expect(openCodeWrapped["type"]).toBe("local");
    expect(Array.isArray(openCodeWrapped["command"])).toBe(true);
    expect(openCodeWrapped["_lelu"]).toEqual({ urlKey: "url", type: "remote" });
    expect(unwrapServerEntry(openCodeWrapped, "opencode")).toEqual(openCodeOrig);
  });
});

// ─── End-to-end `runInit` ─────────────────────────────────────────────────────

describe("lelu-mcp init", () => {
  it("handles missing config files cleanly", async () => {
    const lines: string[] = [];
    const code = await runInit({}, { home: homeDir, cwd: projectDir, platform: "darwin", env: {}, log: (l) => lines.push(l) });
    expect(code).toBe(0);
    expect(lines.join("\n")).toContain("No MCP agent configuration files found");
  });

  it("is read-only by default (dry-run) and does not modify files", async () => {
    const cursorFile = path.join(projectDir, ".cursor", "mcp.json");
    const original = JSON.stringify({
      mcpServers: {
        fs: { command: "npx", args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"] },
      },
    }, null, 2);
    writeFile(cursorFile, original);

    const lines: string[] = [];
    const code = await runInit({}, { home: homeDir, cwd: projectDir, platform: "darwin", env: {}, log: (l) => lines.push(l) });
    expect(code).toBe(0);
    expect(lines.join("\n")).toContain("Dry run: 1 server(s) would be wrapped");
    expect(fs.readFileSync(cursorFile, "utf8")).toBe(original);
    expect(fs.existsSync(backupPath(cursorFile))).toBe(false);
  });

  it("wraps multiple servers across agents, skips lelu & already-wrapped, is idempotent, and restores cleanly with --undo", async () => {
    // 1. Claude Code project .mcp.json (remote type: "http" + lelu self + already wrapped)
    const claudeProject = path.join(projectDir, ".mcp.json");
    const claudeProjectOrig = JSON.stringify({
      mcpServers: {
        lelu: { command: "npx", args: ["-y", "lelu-mcp", "start", "--transport", "stdio"] },
        already: { command: "npx", args: ["-y", "lelu-mcp", "proxy", "--server-name", "already", "--", "node", "a.js"] },
        github: {
          type: "http",
          url: "https://api.githubcopilot.com/mcp/",
          headers: { Authorization: "Bearer ${GITHUB_TOKEN}" },
        },
        localfs: {
          command: "npx",
          args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"],
          env: { DEBUG: "1" },
        },
      },
    }, null, 2) + "\n";
    writeFile(claudeProject, claudeProjectOrig);

    // 2. Gemini CLI settings.json (httpUrl)
    const geminiFile = path.join(projectDir, ".gemini", "settings.json");
    const geminiOrig = JSON.stringify({
      theme: "dark",
      mcpServers: {
        docs: {
          httpUrl: "https://docs.example.com/mcp",
          headers: { "X-Token": "literal-secret-abc" },
        },
      },
    }, null, 2) + "\n";
    writeFile(geminiFile, geminiOrig);

    // 3. VS Code .vscode/mcp.json (JSONC with comments + trailing comma + type: "sse")
    const vscodeFile = path.join(projectDir, ".vscode", "mcp.json");
    const vscodeOrig = `{
  // User comment that backup restore preserves
  "servers": {
    "sse-srv": {
      "type": "sse",
      "url": "https://sse.example.com/events",
      "headers": {
        "Authorization": "Bearer \${SSE_TOKEN}",
      },
    },
  },
}
`;
    writeFile(vscodeFile, vscodeOrig);

    // 4. Codex CLI config.toml (multi-line args with commas & quotes)
    const codexFile = path.join(homeDir, ".codex", "config.toml");
    const codexOrig = `# My Codex config
model = "o4-mini"

[mcp_servers.fs]
command = "npx"
args = [
  "-y",
  "@modelcontextprotocol/server-filesystem",
  "/tmp/dir,with,commas",
]

[mcp_servers.remote_api]
url = "https://api.example.com/mcp"
bearer_token_env_var = "EXAMPLE_TOKEN"
`;
    writeFile(codexFile, codexOrig);

    // 5. OpenCode opencode.json
    const openCodeFile = path.join(projectDir, "opencode.json");
    const openCodeOrig = JSON.stringify({
      mcp: {
        servers: {
          tools: { type: "local", command: ["node", "tools.js"], environment: { FOO: "bar" } },
          cloud: { type: "remote", url: "https://cloud.example.com/mcp", headers: { Authorization: "Bearer ${CLOUD_KEY}" } },
        },
      },
    }, null, 2) + "\n";
    writeFile(openCodeFile, openCodeOrig);

    const deps = { home: homeDir, cwd: projectDir, platform: "darwin" as const, env: {} };

    // First --write
    const firstLog: string[] = [];
    const code1 = await runInit({ write: "true" }, { ...deps, log: (l) => firstLog.push(l) });
    expect(code1).toBe(0);
    // Literal secret warning emitted without secret value
    expect(firstLog.join("\n")).toContain('header "X-Token"');
    expect(firstLog.join("\n")).not.toContain("literal-secret-abc");

    // Verify backups created
    for (const f of [claudeProject, geminiFile, vscodeFile, codexFile, openCodeFile]) {
      expect(fs.existsSync(backupPath(f))).toBe(true);
    }

    // Verify wrapped contents
    const claudeAfter = JSON.parse(fs.readFileSync(claudeProject, "utf8")) as Record<string, Record<string, Record<string, unknown>>>;
    expect(claudeAfter["mcpServers"]!["lelu"]!["args"]).toEqual(["-y", "lelu-mcp", "start", "--transport", "stdio"]);
    expect(claudeAfter["mcpServers"]!["already"]!["args"]).toEqual(["-y", "lelu-mcp", "proxy", "--server-name", "already", "--", "node", "a.js"]);
    expect(claudeAfter["mcpServers"]!["github"]!["type"]).toBe("stdio");
    expect(claudeAfter["mcpServers"]!["github"]!["_lelu"]).toEqual({ urlKey: "url", type: "http" });
    expect(claudeAfter["mcpServers"]!["github"]!["args"]).toEqual([
      "-y", "lelu-mcp", "proxy", "--server-name", "github", "--url", "https://api.githubcopilot.com/mcp/",
      "--header", "Authorization: Bearer ${GITHUB_TOKEN}",
    ]);
    expect(claudeAfter["mcpServers"]!["localfs"]!["env"]).toEqual({ DEBUG: "1" });

    const geminiAfter = JSON.parse(fs.readFileSync(geminiFile, "utf8")) as Record<string, unknown>;
    expect(geminiAfter["theme"]).toBe("dark");
    const geminiDocs = (geminiAfter["mcpServers"] as Record<string, Record<string, unknown>>)["docs"]!;
    expect(geminiDocs["_lelu"]).toEqual({ urlKey: "httpUrl" });
    expect(geminiDocs["httpUrl"]).toBeUndefined();

    const vscodeAfter = JSON.parse(fs.readFileSync(vscodeFile, "utf8")) as Record<string, Record<string, Record<string, unknown>>>;
    expect(vscodeAfter["servers"]!["sse-srv"]!["type"]).toBe("stdio");
    expect(vscodeAfter["servers"]!["sse-srv"]!["_lelu"]).toEqual({ urlKey: "url", type: "sse" });

    const codexAfterParsed = parseToml(fs.readFileSync(codexFile, "utf8"));
    expect(codexAfterParsed["model"]).toBe("o4-mini");
    const codexMcp = codexAfterParsed["mcp_servers"] as Record<string, Record<string, unknown>>;
    expect(codexMcp["fs"]!["args"]).toEqual([
      "-y", "lelu-mcp", "proxy", "--server-name", "fs", "--",
      "npx", "-y", "@modelcontextprotocol/server-filesystem", "/tmp/dir,with,commas",
    ]);
    expect(codexMcp["remote_api"]!["args"]).toEqual([
      "-y", "lelu-mcp", "proxy", "--server-name", "remote_api",
      "--url", "https://api.example.com/mcp", "--header", "Authorization: Bearer ${EXAMPLE_TOKEN}",
    ]);

    // Second --write MUST be idempotent (no files changed)
    const snapshotClaude = fs.readFileSync(claudeProject, "utf8");
    const snapshotCodex = fs.readFileSync(codexFile, "utf8");
    const secondLog: string[] = [];
    const code2 = await runInit({ write: "true" }, { ...deps, log: (l) => secondLog.push(l) });
    expect(code2).toBe(0);
    expect(secondLog.join("\n")).toContain("No files changed");
    expect(fs.readFileSync(claudeProject, "utf8")).toBe(snapshotClaude);
    expect(fs.readFileSync(codexFile, "utf8")).toBe(snapshotCodex);

    // --undo restores exact originals from backups and removes backups
    const undoLog: string[] = [];
    const codeUndo = await runInit({ undo: "true" }, { ...deps, log: (l) => undoLog.push(l) });
    expect(codeUndo).toBe(0);
    expect(fs.readFileSync(claudeProject, "utf8")).toBe(claudeProjectOrig);
    expect(fs.readFileSync(geminiFile, "utf8")).toBe(geminiOrig);
    expect(fs.readFileSync(vscodeFile, "utf8")).toBe(vscodeOrig);
    expect(fs.readFileSync(codexFile, "utf8")).toBe(codexOrig);
    expect(fs.readFileSync(openCodeFile, "utf8")).toBe(openCodeOrig);
    for (const f of [claudeProject, geminiFile, vscodeFile, codexFile, openCodeFile]) {
      expect(fs.existsSync(backupPath(f))).toBe(false);
    }
  });

  it("falls back to _lelu metadata unwrap on --undo when backups were deleted", async () => {
    const claudeFile = path.join(projectDir, ".mcp.json");
    const geminiFile = path.join(projectDir, ".gemini", "settings.json");
    const vscodeFile = path.join(projectDir, ".vscode", "mcp.json");
    writeFile(claudeFile, JSON.stringify({
      mcpServers: {
        remote: { type: "http", url: "https://a.example.com/mcp", headers: { Authorization: "Bearer ${TOK}" } },
      },
    }, null, 2));
    writeFile(geminiFile, JSON.stringify({
      mcpServers: {
        gem: { httpUrl: "https://g.example.com/mcp", headers: { "X-Key": "${KEY}" } },
      },
    }, null, 2));
    writeFile(vscodeFile, JSON.stringify({
      servers: {
        vs: { type: "sse", url: "https://v.example.com/sse" },
      },
    }, null, 2));

    const deps = { home: homeDir, cwd: projectDir, platform: "darwin" as const, env: {}, log: () => {} };
    expect(await runInit({ write: "true" }, deps)).toBe(0);

    // Delete all .lelu-backup files to force metadata-based unwrap
    for (const f of [claudeFile, geminiFile, vscodeFile]) {
      fs.rmSync(backupPath(f), { force: true });
    }

    expect(await runInit({ undo: "true" }, deps)).toBe(0);

    const claudeRestored = JSON.parse(fs.readFileSync(claudeFile, "utf8")) as Record<string, Record<string, Record<string, unknown>>>;
    expect(claudeRestored["mcpServers"]!["remote"]).toEqual({
      type: "http",
      url: "https://a.example.com/mcp",
      headers: { Authorization: "Bearer ${TOK}" },
    });

    const geminiRestored = JSON.parse(fs.readFileSync(geminiFile, "utf8")) as Record<string, Record<string, Record<string, unknown>>>;
    expect(geminiRestored["mcpServers"]!["gem"]).toEqual({
      httpUrl: "https://g.example.com/mcp",
      headers: { "X-Key": "${KEY}" },
    });

    const vscodeRestored = JSON.parse(fs.readFileSync(vscodeFile, "utf8")) as Record<string, Record<string, Record<string, unknown>>>;
    expect(vscodeRestored["servers"]!["vs"]).toEqual({
      type: "sse",
      url: "https://v.example.com/sse",
    });
  });

  it("reports malformed JSON and TOML without modifying them", async () => {
    const badJson = path.join(projectDir, ".cursor", "mcp.json");
    const badToml = path.join(homeDir, ".codex", "config.toml");
    writeFile(badJson, "{ not valid json");
    writeFile(badToml, "[mcp_servers.broken\ncommand = ");

    const lines: string[] = [];
    const code = await runInit({ write: "true" }, {
      home: homeDir,
      cwd: projectDir,
      platform: "darwin",
      env: {},
      log: (l) => lines.push(l),
    });
    expect(code).toBe(1);
    expect(lines.join("\n")).toContain("Failed to parse");
    expect(fs.readFileSync(badJson, "utf8")).toBe("{ not valid json");
    expect(fs.readFileSync(badToml, "utf8")).toBe("[mcp_servers.broken\ncommand = ");
  });

  it("reports permission errors without crashing discovery of other files", async () => {
    if (process.platform === "win32" || process.getuid?.() === 0) return;
    const unreadable = path.join(projectDir, ".cursor", "mcp.json");
    const readable = path.join(projectDir, ".mcp.json");
    writeFile(unreadable, JSON.stringify({ mcpServers: { a: { command: "node", args: ["a.js"] } } }));
    writeFile(readable, JSON.stringify({ mcpServers: { b: { command: "node", args: ["b.js"] } } }));
    fs.chmodSync(unreadable, 0o000);

    const lines: string[] = [];
    const code = await runInit({}, {
      home: homeDir,
      cwd: projectDir,
      platform: "darwin",
      env: {},
      log: (l) => lines.push(l),
    });
    expect(code).toBe(1);
    expect(lines.join("\n")).toContain("Cannot read");
    expect(lines.join("\n")).toContain("[WRAP] b (stdio)");
  });
});

// ─── `lelu-mcp doctor` ────────────────────────────────────────────────────────

describe("lelu-mcp doctor", () => {
  it("checks GET /healthz and reports [ENFORCED] vs [UNENFORCED] servers", async () => {
    const cursorFile = path.join(projectDir, ".cursor", "mcp.json");
    writeFile(cursorFile, JSON.stringify({
      mcpServers: {
        enforced_srv: { command: "npx", args: ["-y", "lelu-mcp", "proxy", "--server-name", "enforced_srv", "--", "node", "a.js"] },
        raw_srv: { command: "node", args: ["b.js"] },
        lelu: { command: "npx", args: ["-y", "lelu-mcp", "start"] },
      },
    }, null, 2));

    // Spin up a real local HTTP server answering GET /healthz
    const server = http.createServer((req, res) => {
      if (req.url === "/healthz" && req.method === "GET") {
        res.writeHead(200, { "Content-Type": "application/json" });
        res.end('{"status":"ok"}');
        return;
      }
      res.writeHead(404);
      res.end();
    });
    await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
    const port = (server.address() as { port: number }).port;
    const engineUrl = `http://127.0.0.1:${port}`;

    try {
      const lines1: string[] = [];
      const code1 = await runDoctor(
        { "engine-url": engineUrl },
        { home: homeDir, cwd: projectDir, platform: "darwin", env: {}, log: (l) => lines1.push(l) },
      );
      expect(code1).toBe(1); // unenforced server present
      const out1 = lines1.join("\n");
      expect(out1).toContain("Engine: reachable");
      expect(out1).toContain("[ENFORCED]   enforced_srv");
      expect(out1).toContain("[UNENFORCED] raw_srv");
      expect(out1).toContain("[LELU]       lelu");
      expect(out1).toContain("1 enforced, 1 unenforced");

      // Wrap the remaining server, then doctor should return 0!
      expect(await runInit({ write: "true" }, { home: homeDir, cwd: projectDir, platform: "darwin", env: {}, log: () => {} })).toBe(0);
      const lines2: string[] = [];
      const code2 = await runDoctor(
        { "engine-url": engineUrl },
        { home: homeDir, cwd: projectDir, platform: "darwin", env: {}, log: (l) => lines2.push(l) },
      );
      expect(code2).toBe(0);
      expect(lines2.join("\n")).toContain("2 enforced, 0 unenforced");
    } finally {
      server.closeAllConnections();
      await new Promise<void>((resolve) => server.close(() => resolve()));
    }
  });

  it("reports engine unreachable when /healthz fails", async () => {
    const res = await diagnose(
      { "engine-url": "http://127.0.0.1:1" },
      {
        home: homeDir,
        cwd: projectDir,
        platform: "darwin",
        env: {},
        fetchFn: (async () => { throw new Error("ECONNREFUSED"); }) as typeof fetch,
      },
    );
    expect(res.engineReachable).toBe(false);
    expect(res.engineDetail).toContain("ECONNREFUSED");
  });

  it("resolves doctor engine URL from flag, env, or default localhost:8082", () => {
    expect(resolveDoctorEngineUrl({ "engine-url": "http://engine:8082/" }, {})).toBe("http://engine:8082");
    expect(resolveDoctorEngineUrl({}, { LELU_ENGINE_URL: "http://env-engine:8082/" })).toBe("http://env-engine:8082");
    expect(resolveDoctorEngineUrl({}, { LELU_HOME: path.join(tmpDir, "empty-lelu-home") })).toBe("http://localhost:8082");
  });
});
