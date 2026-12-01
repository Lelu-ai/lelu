# lelu-mcp

MCP (Model Context Protocol) server for [Lelu](https://github.com/Lelu-ai/lelu) — policy-gated authorization for AI agents.

Give your agent a `lelu_agent_authorize` tool: before it acts, Lelu decides **allow / deny / human-review / redirect-to-sandbox** based on your policy.

## Quickstart — no account, no Docker, no config

```bash
npx -y lelu-mcp start
```

On first run this downloads the Lelu engine binary (cached in `~/.lelu/bin`), writes a starter policy to `~/.lelu/policy.yaml`, starts the engine locally, and serves MCP over stdio. Everything runs on your machine.

The download comes from the newest engine release that has a binary for your platform and a `SHA256SUMS.txt`; it is checksum-verified before it is written to disk, and resumes if the connection drops. If the local engine can't be started, `lelu-mcp` exits with the reason instead of serving tools with nothing behind them. It never quietly switches to some other engine (such as whatever answers on `localhost:8082`); it only uses an engine you name with `--engine-url` / `LELU_ENGINE_URL` (or `--no-local` for `localhost:8082`).

**Claude Code:**

```bash
claude mcp add lelu -- npx -y lelu-mcp start --transport stdio --preset coding-agent
```

`--preset coding-agent` writes `~/.lelu/policy.coding-agent.yaml`: editing files, running tests, builds and local git are allowed; package installs, pushes, merges, deploys and anything touching secrets or env files go to human review; destructive and execution actions stay denied. Omit it for the general starter policy.

**Claude Desktop / Cursor** (`claude_desktop_config.json` / `.cursor/mcp.json`):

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

Or let the CLI produce it:

```bash
npx lelu-mcp add --cursor             # print the config above and where it goes
npx lelu-mcp add --cursor --write     # add it to .cursor/mcp.json in this project
npx lelu-mcp add --open-code --write  # add it to ./opencode.json (Open Code's format)
```

`--write` keeps the other servers already in the file, and refuses to touch a file it can't parse (or an `opencode.jsonc`). `--mode sse` targets the Docker Compose HTTP/SSE server instead (`http://localhost:3003/sse`, override with `--url`); that config carries an `Authorization: Bearer <MCP_AUTH_TOKEN>` header for you to fill in.

### Engine version and updates

At each start, `lelu-mcp` prints the engine version it is running and where the binary came from. Without `LELU_ENGINE_VERSION`, it looks up the newest engine release and replaces the cached binary when a newer one exists (the release a binary came from is recorded beside it in `~/.lelu/bin/<binary>.release.json`; a binary cached by an older `lelu-mcp` has no record and is replaced). If GitHub can't be reached, the cached engine keeps running and a notice says why. With `LELU_ENGINE_VERSION` set, that release is used, downloaded if the cached binary is a different one, with no release lookup. Every download is checksum-verified before it replaces the cached binary.

The local engine runs with per-install secrets generated on first run and kept in `~/.lelu` (mode 0600): `engine.key` (the API key), `engine.jwt.key` (`JWT_SIGNING_KEY`, which signs the tokens `lelu_mint_token` returns), `engine.vault.key` (`VAULT_KEY`) and `engine.reviewer.key` (the reviewer secret, see below). Setting `JWT_SIGNING_KEY`, `VAULT_KEY` or `LELU_REVIEWER_KEYS` yourself overrides them.

## Before you trust human review

The agent talks to the engine with the API key. If that key alone could approve a review, the agent could approve the reviews it triggered, and human review would be a record, not a control.

So `lelu-mcp start` also generates a reviewer secret, stores it in `~/.lelu/engine.reviewer.key` (mode 0600), and starts the engine with `LELU_REVIEWER_KEYS=human:<secret>`. At startup it prints the file's path to stderr, never the secret. No MCP tool returns the secret, and no MCP tool can approve or deny a review.

Approving or denying a review then needs the secret in the `X-Lelu-Reviewer-Key` header, as well as the API key. The engine records the reviewer as `human` and ignores any `resolved_by` in the body. Without the header it answers `403`.

```bash
LELU=~/.lelu
ENGINE_URL="$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["url"])' "$LELU/engine.json")"
curl -X POST "$ENGINE_URL/v1/queue/$REVIEW_ID/approve" \
  -H "Authorization: Bearer $(cat "$LELU/engine.key")" \
  -H "X-Lelu-Reviewer-Key: $(cat "$LELU/engine.reviewer.key")" \
  -H "Content-Type: application/json" \
  -d '{"note":"Checked the target branch."}'
```

`REVIEW_ID` is the `review_id` from `lelu_agent_authorize`. Use `/deny` in place of `/approve` to deny.

To use your own reviewers, set `LELU_REVIEWER_KEYS` before starting: `name:secret` pairs, comma separated, each secret at least 16 characters. The engine ignores shorter ones. Your value replaces the generated secret.

**One limit.** File permissions keep the secret out of the model's context, not away from your user account. An agent that can run shell commands as you can read `~/.lelu/engine.reviewer.key`. If your agent has shell access, block its reads of `~/.lelu`, or set `LELU_REVIEWER_KEYS` to a secret kept off the machine the agent runs on.

## Change the rules

Edit `~/.lelu/policy.yaml` (or `policy.coding-agent.yaml` for that preset) and restart. The general starter policy denies destructive actions and their common synonyms (`*delete*`, `*drop*`, `*destroy*`, `rm_*`, `remove_*`, `unlink_*`…) and execution (`*exec*`, `*shell*`, `*command*`, `*sql*`, `bash*`), routes anything touching secrets, credentials or env files plus payments and outbound email to human review, redirects production writes to a sandbox path, allows reads, and **default-denies everything else**.

Rules are evaluated top to bottom and the first match on the action **name** wins, so they are a vocabulary list: keep deny/review rules above allow rules (otherwise `read_*` would allow `read_secrets`), and list the synonyms your agent uses.

Omitting `confidence` never loosens a deny: an action the policy denies stays denied without it. Other actions without confidence go to human review in local mode.

```yaml
rules:
  - id: allow-jira
    match: "jira_*"
    decision: allow
```

## Tools exposed to the agent

| Tool | What it does |
|---|---|
| `lelu_agent_authorize` | Authorize an agent action (confidence-aware). Status is `ALLOWED`, `DENIED`, `REQUIRES_HUMAN_REVIEW` (with `review_id`) or `COMPUTE` (run `safe_tool` with `safe_args` instead of the original action) |
| `lelu_authorize` | Authorize a human user action |
| `lelu_mint_token` | Mint a short-lived scoped JWT |
| `lelu_revoke_token` | Revoke a JIT token immediately, by the `token_id` `lelu_mint_token` returned |
| `lelu_get_review` | Read a human-review item's status and note by `review_id` (read-only) |
| `lelu_health` | Check engine health |

## Confidence in local dev mode

Production engines require a verified confidence signal (provider logprobs/entropy) and never trust agent self-reports. MCP hosts can't produce those signals, so the local engine starts with `CONFIDENCE_ALLOW_UNVERIFIED=true` (the tool's optional `confidence` param is honored) and `CONFIDENCE_MISSING_MODE=review` (omitting confidence routes the action to human review). Set either env var yourself to override.

## Connect to an existing engine instead

If you already run the engine (Docker, Kubernetes, or a remote host), point at it — no local engine is spawned:

```bash
npx lelu-mcp start --engine-url http://lelu.internal:8082 --api-key <key>
```

For the engine started by the repo's `docker compose up`, that's `--engine-url http://localhost:8083 --api-key lelu-dev-key` (Compose publishes the engine on host port `8083`; use your `API_KEY` if you set one).

## HTTP transport (Docker Compose)

`--transport http` serves MCP over HTTP/SSE (`GET /sse`, `POST /messages`). Because that port fronts the engine's API key, it refuses to start without `MCP_AUTH_TOKEN` (16+ characters), and every request except `GET /healthz` must carry `Authorization: Bearer <MCP_AUTH_TOKEN>`.

The repo's `docker-compose.yml` runs this as the `mcp` service on host port `3003`:

```bash
export MCP_AUTH_TOKEN="$(openssl rand -hex 24)"
docker compose up -d
claude mcp add --transport sse lelu http://localhost:3003/sse \
  --header "Authorization: Bearer $MCP_AUTH_TOKEN"
```

Without `MCP_AUTH_TOKEN` the `mcp` container exits at startup and says why (`docker compose logs mcp`); the other services still start.

## Configuration

| Env var | Meaning | Default |
|---|---|---|
| `LELU_ENGINE_URL` | Use this engine instead of spawning one | *(local mode)* |
| `LELU_API_KEY` | Bearer key sent to the engine | *(none)* |
| `LELU_HOME` | Local data dir (binary cache, policy, SQLite) | `~/.lelu` |
| `LELU_REVIEWER_KEYS` | Reviewer secrets, `name:secret,...` (secrets 16+ chars). Replaces the generated `~/.lelu/engine.reviewer.key` | `human:<generated>` |
| `LELU_POLICY_PATH` | Policy file for the local engine | `~/.lelu/policy.yaml` (`policy.<preset>.yaml` for a non-general preset) |
| `LELU_POLICY_PRESET` | Starter policy written on first run: `general` or `coding-agent` | `general` |
| `LELU_ENGINE_BINARY` | Use a locally built engine binary (skips download) | *(download)* |
| `LELU_ENGINE_VERSION` | Pin an engine release, e.g. `0.1.0`; a cached binary of another release is replaced | newest, checked at each start |
| `MCP_AUTH_TOKEN` | Bearer token HTTP clients must send; required for `--transport http` (16+ chars) | *(none — HTTP won't start)* |
| `MCP_BIND_ADDR` | Address the HTTP transport listens on | `127.0.0.1` |

Flags: `--engine-url`, `--api-key`, `--timeout <ms>`, `--transport stdio|http`, `--port`, `--no-local`, `--preset general|coding-agent`. Run `npx lelu-mcp --help` for everything.

## License

MIT
