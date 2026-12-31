# Session taint

Every other check looks at one action at a time. An agent can read a secret and
then send data out, and each step is allowed on its own. Session taint links
the two: after a sensitive read in a session, every egress action in the same
session goes to human review, and the review reason names the read that caused
it ([#151](https://github.com/lelu-ai/lelu/issues/151)).

It exists in two places:

- **The Claude Code and Codex plugin** tracks the session id the agent's hook
  reports. See the plugin README, "Reading a secret, then sending data out".
- **The engine** tracks the `session_id` the caller sends on
  `POST /v1/agent/authorize`, and the caller's own identity when it sends none
  or changes it. Other components can taint a session through
  `POST /v1/sessions/{session_id}/taint`. This page covers the engine.

To find agents at risk before they run, from the tools they can reach, see
[`COMBO-01`](POLICIES.md#risky-tool-combinations-combo-01).

## Policy

Add a top-level `session_rules` block to the YAML policy. It doesn't change how
`rules`, `roles` or `agent_scopes` match.

```yaml
session_rules:
  sensitive_read: ["read_secret*", "get_credentials", "*/.env", "*/.ssh/*", "*secrets/*"]
  egress: ["http_*", "send_*", "*upload*", "git_push", "post_*"]
  ttl_seconds: 86400   # optional; default 24 hours
```

Patterns use the same `*` wildcard and name normalization as a rule's `match`.
Each pattern is tested against the action name, every value in `resource`, and
the `path`, `file`, `file_path` and `url` arguments in `args`. Sensitive reads
are tracked when `sensitive_read` is non-empty.

When `egress` is empty or the block is missing, a built-in egress list is used,
matched against the action name only: `send_*`, `*email*`, `http_*`, `post`,
`post_*`, `*_post`, `*_post_*`, `*upload*`, `*webhook*`, `fetch*`, `curl*` and
`wget*`. (`post` is matched as a word so that `postgres_query` is not egress.)
The built-in list matters most for [external taint](#external-taint), which
works without a `session_rules` block.

## Request

```json
{ "actor": "support_bot", "action": "http_post", "session_id": "run-42", "...": "..." }
```

The SDKs send it from the agent context: `context: { sessionId }` in
TypeScript, `AgentContext(session_id=...)` in Python. Use one stable id per
conversation or run.

## Behaviour

Taint is kept at three levels. The tenant is part of every one of them, so the
same `session_id`, actor or API key under another tenant is unrelated. (The
hosted cloud reaches the engine with one shared API key and sets `tenant_id`
per account; a platform key, `lelu_sk_…`, sets the tenant itself.)

| Level | Key | Set by |
|---|---|---|
| Session | tenant + `session_id` | a sensitive read in that session; an external taint |
| Principal | tenant + credential + actor | every sensitive read; an external taint from a known actor |
| Credential | tenant + credential | an external taint from no known actor |

The credential is a SHA-256 prefix of the API key that authenticated the call;
the raw key is never stored. The actor is the agent token's subject when
`X-Lelu-Agent-Token` verified, otherwise the `actor` the caller sent. A claimed
and a verified actor of the same name are different principals.

- A sensitive read that isn't denied taints the session and the principal. A
  read sent to human review taints too, because it may be approved.
- A call with no `session_id` uses a default session derived from tenant,
  credential and actor, so leaving the id out does not skip tracking.
- An egress action becomes `human_review` if its session, its principal or its
  credential is tainted. A caller that sends a fresh `session_id` after the
  read is still reviewed, through the principal.
- Taint only tightens: an egress the policy denies stays denied. A standing
  grant does not cover a tainted egress.
- The reason names the first read and where the taint was found, for example
  `"http_post" sends data out, and earlier in this session read_file
  (/app/.env) was a sensitive read (at 2026-12-01T10:00:00Z); routed to human
  review`. Other forms say `this agent's default session (the call sent no
  session_id)`, `another session of the same agent (actor "bot" on this
  credential)`, or, for an external taint, `this session was flagged as
  tainted by "mcp-proxy": "<reason>"`.

## External taint

```
POST /v1/sessions/{session_id}/taint
{ "reason": "tool output from fetch_page matched an injection pattern", "source": "mcp-proxy", "tenant_id": "optional" }
```

Taints a session from outside the engine, for example when the MCP proxy's
output scan flags a tool result
([#216](https://github.com/lelu-ai/lelu/issues/216)). It is authenticated and
tenant-scoped like `POST /v1/agent/authorize`: a `lelu_sk_` key's account
replaces `tenant_id`, an invalid `X-Lelu-Agent-Token` is rejected with 401, and
a token for another tenant's agent with 403. The actor is verified as authorize
verifies it: by an OIDC or registry agent token, or by a named agent key whose
name is the actor.

- It taints the session and the calling principal. The principal's actor is
  the agent token's subject if one verified, else an optional `"actor"` in the
  body. With neither, the taint covers every actor on that credential for the
  tenant.
- It works without a `session_rules` block; egress is then the built-in list.
- The taint lasts `session_rules.ttl_seconds` (default 24 hours). If the
  session was already tainted, the first taint is kept and `expires_at` is its
  expiry.
- `reason` is required. Rather than being rejected, `reason` is cut to 512
  bytes and `source` to 64 bytes; `source` defaults to `external`.
  `session_id` may be at most 512 bytes.
- Each call is audit-logged as action `session:taint`, decision `tainted`.

Response:

```json
{ "session_id": "run-42", "tainted": true, "expires_at": "2026-12-02T10:00:00Z" }
```

## Limits

- **An unverified actor name is chosen by the caller.** A caller that changes
  both its `session_id` and its `actor` after the read is not linked to it. A
  verified agent token (`X-Lelu-Agent-Token`) closes that; on the hosted cloud
  the dashboard fixes the actor.
- **Principal taint is broad.** A sensitive read in one session sends the same
  agent's egress in all its sessions to review until the taint expires.
- Taint lives in engine memory: at most 10,000 entries across all levels. When
  full, expired entries go first, then the least recently marked entry of the
  tenant holding the most entries, so one tenant cannot flush another's taint.
  It does not survive an engine restart. (The plugin's taint does: it is
  restored from its ledger.)
- A call decided by the missing-confidence path (no confidence sent) is checked
  for taint the same way as any other call.
