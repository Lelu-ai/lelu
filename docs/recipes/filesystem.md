# Add approvals to the filesystem MCP server

The [filesystem MCP server](https://github.com/modelcontextprotocol/servers/tree/main/src/filesystem)
can overwrite and move your files. Put `lelu-mcp proxy` in front of it and
reads go straight through, while every write waits until you approve it.

It runs on your machine. There is no account to create and no policy to write.
You need Node.js 20 or newer.

## Set it up

**Claude Code**, from the project directory:

```bash
claude mcp add filesystem -- npx -y lelu-mcp proxy --server-name filesystem \
  --preset coding-agent -- npx -y @modelcontextprotocol/server-filesystem "$PWD"
```

**Cursor or Claude Desktop** (`.cursor/mcp.json` or `claude_desktop_config.json`):

```json
{
  "mcpServers": {
    "filesystem": {
      "command": "npx",
      "args": ["-y", "lelu-mcp", "proxy", "--server-name", "filesystem",
               "--preset", "coding-agent", "--",
               "npx", "-y", "@modelcontextprotocol/server-filesystem", "/path/to/project"]
    }
  }
}
```

If you already have a `filesystem` entry, replace it. With both configured, the
agent can still use the one that has no proxy.

The first start downloads the Lelu engine, which can take longer than your
client waits for a server. Run `npx -y lelu-mcp start` once in a terminal first,
and stop it with Ctrl+C when the engine is running.

## What happens to each tool

| Tool | Result | Why |
|---|---|---|
| `read_text_file`, `list_directory` | runs | the preset allows `read_*` and `list_*` |
| `create_directory` | runs | the preset allows `create_*`, and the server marks it non-destructive |
| `write_file`, `edit_file` | **held for approval** | the server marks them `destructiveHint: true` |
| `read_text_file` on `.env` | **held for approval** | the preset reviews calls that touch env files |
| `move_file`, `directory_tree` | blocked | no rule in the preset names them |

The preset allows `write_*` and `edit_*` by name, but a tool's own
`destructiveHint` can make a decision stricter, so these calls are held. It
never works the other way: a server can't loosen your policy by calling its
tool read-only.

To allow `directory_tree`, add this to `~/.lelu/policy.coding-agent.yaml`
above the final `match: "*"` rule, then restart your MCP client:

```yaml
  - id: allow-directory-tree
    match: "directory_tree"
    decision: allow
```

## Approve or deny a held call

When a call is held, the proxy writes the review ID to its log (your client's
MCP log for this server):

```text
write_file: held for human review 4c190ef3-7d69-41f6-878c-56e4e8817d6b (…)
```

Approve it from your own terminal:

```bash
REVIEW_ID=4c190ef3-7d69-41f6-878c-56e4e8817d6b
ENGINE_URL="$(python3 -c 'import json,os;print(json.load(open(os.path.expanduser("~/.lelu/engine.json")))["url"])')"
curl -X POST "$ENGINE_URL/v1/queue/$REVIEW_ID/approve" \
  -H "Authorization: Bearer $(cat ~/.lelu/engine.key)" \
  -H "X-Lelu-Reviewer-Key: $(cat ~/.lelu/engine.reviewer.key)" \
  -H "Content-Type: application/json" -d '{}'
```

Use `/deny` to refuse it. The approval covers that exact call. The API key alone
gets `403`: approving takes the reviewer key as well.

A call nobody answers is blocked after five minutes. Change that with
`--review-timeout <ms>`. If your client gives up on a tool call sooner, raise
the client's timeout.

## What this does not protect against

- **An agent with shell access.** It can change files without this server, and
  it can read `~/.lelu/engine.reviewer.key` and approve its own calls. Move the
  reviewer secret off disk with `npx -y lelu-mcp reviewer-key`, and see
  [Before you trust human review](../../sdk/mcp#before-you-trust-human-review).
- **A server that mislabels a tool.** If a server leaves out `destructiveHint`,
  only your policy rules decide.

More: [all proxy options](../../sdk/mcp#enforce-on-another-mcp-server-lelu-mcp-proxy)
