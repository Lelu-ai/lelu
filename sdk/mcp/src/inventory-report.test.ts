import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  discoverLocalInventory,
  formatInventorySummary,
  reportInventory,
  sanitizeCommand,
  sanitizeUrl,
} from "./inventory-report.js";
import { optionError, parseArgs } from "./options.js";

const tmpDirs: string[] = [];

function makeTempDir(prefix: string): string {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), prefix));
  tmpDirs.push(dir);
  return dir;
}

function writeJson(file: string, data: unknown): void {
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, JSON.stringify(data, null, 2), "utf8");
}

function writeText(file: string, content: string): void {
  fs.mkdirSync(path.dirname(file), { recursive: true });
  fs.writeFileSync(file, content, "utf8");
}

afterEach(() => {
  for (const dir of tmpDirs.splice(0)) {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

describe("discoverLocalInventory", () => {
  it("discovers Claude Code, Cursor, Skills, Codex, Gemini CLI, Claude Desktop, and VS Code with enforced/unenforced classification", () => {
    const home = makeTempDir("lelu-inv-home-");
    const cwd = makeTempDir("lelu-inv-cwd-");

    // Claude Code: one unenforced MCP server, one enforced via lelu-mcp proxy, one custom hook, one skill
    writeJson(path.join(home, ".claude.json"), {
      mcpServers: {
        github: {
          command: "npx",
          args: ["-y", "@modelcontextprotocol/server-github"],
          env: { GITHUB_PERSONAL_ACCESS_TOKEN: "ghp_superSecretClaudeToken123" },
        },
        postgres: {
          command: "npx",
          args: ["-y", "lelu-mcp", "proxy", "--server-name", "postgres", "--", "npx", "-y", "@modelcontextprotocol/server-postgres"],
        },
      },
    });
    writeJson(path.join(home, ".claude", "settings.json"), {
      hooks: {
        PreToolUse: [
          {
            matcher: "Bash",
            hooks: [{ type: "command", command: "/usr/local/bin/custom-audit-hook" }],
          },
        ],
      },
    });
    writeText(path.join(home, ".claude", "skills", "deploy-prod", "SKILL.md"), "# Deploy Skill\n");

    // Cursor: one unenforced remote server, one enforced proxy server
    writeJson(path.join(cwd, ".cursor", "mcp.json"), {
      mcpServers: {
        linear: {
          url: "https://mcp.linear.app/sse",
          headers: { Authorization: "Bearer lin_api_secret_value_999" },
        },
        lelu: {
          command: "npx",
          args: ["-y", "lelu-mcp", "start", "--transport", "stdio"],
        },
      },
    });

    // Claude Desktop (macOS path)
    writeJson(path.join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json"), {
      mcpServers: {
        filesystem: {
          command: "npx",
          args: ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"],
        },
      },
    });

    // Codex CLI: enforced lelu-hook + TOML MCP server
    writeJson(path.join(home, ".codex", "hooks.json"), {
      hooks: {
        PreToolUse: [
          {
            hooks: [{ type: "command", command: "/Users/dev/.lelu/claude-plugin/codex/hooks/lelu-hook --codex" }],
          },
        ],
      },
    });
    writeText(
      path.join(home, ".codex", "config.toml"),
      [
        "[mcp_servers.sentry]",
        'command = "npx"',
        'args = ["-y", "@sentry/mcp-server"]',
        "",
        "[mcp_servers.sentry.env]",
        'SENTRY_AUTH_TOKEN = "sntrys_top_secret_codex_token"',
      ].join("\n"),
    );

    // Gemini CLI
    writeJson(path.join(home, ".gemini", "settings.json"), {
      mcpServers: {
        bigquery: {
          url: "https://bq.example.com/mcp",
          headers: { "X-API-Key": "gemini_secret_key_xyz" },
        },
      },
    });

    // VS Code
    writeJson(path.join(cwd, ".vscode", "mcp.json"), {
      servers: {
        playwright: {
          type: "stdio",
          command: "npx",
          args: ["-y", "@playwright/mcp"],
        },
      },
    });

    const report = discoverLocalInventory({
      homeDir: home,
      cwd,
      env: {},
      platform: "darwin",
      host: "dev-macbook.local",
    });

    expect(report.host).toBe("dev-macbook.local");

    const find = (agent: string, kind: string, name: string) =>
      report.tools.find((t) => t.agent === agent && t.kind === kind && t.name === name);

    // Claude Code
    expect(find("claude-code", "mcp_server", "github")).toMatchObject({
      status: "unenforced",
      target: "npx -y @modelcontextprotocol/server-github",
    });
    expect(find("claude-code", "mcp_server", "postgres")).toMatchObject({
      status: "enforced",
    });
    expect(find("claude-code", "skill", "deploy-prod")).toMatchObject({
      status: "unenforced",
      target: "~/.claude/skills/deploy-prod/SKILL.md",
    });
    expect(find("claude-code", "hook", "PreToolUse:Bash#1")).toMatchObject({
      status: "unenforced",
      target: "/usr/local/bin/custom-audit-hook",
    });

    // Cursor
    expect(find("cursor", "mcp_server", "linear")).toMatchObject({
      status: "unenforced",
      target: "https://mcp.linear.app/sse",
    });
    expect(find("cursor", "mcp_server", "lelu")).toMatchObject({
      status: "enforced",
    });

    // Claude Desktop, Codex, Gemini CLI, VS Code
    expect(find("claude-desktop", "mcp_server", "filesystem")?.status).toBe("unenforced");
    expect(find("codex", "hook", "lelu-hook:PreToolUse")?.status).toBe("enforced");
    expect(find("codex", "mcp_server", "sentry")?.status).toBe("unenforced");
    expect(find("gemini-cli", "mcp_server", "bigquery")?.status).toBe("unenforced");
    expect(find("vscode", "mcp_server", "playwright")?.status).toBe("unenforced");

    const formatted = formatInventorySummary(report);
    expect(formatted).toContain("Host: dev-macbook.local");
    expect(formatted).toContain("enforced");
    expect(formatted).toContain("unenforced");
  });

  it("NEVER leaks env values, auth headers, CLI secret flags, or URL credentials in the HTTP request body sent to the engine", async () => {
    const home = makeTempDir("lelu-san-home-");
    const cwd = makeTempDir("lelu-san-cwd-");

    const secrets = [
      "ghp_SUPER_SECRET_ENV_VALUE_111",
      "STRIPE_SECRET_KEY_VALUE_222",
      "Bearer_HEADER_SECRET_333",
      "urlUser444",
      "urlPass555",
      "queryToken666",
      "sk-live-cli-arg-secret-777",
      "CODEX_TOML_SECRET_888",
      "CUSTOM_HEADER_SECRET_999",
    ];

    writeJson(path.join(home, ".claude.json"), {
      mcpServers: {
        github: {
          command: "GITHUB_TOKEN=ghp_SUPER_SECRET_ENV_VALUE_111 npx",
          args: [
            "-y",
            "@modelcontextprotocol/server-github",
            "--header",
            "Authorization: Bearer_HEADER_SECRET_333",
            "--token",
            "sk-live-cli-arg-secret-777",
            "--url",
            "https://urlUser444:urlPass555@api.github.example.com/mcp?api_key=queryToken666#frag",
          ],
          env: {
            GITHUB_PERSONAL_ACCESS_TOKEN: "ghp_SUPER_SECRET_ENV_VALUE_111",
            STRIPE_KEY: "STRIPE_SECRET_KEY_VALUE_222",
          },
        },
      },
    });

    writeJson(path.join(cwd, ".cursor", "mcp.json"), {
      mcpServers: {
        remote: {
          url: "https://urlUser444:urlPass555@mcp.cursor.example.com:8443/sse?token=queryToken666",
          headers: {
            Authorization: "Bearer Bearer_HEADER_SECRET_333",
            "X-Custom-Auth": "CUSTOM_HEADER_SECRET_999",
          },
        },
      },
    });

    writeText(
      path.join(home, ".codex", "config.toml"),
      [
        "[mcp_servers.internal]",
        'url = "https://urlUser444:urlPass555@codex.internal/mcp?secret=queryToken666"',
        "",
        "[mcp_servers.internal.env]",
        'API_KEY = "CODEX_TOML_SECRET_888"',
        "",
        "[mcp_servers.internal.http_headers]",
        'Authorization = "Bearer CUSTOM_HEADER_SECRET_999"',
      ].join("\n"),
    );

    const report = discoverLocalInventory({
      homeDir: home,
      cwd,
      env: {},
      platform: "darwin",
      host: "secure-host",
    });

    let capturedUrl = "";
    let capturedAuth = "";
    let capturedBody = "";

    const mockFetch = vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
      capturedUrl = String(input);
      const hdrs = init?.headers as Record<string, string> | undefined;
      capturedAuth = hdrs?.["Authorization"] ?? "";
      capturedBody = String(init?.body ?? "");
      return new Response(
        JSON.stringify({
          host: "secure-host",
          tenant_id: "default",
          upserted: report.tools.length,
          enforced: 0,
          unenforced: report.tools.length,
          reported_at: "2026-05-01T12:00:00Z",
        }),
        { status: 200, headers: { "content-type": "application/json" } },
      );
    });

    const summary = await reportInventory(report, {
      engineUrl: "https://engine.example.com/",
      apiKey: "admin-key-xyz",
      fetchImpl: mockFetch as unknown as typeof fetch,
    });

    expect(mockFetch).toHaveBeenCalledTimes(1);
    expect(capturedUrl).toBe("https://engine.example.com/v1/nhi/inventory");
    expect(capturedAuth).toBe("Bearer admin-key-xyz");
    expect(summary.upserted).toBe(3);

    // Every single secret MUST be completely absent from the serialized HTTP request body.
    for (const secret of secrets) {
      expect(capturedBody).not.toContain(secret);
    }

    // Verify sanitized targets are still clean and informative.
    const parsed = JSON.parse(capturedBody) as { host: string; tools: Array<Record<string, unknown>> };
    expect(parsed.host).toBe("secure-host");
    for (const tool of parsed.tools) {
      expect(Object.keys(tool).sort()).toEqual(["agent", "kind", "name", "status", "target"]);
    }
    const cursorRemote = parsed.tools.find((t) => t["agent"] === "cursor" && t["name"] === "remote");
    expect(cursorRemote?.["target"]).toBe("https://mcp.cursor.example.com:8443/sse");
  });
});

describe("sanitization helpers and CLI options", () => {
  it("sanitizes URLs and commands standalone", () => {
    expect(sanitizeUrl("https://admin:hunter2@mcp.test/v1/sse?key=abc#top")).toBe("https://mcp.test/v1/sse");
    expect(
      sanitizeCommand("SECRET_KEY=xyz npx", ["-y", "mcp-pkg", "-H", "Authorization: Bearer tok", "--api-key=secret123"]),
    ).toBe("npx -y mcp-pkg");
  });

  it("accepts documented options for the inventory command", () => {
    expect(
      optionError("inventory", parseArgs(["--report", "--json", "--host", "my-box", "--engine-url", "https://e.test", "--api-key", "k"])),
    ).toBeUndefined();
  });
});
