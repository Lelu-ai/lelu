import { describe, it, expect, afterEach } from "vitest";
import * as fs from "node:fs";
import * as fsp from "node:fs/promises";
import * as os from "node:os";
import * as path from "node:path";
import { parse as parseJsonc } from "jsonc-parser";
import { parse as parseToml } from "smol-toml";
import { discoverAgentConfigs, planAndApplyInit, runDoctor } from "./init.js";

const tempDirs: string[] = [];

async function makeTempEnv() {
  const root = await fsp.mkdtemp(path.join(os.tmpdir(), "lelu-init-test-"));
  tempDirs.push(root);
  const homeDir = path.join(root, "home");
  const cwd = path.join(root, "project");
  const appData = path.join(root, "appdata");
  await fsp.mkdir(homeDir, { recursive: true });
  await fsp.mkdir(cwd, { recursive: true });
  await fsp.mkdir(appData, { recursive: true });
  return { homeDir, cwd, appData };
}

afterEach(async () => {
  while (tempDirs.length > 0) {
    const dir = tempDirs.pop()!;
    await fsp.rm(dir, { recursive: true, force: true }).catch(() => {});
  }
});

describe("lelu-mcp init & doctor", () => {
  it("preserves disabled/cwd/extra fields, handles Claude projects scope, real OpenCode, Gemini httpUrl, skips unknown, and unwraps cleanly on undo", async () => {
    const { homeDir, cwd, appData } = await makeTempEnv();

    // 1. Claude Code ~/.claude.json with top-level + projects[cwd].mcpServers + extra user settings
    const claudeUser = path.join(homeDir, ".claude.json");
    await fsp.writeFile(
      claudeUser,
      JSON.stringify(
        {
          theme: "dark",
          projects: {
            [cwd]: {
              allowedTools: ["Read"],
              mcpServers: {
                local_db: { command: "node", args: ["db.js"], cwd: "/srv/app", disabled: true },
              },
            },
          },
        },
        null,
        2,
      ),
      { encoding: "utf8", mode: 0o600 },
    );

    // 2. Claude Code project .mcp.json (stdio + remote URL with ${TOKEN})
    const claudeProj = path.join(cwd, ".mcp.json");
    await fsp.writeFile(
      claudeProj,
      JSON.stringify(
        {
          mcpServers: {
            filesystem: { command: "npx", args: ["-y", "@modelcontextprotocol/server-filesystem", "."] },
            github: { url: "https://api.githubcopilot.com/mcp/", headers: { Authorization: "Bearer ${GITHUB_TOKEN}" } },
          },
        },
        null,
        2,
      ),
      "utf8",
    );

    // 3. Gemini CLI .gemini/settings.json with httpUrl and an unrecognized entry
    const geminiProj = path.join(cwd, ".gemini", "settings.json");
    await fsp.mkdir(path.dirname(geminiProj), { recursive: true });
    await fsp.writeFile(
      geminiProj,
      JSON.stringify({
        mcpServers: {
          streamable: { httpUrl: "https://mcp.example.com/stream", timeout: 5000 },
          broken_shape: { description: "no command or url" },
        },
      }),
      "utf8",
    );

    // 4. Real OpenCode opencode.json (`mcp.<name>` directly, local + remote)
    const openCodeProj = path.join(cwd, "opencode.json");
    await fsp.writeFile(
      openCodeProj,
      JSON.stringify({
        mcp: {
          fs: { type: "local", command: ["npx", "fs-mcp"], enabled: true },
          api: { type: "remote", url: "https://api.example.com/mcp", headers: { "X-Api-Key": "${KEY}" } },
        },
      }),
      "utf8",
    );

    // 5. VS Code .vscode/mcp.json with remote type: "http" + envFile
    const vscodeProj = path.join(cwd, ".vscode", "mcp.json");
    await fsp.mkdir(path.dirname(vscodeProj), { recursive: true });
    await fsp.writeFile(
      vscodeProj,
      JSON.stringify({
        servers: {
          remote_vs: { type: "http", url: "https://vs.example.com/mcp", envFile: "${workspaceFolder}/.env" },
        },
      }),
      "utf8",
    );

    // 6. Codex CLI ~/.codex/config.toml
    const codexToml = path.join(homeDir, ".codex", "config.toml");
    await fsp.mkdir(path.dirname(codexToml), { recursive: true });
    await fsp.writeFile(
      codexToml,
      `[mcp_servers.fs]\ncommand = "npx"\nargs = ["-y", "server-fs"]\nenabled = true\n`,
      "utf8",
    );

    const discovered = discoverAgentConfigs({ cwd, homeDir, appData, platform: "linux" });
    expect(discovered.length).toBe(6);

    // Invalid preset must throw.
    await expect(
      planAndApplyInit({ cwd, homeDir, appData, platform: "linux", preset: "typo" }),
    ).rejects.toThrow(/Unknown policy preset/);

    // Apply --write.
    const applied = await planAndApplyInit({ cwd, homeDir, appData, platform: "linux", write: true });
    expect(applied.writtenFiles.length).toBe(6);

    // Check Claude projects[cwd] preserved disabled + cwd.
    const claudeUserAfter = JSON.parse(await fsp.readFile(claudeUser, "utf8"));
    const localDb = claudeUserAfter.projects[cwd].mcpServers.local_db;
    expect(localDb.disabled).toBe(true);
    expect(localDb.cwd).toBe("/srv/app");
    expect(localDb.args).toContain("lelu-mcp");
    expect(localDb.env?.LELU_API_KEY).toBeUndefined();

    // Backup mode check on POSIX.
    if (process.platform !== "win32") {
      const backupStat = await fsp.stat(claudeUser + ".lelu-backup");
      expect(backupStat.mode & 0o777).toBe(0o600);
    }

    // Check project .mcp.json has no LELU_API_KEY leaked.
    const claudeProjRaw = await fsp.readFile(claudeProj, "utf8");
    expect(claudeProjRaw).not.toContain("LELU_API_KEY");

    // Check Gemini httpUrl wrapped and unrecognized entry left untouched.
    const geminiAfter = JSON.parse(await fsp.readFile(geminiProj, "utf8"));
    expect(geminiAfter.mcpServers.streamable.args).toContain("--url");
    expect(geminiAfter.mcpServers.streamable.args).toContain("https://mcp.example.com/stream");
    expect(geminiAfter.mcpServers.streamable.timeout).toBe(5000);
    expect(geminiAfter.mcpServers.broken_shape).toEqual({ description: "no command or url" });

    // Check OpenCode real format (`mcp.<name>`) preserved `enabled: true` and wrapped `api`.
    const openCodeAfter = JSON.parse(await fsp.readFile(openCodeProj, "utf8"));
    expect(openCodeAfter.mcp.fs.type).toBe("local");
    expect(openCodeAfter.mcp.fs.enabled).toBe(true);
    expect(openCodeAfter.mcp.fs.command).toContain("lelu-mcp");
    expect(openCodeAfter.mcp.api.type).toBe("local");
    expect(openCodeAfter.mcp.api.command).toContain("--url");
    expect(openCodeAfter.mcp.api.url).toBeUndefined();

    // Check VS Code remote server switched type to "stdio" and kept envFile.
    const vscodeAfter = JSON.parse(await fsp.readFile(vscodeProj, "utf8"));
    expect(vscodeAfter.servers.remote_vs.type).toBe("stdio");
    expect(vscodeAfter.servers.remote_vs.envFile).toBe("${workspaceFolder}/.env");
    expect(vscodeAfter.servers.remote_vs.url).toBeUndefined();

    // Second --write is idempotent.
    const second = await planAndApplyInit({ cwd, homeDir, appData, platform: "linux", write: true });
    expect(second.writtenFiles.length).toBe(0);

    // Doctor without explicit LELU_ENGINE_URL omits engineReachable (auto-start mode).
    const doc = await runDoctor({ cwd, homeDir, appData, platform: "linux" });
    expect(doc.enforced).toBe(8);
    expect(doc.unenforced).toBe(0);
    expect(doc.engineReachable).toBeUndefined();

    // Simulate Claude Code updating ~/.claude.json after init --write.
    claudeUserAfter.numStartups = 42;
    await fsp.writeFile(claudeUser, JSON.stringify(claudeUserAfter, null, 2), "utf8");

    // --undo unwraps only wrapped entries, preserving numStartups: 42 and keeping backup.
    const undone = await planAndApplyInit({ cwd, homeDir, appData, platform: "linux", undo: true });
    expect(undone.restoredFiles.length).toBe(6);

    const claudeUndone = JSON.parse(await fsp.readFile(claudeUser, "utf8"));
    expect(claudeUndone.numStartups).toBe(42);
    expect(claudeUndone.projects[cwd].mcpServers.local_db).toEqual({
      command: "node",
      args: ["db.js"],
      cwd: "/srv/app",
      disabled: true,
    });
    expect(fs.existsSync(claudeUser + ".lelu-backup")).toBe(true);

    const openCodeUndone = JSON.parse(await fsp.readFile(openCodeProj, "utf8"));
    expect(openCodeUndone.mcp.api).toEqual({
      type: "remote",
      url: "https://api.example.com/mcp",
      headers: { "X-Api-Key": "${KEY}" },
    });
  });

  it("handles Claude Code type:http remote, Codex multi-line args, Gemini httpUrl, VS Code SSE/JSONC, and literal header warnings", async () => {
    const { homeDir, cwd, appData } = await makeTempEnv();

    // 1. Claude Code .mcp.json with type: "http" remote server (plus a literal header to test warning).
    const claudeProj = path.join(cwd, ".mcp.json");
    await fsp.writeFile(
      claudeProj,
      JSON.stringify({
        mcpServers: {
          gh: {
            type: "http",
            url: "https://api.example.com/mcp",
            headers: { Authorization: "Bearer literal-secret-123" },
          },
        },
      }),
      "utf8",
    );

    // 2. Codex config.toml with multi-line args, comma inside arg, and escaped quote.
    const codexCfg = path.join(homeDir, ".codex", "config.toml");
    await fsp.mkdir(path.dirname(codexCfg), { recursive: true });
    await fsp.writeFile(
      codexCfg,
      [
        `model = "gpt-5"`,
        ``,
        `[mcp_servers.fs]`,
        `command = "npx"`,
        `args = [`,
        `  "-y",`,
        `  "fs-mcp",`,
        `  "--filter=a,b",`,
        `]`,
        ``,
      ].join("\n"),
      "utf8",
    );

    // 3. Gemini settings.json with httpUrl.
    const geminiCfg = path.join(homeDir, ".gemini", "settings.json");
    await fsp.mkdir(path.dirname(geminiCfg), { recursive: true });
    await fsp.writeFile(
      geminiCfg,
      JSON.stringify({
        mcpServers: {
          gem: {
            httpUrl: "https://gemini-mcp.example.com/mcp",
            headers: { Authorization: "Bearer ${GEM_TOKEN}" },
          },
        },
      }),
      "utf8",
    );

    // 4. VS Code mcp.json with JSONC comments and type: "sse".
    const vscodeCfg = path.join(cwd, ".vscode", "mcp.json");
    await fsp.mkdir(path.dirname(vscodeCfg), { recursive: true });
    await fsp.writeFile(
      vscodeCfg,
      [
        `// VS Code workspace MCP servers`,
        `{`,
        `  "servers": {`,
        `    "events": {`,
        `      "type": "sse",`,
        `      "url": "https://sse.example.com/events",`,
        `    },`,
        `  },`,
        `}`,
      ].join("\n"),
      "utf8",
    );

    // Apply --write and check plan warnings.
    const applied = await planAndApplyInit({ cwd, homeDir, appData, platform: "linux", write: true });
    expect(applied.writtenFiles).toHaveLength(4);

    const claudePlan = applied.plans.find((p) => p.config.filePath === claudeProj);
    expect(claudePlan?.servers[0]?.warnings?.[0]).toContain("literal value");
    const geminiPlan = applied.plans.find((p) => p.config.filePath === geminiCfg);
    expect(geminiPlan?.servers[0]?.warnings).toBeUndefined();

    // Claude Code entry must have type: "stdio" (never "http") and no url/headers.
    const claudeWrapped = JSON.parse(await fsp.readFile(claudeProj, "utf8"));
    expect(claudeWrapped.mcpServers.gh.type).toBe("stdio");
    expect(claudeWrapped.mcpServers.gh.command).toBe("npx");
    expect(claudeWrapped.mcpServers.gh.url).toBeUndefined();

    // Codex config.toml must be valid TOML with all original multi-line args preserved in proxy args.
    const codexWrappedRaw = await fsp.readFile(codexCfg, "utf8");
    const codexWrapped = parseToml(codexWrappedRaw) as {
      model: string;
      mcp_servers: { fs: { command: string; args: string[] } };
    };
    expect(codexWrapped.model).toBe("gpt-5");
    expect(codexWrapped.mcp_servers.fs.command).toBe("npx");
    expect(codexWrapped.mcp_servers.fs.args).toContain("--filter=a,b");

    // VS Code JSONC comment preserved and type changed to "stdio".
    const vscodeWrappedRaw = await fsp.readFile(vscodeCfg, "utf8");
    expect(vscodeWrappedRaw).toContain("// VS Code workspace MCP servers");
    const vscodeWrapped = parseJsonc(vscodeWrappedRaw) as { servers: { events: { type: string; command: string } } };
    expect(vscodeWrapped.servers.events.type).toBe("stdio");
    expect(vscodeWrapped.servers.events.command).toBe("npx");

    // --undo restores exact original transports and keys.
    const undone = await planAndApplyInit({ cwd, homeDir, appData, platform: "linux", undo: true });
    expect(undone.restoredFiles).toHaveLength(4);

    const claudeUndone = JSON.parse(await fsp.readFile(claudeProj, "utf8"));
    expect(claudeUndone.mcpServers.gh).toEqual({
      type: "http",
      url: "https://api.example.com/mcp",
      headers: { Authorization: "Bearer literal-secret-123" },
    });

    const codexUndone = parseToml(await fsp.readFile(codexCfg, "utf8")) as {
      mcp_servers: { fs: { command: string; args: string[] } };
    };
    expect(codexUndone.mcp_servers.fs).toEqual({
      command: "npx",
      args: ["-y", "fs-mcp", "--filter=a,b"],
    });

    const geminiUndone = JSON.parse(await fsp.readFile(geminiCfg, "utf8"));
    expect(geminiUndone.mcpServers.gem).toEqual({
      httpUrl: "https://gemini-mcp.example.com/mcp",
      headers: { Authorization: "Bearer ${GEM_TOKEN}" },
    });

    const vscodeUndoneRaw = await fsp.readFile(vscodeCfg, "utf8");
    expect(vscodeUndoneRaw).toContain("// VS Code workspace MCP servers");
    const vscodeUndone = parseJsonc(vscodeUndoneRaw) as { servers: { events: Record<string, unknown> } };
    expect(vscodeUndone.servers.events).toEqual({
      type: "sse",
      url: "https://sse.example.com/events",
    });
  });
});
