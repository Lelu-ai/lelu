# lelu-mcp

**Check what your AI agent does before it does it.** Lelu checks every tool call in Claude Code and Codex, and every call to the MCP servers you put behind it from Cursor or any other client. It lets the call through, blocks it, or stops and asks you. Open source, runs on your machine, no account.

[![Indexed on TensorBlock MCP Index](https://mcp-index.tensorblock.co/v1/servers/github-lelu-ai-lelu-cae376f7/badge.svg)](https://www.tensorblock.co/mcp/servers/github-lelu-ai-lelu-cae376f7)

## Guard Claude Code and Codex

```bash
npx -y lelu-mcp setup
```

This installs a hook that runs before every tool call, outside the model. With blocking on, in Claude Code:

| The agent tries | Lelu |
|---|---|
| `d=$HOME; rm -rf "$d"` | ⛔ denies: it sees your home folder behind the variable |
| edit `.env` | ⛔ denies: protected file |
| `git push --force origin main` | ⛔ denies: tells the agent to use a new branch and a pull request |
| `cat .env`, or read `~/.ssh/id_ed25519` | 🙋 asks you |
| `curl … \| sh` | 🙋 asks you |
| `npm test`, `rm -rf node_modules` | passes |

**It starts in shadow mode**, which records what it would have stopped and blocks nothing (only changes to Lelu's own files still ask). To turn blocking on, run `/lelu:enforce` in Claude Code, or `echo enforce > ~/.lelu/claude-plugin/mode`.

Setup shows its changes and asks first, and keeps your own hooks. Linux and macOS. The hook can't see inside script files or programs the agent runs, so treat it as a safety net, not a sandbox. [Demo video](https://github.com/Lelu-ai/lelu#readme) · [All rules and limits](https://github.com/Lelu-ai/lelu/tree/main/plugin-claude-code)

### Check every tool call: `lelu-mcp setup`

```bash
npx -y lelu-mcp setup --dry-run    # only show the changes
npx -y lelu-mcp setup --codex      # only one agent: --claude or --codex
npx -y lelu-mcp setup --uninstall  # take it out again
```

## See what nothing checks: `lelu-mcp audit`

```bash
npx -y lelu-mcp audit                      # a summary in the terminal
npx -y lelu-mcp audit --html > audit.html  # one page to share; --json for scripts
```

A read-only report on the coding agents on your machine: MCP servers and tools nothing checks, combinations that can leak private data, secrets in plain text, Skills with hidden instructions, and packages without a fixed version, each with a fix. It needs no engine, account or network access, and never shows a secret's value. [What it checks, and what it can't](https://github.com/Lelu-ai/lelu/blob/main/docs/MCP_SERVER.md#see-what-nothing-checks-lelu-mcp-audit)

To collect this from several machines, `audit --report --engine-url <url>` sends the MCP servers and Skills it finds, and what checks each, to an engine you host. No arguments, environment values, headers or tokens are sent; `--dry-run` prints what would be. [How it works](https://github.com/Lelu-ai/lelu/blob/main/docs/MCP_SERVER.md#send-it-to-your-engine---report)

## Enforce on another MCP server: `lelu-mcp proxy`

Put Lelu in front of any MCP server. Every call is checked before the server sees it, and the model can't skip the check, because it reaches the server only through the proxy:

```bash
claude mcp add filesystem -- npx -y lelu-mcp proxy --server-name filesystem \
  --preset coding-agent -- npx -y @modelcontextprotocol/server-filesystem "$PWD"
```

- **Allow, deny, hold for approval, or redirect** to a safer tool, by your policy.
- **Tool definitions are pinned**, so a tool that changes after you accepted it is hidden and its calls are blocked or held.
- **Tool output is scanned** for prompt injection and wrapped as untrusted before the model reads it.
- **If the engine can't be reached, the call is blocked.**

Remote servers work too, with `--url`. [All proxy options](https://github.com/Lelu-ai/lelu/blob/main/docs/MCP_SERVER.md#enforce-on-another-mcp-server-lelu-mcp-proxy)

## Several servers behind one endpoint: `lelu-mcp gateway`

The same checks for several MCP servers at once, over stdio for one client or as a shared HTTP service for a team. [Gateway guide](https://github.com/Lelu-ai/lelu/blob/main/docs/MCP_SERVER.md#several-servers-behind-one-endpoint-lelu-mcp-gateway)

## Give the agent a tool to ask first

`lelu-mcp start` serves MCP tools the agent can call to check an action. They only help when the model chooses to call them; to check every call, use `setup` or `proxy`.

[![Add to Cursor](https://cursor.com/deeplink/mcp-install-dark.svg)](https://cursor.com/install-mcp?name=lelu&config=eyJjb21tYW5kIjoibnB4IiwiYXJncyI6WyIteSIsImxlbHUtbWNwIiwic3RhcnQiLCItLXRyYW5zcG9ydCIsInN0ZGlvIiwiLS1wcmVzZXQiLCJjb2RpbmctYWdlbnQiXX0%3D)
[![Install in VS Code](https://img.shields.io/badge/VS_Code-Install_Lelu-0098FF?style=flat-square)](https://vscode.dev/redirect?url=vscode%3Amcp%2Finstall%3F%257B%2522name%2522%253A%2522lelu%2522%252C%2522command%2522%253A%2522npx%2522%252C%2522args%2522%253A%255B%2522-y%2522%252C%2522lelu-mcp%2522%252C%2522start%2522%252C%2522--transport%2522%252C%2522stdio%2522%252C%2522--preset%2522%252C%2522coding-agent%2522%255D%257D)

```bash
claude mcp add lelu -- npx -y lelu-mcp start --transport stdio --preset coding-agent
```

Claude Desktop, Cursor and other clients with an `mcpServers` config:

```json
{
  "mcpServers": {
    "lelu": {
      "command": "npx",
      "args": ["-y", "lelu-mcp", "start", "--transport", "stdio", "--preset", "coding-agent"]
    }
  }
}
```

The first run downloads the Lelu engine, verifies its checksum and writes a starter policy to `~/.lelu`. [Download problems](https://github.com/Lelu-ai/lelu/blob/main/docs/MCP_SERVER.md#if-the-engine-download-fails-or-hangs) · [Tools exposed to the agent](https://github.com/Lelu-ai/lelu/blob/main/docs/MCP_SERVER.md#tools-exposed-to-the-agent)

## Before you trust human review

Answer held `proxy` and `start` calls in your own terminal, not through the agent:

```bash
npx -y lelu-mcp approve                 # list what is waiting
npx -y lelu-mcp approve <review-id>
npx -y lelu-mcp deny <review-id>
```

By default the secret that approves reviews is a file in `~/.lelu`. An agent that can run shell commands as you can read it and approve its own calls. To take it off the machine, run `npx -y lelu-mcp reviewer-key` in your own terminal and save the secret it prints. [How this works, and what it doesn't cover](https://github.com/Lelu-ai/lelu/blob/main/docs/MCP_SERVER.md#before-you-trust-human-review)

## Change the rules

Edit `~/.lelu/policy.coding-agent.yaml` (or `policy.yaml` without the preset) and restart. The first rule that matches wins:

```yaml
rules:
  - id: allow-jira
    match: "jira_*"
    decision: allow
```

These rules are for `start`, `proxy` and `gateway`. The hook has [its own](https://github.com/Lelu-ai/lelu/tree/main/plugin-claude-code#commands).

## More

- [Full reference](https://github.com/Lelu-ai/lelu/blob/main/docs/MCP_SERVER.md): every option, [environment variables](https://github.com/Lelu-ai/lelu/blob/main/docs/MCP_SERVER.md#configuration), [your own engine](https://github.com/Lelu-ai/lelu/blob/main/docs/MCP_SERVER.md#connect-to-an-existing-engine-instead), [Docker and HTTP](https://github.com/Lelu-ai/lelu/blob/main/docs/MCP_SERVER.md#http-transport-docker-compose)
- [Signed audit log](https://github.com/Lelu-ai/lelu/blob/main/docs/MCP_SERVER.md#keep-the-audit-log-in-a-file)
- [Questions and ideas](https://github.com/Lelu-ai/lelu/discussions) · [Report a bug](https://github.com/Lelu-ai/lelu/issues)

Requires Node.js 20 or newer. MIT license.
