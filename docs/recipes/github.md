# Add approvals to the GitHub MCP server

[GitHub's remote MCP server](https://github.com/github/github-mcp-server/blob/main/docs/remote-server.md)
can merge pull requests, push commits and delete files. Put `lelu-mcp proxy` in
front of it and most reads go straight through, `merge_pull_request` and
`push_files` wait until you approve them, and `delete_file` is blocked. One
write, `create_or_update_file`, still commits without asking until you
[add a rule](#policy-rules-to-add).

The proxy runs on your machine and connects to GitHub for you. You need Node.js
20 or newer.

## Set it up

**1. Make a token.** Create a
[fine-grained personal access token](https://github.com/settings/personal-access-tokens/new)
limited to the repositories the agent works on, with read and write access to
Contents, Issues and Pull requests. Leave Administration off. What the token
can't do, the agent can't do through this server either, whatever your policy
says.

**2. Put it in your environment**, in the terminal you start Claude Code from
(bash or zsh). Run this, paste the token and press Enter. Nothing is shown, and
the token doesn't end up in your shell history:

```bash
read -rs GITHUB_TOKEN && export GITHUB_TOKEN
```

**3. Add the server.** For **Claude Code**, from the project directory:

```bash
claude mcp add github --env 'GH_MCP_TOKEN=${GITHUB_TOKEN}' -- npx -y lelu-mcp proxy \
  --preset coding-agent --url https://api.githubcopilot.com/mcp/ \
  --header 'Authorization: Bearer ${GH_MCP_TOKEN}'
```

Keep the single quotes, so the shell leaves both `${…}` alone. The two names are
different on purpose. Claude Code replaces `${VAR}` in a server's arguments with
the variable's value, so `Bearer ${GITHUB_TOKEN}` would put the token itself in
the proxy's command line, where `ps` shows it. `GH_MCP_TOKEN` is set only for
the proxy, which fills it in when it sends the header.

**Cursor or Claude Desktop** (`.cursor/mcp.json` or `claude_desktop_config.json`):

```json
{
  "mcpServers": {
    "github": {
      "command": "npx",
      "args": ["-y", "lelu-mcp", "proxy", "--preset", "coding-agent",
               "--url", "https://api.githubcopilot.com/mcp/",
               "--header", "Authorization: Bearer ${GH_MCP_TOKEN}"],
      "env": { "GH_MCP_TOKEN": "…" }
    }
  }
}
```

Here the token is in the file's `env` block, so don't commit the file.

If you already have a `github` entry, replace it. With both configured, the
agent can still use the one that has no proxy.

The first start downloads the Lelu engine, which can take longer than your
client waits for a server. Run `npx -y lelu-mcp start` once in a terminal first,
and stop it with Ctrl+C when the engine is running.

## What happens to each tool

| Tool | Result | Why |
|---|---|---|
| `get_file_contents`, `list_commits`, `list_issues` | runs | the preset allows `get_*` and `list_*` |
| `create_branch`, `create_pull_request` | runs | the preset allows `create_*` |
| `create_or_update_file` | **runs, and commits to the branch** | `create_*` matches it too; see below |
| `push_files` | **held for approval** | the preset reviews `*push*` |
| `merge_pull_request` | **held for approval** | the preset reviews `*merge*` |
| `get_file_contents` on `.env` | **held for approval** | the preset reviews calls that touch env files |
| `delete_file` | blocked, and hidden from the tool list | the preset denies `*delete*` |
| `issue_read`, `pull_request_read` | blocked | no rule in the preset names them |
| `issue_write`, `add_issue_comment` | blocked | no rule in the preset names them |

Apart from the rules for secret files, the preset decides by tool name. GitHub's server doesn't set `destructiveHint`
on `merge_pull_request`, `push_files` or `create_or_update_file`, so that hint
can't make those calls stricter.

## Policy rules to add

`create_or_update_file` can commit to `main` without asking you, and the agent
can't read a single issue or pull request. To fix both, add this to
`~/.lelu/policy.coding-agent.yaml` above the `allow-read` rule, then restart your
MCP client:

```yaml
  - id: review-create-or-update-file
    match: "create_or_update_file"
    decision: human_review
    reason: "This commits to a branch on GitHub; a human approves it."
  - id: allow-issue-read
    match: "issue_read"
    decision: allow
  - id: allow-pull-request-read
    match: "pull_request_read"
    decision: allow
```

The first rule that matches wins, so the review rule has to come before
`allow-create`.

## Approve or deny a held call

When a call is held, the proxy writes the review ID to its log (your client's
MCP log for this server):

```text
push_files: held for human review f72b279b-5346-47f5-ace6-ecf68996418a (Pushing changes leaves this machine; a human approves it.)
```

Approve it from your own terminal:

```bash
npx -y lelu-mcp approve f72b279b-5346-47f5-ace6-ecf68996418a
```

Use `deny` to refuse it, or leave out the ID to list the calls waiting. The
approval covers that exact call. The command refuses to run without a terminal,
which is what an agent's shell usually lacks.

A call nobody answers is blocked after five minutes. Change that with
`--review-timeout <ms>`. If your client gives up on a tool call sooner, raise
the client's timeout.

## What this does not protect against

- **An agent with shell access.** It can run `git push` or `gh` with your own
  login, without this server. It can also read `GITHUB_TOKEN` from its
  environment and `~/.lelu/engine.reviewer.key` from disk, and approve its own
  calls. Limit the token, protect your branches on GitHub, move the reviewer
  secret off disk with `npx -y lelu-mcp reviewer-key`, and see
  [Before you trust human review](../../docs/MCP_SERVER.md#before-you-trust-human-review).
- **New or renamed tools.** GitHub can add tools at any time, and the preset only
  knows their names. A new `create_*` tool runs without asking unless an earlier
  rule matches it or GitHub marks it `destructiveHint: true`.

More: [all proxy options](../../docs/MCP_SERVER.md#enforce-on-another-mcp-server-lelu-mcp-proxy)
