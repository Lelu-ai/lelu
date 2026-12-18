---
title: Recipe: add approvals to the GitHub MCP server
labels: good first issue,documentation,level-1-first-timer
---
`docs/recipes/filesystem.md` shows how to put `lelu-mcp proxy` in front of the filesystem MCP server. We want the same page for GitHub's remote MCP server, where the calls worth holding are merges, pushes and deletions.

**What to do**
- Follow "Remote servers (`--url`)" in `sdk/mcp/README.md` to connect the proxy to `https://api.githubcopilot.com/mcp/`. Use a fine-grained token limited to a throwaway repository.
- Call a few read tools and a few write tools. Note which ones run, which are held and which are blocked with the `coding-agent` preset.
- Write `docs/recipes/github.md` with the same sections as the filesystem recipe, and link it from the MCP section of the main `README.md`.

**Done when** every row in the table comes from a call you ran, and the page shows how to keep the token out of the config's arguments. Never paste a real token into the pull request.
