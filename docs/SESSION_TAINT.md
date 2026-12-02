# Session taint

Every other check looks at one action at a time. An agent can read a secret and
then send data out, and each step is allowed on its own. Session taint links
the two: after a sensitive read in a session, every egress action in the same
session goes to human review, and the review reason names the read that caused
it ([#151](https://github.com/lelu-ai/lelu/issues/151)).

It exists in two places:

- **The Claude Code and Codex plugin** tracks the session id the agent's hook
  reports. See the plugin README, "Reading a secret, then sending data out".
- **The engine** tracks a `session_id` the caller sends on
  `POST /v1/agent/authorize`. This page covers the engine.

## Policy

Add a top-level `session_rules` block to the YAML policy. It doesn't change how
`rules`, `roles` or `agent_scopes` match.

```yaml
session_rules:
  sensitive_read: ["read_secret*", "get_credentials", "*/.env", "*/.ssh/*", "*secrets/*"]
  egress: ["http_*", "send_*", "*upload*", "git_push", "post_*"]
  ttl_seconds: 86400   # optional; default 24 hours
```

Patterns use the same `*` wildcard as a rule's `match`. Each pattern is tested
against the action name, every value in `resource`, and the `path`, `file`,
`file_path` and `url` arguments in `args`. Taint is on only when both lists are
non-empty.

## Request

```json
{ "actor": "support_bot", "action": "http_post", "session_id": "run-42", "...": "..." }
```

The SDKs send it from the agent context: `context: { sessionId }` in
TypeScript, `AgentContext(session_id=...)` in Python. Use one stable id per
conversation or run.

## Behaviour

- A sensitive read that isn't denied taints `(tenant, session_id)`. A read sent
  to human review taints too, because it may be approved.
- An egress action in a tainted session becomes `human_review`. Taint only
  tightens: an egress the policy denies stays denied.
- The reason names the first read, for example `"http_post" sends data out, and
  earlier in this session read_file (/app/.env) was a sensitive read (at
  2026-12-01T10:00:00Z); routed to human review`.
- The same `session_id` under another tenant is a different session.
- A call with no `session_id` is not tracked.

## Limits

- **The session id is chosen by the caller.** This guards an honest agent's
  session against prompt injection that tries to read and then send. It doesn't
  stop a caller that sends a new `session_id` for every call.
- Taint lives in engine memory: at most 10,000 sessions, oldest dropped first.
  It does not survive an engine restart. (The plugin's taint does: it is
  restored from its ledger.)
- A call decided by the missing-confidence path (no confidence sent) is not
  checked for taint.
