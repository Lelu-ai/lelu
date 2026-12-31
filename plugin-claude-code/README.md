# Lelu — guardrails for Claude Code

Claude Code is fast, and sometimes it is fast at the wrong thing. Lelu checks every tool call before it runs and stops the ones you would never have approved:

- **Destructive commands**, including disguised ones: `rm -rf ~/`, `rm -rf $HOME`, `sudo rm -fr /`, reversed and long-form flags. Lelu expands the command the way the shell would, so it sees the real target, not the text. It follows variables the command sets itself (`d=$HOME; rm -rf "$d"`), including assignments that might not run, and reads the command inside `bash -c '…'`, `sh -c`, `eval` and `wsl.exe -- …`. A delete aimed at a variable that isn't set, or at one set by `$(…)`, goes to review. A recursive delete is denied when an unquoted variable splits into several paths (`rm -rf $R` with a space in `R`), and when it targets the working directory or a folder above it, or everything in one (`rm -rf *`). It follows `cd` through the line, so `cd ~ && rm -rf *` is denied and `cd build && rm -rf *` is not. If a `cd` goes somewhere only known at run time, a recursive delete after it goes to review. ([benchmark](https://github.com/Lelu-ai/lelu/blob/main/plugin-claude-code-src/benchmarks/report.md))
- **Risky git**: `git push --force-with-lease` asks you first. So does `git push --force` up to 0.5.1; in later versions it is blocked, and the agent is told to push to a new branch and open a pull request instead. In versions after 0.5.1, asking first also covers two commands that look read-only: `git diff`, `log` or `show` with `--output=<file>`, which writes a file, and `git remote show <url>`, which contacts that address.
- **Actions you can't take back** (plugin versions after 0.4.1): these ask you first.
  - *git work*: `reset --hard`, `clean -f`, `checkout -- file`, `restore`, `stash drop`, `branch -D`, deleting a remote branch
  - *databases*: `DROP`, `TRUNCATE`, and `DELETE` or `UPDATE` without `WHERE`, passed to `psql`, `mysql`, `sqlite3` and others, including through `docker exec`, a pipe or a here-document; `prisma migrate reset`, `rails db:drop`, `redis-cli flushall`
  - *infrastructure*: `terraform destroy`, `kubectl delete` (except a pod), `helm uninstall`, `docker volume rm`, `docker compose down -v`, deletes in `aws`, `gcloud`, `az`, Railway, Fly, Heroku and others, `gh repo delete`, `curl -X DELETE` to another machine
  - *publishing and disks*: `npm publish`, `cargo publish`, `mkfs`, `dd` or a redirect onto a disk

  `--dry-run` forms are left alone. `find … -delete` and `find … -exec rm` follow the same rule as `rm -rf`. To add a tool, add an entry to `irreversible.rules` in `policy.local.json`: `{"irreversible": {"rules": [{"name": "acme", "what": "deletes an Acme site", "commands": ["acme"], "args": ["site delete"]}]}}`. Lelu does not see inside script files, `npm run` scripts, `ssh host '…'`, or SQL loaded with `psql -f`.
- **Your secrets**: reading, searching or copying `~/.ssh`, `~/.aws/credentials`, `.env` and similar files asks you first, and editing protected files is blocked. Rules match whole file and folder names, so `app.environment.ts`, `docs/setup.ssh.md` and `.env.example` are left alone ([details](#which-paths-are-checked)).
- **Data leaving your machine**: `WebFetch` to a site you haven't approved asks you first, and so does piping a download straight into a shell (`curl … | sh`).
- **Runaway sessions**: the same command, URL or edit repeated 5 times within 5 minutes, or a session running for hours, gets a check-in. In versions after 0.5.1, different edits to one file no longer count as a repeat, and a loop asks once every 5 repeats instead of on each one.
- **Switching Lelu off**: changes to Lelu's own files or Claude Code's settings ask you first, in shadow mode too.

It starts in **shadow mode**: it only records what it would have done, and Claude Code works exactly as before, except that changes to Lelu's own files still ask ([why](#lelu-protects-its-own-files)). Run `/lelu:status` to see what it caught, then `/lelu:enforce` when you want it to act. Lelu never answers "allow" itself, so Claude Code's own permission prompts and rules keep working as they do today.

## Install

Inside Claude Code:

```
/plugin marketplace add Lelu-ai/lelu
/plugin install lelu@lelu
```

Or from a terminal, for Claude Code and Codex CLI together: `npx -y lelu-mcp setup`. It downloads only the plugin's folders rather than the whole repository, so it is quicker on a slow connection.

That's all. No account and no cloud service: decisions are made and logged on your machine, in about 20 ms per tool call.

## Uninstall

Inside Claude Code:

```
/plugin uninstall lelu@lelu
```

That removes the hook, but not the background daemon or the data directory. To remove those too, in your own terminal:

```bash
pkill -x lelu-daemon
rm -r ~/.lelu/claude-plugin    # or the folder LELU_DATA_DIR points to
```

The data directory holds the ledger and your own rules (`policy.local.json`), so copy them first if you want to keep them. Leave the rest of `~/.lelu` alone if you use `lelu-mcp`, and skip this step if [Codex](#use-lelu-with-codex-cli) uses Lelu too: it runs the same daemon and checker.

## Commands

| Command | What it does |
|---|---|
| `/lelu:status` | Current mode, what Lelu caught, and the latest catches |
| `/lelu:enforce` | Start blocking and asking (runs a fixed command that writes `enforce` to the mode file; you approve it) |
| `/lelu:shadow` | Back to record-only (writes `shadow` to the mode file; you approve it) |
| `/lelu <rule>` | Add a rule in plain English, e.g. `/lelu never touch the prod database`. Rules are saved in `policy.local.json` in the data directory, so plugin updates keep them. They add to the defaults; they can't remove a default rule. |

## What the plugin downloads

The checker is a compiled Go program, so it is not in the plugin folder. When a session starts, [`hooks/lelu-hook.sh`](hooks/lelu-hook.sh), a short shell script you can read, downloads one file for your OS and CPU (Linux or macOS, amd64 or arm64), **about 1.5 MB**, from this repo's `plugin-claude-code-v<version>` [release](https://github.com/lelu-ai/lelu/releases). It checks the file against that release's `SHA256SUMS.txt` and unpacks it into `~/.lelu/claude-plugin/bin/<version>/`.

- The download runs in the background, so your session starts straight away. In shadow mode, tool calls go through while it finishes; in enforce mode they wait for it.
- It connects only to `github.com` and `release-assets.githubusercontent.com`, over HTTPS, once per plugin version. Nothing is uploaded.
- The file is built from [`plugin-claude-code-src/daemon/`](https://github.com/Lelu-ai/lelu/tree/main/plugin-claude-code-src/daemon) by [this workflow](https://github.com/Lelu-ai/lelu/blob/main/.github/workflows/plugin-claude-code-release.yml), which also publishes a build provenance attestation for each release file. The attestation covers the downloaded `.gz` file, not the unpacked `lelu`, so verify the `.gz` and check that it unpacks to the file you have (use your OS and CPU in the file name):

  ```bash
  gh release download plugin-claude-code-v<version> -R Lelu-ai/lelu -p 'lelu-linux-amd64.gz'
  gh attestation verify lelu-linux-amd64.gz -R Lelu-ai/lelu
  gzip -dc lelu-linux-amd64.gz | cmp - ~/.lelu/claude-plugin/bin/<version>/lelu && echo same
  ```

  The separate `lelu-daemon-<os>-<arch>` and `lelu-hook-<os>-<arch>` files on the release, which `plugin-claude-code-src/install.sh` uses, are attested too and can be verified directly.
- If the download fails, it retries after 10 minutes. It needs `curl` or `wget`, `sha256sum` or `shasum`, and `gzip`.

In versions after 0.5.1, `lelu-hook --version` and `lelu-daemon --version` in that folder print the release they were built for. The two must match.

The plugin stores its ledger, mode, socket, daemon log, your own rules (`policy.local.json`) and the downloaded checker in
`$HOME/.lelu/claude-plugin` by default. Set `LELU_DATA_DIR` to use another
directory. `LELU_HOME` is accepted as a compatibility alias when
`LELU_DATA_DIR` is not set.

## Developing the plugin

Build from source and load the plugin straight from your checkout, so nothing is downloaded:

```bash
git clone https://github.com/lelu-ai/lelu.git && cd lelu
./plugin-claude-code-src/install.sh    # builds hooks/lelu-hook and bin/lelu-daemon with Go, starts the daemon
claude --plugin-dir ./plugin-claude-code
```

When `hooks/lelu-hook` and `bin/lelu-daemon` exist inside the plugin folder, the launcher uses them instead of the release binaries.

## Which tools are checked

The hook runs before every tool call, not a fixed list:

| Tool | Rule |
|---|---|
| `Bash` | Expansion-aware command analysis (above) |
| `Edit`, `Write`, `MultiEdit`, `NotebookEdit` | Denied on a protected path; asks on Lelu's own files and Claude Code's settings ([below](#lelu-protects-its-own-files)) |
| `Read` | Asks before reading a credential, key or env file (`sensitive_paths`), such as `~/.ssh/id_ed25519`, `~/.aws/credentials`, `.env.local` or `~/.lelu/engine.reviewer.key` |
| `Grep`, `Glob` | Ask when the folder or file searched (`path`), or the glob (Grep's `glob`, Glob's `pattern`), points at a credential, key or env file: for example a search of `~/.ssh` or `~/.aws`, or a glob such as `**/.env*`. A search with no such path or glob, such as `**/*.ts` in your project, is not checked further |
| `WebFetch` | Asks unless the host, or a parent domain of it, is in `tools.web_fetch_allowed_hosts`, or you have already allowed the domain in Claude Code (`WebFetch(domain:…)` in your user or project settings) |
| Tools in `tools.allow` | No check of their own: tools that only read or plan, and `Task`/`Agent`, whose sub-agents' tool calls come through this hook too |
| `mcp__*` | Allowed, except after a sensitive read in the same session ([below](#reading-a-secret-then-sending-data-out)). An MCP tool's arguments differ per server, so there is no path or command to check here; to check each call to an MCP server, put [`lelu-mcp proxy`](../docs/MCP_SERVER.md#enforce-on-another-mcp-server-lelu-mcp-proxy) in front of it. Checking MCP tool definitions is [#147](https://github.com/lelu-ai/lelu/issues/147) |
| Any other tool | Asks: a tool Lelu has no rule for, including one Claude Code adds later, is not waved through |

To trust another tool or host, add it to `policy.local.json` in the data directory, for example `{"tools": {"allow": ["MyTool"], "web_fetch_allowed_hosts": ["wiki.example.com"]}}`, and restart the daemon (`pkill -x lelu-daemon`).

The ledger line for each call records what was checked: `command` for `Bash`, `file_path` for the file tools, `url` for `WebFetch`, and `path` and `glob` for `Grep` and `Glob`.

## Which paths are checked

Path rules match whole file and folder names, never part of a name. The default rules in `policies/defaults.json`:

| List | What it matches | Effect |
|---|---|---|
| `protected_paths` | Files named `.env`, `.env.<anything>` (except `.env.example`, `.env.sample`, `.env.template` and `.env.dist`) and `.envrc`; anything in a folder named `.git` or `.ssh`; files whose name starts with `id_rsa` or `id_ed25519`; `.aws/credentials`. Also `$HOME` and `/` themselves | Editing one is denied; `rm -r` of one is denied; any other shell command that writes to one asks ([below](#shell-writes-to-a-protected-path)). `rm -r` of the working directory or a folder above it is denied too |
| `sensitive_paths` | The same env files, `.ssh`, `.gnupg`, keys (`id_rsa*`, `id_ed25519*`, `id_ecdsa*`), `.aws/credentials`, `.aws/config`, `.netrc`, `.git-credentials`, `.docker/config.json`, `.kube/config`, and Lelu's keys (`.lelu/*.key`, `.lelu/*.pem`, `engine.reviewer.key`) | Reading, searching or copying one asks |
| `guarded_paths` | `~/.lelu` (and the data directory, wherever it is), `.claude/plugins`, `.claude/settings.json`, `.claude/settings.local.json`, `.codex/hooks.json`, `.codex/config.toml` | Changing one asks ([below](#lelu-protects-its-own-files)) |

So `app.environment.ts`, `config.env.d.ts`, `docs/setup.ssh.md`, `.github/` and a project folder named `.lelu` are not matched.

`.env`, `.env.local`, `.env.production` and any other `.env.<name>` are matched; `.env.example`, `.env.sample`, `.env.template` and `.env.dist` are not, since they are templates usually committed without secrets. In `~/.lelu`, only the keys count as sensitive: the ledger, the mode file and `engine.json` stay readable for `/lelu:status`, and changing anything there asks (below).

For `Read`, `Edit`, `Write`, `MultiEdit` and `NotebookEdit`, the file path is checked after `~` is expanded, a relative path is resolved against the session's working folder and `..` is removed, so `../.aws/credentials` or `project/../.lelu/claude-plugin/mode` is caught. Symlinks are resolved too: a link in the project that points at `~/.ssh/id_rsa`, or a dangling one a `Write` would create a file through, is checked as its target. On macOS and Windows, whose file systems ignore case, the rules do too, so `~/.SSH/id_rsa` and `.ENV` match. A rule is written as `{"name": ".env"}` (one name), `{"name": ".aws/credentials"}` (names in a row) or `{"name": "id_rsa*"}` (with a wildcard). Rules you add to `policy.local.json` can also use `{"contains": "text"}`, which matches the text anywhere in a path.

### Shell writes to a protected path

A shell command that changes a protected path asks, so `echo … > .git/hooks/pre-commit` doesn't get past the rule that denies the same edit. That covers output redirects, including ones on a block, a subshell or a loop (`{ …; } > .git/config`), and the files written by `tee`, `sed -i`, `perl -i`, `cp`, `mv`, `install`, `ln`, `rsync`, `scp`, `touch`, `truncate`, `chmod`, `chown`, `rm`, `dd of=`, `curl -o`, `wget -O`, `sort -o` and `find -delete`. Commands that only read or name the path (`cat .git/config`, `find . -path ./.git -prune`) are not affected. A command not on this list, a script file or `python -c` can still write there without Lelu noticing, and so can `git` itself (`git config`).

## What the agent is told

When Lelu blocks a call, the reason names what is protected and ends with "Do not try another way to do this. Stop and tell the user." It leaves that sentence out when the reason says how to fix the command, such as quoting a variable, and for your own hookify rules, whose message is shown as you wrote it. The ledger keeps the reason without that sentence.

In versions after 0.5.1, a rule can say what to do instead. A `destructive_commands` rule with `"severity": "deny"` and a `guidance` text blocks the call and ends the reason with "Do this instead: …" in place of that sentence, so the agent carries on without waiting for you. The default force-push rule does this. The ledger records the text as `guidance`.

## Reading a secret, then sending data out

Each check above looks at one call. A session could read `.env` and then
`curl` it somewhere, with each step allowed on its own. Session taint closes
that gap:

1. A call that reads a `sensitive_paths` file taints its session: `Read` of
   one, a `Grep` or `Glob` that searches one, or a `Bash` command that names
   one. In versions after 0.4.1, only listing names (`ls ~/.ssh`) doesn't count, nor does a search
   pattern or printed text that looks like such a path. A call Lelu denied
   didn't run, so it doesn't taint. A call Lelu
   asked about does, because the daemon doesn't learn whether you approved.
2. For the rest of the session, every egress call asks, and the reason names
   the earlier read: the tool, the path and the time.

Egress, set under `session_taint` in `policies/defaults.json`:

| Setting | Default |
|---|---|
| `egress_commands` | `curl`, `wget`, `nc`, `ncat`, `netcat`, `socat`, `telnet`, `ftp`, `sftp`, `scp`, `rsync`, `ssh`, `http`, `https`, `xh`, `gh`, anywhere in a pipeline or after `sudo` |
| `egress_git_subcommands` | `push` |
| `egress_tools` | `WebFetch` (even to an allowed host) and every MCP tool (`mcp__*`). `prefix*` matches a prefix |
| `ttl_seconds` | `86400`: a read keeps its session tainted for 24 hours |

Versions after 0.4.1 make two exceptions: `gh` subcommands that only fetch from github.com
(`gh pr view`, `gh run list`, a plain `gh api` GET), and `curl` when every
request goes to this machine.

Versions after 0.5.1 also count `git fetch`, `pull`, `clone` and `ls-remote` when
they name an address (`git fetch https://…`) rather than a remote (`git fetch
origin`), and see `push` after options such as `git -C dir push`.

You can add egress in `policy.local.json`, for example
`{"session_taint": {"egress_commands": ["aws"]}}`, but not remove it or switch
taint off there.

A tainting call is written to the ledger with a `taint` field. When the daemon
starts, it reads the last 8 MiB of the ledger and taints those sessions again,
so restarting the daemon doesn't clear a session's taint within the TTL.
Shadow mode records the would-be `ask` in the ledger and blocks nothing.

What this doesn't catch: data sent by a program the analysis can't see into,
such as `python -c 'import requests; …'` or a script file, a git remote added with
the secret in its URL and fetched by name afterwards, and a secret copied
into an ordinary file first and sent later by a different session.

## When Lelu can't check an action

If the daemon can't be reached, the checker hasn't been downloaded yet, or the hook input can't be read, Lelu can't check the call. What happens depends on the mode:

- **Shadow mode:** the call goes to Claude Code's normal permission flow, as if Lelu weren't installed. While the checker is still downloading this happens quietly; a failed download is reported when the next session starts, and a daemon that can't be reached shows a warning on the call.
- **Enforce mode:** the call is routed to `ask`, so you approve it yourself. Once blocking is on, stopping the daemon doesn't get an action past Lelu.

Set `LELU_FAIL_CLOSED=1` to always ask, or `LELU_FAIL_CLOSED=0` to never ask, whatever the mode.

If the downloaded checker goes missing, the launcher downloads it again on the next tool call or session start. If that keeps failing, reinstall the plugin with `/plugin install lelu@lelu`. For a plugin built from a checkout, run `./plugin-claude-code-src/install.sh` again.

## The mode file

The mode lives in `mode` in the data directory. Lelu ignores case and whitespace in it: `enforce`, `Enforce` or `ENFORCE\n` all mean enforce, and `shadow` means shadow. A missing file means shadow, the default. Any other value, including an empty file, also means shadow, and Lelu says so: at the start of each session, in `/lelu:status`, and in `daemon.log`. Use `/lelu:enforce` and `/lelu:shadow` rather than editing the file by hand.

## Lelu protects its own files

An agent could try to switch Lelu off instead of getting past it: writing `shadow` to the mode file, editing `policy.local.json`, deleting the downloaded binaries, or changing Claude Code's settings to disable the plugin or its hooks. So any change to these, through `Edit`, `Write`, `MultiEdit`, `NotebookEdit` or a shell command, is routed to `ask`:

- Lelu's data directory (`~/.lelu/` in your home directory, or wherever `LELU_DATA_DIR` points; a `.lelu` folder in a project is not included)
- Claude Code's plugin folder (`~/.claude/plugins/`)
- Claude Code's settings files (`.claude/settings.json` and `.claude/settings.local.json`, in your home directory or a project)
- Codex CLI's hook configuration (`.codex/hooks.json` and `.codex/config.toml`, in your home directory or a project), when you [use Lelu with Codex](#use-lelu-with-codex-cli)

This applies in shadow mode too, the one exception to shadow mode blocking nothing: a change made while Lelu only records would still be in place when you turn enforcement on, so it would switch Lelu off before it ever enforced.

Reading them is not affected, so `/lelu:status` and `cat` or `tail` of the ledger work as before. `/lelu:enforce`, `/lelu:shadow` and `/lelu` still work; you approve the change yourself. The list is `guarded_paths` in `policies/defaults.json`.

At the start of each session the plugin also checks for changes made outside Claude Code:

- its own `hooks.json`, `lelu-hook.sh` and `policies/defaults.json` must be unchanged since this version first ran; if they were edited, it warns you at every session start until you reinstall or accept the change;
- if the mode file or your `policy.local.json` changed since the last session, it tells you once, with the mode Lelu is now in. These also change when you run `/lelu:enforce`, `/lelu:shadow` or `/lelu`, so check the message against what you did.

## Use Lelu with Codex CLI

The daemon and its rules don't depend on Claude Code. `lelu-hook --codex` reads [Codex CLI](https://github.com/openai/codex)'s `PreToolUse` hook input and writes Codex's hook output, and every check above applies: the same shell analysis, path rules, self-protection, loop detection, ledger and mode file.

```bash
npx -y lelu-mcp setup --codex
```

This downloads the checker, verifies it, and adds the hook to `~/.codex/hooks.json` next to any you have ([details](https://github.com/Lelu-ai/lelu/blob/main/docs/MCP_SERVER.md#check-every-tool-call-lelu-mcp-setup)). Then start Codex. Codex runs a hook from your own config only once you have reviewed and trusted it, so approve the Lelu hook when Codex lists it. The hook starts the daemon itself on the first tool call.

To build from source instead:

1. Build the checker from a checkout. This puts `hooks/lelu-hook` and `bin/lelu-daemon` inside `plugin-claude-code/`:

   ```bash
   git clone https://github.com/lelu-ai/lelu.git && cd lelu
   ./plugin-claude-code-src/install.sh
   ```

2. Add the hook to `~/.codex/hooks.json` (or `.codex/hooks.json` in a project), with the absolute path to your checkout:

   ```json
   {
     "hooks": {
       "PreToolUse": [
         {
           "hooks": [
             {
               "type": "command",
               "command": "/path/to/lelu/plugin-claude-code/hooks/lelu-hook --codex",
               "timeout": 600
             }
           ]
         }
       ]
     }
   }
   ```

   The same thing in `~/.codex/config.toml`:

   ```toml
   [[hooks.PreToolUse]]
   [[hooks.PreToolUse.hooks]]
   type = "command"
   command = "/path/to/lelu/plugin-claude-code/hooks/lelu-hook --codex"
   timeout = 600
   ```

3. Start Codex and approve the hook, as above.

Lelu starts in shadow mode, as with Claude Code. Turn blocking on with `echo enforce > ~/.lelu/claude-plugin/mode` (the `/lelu:` commands are Claude Code only). Both agents share the daemon, mode and ledger unless you give one of them its own `LELU_DATA_DIR`.

How Codex's tools are checked:

| Codex tool | Checked as |
|---|---|
| `Bash` (shell commands) | `Bash`. An older `["bash", "-lc", "<script>"]` command is checked as its script |
| `apply_patch` | One `Edit` per file the patch updates, deletes or moves, and a `Write` per file it adds, with paths made absolute against the working directory. A patch Lelu can't read is blocked |
| `spawn_agent` | `Agent` (allowed; the sub-agent's own tool calls come through the hook) |
| `mcp__*` | Allowed, as with Claude Code |
| Any other tool | Blocked as a tool Lelu has no rule for |

Differences from Claude Code:

- **Codex hooks can't ask.** Codex ignores an `ask` answer from a `PreToolUse` hook and runs the tool, so whatever Lelu would route to you for approval is **blocked** in Codex, with the reason. Run the command yourself if you want it. In shadow mode nothing is blocked, except a change to Lelu's or Codex's own hook files, as with Claude Code.
- **When Lelu can't check an action** in enforce mode, the call is blocked rather than asked. If the hook itself fails (it crashes or times out), Codex runs the tool unless you add `"onFailure": "block"` to the hook entry; add it once you enforce.
- **`write_stdin` isn't checked.** Codex doesn't run `PreToolUse` for input sent to a command that is already running, so a command typed into an interactive shell started earlier (for example `bash`, then `rm -rf ~`) is only checked as the first command.
- **Lelu reads inside `bash -c '…'`, `sh -c`, `eval` and `wsl.exe -- …`**, for both agents, and checks the inner command too. A script built at run time (`bash -c "$(curl …)"`, `eval "$(…)"`) is routed to review, because Lelu can't read it. It doesn't look inside `find -exec`, `xargs`, `ssh host '…'`, `docker exec`, a script file, or another language such as `python -c`.

## How it's built

A Go daemon (`plugin-claude-code-src/daemon/` in the repository) behind a local unix socket — no CGO, no database server, an append-only JSONL ledger instead. `hooks/lelu-hook.sh` installs the binaries (see above) and runs `lelu-hook`, the thin adapter that handles every tool call; if the daemon is down it tries to self-start it first, and otherwise follows [When Lelu can't check an action](#when-lelu-cant-check-an-action). `plugin-claude-code-src/install.sh` verifies downloaded binaries against the release's `SHA256SUMS.txt` and only reports success once the daemon's socket is up.

MIT, same license as the rest of this repo.
