# lelu-mcp reference

Every command, option and limit of the [`lelu-mcp`](https://www.npmjs.com/package/lelu-mcp) package. For a short introduction, see the [package README](../sdk/mcp/README.md).

## Quickstart — no account, no Docker, no config

Requires Node.js 20 or newer.

```bash
npx -y lelu-mcp start
```

On first run this downloads the Lelu engine binary (cached in `~/.lelu/bin`), writes a starter policy to `~/.lelu/policy.yaml`, starts the engine locally, and serves MCP over stdio. Everything runs on your machine.

The MCP server answers your client right away, while the engine downloads and starts in the background. A tool call made before the engine is ready waits up to `--timeout`, then returns an error saying how far it is ("No decision was made, so do not treat the action as allowed"). If your client stops `lelu-mcp` during the download, the next start continues where it left off. (`proxy` doesn't serve until the engine is ready, so start `lelu-mcp` once beforehand on a slow connection: `npx -y lelu-mcp start </dev/null`.)

If the engine dies while `start` is running, it is started again on the same address. What it kept only in memory, such as session taint, is lost. `proxy` does not restart it: calls stay blocked until you restart the proxy, so that a crash can't clear a session that is being held for review.

Each `lelu-mcp` version downloads the engine release it was tested with. The download is checksum-verified before it is written to disk, and resumes if the connection drops. If the local engine can't be started, `lelu-mcp` exits with the reason instead of serving tools with nothing behind them. It never quietly switches to some other engine (such as whatever answers on `localhost:8082`); it only uses an engine you name with `--engine-url` / `LELU_ENGINE_URL` (or `--no-local` for `localhost:8082`).

**Cursor and VS Code**, one click, with the coding-agent preset:

[![Add to Cursor](https://cursor.com/deeplink/mcp-install-dark.svg)](https://cursor.com/install-mcp?name=lelu&config=eyJjb21tYW5kIjoibnB4IiwiYXJncyI6WyIteSIsImxlbHUtbWNwIiwic3RhcnQiLCItLXRyYW5zcG9ydCIsInN0ZGlvIiwiLS1wcmVzZXQiLCJjb2RpbmctYWdlbnQiXX0%3D)
[![Install in VS Code](https://img.shields.io/badge/VS_Code-Install_Lelu-0098FF?style=flat-square)](https://vscode.dev/redirect?url=vscode%3Amcp%2Finstall%3F%257B%2522name%2522%253A%2522lelu%2522%252C%2522command%2522%253A%2522npx%2522%252C%2522args%2522%253A%255B%2522-y%2522%252C%2522lelu-mcp%2522%252C%2522start%2522%252C%2522--transport%2522%252C%2522stdio%2522%252C%2522--preset%2522%252C%2522coding-agent%2522%255D%257D)

**Claude Code** (to check every tool call rather than offer tools, see [`setup`](#check-every-tool-call-lelu-mcp-setup)):

```bash
claude mcp add lelu -- npx -y lelu-mcp start --transport stdio --preset coding-agent
```

`--preset coding-agent` writes `~/.lelu/policy.coding-agent.yaml`: editing files, running tests, builds, local git, new branches and new pull requests are allowed; package installs, pushes, merges, deploys, most other `create_*` tools and anything touching secrets or env files go to human review; destructive and execution actions stay denied. Reads and edits of secret files, by path (`.env`, `~/.ssh/`, `*.pem`, `~/.lelu/`, …), go to review even though `read_*` and `edit_*` are allowed. The check covers path arguments such as `path`, `filePath` or `files`, lists, and objects one level down; a path nested deeper, in an argument with another kind of name, or inside free text is not checked. A call with a very long list of paths (about 25 or more) goes to review too. A policy file written by an earlier version keeps its old rules: to get new ones, move it aside and restart. Omit it for the general starter policy.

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
npx lelu-mcp add --vscode --write     # add it to .vscode/mcp.json (VS Code's "servers" format)
npx lelu-mcp add --open-code --write  # add it to ./opencode.json (Open Code's format)
```

`--write` keeps the other servers already in the file, and refuses to touch a file it can't parse (or an `opencode.jsonc`). `--mode sse` targets the Docker Compose HTTP/SSE server instead (`http://localhost:3003/sse`, override with `--url`); that config carries an `Authorization: Bearer <MCP_AUTH_TOKEN>` header for you to fill in.

### Check every tool call: `lelu-mcp setup`

The MCP tools above only help when the model chooses to call them. `setup` installs Lelu's hook into Claude Code and Codex CLI, which runs before every tool call, outside the model:

```bash
npx -y lelu-mcp setup              # each agent found; shows the changes and asks first
npx -y lelu-mcp setup --codex      # only one: --claude or --codex
npx -y lelu-mcp setup --dry-run    # only show the changes
npx -y lelu-mcp setup --uninstall  # take it out again
```

- **Claude Code:** installs the [`lelu` plugin](https://github.com/Lelu-ai/lelu/tree/main/plugin-claude-code) for your user, through `claude plugin`.
- **Codex CLI:** downloads the checker to `~/.lelu/claude-plugin/codex`, verifies it against the release's checksums, and adds one entry to `~/.codex/hooks.json` (or `$CODEX_HOME`). Codex asks you to trust the hook when it next starts.
- Your own hooks stay. Running it again updates the Claude Code plugin to the latest version, and Codex's checker to the one this `lelu-mcp` comes with (`npx -y lelu-mcp@latest setup` gets the newest). A session that is already open keeps the old plugin until you restart it. A `hooks.json` it can't parse is left alone.
- It starts in shadow mode, which records and blocks nothing. Setup never changes the mode; it tells you how to turn blocking on.
- `--uninstall` leaves your ledger, mode and rules in `~/.lelu/claude-plugin`.
- `--yes` skips the question, for scripts. Without a terminal and without `--yes`, nothing changes.
- If you use several Claude Code accounts through `CLAUDE_CONFIG_DIR`, run setup once with each: every folder has its own plugins.

It needs Linux or macOS, and doesn't use the engine: the hook makes its decisions locally with its own rules.

### See what nothing checks: `lelu-mcp audit`

A report on the coding agents on this machine, for before you write any policy:

```bash
npx -y lelu-mcp audit                      # a summary in the terminal
npx -y lelu-mcp audit --json               # for scripts
npx -y lelu-mcp audit --html > audit.html  # one self-contained page to share
```

It reads the config files of Claude Code, Codex CLI, Cursor, Claude Desktop, Gemini CLI, VS Code and OpenCode: yours, and those of the project you run it in. It changes nothing, starts no engine, MCP server or other program, and, without [`--report`](#send-it-to-your-engine---report), makes no network request (`npx` itself downloads `lelu-mcp` the first time).

| Finding | Severity | Reported when |
|---|---|---|
| `exfiltration-path` | high | One agent's unchecked servers can together read private data, read content others wrote, and send data out |
| `hidden-instructions` | high | A Skill, or a server's description in the config, has invisible text or tells the model to hide something from you or to ignore its instructions |
| `plaintext-secret` | high | A server's `env`, headers, arguments or URL hold a secret rather than a reference to one |
| `unchecked-tools` | medium | Neither Lelu's hook nor its proxy sees the calls |
| `shadow-mode` | low | The hook is installed but only records |
| `unpinned-package` | low | `npx`, `uvx` or a similar runner starts a server without an exact version |

Each finding comes with a fix. In the server list, "checked by" tells the two kinds of cover apart: the **proxy** checks every call against your policy, while the **hook** lets MCP calls through unless the session has read a secret.

**No secrets in the report.** It names the variable or header, never the value. Arguments, URL paths and descriptions are left out altogether, because a secret there can't always be recognized. File paths start at `~`. Server, Skill and project names are included, so look through the page before you share it.

What it can't tell you:

- **Tool descriptions aren't read**, because that means starting each server. The proxy screens them when it runs one.
- **What a server can do** is known only for common servers, by package, image or host. One it doesn't know adds nothing to `exfiltration-path`.
- **A secret with no telltale name or shape** is missed.
- **Organization-managed settings and Gemini CLI extensions** aren't read.
- `lelu-mcp` without a version isn't reported, since that is how these docs run it. Pin it too if you pin the rest.

The exit code is 0 whether or not there are findings.

#### Send it to your engine: `--report`

The engine only sees agents that call it. To list the MCP servers and Skills on a machine that nothing checks yet, send them to an engine you host:

```bash
export LELU_API_KEY=…   # the engine's admin key
npx -y lelu-mcp audit --report --engine-url https://lelu.example.com
npx -y lelu-mcp audit --report --dry-run    # print what would be sent, and send nothing
```

`GET /v1/nhi` then lists each one with type `local_tool`, and `by_host` counts them per machine:

| Status | What checks it (`coverage`) |
|---|---|
| `enforced` | `proxy` (or the gateway), `hook` in enforce mode, or `lelu` for Lelu's own server |
| `unenforced` | `none`, or `hook_shadow`: the hook is installed but only records. These get a `LOCAL-01` finding |
| `stale` | Not in any report for 30 days, so its state isn't known |

`enforced` with `hook` is weaker than with `proxy` for an MCP server, as described above.

**What is sent:** the machine's name (its hostname, or `--host <name>`), the directory you ran it in, and for each server and Skill its name, agent, config file and coverage, and what a server launches: the package, program or URL origin. Arguments, environment values, headers, URL paths and the text of a Skill are never sent. The engine refuses a report with any other field, and drops a launch that isn't in that form.

**Each report replaces the last one** for that machine and that project, so running it again updates entries, and servers you removed disappear. Servers found only in a project's own config stay until you run it in that project again. If a config file can't be read, nothing is removed.

Things to know:

- **It needs the engine's admin key**, which can do everything on the engine. Run it where that key may be, for example from your device setup scripts, and don't hand the key to every developer.
- **It is what the machine says.** Whoever holds the key can report anything, and a config can change right after a report.
- **Servers behind a gateway** aren't listed one by one, only the gateway.
- **The hosted cloud** doesn't take reports.
- On a self-hosted dashboard, `LELU_DASHBOARD_LOCAL_TOOLS=on` shows the list to admins on the Security page.

### Engine version and updates

At each start, `lelu-mcp` prints the engine version it is running and where the binary came from. Each `lelu-mcp` version runs the engine release it was tested with, so a start that finds it cached makes no network request, and a new engine reaches you with a new `lelu-mcp`. An older cached binary is replaced; a newer one is kept. (The release a binary came from is recorded beside it in `~/.lelu/bin/<binary>.release.json`.) If the download fails, the cached engine keeps running and a notice says why.

To choose the engine yourself, set `LELU_ENGINE_VERSION` to a release, such as `0.4.15`, or to `latest` to look up the newest release at each start. Every download is checksum-verified before it replaces the cached binary.

#### If the engine download fails or hangs

A download that receives no data for 30 seconds is retried with backoff (up to 8 attempts, resuming where it stopped), and each retry is logged. Releases that ship a gzipped copy of the binary are downloaded compressed. If that isn't enough:

- **Behind a proxy**: set `HTTPS_PROXY` (and `NO_PROXY` for hosts to reach directly). lelu-mcp routes its GitHub requests through it; Node's own `fetch` ignores these variables.
- **"GitHub's API rate limit … is used up"**, or **`api.github.com` unreachable**: only `LELU_ENGINE_VERSION=latest` uses GitHub's API. Unset it, set it to a version, or set `GITHUB_TOKEN` to any GitHub token to raise the limit of 60 requests an hour.
- **No release downloads at all**: download `lelu-engine-<os>-<arch>` from the [engine releases](https://github.com/Lelu-ai/lelu/releases?q=engine-v) yourself, or build it (`go build ./cmd/engine` in `engine/`), then run with `LELU_ENGINE_BINARY=/path/to/lelu-engine`.
- **Engine already running elsewhere**: set `LELU_ENGINE_URL` to it and nothing is downloaded.

The local engine runs with per-install secrets generated on first run and kept in `~/.lelu` (mode 0600): `engine.key` (the API key), `engine.jwt.key` (`JWT_SIGNING_KEY`, which signs the tokens `lelu_mint_token` returns), `engine.vault.key` (`VAULT_KEY`), `engine.admin.key` (`LELU_ADMIN_KEY`) and `engine.reviewer.key` (the reviewer secret, see below; `engine.reviewer.sha256` after `lelu-mcp reviewer-key`). Setting `JWT_SIGNING_KEY`, `VAULT_KEY`, `LELU_REVIEWER_KEYS` or `LELU_REVIEWER_KEY_HASHES` yourself overrides them.

### Keep the audit log in a file

By default the local engine's audit events are relayed on `lelu-mcp`'s stderr, one per line with an `[engine] ` prefix, mixed in with the engine's log lines. To get a file you can hand to `lelu-cli audit verify`, pass `--audit-file`:

```bash
npx -y lelu-mcp start --transport stdio --audit-file ~/.lelu/audit.jsonl
```

- The engine writes the events to that file itself and they are no longer relayed on stderr. The startup banner names the file.
- The file is created with mode `0600` and appended to across restarts. A leading `~` is expanded to your home directory, and a relative path is resolved against the directory `lelu-mcp` runs in.
- **In an MCP host config, give an absolute path or one that starts with `~/`.** A host starts `lelu-mcp` from its own working directory, which on some desktop hosts is `/`, so a relative path such as `audit.jsonl` ends up somewhere you did not expect or fails with permission denied:

  ```json
  "args": ["-y", "lelu-mcp", "start", "--transport", "stdio", "--audit-file", "~/.lelu/audit.jsonl"]
  ```
- `LELU_AUDIT_LOG_PATH` in the environment does the same. If both are set, the flag wins.
- It needs engine 0.4.4 or newer. With an older engine `lelu-mcp` stops the engine and exits with an error, because that engine would ignore the setting and keep writing events to stdout. An engine built from source (it reports version `dev`) is accepted.
- One file per engine: a second `lelu-mcp` pointed at a file another engine has open exits at startup, and the engine's log line says the file is locked.
- If you give two clients different files, also give each its own `LELU_AUDIT_STATE_PATH`, so each file always continues its own chain.
- It only applies to the engine `lelu-mcp` starts. With `--engine-url`, `LELU_ENGINE_URL` or `--no-local` the flag is an error; set `LELU_AUDIT_LOG_PATH` on the engine you run instead.
- `proxy` takes the same flag.

At each start `lelu-mcp` saves the engine's public keys to `~/.lelu/jwks.json`, so you can verify the file after the engine has exited. `lelu-cli` is attached to the [engine releases](https://github.com/Lelu-ai/lelu/releases) after 0.4.9:

```bash
lelu-cli audit verify ~/.lelu/audit.jsonl --jwks ~/.lelu/jwks.json --state ~/.lelu/audit-chain.json
```

Verifying the file, and what a restart or a new file means for the chain, is covered in [AUDIT_RECEIPTS.md](https://github.com/Lelu-ai/lelu/blob/main/docs/AUDIT_RECEIPTS.md#writing-the-log-to-a-file).

## Before you trust human review

The agent talks to the engine with the API key. If that key alone could approve a review, the agent could approve the reviews it triggered, and human review would be a record, not a control.

So `lelu-mcp start` also generates a reviewer secret, stores it in `~/.lelu/engine.reviewer.key` (mode 0600), and starts the engine with `LELU_REVIEWER_KEYS=human:<secret>`. At startup it prints the file's path to stderr, never the secret. No MCP tool returns the secret, and no MCP tool can approve or deny a review.

To answer a review, run this in your own terminal:

```bash
npx -y lelu-mcp approve                 # list what is waiting, with each call's arguments
npx -y lelu-mcp approve <review-id> --note "Checked the target branch."
npx -y lelu-mcp deny <review-id>
```

The review ID is the `review_id` from `lelu_agent_authorize`, or the one `proxy` logs when it holds a call. Each MCP server entry runs its own engine, and the command finds the one holding the call. It refuses to run without a terminal, so an agent's shell doesn't answer a review by accident.

Over HTTP, `POST /v1/queue/<review-id>/approve` (or `/deny`) takes the API key as a Bearer token and the reviewer secret in the `X-Lelu-Reviewer-Key` header. Without that header the engine answers `403`. It records the reviewer as `human` and ignores any `resolved_by` in the body. Send it to the engine holding the call: each running engine's address is in `~/.lelu/engines/<pid>.json`.

To use your own reviewers, set `LELU_REVIEWER_KEYS` before starting: `name:secret` pairs, comma separated, each secret at least 16 characters (the engine refuses to start if any is shorter). Your value replaces the generated secret. To give the local engine only digests of your reviewers' secrets, use `LELU_REVIEWER_KEY_HASHES` (below).

### Keep the reviewer secret out of the agent's reach

File permissions keep `engine.reviewer.key` out of the model's context, not away from your user account. The MCP host starts `lelu-mcp` as you, so the agent runs as you too, and an agent that can run shell commands or read files as you can read the key and approve its own held calls. `lelu-mcp start` says so on stderr each time it starts in this mode.

To keep the secret off the machine, run this once **in your own terminal**, not through the agent:

```bash
npx -y lelu-mcp reviewer-key
```

It prints a new reviewer secret once, keeps only its SHA-256 in `~/.lelu/engine.reviewer.sha256`, and deletes `engine.reviewer.key`. Save the secret where the agent can't read it, such as a password manager, then restart your MCP client. From then on `lelu-mcp start` gives the engine `LELU_REVIEWER_KEY_HASHES=human:<sha256>` instead of the secret, so neither the files in `~/.lelu` nor the engine's environment hold anything that approves a review. `lelu-mcp approve` and `deny` then ask for the secret, without showing what you type.

- `--stdin` hashes a secret you pipe in (16+ characters) instead of generating one, for example `pass show lelu/reviewer | npx -y lelu-mcp reviewer-key --stdin`. Make it a random secret, such as one your password manager generates: the agent can read the digest, and a SHA-256 is fast enough to brute-force offline if the secret could be guessed.
- `--format scrypt` stores a salted scrypt digest (`scrypt$131072$8$1$<salt hex>$<key hex>`, N=2^17, r=8, p=1) instead of the SHA-256, which makes guessing the secret from it slow. It needs an engine newer than 0.4.4; older engines refuse to start with it, and `lelu-mcp` says why. It is not the default because an older engine set with `LELU_ENGINE_VERSION` may not read it. Each approval or denial then costs the engine one scrypt (about 128 MiB and a few hundred milliseconds).
- The command refuses to print the secret when stdout is not a terminal, so it does not end up in a log or an agent's context; `--allow-pipe` overrides that.
- Running it again replaces the secret. To go back to a key file, delete `engine.reviewer.sha256`.
- It needs an engine that supports `LELU_REVIEWER_KEY_HASHES` (newer than 0.4.2). An older engine refuses to start, and `lelu-mcp` says why.

What this does not cover: an agent that can **write** as you can still change `~/.lelu` (the policy, the digest, `engine.admin.key`) and have it take effect at the next restart. Against an agent you don't trust with your account, run the engine as another OS user or on another machine and point `lelu-mcp` at it with `--engine-url`. Setting `LELU_REVIEWER_KEYS` for the local engine does not help: the engine is a child process running as you, and its environment is readable by your user (`/proc/<pid>/environ` on Linux). Use `LELU_REVIEWER_KEY_HASHES` for your own reviewers instead: `name:<sha256 hex of the secret>` for a random secret, or `name:scrypt$N$r$p$<salt hex>$<key hex>` for one that may be guessable (see [DEPLOYMENT_SECURITY.md](https://github.com/Lelu-ai/lelu/blob/main/docs/DEPLOYMENT_SECURITY.md)).

## Change the rules

Edit `~/.lelu/policy.yaml` (or `policy.coding-agent.yaml` for that preset) and restart. The general starter policy denies destructive actions and their common synonyms (`*delete*`, `*drop*` — except `undelete_*` and `dropdown_*` — `*destroy*`, `rm_*`, `remove_*`, `unlink_*`…) and execution (`*exec*`, `*shell*`, `*command*`, `*sql*`, `bash*`), routes anything touching secrets, credentials or env files plus payments and outbound email to human review, redirects production writes to a sandbox path, allows reads, and **default-denies everything else**.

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
| `lelu_get_review` | Read a human-review item's status, resource and note by `review_id`, and what to do next (read-only). After an approval the agent runs the action; calling `lelu_agent_authorize` again would open a new review |
| `lelu_health` | Check engine health, and whether the engine accepts the API key |

These tools only help when the model chooses to call them. To make every tool
call go through Lelu, use the proxy below.

## Enforce on another MCP server: `lelu-mcp proxy`

`lelu-mcp proxy` sits in front of any MCP server. Your MCP client starts the
proxy instead of the server, and the proxy starts the server (or connects to
a remote one, see [Remote servers](#remote-servers---url)). Every
`tools/call` is authorized by the engine before it is forwarded:

| Decision | What the proxy does |
|---|---|
| allow | Forwards the call |
| deny | Returns an error result with the reason. The server never sees the call |
| human_review | Holds the call until a person approves or denies the review, then redeems the approval against the exact same call and forwards it |
| compute | Calls the redirect's tool with its arguments instead of the original |

The model can't skip this step: it reaches the server only through the proxy.
If the engine can't be reached, a review isn't resolved in time, or a redirect
names a tool the server doesn't offer or whose definition is flagged or waiting
for approval, the call is blocked.

Example, Claude Code with the filesystem server:

```bash
claude mcp add filesystem -- npx -y lelu-mcp proxy --server-name filesystem \
  --preset coding-agent -- npx -y @modelcontextprotocol/server-filesystem "$PWD"
```

The same in an `mcpServers` config (Cursor, Claude Desktop):

```json
{
  "mcpServers": {
    "filesystem": {
      "command": "npx",
      "args": ["-y", "lelu-mcp", "proxy", "--server-name", "filesystem", "--",
               "npx", "-y", "@modelcontextprotocol/server-filesystem", "/path/to/project"]
    }
  }
}
```

The engine options of `start` apply (`--engine-url`, `--api-key`, `--preset`,
`--no-local`, `--audit-file`). Options for the proxy:

| Option | Default | Meaning |
|---|---|---|
| `--url <url>` | | Proxy a remote MCP server instead of starting one; see [Remote servers](#remote-servers---url). Give either `--url` or `-- <command>`, not both |
| `--header 'Name: value'` | | HTTP header for the remote server, repeatable. `${VAR}` in the value is read from the environment |
| `--allow-insecure-http` | off | Allow a plain `http://` `--url` to a host other than `localhost`, `127.0.0.1` or `::1` |
| `--server-name <name>` | the command, or for `--url` the URL's origin and path | Name the engine pins tool definitions under. Keep it stable: a changed tool description or schema under the same name is flagged as drift |
| `--actor <name>` | `mcp_proxy` | Actor the engine sees for every call |
| `--confidence <0-1\|none>` | `1` | The proxy has no confidence signal from the model, so it reports the same number for every call. **With the default `1`, confidence thresholds in your policy never trigger: the confidence gate does nothing.** Only policy rules and the risk model decide (high-criticality actions still go to review). `none` sends no confidence, so the engine's missing-signal mode decides (in local mode that routes every call to review) |
| `--review-timeout <ms>` | `300000` | How long to hold a call for human review before blocking it |
| `--approve-in-chat` | off | Also ask about a held call in the MCP client; see [Approve in the chat](#approve-in-the-chat---approve-in-chat) |
| `--no-scan-output` | scanning on | Don't send tool output, resource text and prompt text to the engine's injection scan (`/v1/scan/output`). Also `LELU_SCAN_OUTPUT=off`. Output is still wrapped and image-stripped |
| `--redact-output <mode>` | `secrets` | What to replace with a placeholder in server output: `secrets`, `all` (adds personal data) or `off`; see [Secrets and personal data](#secrets-and-personal-data---redact-output). Also `LELU_REDACT_OUTPUT` |
| `--no-canaries` | canaries on | Don't put a canary in output wrappers or look for one in arguments; see [Following output into later calls](#following-output-into-later-calls-canaries-and-value-labels). Also `LELU_CANARIES=off` |
| `--no-value-labels` | labels on | Don't label calls whose arguments repeat a secret or text from earlier output; same section. Also `LELU_VALUE_LABELS=off` |
| `--allow-image-hosts <hosts>` | none | Comma-separated hosts that images in server output may load from; subdomains match too. Also `LELU_IMAGE_ALLOWLIST`. Every other remote image is replaced |
| `--inject-credential <spec>` | | Inject a stored vault credential into upstream `Authorization`/custom headers (`provider:header=Name[:raw]`) or stdio env (`provider:env=VAR`) only after the call is allowed, using `LELU_PROXY_KEY` (`--proxy-api-key`). **Security boundary:** if `lelu-mcp proxy` runs as the same OS user as an agent with shell access, the agent can read `LELU_PROXY_KEYS` from the proxy's config or environment and fetch tokens for its own allowed calls. To keep raw tokens fully away from the agent, run the proxy as a separate OS user or on another host |
| `--user-id <id>` | `default` | User identity for `--inject-credential` (also sent as `acting_for` on authorize requests) |

### Approve in the chat (`--approve-in-chat`)

With this flag, the proxy also asks about a held call in your MCP client, if
the client can show prompts (MCP elicitation, form mode). You see the server,
the call, why it was held and its arguments, and choose **Approve this call
once** or **Deny**:

```bash
claude mcp add filesystem -- npx -y lelu-mcp proxy --server-name filesystem \
  --preset coding-agent --approve-in-chat -- npx -y @modelcontextprotocol/server-filesystem "$PWD"
```

The answer resolves the same review that Slack or `curl` would, so whoever
answers first decides. Declining the prompt denies the call. Closing it, or
sending no choice, decides nothing: the call stays held for the other channels
until `--review-timeout`.

**A chat approval is only as trustworthy as the client.** The model can't
answer the prompt, but the proxy relies on the client to ask you. Some clients
can answer for you: a Claude Code
[`Elicitation` hook](https://code.claude.com/docs/en/hooks#elicitation) can
accept prompts with no dialog, and an agent that can edit the client's settings
could add one.

The proxy approves with `~/.lelu/engine.reviewer.key`, so the flag has no
effect, and says so at startup, when:

- you ran `lelu-mcp reviewer-key`, which takes the secret off this machine
- you set your own `LELU_REVIEWER_KEYS` or `LELU_REVIEWER_KEY_HASHES`
- the engine isn't the local one (`--engine-url`, `--no-local`)

The proxy never asks in the chat about a tool whose definition changed or that
looks like another tool: approving that accepts the new definition for good, not
one call. It needs an engine that reports why a call was held; with an older one
(0.4.3, for example) there is no prompt. The audit log records a chat approval
in the reviewer's note.

### Remote servers (`--url`)

For an MCP server that runs elsewhere and is reached over HTTP, give its URL
instead of a command:

```bash
export GITHUB_TOKEN=…   # in the environment the MCP client starts the proxy with
claude mcp add github -- npx -y lelu-mcp proxy --preset coding-agent \
  --url https://api.githubcopilot.com/mcp/ \
  --header 'Authorization: Bearer ${GITHUB_TOKEN}'
```

```json
{
  "mcpServers": {
    "github": {
      "command": "npx",
      "args": ["-y", "lelu-mcp", "proxy", "--url", "https://api.githubcopilot.com/mcp/",
               "--header", "Authorization: Bearer ${GITHUB_TOKEN}"],
      "env": { "GITHUB_TOKEN": "…" }
    }
  }
}
```

- The proxy speaks Streamable HTTP to the server. If the server answers that
  with 400, 404 or 405 (it only speaks the older HTTP+SSE transport), the
  proxy connects again over SSE. Authentication errors (401, 403) are not
  retried.
- `--header` can be repeated. The proxy replaces `${VAR}` in a header value
  with the environment variable `VAR`, so the token doesn't have to be
  written into the arguments: it can come from the environment the client
  runs in, or the client config's `env` block. Use single quotes in a shell
  so the shell leaves `${VAR}` alone. An unset or empty variable is an error, and
  Lelu's own variables (`LELU_*`, `MCP_AUTH_TOKEN`) can't be used. Header
  values are never logged; only their names are.
- The URL must be `https://`, except for `localhost`, `127.0.0.1` and `::1`.
  For plain `http://` to any other host, add `--allow-insecure-http`: the
  headers and every tool call and result then cross the network unencrypted.
  Credentials in the URL (`https://user:pass@…`) are refused; use `--header`.
- Tool definitions are pinned under the URL's origin and path (for example
  `https://api.githubcopilot.com/mcp`; no query string, no trailing slash),
  so the pins of two remote servers never mix. `--server-name` overrides it.
  The query string is also left out of the log, as it can carry a key.
- Everything else works as it does for a local server: list screening,
  call authorization, output scanning and the session id.
- One proxy fronts one server. To put several servers behind one endpoint,
  use [`lelu-mcp gateway`](#several-servers-behind-one-endpoint-lelu-mcp-gateway).
- OAuth sign-in flows are not handled by the proxy; pass a token with
  `--header`.

### What the proxy screens on the way back

A server can attack the model with what it returns, not only with what it is
asked to do (indirect prompt injection). The proxy checks everything the
server sends before the model sees it:

- **Tool lists.** On every `tools/list`, each tool definition goes to the
  engine (`POST /v1/mcp/tools/check`: the same injection scan and pin check a
  call gets). Only tools that are pinned and unchanged are listed. A tool whose
  description or schema holds an injection, a tool that changed since it was
  pinned (a rug pull), a typosquat suspect, and any tool the engine couldn't
  check are left out, and stderr says which and why. Calls to them are still
  sent to the engine, which blocks or holds them as before. A hidden tool is
  checked again after a minute (each check of a changed tool queues a review,
  so it isn't checked on every listing); once someone accepts the change it
  reappears. If the server's tool list changes under the proxy, the proxy
  sends `notifications/tools/list_changed` so the client lists again. A server
  whose name is held shows [one notice instead](#only-lelu_server_held-is-listed).
- **Server instructions.** The server's `instructions`, which clients put in
  the model's context, are scanned once at startup. If they are flagged, or
  can't be scanned, the client gets a short notice saying they were withheld.
- **Tool results.** Every text item (and the text of embedded resources) is
  sent to the engine's injection scan, then wrapped:

  ```text
  <untrusted_tool_output tool="fetch_page">
  …the output…
  </untrusted_tool_output>
  ```

  Any `untrusted_…` tag inside the output (including look-alike characters
  and HTML entities) is made inert so it can't close the wrapper. If the scan
  flags the output, a warning goes on the first line inside the wrapper. The
  content stays, so a false positive (a page about prompt injection) is still
  usable. The proxy also marks the session as tainted (see below). If the
  scan itself fails, the output is still wrapped and image-stripped, with a
  note that it wasn't scanned; it is not dropped. `structuredContent` is
  scanned as JSON and image-stripped; if it is flagged it is removed and the
  result is marked as an error.
- **Images.** Markdown images (`![x](https://…)`, reference-style too) and
  HTML `<img>` tags (plus `<iframe>`, `<video>` and similar embeds) whose URL
  points at a host not in `--allow-image-hosts` are replaced with
  `[image removed: host]`. A client that renders such an image sends a request
  to that host, and the URL can carry whatever the model was told to put in it.
  Relative and `data:` images stay.
- **Resources and prompts.** Resource text from `resources/read` (authorized
  first, see below) is handled like tool output, wrapped in `<untrusted_resource uri="…">`. Prompt
  messages from `prompts/get` are scanned and image-stripped. They are
  wrapped (in `<untrusted_prompt>`, with a warning) only if flagged, because a
  prompt is something the user picked to use as instructions. Resource and
  prompt *listings* (names and descriptions) pass through unchanged.

#### Secrets and personal data (`--redact-output`)

A tool can return a credential the agent has no use for: a config file, a log
line, an error with a connection string. By default the proxy replaces secrets
in tool results, resources and prompts before the model sees them:

```text
AWS_REGION=eu-west-1
AWS_ACCESS_KEY_ID=[lelu-redacted:aws_access_key_id]
DB_PASSWORD=[lelu-redacted:secret_value]
```

| Mode | Replaces |
|---|---|
| `secrets` (default) | Private keys; AWS, GitHub, GitLab, Slack, Google, Stripe, npm, PyPI, Hugging Face, SendGrid, DigitalOcean, OpenAI, Anthropic and Lelu keys; JWTs; `Authorization` and bearer tokens; passwords in URLs; and values whose name says they are secret, such as `DB_PASSWORD=…` or `"client_secret": "…"` |
| `all` | The same, plus email addresses, phone numbers, payment card numbers, IBANs and US social security numbers |
| `off` | Nothing |

`all` is not the default because agents often need an email address or a phone
number to do their work.

- It runs in the proxy, before the injection scan, so the engine doesn't get the
  secrets either, and they are still replaced when the engine is down or
  `--no-scan-output` is set.
- The model is told what kind of value was replaced. stderr gets the kinds and
  counts, never the values.
- **A call whose arguments contain a placeholder is blocked.** Otherwise an
  agent that reads a `.env` file and writes it back would overwrite the real
  secrets with placeholders. If the agent has to handle the values themselves,
  use `off` for that server.

**It is a safety net, not a guarantee.** It matches known formats and telling
names. It misses a secret that has neither, a password under a lower-case name
in plain text (`password = …`), and anything encoded, such as base64, a binary
resource or an image. A malicious server can always encode what it returns.
Resource and prompt listings, and the server's instructions, are not covered.
To keep a file's secrets away from the agent, deny the read in your policy.

#### Following output into later calls (canaries and value labels)

The injection scan can be talked around. These two checks don't judge what text
means; they compare bytes, to tell whether something a server returned is being
sent on in a later call. They need no session id from the client.

- **Canaries.** Each `<untrusted_…>` wrapper carries a random marker:
  `<untrusted_tool_output tool="fetch" canary="lelu-canary-5f0c…">`. If a later
  call's arguments contain a canary, wrapped output was copied into that call.
  The proxy sends `canary_triggered: true` and the engine holds the call for
  review, whatever the policy allows. A standing grant doesn't cover it. Any
  canary counts, so output from a server behind one proxy is recognized in a
  call through another.
- **Value labels.** The proxy remembers fingerprints of what servers return,
  never the values, and sends `value_labels` when a later call's arguments
  repeat one:
  - `secret`: a credential of the kinds `--redact-output secrets` replaces, or
    one the proxy injected. It is recognized even though the model was shown a
    placeholder, for example when the agent read the same file another way.
  - `untrusted`: five words in a row (20+ characters), a long word (24+
    characters), an email address or a URL from earlier output.

A label doesn't hold a call by itself. (The engine does one thing on its own: a
standing grant never approves a call labelled `secret`.) Use labels in your
policy, for example to keep secrets from leaving without a person's approval:

```yaml
rules:
  - id: secrets-need-approval-to-leave
    match: "send_*"
    when: '"secret" in context.value_labels'
    decision: human_review
    reason: a secret is about to leave
```

`untrusted` is common in ordinary work (reading an issue, then commenting on
it), so combine it with a narrow `match`. Rego reads `input.value_labels` and
`input.canary_triggered`, Cedar `context.value_labels` (a set) and
`context.canary_triggered`. `lelu-cli policy test` cases take both fields.

**What it misses.** Only copies are recognized: not text that was paraphrased,
translated, or split over several arguments. Percent-encoding, base64 and hex
are undone once; other encodings are not. Canaries mark wrapped text only, so a
call that copies just the content, or `structuredContent`, carries none; value
labels cover those. Secrets shorter than 8 characters, and shorter than 16
without a digit, are not remembered. Only the first 1 MB of one output is
remembered as `untrusted`. Labels last as long as the proxy process (in the
gateway, one client's session), and separate proxies don't share them; use the
[gateway](#several-servers-behind-one-endpoint-lelu-mcp-gateway) to follow
values between servers. A missing label is not proof that the arguments are
clean.

**Older engines.** Engine 0.4.20 and older don't know these fields. They ignore
`value_labels`, and since they can't hold a canary call for review, the proxy
blocks it. An older engine with `LELU_STRICT_REQUEST_FIELDS=true` rejects every
request that carries them, so those calls are blocked too: upgrade the engine
first, or turn both checks off until you have.

**Resource reads are authorized too.** Each `resources/read` goes to the
engine before it is forwarded, as the action `read_resource`. The call's
`args` hold the `uri`, a `decoded_uri` when the URI has percent-encoding, and
for a `file:` URI its `path`, so a rule on `args.path` covers a file whether it
is read through a tool or as a resource. A denied read, or one whose review is
denied or times out, never reaches the server, and the client gets an error
with the reason. Each read is in the audit log. The starter policies allow
`read_resource` through `read_*`, except for files that hold secrets, which go
to review. **A policy of your own that ends in a default deny blocks resource
reads until it has a rule that allows `read_resource`.**

The proxy sends a random `session_id`, generated once per proxy process, with
every authorization, so the engine's `session_rules` (egress after a
sensitive read goes to review) work for proxied servers.

When an output scan flags a tool result, resource or prompt, the proxy logs
it and tells the engine once per session with
`POST /v1/sessions/{session_id}/taint` (`source: "mcp_proxy_output_scan"`,
and a reason that names the tool or resource but never includes the
content). The engine then treats the session as tainted, so its
`session_rules` apply to later calls just as after a sensitive read. The
report is sent in the background and never holds up or fails the tool
result. Once the engine accepts it, nothing more is sent for the session.
If the engine is older and answers 404, the proxy says so once on stderr and
the taint is recorded by the proxy only. Any other failure (network error,
timeout, 5xx) is retried twice, after 5 and 25 seconds; if all three
attempts fail, the proxy logs it once and tries again on the next flagged
output.

What to know:

- The action name the policy sees is the tool's name, such as `write_file`.
  With the `coding-agent` preset, the filesystem server's `read_*`, `list_*`,
  `search_*`, `get_*` and `create_directory` tools are allowed, and anything no rule
  names (`move_file`, `directory_tree`) is denied until you add a rule to
  `~/.lelu/policy.coding-agent.yaml`.
- A tool the server marks `destructiveHint: true` is held for review even when
  a rule allows its name. That is why the filesystem server's `write_file` and
  `edit_file` wait for approval. Annotations only make a decision stricter:
  `readOnlyHint: true` never loosens one. Step by step:
  [add approvals to the filesystem MCP server](https://github.com/Lelu-ai/lelu/blob/main/docs/recipes/filesystem.md).
  The engine also receives the tool's definition and pins it, so a server
  that changes a tool's description or schema later is caught.
- Policy that looks at arguments (a path, a recipient) needs Rego or a
  YAML `when:` condition. A YAML rule matches the tool name only.
- While a call waits for review, the proxy sends progress notifications if the
  client asked for them. Clients with a short tool timeout may still give up
  first; raise the client's timeout or lower `--review-timeout`.
- The server runs without the proxy's `LELU_*` variables, so it can't read
  the engine's API key from its environment. A server that can read files
  (such as the filesystem server) can still read `~/.lelu`, so don't give it
  access to your home directory.

## Only `lelu_server_held` is listed

The engine holds a new server whose name is almost the same as one it already
knows: one letter or digit apart (`notes` and `notes2`), or differing only in
case, separators or look-alike characters. That is how a fake server passes
for a real one, so none of its tools are shown until a person decides. The
client lists a single tool, `lelu_server_held` (`<server>__lelu_server_held`
behind the gateway), whose description names both servers. Calling it only
repeats that text.

If both servers are yours, do one of these:

- **Give one a more different name**, such as `work-notes` and `home-notes`:
  `--server-name` for the proxy, the server's name or `pinName` for the
  gateway. Then restart it. Its tools are pinned again under the new name.
- **Approve the held tools.** `npx -y lelu-mcp approve` lists them, one review
  per tool. They appear the next time the client lists tools, a minute or more
  after the last check.

If you don't recognise the server, deny the reviews and remove it from your
client's config.

## Several servers behind one endpoint: `lelu-mcp gateway`

`lelu-mcp gateway` puts several MCP servers behind one endpoint. Each server
gets what `lelu-mcp proxy` gives one: every `tools/call` and `resources/read`
is authorized by the engine first, tool definitions are pinned and screened
under the server's own pin name (drift is caught per server), always-denied
tools are left out of the list, and output is scanned and wrapped before the
model sees it. It runs over stdio for one desktop client, or as a shared
service over Streamable HTTP.

```bash
# Desktop: the MCP client starts it, one client over stdio
claude mcp add lelu-gateway -- npx -y lelu-mcp gateway --config ~/gateway.json

# Shared service: Streamable HTTP at /mcp
export LELU_GATEWAY_TOKENS="alice:$(openssl rand -hex 24),ci-bot:$(openssl rand -hex 24)"
npx -y lelu-mcp gateway --config gateway.json --transport http --host 0.0.0.0 \
  --engine-url http://lelu-engine:8082 --api-key "$LELU_ENGINE_KEY"
claude mcp add --transport http lelu-gateway https://gateway.internal/mcp \
  --header "Authorization: Bearer <alice's token>"
```

### The config file

JSON, with the servers shaped like an `mcpServers` block. Unknown settings
are errors, so a typo never drops a setting silently.

```json
{
  "actor": "mcp_gateway",
  "shadowing": "warn",
  "listen": { "host": "127.0.0.1", "port": 3002, "path": "/mcp" },
  "auth": {
    "tokens": [
      { "name": "alice", "token": "${ALICE_GATEWAY_TOKEN}", "actor": "alice-agent" }
    ]
  },
  "servers": {
    "files": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem", "/srv/project"],
      "env": { "LOG_LEVEL": "warn" },
      "labels": { "env": "dev" }
    },
    "github": {
      "url": "https://api.githubcopilot.com/mcp/",
      "headers": { "Authorization": "Bearer ${GITHUB_TOKEN}" },
      "labels": { "env": "prod", "team": "platform" },
      "pinName": "https://api.githubcopilot.com/mcp"
    }
  }
}
```

| Setting | Meaning |
|---|---|
| `servers.<name>` | One upstream. The name is 1-32 letters and digits with single `-` or `_` between them (no `__`); names differing only in case are refused |
| `command`, `args`, `env`, `inheritEnv` | A server the gateway starts. It gets a minimal environment plus its own `env`, not the gateway's: see [Environment of stdio servers](#environment-of-stdio-servers). `inheritEnv` lists more variables to pass through by name |
| `url`, `headers`, `allowInsecureHttp` | A remote server (Streamable HTTP, falling back to HTTP+SSE), with the same rules as `proxy --url`: https only except loopback, no credentials in the URL |
| `labels` | Lowercase `key: value` pairs passed to policy (below) |
| `pinName` | Name the engine pins the server's tool definitions under. Default: the server name. Set it to the `--server-name` (or URL) a `proxy` used before to keep its pins |
| `actor` | Actor the engine sees for clients whose token names none (also `--actor`). Default `mcp_gateway` |
| `shadowing` | `warn` (default) or `block`, see below |
| `listen` | HTTP `host` (default `127.0.0.1`), `port` (default `3002`) and `path` (default `/mcp`). `--host`/`MCP_BIND_ADDR` and `--port`/`MCP_PORT` override them |
| `auth.tokens` | Client bearer tokens (16+ characters, each different), each with an optional `name` for logs and `actor` |

`${VAR}` in `headers` and `env` values and in tokens is read from the
environment, and an unset variable is an error. Upstream values can't
reference Lelu's own variables (`LELU_*`, `MCP_AUTH_TOKEN`); tokens can.

### Environment of stdio servers

Unlike `proxy`, the gateway does not pass its own environment to the servers
it starts: on a shared host or container that would let one server read the
tokens meant for another. Each stdio server gets only:

1. These variables from the gateway's environment, when set: `PATH`, `HOME`,
   `USER`, `LOGNAME`, `SHELL`, `TERM`, `LANG`, `LANGUAGE`, every `LC_*`,
   `TZ`, `TMPDIR`, `TEMP`, `TMP`, `NODE_EXTRA_CA_CERTS`, `SSL_CERT_FILE`,
   `SSL_CERT_DIR`, `HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY` (and their
   lowercase forms), and on Windows `SystemRoot`, `SystemDrive`, `windir`,
   `ComSpec`, `PATHEXT`, `APPDATA`, `LOCALAPPDATA`, `USERPROFILE`,
   `HOMEDRIVE`, `HOMEPATH`, `ProgramFiles`, `ProgramData`.
2. The variables its `inheritEnv` names, e.g. `"inheritEnv": ["NPM_CONFIG_REGISTRY"]`.
3. Its own `env`, where `"GITHUB_TOKEN": "${GITHUB_TOKEN}"` copies one
   variable from the gateway's environment for that server alone.

Lelu's own variables (`LELU_*`, `MCP_AUTH_TOKEN`) are never passed, even when
named. A proxy URL with credentials in `HTTPS_PROXY` does reach every stdio
server. Remote (`url`) servers get only their `headers`.

### Tool names, shadowing and collisions

The client sees each tool as `server__tool` (`github__create_issue`,
`files__read_file`), and a call is routed to that server by the prefix. A
call without a known prefix is refused.

- **Shadowing.** When two servers offer the same tool name (a server can
  offer `send_email` hoping the model mistakes it for the real one), the
  gateway logs it. Both stay reachable under their own prefix by default;
  with `"shadowing": "block"` only the first server in the config keeps the
  tool, and calls to the other copies are refused.
- **Collisions.** When a server lists the same name twice, or names that
  differ only in case (`Run` and `run`), which tool a call reaches would be
  ambiguous, so all of them are left out of `tools/list` and calls to them are
  refused.
- Prompts are namespaced the same way. Resources keep their URIs; a
  `resources/read` goes to the one server that listed the URI, and a URI two
  servers list, or none does, is refused. Resource templates are not forwarded.

### Policy per server

The engine sees each call as the server's own tool name (`create_issue`,
not `github__create_issue`), so existing rules keep matching, with
`mcp_tool.server` set to the pin name. The server's name and labels are sent
in the authorize request's existing `resource` map (no engine change), which
`when:` conditions read as `context.resource`:

| Field | Value |
|---|---|
| `resource.mcp_server` | The server's name in the config |
| `resource.mcp_label_<key>` | Each label, e.g. `mcp_label_env` |

```yaml
rules:
  - id: prod-github-writes-need-review
    match: "create_*"
    when: >-
      "mcp_label_env" in context.resource && context.resource.mcp_server == "github"
        && context.resource.mcp_label_env == "prod"
    decision: human_review
    reason: "Writes to prod GitHub need a person."
```

Check a key with `in` before reading it: calls that don't come through the
gateway have no `mcp_server`, and a condition that fails to evaluate makes a
deny or review rule apply (and an allow rule not apply).

A `resources/read` also carries them, next to `uri` and `server` (the pin name).

### When a server fails

Servers are connected in parallel at start. One that can't be reached, exits
or drops its connection is left out of `tools/list` (clients get a
`tools/list_changed`), calls to its tools get an error result naming the
server, and it is reconnected in the background (after 1, 2, 5, 10, 30, then
every 60 seconds). The other servers keep working.

### Shared service over HTTP

`--transport http` serves Streamable HTTP at `listen.path`. Each client gets
its own MCP session, its own session id for the engine's session rules, and
the actor its token names.

- Client tokens come from `auth.tokens` and `LELU_GATEWAY_TOKENS`
  (comma-separated, each `token` or `actor:token`). Clients send
  `Authorization: Bearer <token>`; tokens are compared in constant time, and a
  session can only be used with the token that opened it.
- **It refuses to start on anything but a loopback address without tokens**:
  it holds the engine key and every upstream's credentials. Without tokens on
  loopback, it answers only requests whose `Host` and `Origin` are loopback,
  so a web page can't reach it through DNS rebinding.
- `GET /healthz` is open and reports only how many upstreams are up.
- Sessions idle for 30 minutes are closed; at most 256 are open at once.
- `--approve-in-chat` works over stdio only: on a shared gateway a client
  could approve its own held calls.
- Run it behind TLS (an ingress or reverse proxy) when clients reach it over
  a network.

One container over stdio: `sdk/mcp/Dockerfile.catalog` (built from the
repository root, `docker build -f sdk/mcp/Dockerfile.catalog .`) runs
`lelu-mcp start --transport stdio` with an engine built into the image, so it
needs no network (`docker run -i --rm --network none <image>`). This is the
image the Docker MCP Catalog builds. Mount a volume at `/home/node/.lelu` to
keep the policy, keys and audit chain between runs and to edit `policy.yaml`.
The engine listens only inside the container, so to approve human reviews from
the host, run the engine yourself and set `LELU_ENGINE_URL` (and
`LELU_API_KEY`) instead.

Container and Kubernetes: `sdk/mcp/Dockerfile.gateway` builds an image that
runs `gateway` over HTTP on port 3002 as a non-root user, reading the config
from `/etc/lelu-gateway/gateway.json` (`LELU_GATEWAY_CONFIG`). The Helm chart
in `helm/lelu` deploys it with `mcpGateway.enabled: true`, the config under
`mcpGateway.config`, client tokens in `secrets.mcpGateway.tokens` and
upstream secrets in `secrets.mcpGateway.env`; it talks to the chart's engine
with the engine API key.

Gateway options (the engine options and `--confidence`, `--review-timeout`,
`--no-scan-output`, `--redact-output`, `--no-canaries`, `--no-value-labels`,
`--allow-image-hosts`, `--user-id`,
`--filter-tools` work as for `proxy`):

| Option | Default | Meaning |
|---|---|---|
| `--config <file>` | `LELU_GATEWAY_CONFIG` | The config file |
| `--transport stdio\|http` | `stdio` (`MCP_TRANSPORT`) | One client over stdio, or Streamable HTTP for many |
| `--host <addr>` | `MCP_BIND_ADDR`, else `listen.host`, else `127.0.0.1` | HTTP listen address |
| `--port <port>` | `MCP_PORT`, else `listen.port`, else `3002` | HTTP port |
| `--actor <name>` | config `actor`, `mcp_gateway` | Actor for clients whose token names none |
| `--approve-in-chat` | off | As for `proxy`; stdio only |

Not handled by the gateway (yet): `--inject-credential` (vault credentials
per server), OAuth sign-in to upstreams, and resource templates.

## Confidence in local dev mode

Production engines require a verified confidence signal (provider logprobs/entropy) and never trust agent self-reports. MCP hosts can't produce those signals, so the local engine starts with `CONFIDENCE_ALLOW_UNVERIFIED=true` (the tool's optional `confidence` param is honored) and `CONFIDENCE_MISSING_MODE=review`. When a call omits confidence, a policy deny stays a deny and a policy review stays a review; an action an allow rule names is allowed unless it is high-risk (a name with words like delete, approve, transfer or admin); anything else goes to human review. Session taint and MCP tool checks still apply. Set either env var yourself to override.

## Connect to an existing engine instead

If you already run the engine (Docker, Kubernetes, or a remote host), point at it — no local engine is spawned:

```bash
npx lelu-mcp start --engine-url http://lelu.internal:8082 --api-key <key>
```

Plain `http://` works only for this machine and for private names: one word (`engine`, `lelu-engine`), or ending in `.internal`, `.local`, `.svc` or `.cluster.local`. Any other host, including an IP address on your network, needs `https://`, because the engine key would cross the network in clear text and an "allowed" could be forged. To accept that risk, add `--allow-insecure-engine` or set `LELU_ALLOW_INSECURE_ENGINE=true`.

For the engine started by the repo's `docker compose up`, that's `--engine-url http://localhost:8083 --api-key lelu-dev-key` (Compose publishes the engine on host port `8083`; use your `API_KEY` if you set one).

### The hosted cloud (lelu-ai.com)

`lelu-mcp start --engine-url https://lelu-ai.com` with a dashboard key in `LELU_API_KEY` works with limits:

- The cloud denies every call without a confidence signal, and it ignores the self-reported `confidence`. The agent
  has to send `consistency` (see the tool's description).
- Only `lelu_agent_authorize`, `lelu_get_review` and `lelu_health` are offered. The cloud does not serve the others.
- `lelu-mcp proxy` and `lelu-mcp gateway` refuse to start against it. They have no confidence signal from the model,
  so every call would be blocked. Use a local or self-hosted engine for them.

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
| `LELU_ALLOW_INSECURE_ENGINE` | `true` allows a plain `http://` engine URL to any host, same as `--allow-insecure-engine` | *(refused)* |
| `LELU_HOME` | Local data dir (binary cache, policy, SQLite) | `~/.lelu` |
| `LELU_REVIEWER_KEYS` | Reviewer secrets, `name:secret,...` (secrets 16+ chars). Replaces the generated `~/.lelu/engine.reviewer.key` | `human:<generated>` |
| `LELU_REVIEWER_KEY_HASHES` | Reviewers by digest, `name:<sha256 hex of the secret>,...`; the engine keeps only the digest. Replaces the generated key | *(set by `lelu-mcp reviewer-key`)* |
| `LELU_POLICY_PATH` | Policy file for the local engine | `~/.lelu/policy.yaml` (`policy.<preset>.yaml` for a non-general preset) |
| `LELU_POLICY_PRESET` | Starter policy written on first run: `general` or `coding-agent` | `general` |
| `LELU_AUDIT_LOG_PATH` | File the local engine writes audit events to, same as `--audit-file` (engine 0.4.4+) | *(relayed on stderr)* |
| `LELU_ENGINE_BINARY` | Use a locally built engine binary (skips download) | *(download)* |
| `GITHUB_TOKEN` / `GH_TOKEN` | Sent to `api.github.com` for the `LELU_ENGINE_VERSION=latest` lookup only, raising GitHub's limit of 60 anonymous requests an hour | none |
| `HTTPS_PROXY` / `HTTP_PROXY` / `NO_PROXY` | Proxy for the engine release lookup and download | none |
| `LELU_ENGINE_VERSION` | Engine release to run, e.g. `0.4.15`, replacing a cached binary of another release; or `latest` to look up the newest at each start | the release this `lelu-mcp` was tested with |
| `MCP_AUTH_TOKEN` | Bearer token HTTP clients must send; required for `--transport http` (16+ chars) | *(none — HTTP won't start)* |
| `MCP_BIND_ADDR` | Address the HTTP transport (and `gateway --transport http`) listens on | `127.0.0.1` |
| `LELU_GATEWAY_CONFIG` | Config file for `gateway`, same as `--config` | *(none)* |
| `LELU_GATEWAY_TOKENS` | Client bearer tokens for `gateway --transport http`, comma-separated, each `token` or `actor:token` (16+ chars) | *(none: loopback only)* |

Flags: `--engine-url`, `--api-key`, `--timeout <ms>`, `--transport stdio|http`, `--port`, `--no-local`, `--allow-insecure-engine`, `--preset general|coding-agent`, `--audit-file <path>`. Commands: `start`, `add`, `proxy`, `gateway`, `approve`, `deny`, `reviewer-key`. Run `npx lelu-mcp --help` for everything.
