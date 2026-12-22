# Guardrails for parallel agents in Paradev

[Paradev](https://github.com/paradevai/paradev) runs many coding agents at once,
each in its own Git worktree. By default it
[starts Claude Code with `--dangerously-skip-permissions`](https://docs.paradev.com/agents/claude-code),
so the agent acts without asking, and its worktrees separate files but don't
sandbox processes: an agent can still reach your home directory.

Lelu's hook checks each tool call before it runs. You keep the speed for
ordinary work, and the risky calls are stopped or put to you.

## Set it up

You need Node.js 20 or newer, on Linux or macOS.

```bash
npx -y lelu-mcp setup
```

It finds Claude Code and Codex CLI, shows what it will change, and asks. Paradev
runs the agents you already have, so there is nothing to set in Paradev. Start
new sessions afterwards; running ones don't have the hook.

Lelu starts in shadow mode: it records what it would stop and blocks nothing.
Work as usual for a while, then look at what it caught with `/lelu:status` in
Claude Code. When you want it to act, run `/lelu:enforce`, or for every agent at
once:

```bash
echo enforce > ~/.lelu/claude-plugin/mode
```

## What happens with permissions skipped

In enforce mode:

| Lelu's decision | Claude Code | Codex CLI |
|---|---|---|
| deny, such as `rm -rf` of a `.env` file | blocked | blocked |
| ask, such as reading `.env` | **you are asked**, even with `--dangerously-skip-permissions` | blocked: Codex hooks can't ask |
| an ordinary call, such as editing a project file or running tests | runs | runs |

With `claude -p`, where nobody can answer, "ask" blocks the call.

We checked this with Claude Code 2.1.352 and Codex CLI 0.179.0 on Linux, started
with the flags Paradev uses. We ran the agents directly, not inside the Paradev
app.

## Several sessions, several accounts

- All sessions share one local daemon, one mode and one ledger
  (`~/.lelu/claude-plugin/ledger.jsonl`). Each line has the session's ID and
  working directory, so you can tell which worktree a call came from.
- Each Claude Code account Paradev adds has its own config folder, with its own
  plugins. **An account without the plugin is not checked.** Run setup once for
  each: `CLAUDE_CONFIG_DIR=/path/to/account npx -y lelu-mcp setup --claude`.
- Setup covers Claude Code and Codex CLI. Other agents you run in Paradev are
  not checked.
- Agents on a cloud or remote machine need Lelu installed there.

## Limits

The hook checks the call an agent makes, not what a script does once it is
running. It is a guardrail, not a sandbox: see
[what is checked](../../plugin-claude-code/README.md#which-tools-are-checked).

To remove it: `npx -y lelu-mcp setup --uninstall`.
