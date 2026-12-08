import { describe, it, expect, afterEach } from "vitest";
import * as fs from "node:fs";
import * as fsp from "node:fs/promises";
import * as os from "node:os";
import * as path from "node:path";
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
});
