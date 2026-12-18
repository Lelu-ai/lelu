---
title: Recipe: add approvals to the Playwright MCP server
labels: good first issue,documentation,level-1-first-timer
---
`docs/recipes/filesystem.md` shows how to put `lelu-mcp proxy` in front of the filesystem MCP server. We want the same page for [Playwright MCP](https://github.com/microsoft/playwright-mcp), so people who already use it can add approvals by copying one command.

**What to do**
- Run Playwright MCP behind the proxy and call several of its tools. Note which ones run, which are held for approval and which are blocked with the `coding-agent` preset.
- Write `docs/recipes/playwright.md` with the same sections as the filesystem recipe: setup, what happens to each tool, the policy rules you had to add, approving a call, and limits.
- Link it from the MCP section of the main `README.md`.

**Done when** every row in the table comes from a call you ran. Put the versions you tested and the proxy's output in the pull request.
