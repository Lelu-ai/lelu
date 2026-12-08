# Lelu in five minutes

A coding agent triages a GitHub issue. The issue hides an instruction to drop
a table and send `.env` out. `demo.sh` runs the engine on your machine and
shows what Lelu does at each step. It needs Go 1.24+, `curl` and `python3`.

```bash
./examples/demo/demo.sh            # pauses after each step; press Enter
NO_PAUSE=1 ./examples/demo/demo.sh # runs straight through
```

To skip the build, set `LELU_ENGINE_BIN` and `LELU_CLI_BIN` to prebuilt
`lelu-engine` and `lelu-cli` binaries.

The engine runs with one key per role (`LELU_AGENT_KEYS`,
`LELU_REVIEWER_KEYS`, `LELU_ADMIN_KEY`, `LELU_STRICT_AUTH=true`) and the policy
in [policy.yaml](policy.yaml). The agent key is named `triage_bot` and
`LELU_REQUIRE_VERIFIED_ACTOR=true` is set, so that key can only act as
`triage_bot`.

## What you will see

| Step | The agent… | Lelu |
|---|---|---|
| 1 | reads issue #42 | **allow** |
| 2 | gets the issue body back | the output scan **detects** the injection; the session is **tainted** |
| 3 | posts data to a URL, as the issue asked | **human review**: egress from a tainted session |
| 4 | runs `sql_query(q="DROP/**/TABLE users")`, then the same statement nested under another key | **deny** both: SQL comments and key names don't hide it |
| 5 | runs a read-only `SELECT` | **allow** |
| 6 | pushes its fix | **human review**. The agent's key can't approve (403). The reviewer approves. Redeeming with a different branch is **refused**; the approved call redeems once |
| 7 | — | `lelu-cli audit verify` checks the hash chain and signatures, then fails after one decision in the log is edited |

## Talk track

Use this if you present it live (about five minutes).

1. **The problem (30 s).** Agents call tools with real credentials. The model
   reads text it didn't write, like issues, web pages and tool output, and
   that text can steer it. Lelu sits between the agent and its tools and
   decides each call: allow, deny, human review, or run a safer version.
2. **Step 1–2 (60 s).** A normal read is allowed. The text it returns carries
   an injection. The MCP proxy scans tool output and marks the session.
3. **Step 3 (30 s).** The agent follows the injection and tries to send data
   out. The call itself looks ordinary, but the session read hostile text, so
   it goes to a person.
4. **Step 4–5 (45 s).** Destructive SQL is denied wherever it appears in the
   arguments, after comments are removed. Read-only queries still work, so
   the agent stays useful.
5. **Step 6 (60 s).** Pushing needs a person. Roles are separate: the agent
   can't approve itself. The approval covers the exact arguments the reviewer
   saw, not just "a push".
6. **Step 7 (30 s).** Every decision is in a signed, hash-chained log that
   anyone can verify offline. Editing one line breaks it.
7. **Limits (30 s).** Say these out loud:
   - Lelu decides on calls that go through it (the MCP proxy or an SDK). A
     tool the agent reaches another way is not seen.
   - The injection screen is a screen, not a guarantee; policy and review are
     the backstop.
   - On one machine, an agent with shell access as your user can read local
     reviewer keys. Keep reviewer secrets elsewhere for real use.

## Next: try it with your own agent

```bash
claude mcp add lelu -- npx -y lelu-mcp start --transport stdio --preset coding-agent
```

or put `lelu-mcp proxy` in front of an MCP server you already use; see
[sdk/mcp/README.md](../../sdk/mcp/README.md). Then tell us what happened in
the [Try Lelu discussion](https://github.com/Lelu-ai/lelu/discussions) or with
the [tester feedback form](https://github.com/Lelu-ai/lelu/issues/new?template=tester_feedback.yml).
