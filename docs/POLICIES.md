# Lelu Policies

Lelu evaluates every agent action against a policy file (YAML by default; OPA/Rego and [Cedar](CEDAR.md) are also supported). Top-level `rules` are evaluated first, in order — **first match wins** — before per-agent `agent_scopes` and `roles`.

## The four decisions

Every policy rule produces one of four decisions:

| Decision | Meaning |
| --- | --- |
| `allow` | The action is permitted (subject to confidence, risk, and taint checks). |
| `deny` | The action is blocked. Optionally includes `guidance` telling the agent what to do instead. |
| `human_review` | The action is held in the approval queue until a human reviewer approves or denies it. |
| `compute` | **Redirect**: the original action is not run; instead, Lelu routes the call to a safer tool (`safe_tool`) with safe arguments (`safe_args`). |

### `compute` as redirect

In Lelu's policy schema, `decision: compute` is a **redirect**. Rather than hard-blocking a risky call or waiting for a human, a `compute` rule tells the caller (such as `lelu-mcp proxy` or an SDK) to run a safer alternative tool instead — for example, redirecting a production write to a sandbox path:

```yaml
rules:
  - id: compute-prod-writes
    match: "write_*_prod"
    decision: compute
    safe_tool: write_file
    safe_args:
      path: "/tmp/lelu-sandbox/{original}"
      sandboxed: true
    reason: "Production writes are redirected to a sandbox path."
```

In `/v1/agent/authorize`, a `compute` redirect sets `allowed: false` alongside `redirect: { tool, args }` (and the legacy `compute: true`, `safe_tool`, `safe_args` fields for backward compatibility), so a client that only checks `allowed` never runs the original action.

---

## Block with guidance (a "nudge")

A bare `deny` tells the agent that an action was blocked, which often leaves the model guessing or retrying variations of the same forbidden call. On any `decision: deny` rule, you can add an optional `guidance` field with a concrete, actionable instruction the agent can follow right away.

Because `guidance` is an optional field on `deny` rather than a fifth decision type, all existing SDKs, policies, and audit verifiers remain backward compatible.

### YAML rule syntax

```yaml
version: "1.0"

rules:
  - id: deny-force-push
    match: "*force*"
    decision: deny
    reason: "Force operations rewrite shared history and are blocked."
    guidance: "Push to a new branch and open a pull request instead."

  - id: deny-raw-sql
    match: "*sql*"
    decision: deny
    reason: "Direct SQL execution is not permitted."
    guidance: "Use the read-only reporting API (get_report) instead."
```

`guidance` is only valid on `decision: deny` rules. Setting `guidance` on an `allow`, `human_review`, or `compute` rule is rejected when the policy loads.

### OPA/Rego output

When using `REGO_POLICY_PATH`, a Rego rule that denies a call can include `"guidance"` in its returned decision object:

```rego
package lelu
import rego.v1

authz := {
  "allowed": false,
  "reason": "Force push is not allowed on shared branches.",
  "guidance": "Push to a new branch and open a pull request instead.",
} if {
  contains(input.action_normalized, "force")
}
```

### HTTP response (`/v1/agent/authorize`)

When a deny rule with `guidance` matches, the engine returns `guidance` alongside `reason` (and omits `guidance` when unset):

```json
{
  "allowed": false,
  "reason": "Force operations rewrite shared history and are blocked.",
  "guidance": "Push to a new branch and open a pull request instead.",
  "trace_id": "tr_...",
  "requires_human_review": false
}
```

### How agents see `guidance`

- **MCP proxy (`lelu-mcp proxy` / `lelu-mcp gateway`)**: When a tool call or resource read is denied with `guidance`, the error returned to the model includes an actionable line:
  ```text
  Lelu blocked the call to "git_force_push": Force operations rewrite shared history and are blocked. (trace_id tr_...)
  Do this instead: Push to a new branch and open a pull request instead.
  ```
- **MCP authorization tool (`lelu_agent_authorize`)**: Forwards `guidance` and `next_step: "Do this instead: <guidance>"` in the JSON decision payload.
- **Claude Code / Codex hook (`plugin-claude-code`)**: Rules with `guidance` surface `"Do this instead: <guidance>"` in `permissionDecisionReason` when a call is denied.

### Audit trail

Whenever a denied call carries `guidance`, Lelu records `guidance` next to `reason` in the audit event and includes it in the signed receipt (`omitempty`, so existing audit chains without `guidance` verify identically). Reviewers inspecting the audit log can see both why the action was blocked and what the agent was instructed to do instead.
