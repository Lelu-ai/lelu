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
  it("discovers, plans, writes idempotently, and undoes across Claude Code, Cursor, Codex, OpenCode, and VS Code", async () => {
    const { homeDir, cwd, appData } = await makeTempEnv();

    // 1. Claude Code project .mcp.json (stdio + remote URL with ${TOKEN})
    const claudeProj = path.join(cwd, ".mcp.json");
    const claudeOrig = JSON.stringify(
      {
        mcpServers: {
          filesystem: { command: "npx", args: ["-y", "@modelcontextprotocol/server-filesystem", "."] },
          github: { url: "https://api.githubcopilot.com/mcp/", headers: { Authorization: "Bearer ${GITHUB_TOKEN}" } },
        },
      },
      null,
      2,
    );
    await fsp.writeFile(claudeProj, claudeOrig, "utf8");

    // 2. Cursor project .cursor/mcp.json
    const cursorProj = path.join(cwd, ".cursor", "mcp.json");
    await fsp.mkdir(path.dirname(cursorProj), { recursive: true });
    await fsp.writeFile(
      cursorProj,
      JSON.stringify({ mcpServers: { db: { command: "node", args: ["db-mcp.js"], env: { DB_URL: "postgres://..." } } } }),
      "utf8",
    );

    // 3. Codex CLI ~/.codex/config.toml
    const codexToml = path.join(homeDir, ".codex", "config.toml");
    await fsp.mkdir(path.dirname(codexToml), { recursive: true });
    await fsp.writeFile(
      codexToml,
      `[mcp_servers.fs]\ncommand = "npx"\nargs = ["-y", "server-fs"]\n`,
      "utf8",
    );

    // 4. OpenCode opencode.json
    const openCodeProj = path.join(cwd, "opencode.json");
    await fsp.writeFile(
      openCodeProj,
      JSON.stringify({ mcp: { servers: { local_tool: { type: "local", command: ["node", "tool.js"] } } } }),
      "utf8",
    );

    // 5. VS Code .vscode/mcp.json
    const vscodeProj = path.join(cwd, ".vscode", "mcp.json");
    await fsp.mkdir(path.dirname(vscodeProj), { recursive: true });
    await fsp.writeFile(
      vscodeProj,
      JSON.stringify({ servers: { search: { command: "uvx", args: ["mcp-search"] } } }),
      "utf8",
    );

    const discovered = discoverAgentConfigs({ cwd, homeDir, appData, platform: "linux" });
    expect(discovered.length).toBe(5);

    // Dry run: must not modify files.
    const dry = await planAndApplyInit({ cwd, homeDir, appData, platform: "linux", write: false });
    expect(dry.writtenFiles.length).toBe(0);
    expect(dry.plans.every((p) => p.needsWrite)).toBe(true);
    expect(await fsp.readFile(claudeProj, "utf8")).toBe(claudeOrig);

    // Doctor before --write: 0 enforced, 6 unenforced.
    const docBefore = await runDoctor({ cwd, homeDir, appData, platform: "linux", engineUrl: "http://127.0.0.1:1" });
    expect(docBefore.enforced).toBe(0);
    expect(docBefore.unenforced).toBe(6);

    // Apply --write.
    const applied = await planAndApplyInit({ cwd, homeDir, appData, platform: "linux", write: true });
    expect(applied.writtenFiles.length).toBe(5);
    expect(applied.backupFiles.length).toBe(5);

    const claudeAfter = JSON.parse(await fsp.readFile(claudeProj, "utf8"));
    expect(claudeAfter.mcpServers.filesystem.command).toBe("npx");
    expect(claudeAfter.mcpServers.filesystem.args).toContain("lelu-mcp");
    expect(claudeAfter.mcpServers.filesystem.args).toContain("proxy");
    expect(claudeAfter.mcpServers.github.args).toContain("--url");
    expect(claudeAfter.mcpServers.github.args).toContain("https://api.githubcopilot.com/mcp/");
    expect(claudeAfter.mcpServers.github.args).toContain("Authorization: Bearer ${GITHUB_TOKEN}");

    const codexAfter = await fsp.readFile(codexToml, "utf8");
    expect(codexAfter).toContain("lelu-mcp");
    expect(codexAfter).toContain("proxy");

    // Second --write must be completely idempotent.
    const second = await planAndApplyInit({ cwd, homeDir, appData, platform: "linux", write: true });
    expect(second.writtenFiles.length).toBe(0);
    expect(second.plans.every((p) => !p.needsWrite)).toBe(true);

    // Doctor after --write: 6 enforced, 0 unenforced.
    const docAfter = await runDoctor({ cwd, homeDir, appData, platform: "linux", engineUrl: "http://127.0.0.1:1" });
    expect(docAfter.enforced).toBe(6);
    expect(docAfter.unenforced).toBe(0);

    // --undo restores original files and removes backups.
    const undone = await planAndApplyInit({ cwd, homeDir, appData, platform: "linux", undo: true });
    expect(undone.restoredFiles.length).toBe(5);
    expect(await fsp.readFile(claudeProj, "utf8")).toBe(claudeOrig);
    expect(fs.existsSync(claudeProj + ".lelu-backup")).toBe(false);
  });
});
