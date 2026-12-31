# Add approvals to the Playwright MCP server

The [Playwright MCP server](https://github.com/microsoft/playwright-mcp) lets an
agent open pages, click, type and run JavaScript in a browser. Put `lelu-mcp
proxy` in front of it and add the rules below, and the agent can look at a page
freely, while everything that acts in the browser waits until you approve it.

It runs on your machine. There is no account to create. You need Node.js 20 or
newer.

## Set it up

**1. Create the policy file.** Run this once in a terminal, and stop it with
Ctrl+C when it says `Listening on stdio…`:

```bash
npx -y lelu-mcp start --preset coding-agent
```

It also downloads the Lelu engine, which can take longer than your client waits
for a server.

**2. Add the [policy rules](#policy-rules-to-add).** Without them, the preset
blocks every Playwright tool.

**3. Add the server.** For **Claude Code**, from the project directory:

```bash
claude mcp add playwright -- npx -y lelu-mcp proxy --server-name playwright \
  --preset coding-agent -- npx -y @playwright/mcp@latest
```

**Cursor or Claude Desktop** (`.cursor/mcp.json` or `claude_desktop_config.json`):

```json
{
  "mcpServers": {
    "playwright": {
      "command": "npx",
      "args": ["-y", "lelu-mcp", "proxy", "--server-name", "playwright",
               "--preset", "coding-agent", "--",
               "npx", "-y", "@playwright/mcp@latest"]
    }
  }
}
```

If you already have a `playwright` entry, replace it. With both configured, the
agent can still use the one that has no proxy.

## Policy rules to add

Add these to `~/.lelu/policy.coding-agent.yaml` above the final `match: "*"` rule,
then restart your MCP client:

```yaml
  - id: playwright-deny-run-code
    match: "browser_run_code_unsafe"
    decision: deny
    reason: "Runs code in the Playwright server, outside the page."
  - id: playwright-allow-snapshot
    match: "browser_snapshot"
    decision: allow
  - id: playwright-allow-find
    match: "browser_find"
    decision: allow
  - id: playwright-allow-screenshot
    match: "browser_take_screenshot"
    decision: allow
  - id: playwright-allow-console
    match: "browser_console_messages"
    decision: allow
  - id: playwright-allow-network
    match: "browser_network_request*"
    decision: allow
  - id: playwright-allow-wait
    match: "browser_wait_for"
    decision: allow
  - id: playwright-review-rest
    match: "browser_*"
    decision: human_review
    reason: "This acts in the browser; a human approves it."
```

The first rule that matches wins, so `playwright-review-rest` has to come last. It
also covers tools Playwright adds later.

**An allow rule for `browser_navigate` has no effect.** The server marks that tool
`destructiveHint: true`, and a tool's own hint can make a decision stricter, never
looser. The same goes for every tool in the "held" row below, so each navigation
and click needs an approval.

## What happens to each tool

With the preset and the rules above, tested with `lelu-mcp` 0.1.23, Lelu engine
0.4.17 and `@playwright/mcp` 0.0.88 on Linux:

| Tool | Result | Why |
|---|---|---|
| `browser_snapshot`, `browser_find`, `browser_take_screenshot`, `browser_console_messages`, `browser_network_requests`, `browser_network_request`, `browser_wait_for` | runs | the `playwright-allow-*` rules, and the server marks them read-only |
| `browser_navigate`, `browser_navigate_back`, `browser_click`, `browser_type`, `browser_press_key`, `browser_fill_form`, `browser_select_option`, `browser_hover`, `browser_drag`, `browser_tabs`, `browser_evaluate`, `browser_file_upload`, `browser_handle_dialog`, `browser_resize`, `browser_emulate_media`, `browser_close` | **held for approval** | `playwright-review-rest` |
| `browser_navigate` to a `.env` file | **held for approval** | the preset reviews calls that touch env files, whatever rule you add below it |
| `browser_run_code_unsafe` | blocked | `playwright-deny-run-code` |
| `browser_drop` | blocked, and hidden from the tool list | the preset's `deny-drop` rule denies `*drop*` |

## Approve or deny a held call

When a call is held, the proxy writes the review ID to its log (your client's
MCP log for this server):

```text
browser_click: held for human review a72db998-307f-4bb2-a4b8-fa87680295df (This acts in the browser; a human approves it.)
```

Approve it from your own terminal:

```bash
npx -y lelu-mcp approve a72db998-307f-4bb2-a4b8-fa87680295df
```

The click then runs, and the agent gets its result. Use `deny` to refuse it, or
leave out the ID to list the calls waiting. The approval covers that exact call.
The command refuses to run without a terminal, which is what an agent's shell
usually lacks.

A call nobody answers is blocked after five minutes. Change that with
`--review-timeout <ms>`. If your client gives up on a tool call sooner, raise
the client's timeout.

## What this does not protect against

- **What a click does.** You approve "click `e3`", not its effect on the site. Look
  at the page before you approve, and don't let the agent use a browser profile
  that is signed in to accounts it doesn't need (`--isolated` keeps the profile in
  memory).
- **Instructions in a page.** The agent reads what a page says, and the page may be
  written to steer it. The proxy scans and labels that text, but can miss some.
- **An agent with shell access.** It can start a browser of its own without this
  server, and it can read `~/.lelu/engine.reviewer.key` and approve its own calls.
  Move the reviewer secret off disk with `npx -y lelu-mcp reviewer-key`, and see
  [Before you trust human review](../../docs/MCP_SERVER.md#before-you-trust-human-review).

More: [all proxy options](../../docs/MCP_SERVER.md#enforce-on-another-mcp-server-lelu-mcp-proxy)
