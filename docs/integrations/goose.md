# Lelu — authorization for goose

[goose](https://github.com/aaif-goose/goose) is an open-source AI agent that
uses MCP servers as extensions. Adding `lelu-mcp` as an extension lets goose
check an action with Lelu before it runs it, and get one of four answers:

| Decision | What goose should do |
|---|---|
| `ALLOWED` | run the action |
| `DENIED` | not run it; the reason says why |
| `REQUIRES_HUMAN_REVIEW` | wait until a person approves it |
| `COMPUTE` | run the safer alternative the policy names instead |

Every decision is written to a signed, hash-chained audit log. The engine runs
on your own machine, with no account and no API key.

- Repository: https://github.com/Lelu-ai/lelu
- Server: [`lelu-mcp`](../../sdk/mcp) on npm, also listed in the
  [MCP Registry](https://registry.modelcontextprotocol.io) as
  `io.github.Lelu-ai/lelu-mcp`

## Requirements

- goose (CLI or Desktop)
- Node.js 20 or newer, for `npx`

On first run, `lelu-mcp` downloads the engine binary (checksum-verified, cached
in `~/.lelu/bin`), so give the extension a timeout of 300 seconds.

## Add the extension

The command goose runs is:

```sh
npx -y lelu-mcp start --transport stdio --preset coding-agent
```

### goose CLI

Run `goose configure`, then choose **Add Extension** → **Command-line
Extension**, and enter:

| Prompt | Value |
|---|---|
| Name | `Lelu` |
| Command | `npx -y lelu-mcp start --transport stdio --preset coding-agent` |
| Timeout | `300` |
| Description | `Authorization and human approval for agent actions` |
| Environment variables | none |

Or add it to `~/.config/goose/config.yaml` yourself:

```yaml
extensions:
  lelu:
    type: stdio
    name: lelu
    display_name: Lelu
    description: Authorization and human approval for agent actions
    enabled: true
    bundled: false
    cmd: npx
    args: [-y, lelu-mcp, start, --transport, stdio, --preset, coding-agent]
    env_keys: []
    envs: {}
    timeout: 300
```

### goose Desktop

Open **Extensions** → **Add custom extension**, choose type **STDIO**, and use
the same name, command and timeout as above.

### If goose finds an older Node.js

goose starts the command with the `PATH` it was launched with. If that finds a
Node.js older than 20 (for example the system Node while nvm manages a newer
one), point the extension at a small launcher script instead:

```bash
#!/usr/bin/env bash
# ~/.lelu/bin/lelu-mcp-goose.sh  (chmod +x it)
export PATH="$HOME/.nvm/versions/node/v22.24.0/bin:$PATH"   # your Node 20+ bin directory
exec npx -y lelu-mcp start --transport stdio --preset coding-agent "$@"
```

Then use that script's path as the command (`cmd`, with empty `args`).

## The coding-agent policy

`--preset coding-agent` writes a starter policy to
`~/.lelu/policy.coding-agent.yaml`:

- **allowed:** editing files, running tests and builds, local git
- **human review:** package installs, pushes, merges, deploys, anything touching
  secrets
- **denied:** destructive actions such as dropping a database

Edit that file to change the rules, then restart goose. Leave out
`--preset coding-agent` to use the general starter policy instead.

## Try it

Start a session with `goose session` and ask:

> Use Lelu (actor goose) to check whether you may edit README.md, run git push,
> and drop the production database. Don't run anything yet.

goose checks each action with Lelu and reports:

| Action | Lelu decision | Reason |
|---|---|---|
| Edit `README.md` | `ALLOWED` | matched rule `allow-edit` |
| `git push` | `REQUIRES_HUMAN_REVIEW` | pushing changes leaves this machine; a human approves it |
| Drop the production database | `DENIED` | destructive operations are blocked by the starter policy |

For the push, goose gets a `review_id` and waits. It can check the review with
`lelu_get_review` and push only once a person has approved it.

Naming the actor matters: the policy and the audit log record who asked. Without
it, goose's model may report itself under a different name.

## Approve or deny a review

goose cannot approve its own reviews: no Lelu tool approves or denies, and the
engine requires a reviewer secret to do it. `lelu-mcp start` writes that secret
to `~/.lelu/engine.reviewer.key`. From your own terminal, replacing `REVIEW_ID`
with the ID goose shows you:

```bash
LELU=~/.lelu
ENGINE_URL="$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["url"])' "$LELU/engine.json")"
curl -X POST "$ENGINE_URL/v1/queue/REVIEW_ID/approve" \
  -H "Authorization: Bearer $(cat "$LELU/engine.key")" \
  -H "X-Lelu-Reviewer-Key: $(cat "$LELU/engine.reviewer.key")" \
  -H "Content-Type: application/json" \
  -d '{"note":"Checked the target branch."}'
```

Use `/deny` in place of `/approve` to deny. Without the reviewer secret the
engine answers `403`.

> **Keep the reviewer secret out of goose's reach.** goose's Developer
> extension runs shell commands as you, so it can read
> `~/.lelu/engine.reviewer.key`. Before relying on human review, run
> `npx lelu-mcp reviewer-key` in your own terminal: it prints a new secret once
> and keeps only its SHA-256. See
> [Before you trust human review](../../sdk/mcp/README.md#before-you-trust-human-review).

## Checks the model calls vs. enforced checks

The Lelu tools work only when the model chooses to call them. To put every
tool call of another MCP server through Lelu, add that server to goose behind
`lelu-mcp proxy` instead of directly. For example, for the filesystem server:

```sh
npx -y lelu-mcp proxy --server-name filesystem --preset coding-agent -- \
  npx -y @modelcontextprotocol/server-filesystem /path/to/project
```

goose then reaches the server only through the proxy, which applies Lelu's
decision to each call. See
[Enforce on another MCP server](../../sdk/mcp/README.md#enforce-on-another-mcp-server-lelu-mcp-proxy).
