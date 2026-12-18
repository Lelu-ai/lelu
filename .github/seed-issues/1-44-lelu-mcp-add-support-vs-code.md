---
title: `lelu-mcp add`: support VS Code (`--vscode`)
labels: good first issue,enhancement,level-1-first-timer
---
`npx lelu-mcp add` prints or writes the MCP config for Cursor, Claude Code and Open Code. VS Code is missing, so VS Code users have to write it by hand.

VS Code reads `.vscode/mcp.json`, and its top-level key is `servers`, not `mcpServers`. See the [VS Code MCP docs](https://code.visualstudio.com/docs/copilot/customization/mcp-servers).

**What to do**
- In `sdk/mcp/src/add.ts`, add a `vscode` target next to `open-code`, with its own entry format.
- Make `npx lelu-mcp add --vscode` print the config, and `--vscode --write` add it to `.vscode/mcp.json`. Keep the other servers in the file, and refuse a file that can't be parsed, as the Cursor target does.
- Add the flag to the help text in `sdk/mcp/src/cli.ts` and to `sdk/mcp/README.md`.

**Done when** tests in `sdk/mcp/src/add.test.ts` cover printing, writing a new file and merging into an existing one, and `npm test` passes in `sdk/mcp`.
