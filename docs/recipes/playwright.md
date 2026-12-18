# Add approvals to the Playwright MCP server

The [Playwright MCP server](https://github.com/microsoft/playwright-mcp) can open
pages, click, type and run JavaScript in your browser. Put `lelu-mcp proxy` in
front of it and read-only tools run through, while tools that change the page
wait for a reviewer.

## Set it up

```bash
npx -y lelu-mcp proxy --server-name playwright --preset coding-agent -- npx -y @playwright/mcp@latest
```

On Windows, use `npx.cmd` and wrap the package name in quotes. The published
`lelu-mcp` package fails to start on Windows until the policy fix in #455 is
released.

## What happens to each tool

Tested with Node 26.15.0, Playwright 1.67.0-alpha-2026-12-17 and lelu engine 0.4.9.

| Tool | Result | Why |
|---|---|---|
| `browser_drop` | hidden from the tool list | always-denied destructive rule |
| `browser_snapshot` | runs | allowed by the rule `pw-allow-snapshot` |
| `browser_navigate` | held for review | allow rule present, but the tool's `destructiveHint=true` annotation escalates it to review |
| `browser_click` | held for review | matched `pw-review-click`; timed out after 30 s with no reviewer |
| `browser_evaluate` | held for review | matched `pw-review-evaluate` |

The engine uses a tool's own annotations to make decisions stricter. An allow
rule alone does not let a `destructiveHint=true` tool through.

## Policy rules you had to add

Add these above the `default-deny` rule in `~/.lelu/policy.coding-agent.yaml`.
They are examples for testing, not recommendations:

```yaml
  - id: pw-allow-snapshot
    match: "browser_snapshot"
    decision: allow
  - id: pw-allow-navigate
    match: "browser_navigate"
    decision: allow
  - id: pw-review-click
    match: "browser_click"
    decision: human_review
  - id: pw-review-evaluate
    match: "browser_evaluate"
    decision: human_review
```

Don't allow `browser_evaluate` or `browser_run_code_unsafe` for general use.

## Approving a held call

When a call is held, the proxy logs a review ID. Approve it with the same
command as the [filesystem recipe](filesystem.md#approve-or-deny-a-held-call).
This approval path was not tested in this recipe.

## What this does not protect against

- **An agent with shell access** can change the browser or files without this server.
- **Pages the agent visits** can contain instructions. Output scanning helps but is not a guarantee.
- **Destructive tools you allow** run without review.

More: [all proxy options](../../sdk/mcp#enforce-on-another-mcp-server-lelu-mcp-proxy)
