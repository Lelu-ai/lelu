# Changelog

## [0.5.1](https://github.com/Lelu-ai/lelu/compare/plugin-claude-code-v0.5.0...plugin-claude-code-v0.5.1) (2026-12-29)


### Bug Fixes

* **plugin:** check shell writes to protected paths, and redirects on groups ([9f51b08](https://github.com/Lelu-ai/lelu/commit/9f51b088))
  * A shell command that writes to a protected path, such as `echo … > .git/hooks/pre-commit`, `tee`, `sed -i` or `cp`, now asks. Before, only the edit tools were stopped there. Commands that only read or name the path are unaffected.
  * Redirects on a block, a subshell, a loop or a bare `>` (`{ …; } > file`) are now checked. Before, they could change `.env` or Lelu's own mode file without Lelu noticing.
  * A block now names the protected path and tells the agent to stop and tell the user, unless the reason says how to fix the command.
* **plugin:** follow `cd` when judging deletes ([7789209](https://github.com/Lelu-ai/lelu/commit/7789209f))
  * `cd ~ && rm -rf *` is denied. `cd`, `pushd` and `popd` are followed through `&&`, `||`, `;`, subshells, loops, `eval` and `bash -c`. `cd build && rm -rf *` stays allowed.
  * `rm -r` without `-f`, `rm -R`, and `find … -exec rm` follow the same rule as `rm -rf`.
* **plugin:** ask before an agent runs `lelu-mcp approve` or `lelu-mcp deny`, which answer a review held for a person ([dd53452](https://github.com/Lelu-ai/lelu/commit/dd534525))


### Behavior changes

* In enforce mode, the commands above that now ask are blocked in Codex, whose hooks can't ask. This includes shell writes inside `.git`, such as adding a line to `.git/info/exclude`.

## [0.5.0](https://github.com/Lelu-ai/lelu/compare/plugin-claude-code-v0.4.1...plugin-claude-code-v0.5.0) (2026-12-25)


### Features

* **plugin:** ask before actions that can't be undone ([f292d4b](https://github.com/Lelu-ai/lelu/commit/f292d4b0))
  * Covers git (`reset --hard`, `clean -f`, `branch -D`), databases (`DROP`, `TRUNCATE`, `DELETE` or `UPDATE` without `WHERE`), infrastructure (`terraform destroy`, `kubectl delete`, `docker volume rm`, cloud CLI deletes), publishing (`npm publish`, `cargo publish`) and disks (`mkfs`, `dd`).
  * The rules are under `irreversible` in `policies/defaults.json`. Add your own in `policy.local.json`.
  * Commands run by `find -exec` and `xargs` are checked too, and `find -delete` follows the same rule as `rm -rf`.


### Bug Fixes

* **plugin:** fewer false alarms after a secret read ([f292d4b](https://github.com/Lelu-ai/lelu/commit/f292d4b0))
  * A search pattern, printed text or a file listing (`ls ~/.ssh`) no longer counts as reading a secret.
  * `gh` commands that only fetch from github.com, and `curl` to this machine, no longer count as sending data out.


### Behavior changes

* In enforce mode, the commands above now ask in Claude Code and are blocked in Codex, whose hooks can't ask.

## [0.4.1](https://github.com/Lelu-ai/lelu/compare/plugin-claude-code-v0.4.0...plugin-claude-code-v0.4.1) (2026-12-21)


### Bug Fixes

* **plugin:** deny recursive deletes that word-split or hit the working directory ([ca94301](https://github.com/Lelu-ai/lelu/commit/ca943012))
  * When an unquoted variable splits into several paths (`rm -rf $R` with a space in `R`), the delete is denied with a reason asking to quote it. Unquoted variables without a space, quoted variables and globs are unaffected. From anthropics/claude-code#118331, where this deleted a sibling repository.
  * `rm -rf` of the working directory or any folder above it is denied. Folders are compared by whole name, so `~/Dev/Foo` is not a parent of `~/Dev/Foo Git/Proj`.


### Behavior changes

* `FILES="a b"; rm -rf $FILES` is now denied: a list kept in one unquoted variable looks the same as the bug. Use an array or quote each path.

## [0.4.0](https://github.com/Lelu-ai/lelu/compare/plugin-claude-code-v0.3.1...plugin-claude-code-v0.4.0) (2026-12-21)


### Features

* **plugin:** check commands inside `bash -c`, `sh -c`, `eval` and `wsl.exe --`, and follow variables the command sets ([f3b217d](https://github.com/Lelu-ai/lelu/commit/f3b217d9))
  * `d=$HOME; rm -rf "$d"` is denied. An assignment that may not run (after `&&`, inside `if`, a loop or a subshell) keeps the old value possible, so `cd /nope && export HOME=$(mktemp -d) && …; rm -rf "$HOME"` is denied too.
  * The script given to `bash/sh/zsh/dash/ksh -c` (with `$0`, `$1` taken from the trailing arguments), `eval` and `wsl.exe -- …` is parsed and checked with the rest of the line. `sudo -u user`, `env`, `nohup`, `timeout` and `nice` prefixes are skipped when finding the command that runs, so `sudo -u root rm -rf ~` is caught.
  * A script built at run time (`bash -c "$(curl …)"`, `eval "$(…)"`) is routed to review with the rule `unreadable-inner-command`.
* **plugin:** session taint: after a session reads a credential, key or env file, any later egress (`curl`, `ssh`, `scp`, `git push`, `WebFetch`, `mcp__*` tools and similar) asks for the rest of the session ([2351b1f](https://github.com/Lelu-ai/lelu/commit/2351b1fb))
* **plugin:** Codex CLI adapter: `lelu-hook --codex` answers Codex's `PreToolUse` hook with the same policy, including `apply_patch` and `spawn_agent` ([9f3e683](https://github.com/Lelu-ai/lelu/commit/9f3e6833))
* **plugin:** `MultiEdit`, `NotebookEdit` and reads of secret files are checked against the resolved path, so `../.aws/credentials`, `~/.ssh/id_rsa` and symlinks no longer slip past the path rules ([7a3cb9f](https://github.com/Lelu-ai/lelu/commit/7a3cb9ff))


### Bug Fixes

* **plugin:** reads of Lelu's own keys (`~/.lelu/*.key`, `~/.lelu/*.pem`, `engine.reviewer.key`) go to review ([4a94e71](https://github.com/Lelu-ai/lelu/commit/4a94e719))
* **plugin:** the plugin folder holds only what Claude Code loads; the Go source, benchmarks and `install.sh` moved to `plugin-claude-code-src/` ([a84c023](https://github.com/Lelu-ai/lelu/commit/a84c0235))


### Behavior changes

* A recursive delete whose target can't be known without running code now asks: `X=$(mktemp -d); …; rm -rf "$X"`, a variable that isn't set, and `eval "$(…)"`.

## [0.3.1](https://github.com/Lelu-ai/lelu/compare/plugin-claude-code-v0.3.0...plugin-claude-code-v0.3.1) (2026-11-29)


### Bug Fixes

* **plugin:** match whole path names, check Grep and Glob, guard in shadow mode ([fccecab](https://github.com/Lelu-ai/lelu/commit/fccecab))
  * Path rules match whole file and folder names (a new `name` rule form), so `app.environment.ts`, `config.env.d.ts` and `docs/setup.ssh.md` are no longer denied, and a project folder named `.lelu` no longer asks. Files named `.env`, `.env.*` and `.envrc`, folders named `.ssh`, `.git` and `.gnupg`, and `id_rsa*`/`id_ed25519*`/`id_ecdsa*` keys are still caught; `.env.example`, `.env.sample`, `.env.template` and `.env.dist` still pass. The data-directory guard is anchored to `~/.lelu` (new `under` form). `contains` still works for rules you add.
  * `Grep` and `Glob` ask when the searched path, Grep's `glob` or Glob's `pattern` points at a credential, key or env file, and the ledger records the path and glob.
  * The mode file ignores case and surrounding whitespace. Any other value still means shadow, and session start, `/lelu:status` and `daemon.log` say so. `/lelu:enforce` and `/lelu:shadow` run one fixed command and check what it wrote.
  * In shadow mode (the default), writes to the mode file, `policy.local.json`, the plugin's hooks and Claude Code's settings now ask, as they do in enforce mode. Session start also reports a changed mode file or `policy.local.json`.
  * When the downloaded checker is missing, the message no longer points at an `install.sh` that does not exist.
* **plugin:** release binaries no longer report `vcs.modified=true`: the release workflow builds outside the repository, so one binary's output no longer marks the tree as changed for the next.

### Upgrade note

The rules in `policies/defaults.json` now use the `name` and `under` forms, which the 0.3.0 checker does not understand. Plugin files and checker binary must come from the same release; this version bump makes the launcher download the 0.3.1 checker that reads them.

## [0.3.0](https://github.com/Lelu-ai/lelu/compare/plugin-claude-code-v0.2.1...plugin-claude-code-v0.3.0) (2026-11-27)


### Features

* **plugin:** 4x smaller download, instant session start, fewer prompts ([71c203e](https://github.com/Lelu-ai/lelu/commit/71c203efa55df8270c004be5851a45f787df5417))
  * Hook and daemon are one binary (`cmd/lelu`), published gzipped: about 1.5 MB per platform instead of two binaries totalling 6.2 MB. The separate `lelu-daemon-*` and `lelu-hook-*` binaries are still published for `install.sh`.
  * Session start no longer waits for the download, which runs in the background. In shadow mode tool calls pass through until it finishes; in enforce mode they wait for it or ask, as before.
  * New users see a one-time welcome that explains shadow mode and the commands.
  * Commands are renamed to `/lelu:status`, `/lelu:enforce` and `/lelu:shadow` (were `/lelu:lelu-status` and so on). `/lelu:status` leads with what Lelu caught and no longer reads the whole ledger.
  * In enforce mode, `WebFetch` to a domain already allowed in Claude Code's settings no longer asks, and more of Claude Code's own tools are on the allow list.

## [0.2.1](https://github.com/Lelu-ai/lelu/compare/plugin-claude-code-v0.2.0...plugin-claude-code-v0.2.1) (2026-11-27)


### Bug Fixes

* **plugin:** protect Lelu's own files and make the first download reliable ([bb2804d](https://github.com/Lelu-ai/lelu/commit/bb2804db73877de66c303aa4f0edae81dcacb191))
  * Changes to Lelu's data directory (including a custom `LELU_DATA_DIR`), `~/.claude/plugins/` and `.claude/settings*.json`, through a file tool or a shell command, are routed to ask, so an agent cannot switch Lelu off by editing its mode file, policy or binaries ([#118](https://github.com/Lelu-ai/lelu/issues/118)). Reads stay quiet.
  * The binary download has no overall time limit: curl gives up only when the transfer stalls below 1 KB/s for a minute, and curl and wget both retry. The download lock records its process ID and is cleared at once when that process is gone. The SessionStart timeout is 10 minutes.

## [0.2.0](https://github.com/Lelu-ai/lelu/compare/plugin-claude-code-v0.1.0...plugin-claude-code-v0.2.0) (2026-11-26)


### Bug Fixes

* **plugin:** work after a marketplace install, fail closed, hook every tool ([b92c0a8](https://github.com/Lelu-ai/lelu/commit/b92c0a82f2a4dcf54a64095fbce61354258e34cf))
  * A marketplace install had no hook binary, so every tool call went unchecked. `hooks/lelu-hook.sh` now downloads `lelu-hook` and `lelu-daemon` for this OS and CPU on first use, checks them against the release's `SHA256SUMS.txt`, and installs them under `~/.lelu/claude-plugin/bin/<version>`. A SessionStart hook does this before the first tool call.
  * Fail closed in enforce mode: when Lelu cannot check an action, the call is routed to ask ([#144](https://github.com/Lelu-ai/lelu/issues/144)). `LELU_FAIL_CLOSED=1` or `0` overrides.
  * Every tool is hooked (matcher `*`) ([#145](https://github.com/Lelu-ai/lelu/issues/145)): `MultiEdit` and `NotebookEdit` get the protected-path rule, reading a credential, key or env file asks, `WebFetch` asks unless the host is allowed, and a tool with no rule that is not on `tools.allow` asks.
  * The daemon also loads `policy.local.json` from the data directory, so user rules survive plugin updates.
* **plugin:** handle process substitution and recover from daemon panics ([6860e0d](https://github.com/Lelu-ai/lelu/commit/6860e0d1c4d14668a3d3d76bd52f4dd4ae89ead5))
* **plugin:** never emit an explicit allow; close detection gaps ([72c4d6d](https://github.com/Lelu-ai/lelu/commit/72c4d6de799c802a19a6f9589ed566352b9ec4f2))
* **plugin:** harden installer downloads and daemon startup ([9e3bd44](https://github.com/Lelu-ai/lelu/commit/9e3bd449ffd37deb7264b32eb8fbc60d7fca4db9))
* **plugin:** unify Claude Code data directory handling ([0c77c22](https://github.com/Lelu-ai/lelu/commit/0c77c221f4cc994e9e26a48f1a1a6c94f7e15a74))

## [0.1.0](https://github.com/Lelu-ai/lelu/releases/tag/plugin-claude-code-v0.1.0) (2026-07-24)


### Features

* **plugin:** add Claude Code plugin — expansion-aware PreToolUse guardrail ([699b1d8](https://github.com/Lelu-ai/lelu/commit/699b1d8c2dcb38a108e6addb1c4c30e175cb90e4))
* **plugin:** add Harbor/Terminal-Bench agent ([ddfdb6f](https://github.com/Lelu-ai/lelu/commit/ddfdb6feefb86654a4ff2af8dcd1598c11729fbd))
* **plugin:** add hookify-vs-Lelu benchmark, generated from real code ([6a49730](https://github.com/Lelu-ai/lelu/commit/6a497305b2978e7798d2dbd8010c7232461a9dbd))
* **plugin:** add loop/retry-storm detection (Tier 2) ([f3ee3c9](https://github.com/Lelu-ai/lelu/commit/f3ee3c9631c7bcf3a8b0f7517ed2f448c542b648))
* **plugin:** add session wall-clock budget checking ([f15d701](https://github.com/Lelu-ai/lelu/commit/f15d701cd2ccf0721e3987a44394b5ad527aa692))
* **plugin:** close the no-Go-toolchain install gap, fix a .git/.github false positive ([88971d0](https://github.com/Lelu-ai/lelu/commit/88971d0a83d3e6852f9ea4c8ff540791f2ec95c8))
* **plugin:** import hookify rules — zero-edit migration path ([6a17aae](https://github.com/Lelu-ai/lelu/commit/6a17aae73a65da747af42f8b78f26dcc062c72ba))


### Bug Fixes

* **plugin:** self-start the daemon on crash, and stop nagging on benign `$(...)` ([7eb5df9](https://github.com/Lelu-ai/lelu/commit/7eb5df9101ab7a76b53b9b728fec62423ffb381a))
