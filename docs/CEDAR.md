# Cedar policies

The engine can decide requests with a [Cedar](https://www.cedarpolicy.com/)
policy instead of the YAML policy or Rego, using the
[cedar-go](https://github.com/cedar-policy/cedar-go) library. Teams that
already write Cedar can reuse it. A sample is in
[config/auth.cedar](../config/auth.cedar).

## Selecting Cedar

A policy file whose name ends in `.cedar` is Cedar.

| Where | How |
| --- | --- |
| Engine | `POLICY_PATH=/etc/lelu/auth.cedar`. The file must exist and parse, or the engine does not start. `REGO_POLICY_PATH` must be unset. |
| `lelu-cli policy test` | `--policy config/auth.cedar` (see [POLICY_TEST.md](POLICY_TEST.md)) |
| `lelu-cli policy replay` | `--policy proposed.cedar`, and `--current current.cedar` (see [POLICY_REPLAY.md](POLICY_REPLAY.md)) |
| `lelu-cli -policy` | `-policy config/auth.cedar -input request.json` |

Like Rego, a Cedar policy **replaces** YAML evaluation; it does not layer on
top of it. One `.cedar` file holds the whole policy; directories of `.cedar`
files are not loaded.

## How a request maps to Cedar

| Cedar | Agent request | Human request |
| --- | --- | --- |
| `principal` | `Agent::"<name>"`: the agent's registry `policy_scope` when it has one, otherwise `actor` | `User::"<user_id>"` |
| `action` | `Action::"<action>"`, with the action **normalized** (lowercase snake_case, lookalike characters folded), the same form YAML patterns match. `getCustomer`, `get-customer` and `get_customer` are all `Action::"get_customer"`. | same |
| `resource` | `Resource::"<resource.id>"` (`Resource::""` when the request has no `id`). Its attributes are the request's `resource` map, so `resource has type && resource.type == "invoice"` works. | same |

`context` holds:

| Key | Type | Notes |
| --- | --- | --- |
| `kind` | String | `"agent"` or `"human"` |
| `tenant_id` | String | |
| `action` | String | the action exactly as sent |
| `action_normalized` | String | the form used for `action` above |
| `resource` | Record | the request's resource map (strings) |
| `provider_signal_present` | Bool | confidence came from a provider signal (#253); always `false` for humans |
| `confidence_source` | String | where the confidence came from: `logprobs`, `consistency` (lower assurance, see [CONFIDENCE_AUDITOR.md](CONFIDENCE_AUDITOR.md)) or `self_reported`; `none` for humans |
| `injection_score` | decimal | the prompt-injection screen's 0–1 score, `decimal("0.0")` when nothing was found and for humans. Scores at or above `LELU_INJECTION_REVIEW_SCORE` already go to review; use this to act on lower ones, e.g. `context.injection_score.greaterThan(decimal("0.2"))` |
| `value_labels`, `canary_triggered` | Set of String, Bool | what the MCP proxy recognized in the arguments as coming from earlier tool output: `"secret"`, `"untrusted"`, and whether a canary was there ([MCP_SERVER.md](MCP_SERVER.md#following-output-into-later-calls-canaries-and-value-labels)); empty and `false` for humans. E.g. `context.value_labels.contains("secret")` |
| `user_id` | String | humans only |
| `actor` | String | agents: the caller's actor (registry ID) |
| `policy_scope` | String | agents: the registry scope, or `""` |
| `acting_for`, `scope` | String | agents |
| `trust_tier` | String | agents: `supervised`, `assisted` or `autonomous` (`supervised` when unknown) |
| `confidence` | decimal | agents: compare with `context.confidence.greaterThanOrEqual(decimal("0.9"))` |
| `args` | Record | agents: the call's arguments, converted as below |
| `code_tool`, `code_args`, `code_args_size` | Bool, Set of String, Long | agents: as for YAML `when:` conditions (SQL and shell found in the arguments) |
| `agent` | Record | agents: the caller's verified identity, `verified`, `method`, `id`, `issuer`, `issuer_name`, `subject`, `tenant` and `claims` (see [AGENT_IDENTITY.md](AGENT_IDENTITY.md)): `context.agent.verified && context.agent.claims.repository == "acme/deploy"` |
| `user`, `user_absent` | Record, Bool | agents: the verified user the agent acts for (`X-Lelu-User-Token`), the same fields as `agent` plus `present`; `user_absent` is true when no verified user came with the call (see [ON_BEHALF_OF.md](ON_BEHALF_OF.md)). YAML `user_permissions` do not apply to Cedar: write the intersection here |

Read optional keys with `has` first: `context.args has amount && context.args.amount > 100`.

### Argument conversion

Cedar has no null, no floating point and no ordered list, so arguments are
converted:

- An integer that fits in 64 bits is a `Long`. `3.0` is the integer 3.
- A number with up to four fraction digits is a `decimal`. Compare it with
  `.lessThan()` / `.greaterThan()`; `<` and `>` only take `Long`, so mixing the
  two in one comparison is an evaluation error (and therefore a deny, below).
- Any other number (more fraction digits, beyond 64 bits) becomes a `String`
  holding the number as sent, so a numeric comparison on it fails rather than
  compare a rounded value.
- `null` values are left out of their record.
- A list becomes a `Set`: order and duplicates are lost.

`confidence` keeps four fraction digits; further digits are cut off, never
rounded up, so 0.89999 does not reach a 0.9 threshold.

## How Cedar decisions map to Lelu decisions

Cedar decides only permit or forbid. Lelu reads annotations on the policies
that matched:

| Annotation | On | Meaning |
| --- | --- | --- |
| `@id("...")` | any | the policy's name in reasons (default `policy<N>`, counting from 0 in file order) |
| `@reason("...")` | any | the decision reason |
| `@decision("human_review")` | permit | the call needs a human |
| `@approvals_required("2")` | human_review permit | distinct reviewers needed (1 to 10) |
| `@review_sla("30m")` | human_review permit | how long the review may wait before it escalates |
| `@auto_approve("task_aligned")` | human_review permit | the engine may approve a low-risk call the user's original request asks for, when every matching human_review permit has it ([TASK_ALIGNED_AUTO_APPROVE.md](TASK_ALIGNED_AUTO_APPROVE.md)) |
| `@decision("compute")` | permit | redirect the call to `@safe_tool` |
| `@safe_tool("...")`, `@safe_args("{...}")` | compute permit | the safe tool and its arguments (a JSON object) |

The decision is:

1. Any matching `forbid`: **deny**.
2. Otherwise, any matching `@decision("human_review")` permit: **human review**.
3. Otherwise, any matching `@decision("compute")` permit: **compute** (the first in file order).
4. Otherwise, any matching permit: **allow**.
5. No matching policy: **deny**.

Annotations are checked when the policy loads: an unknown `@decision`, a
`compute` without `@safe_tool`, or a `@decision` other than `deny` on a forbid
is a load error, not a silent allow.

## Differences from Cedar and from YAML

- **Errors deny.** Cedar skips a policy whose condition fails to evaluate (a
  missing attribute, a type mismatch). Lelu denies the whole request instead,
  naming the policy, so a `forbid` that errors can never let a call through.
  The flip side is that an erroring permit also denies; guard with `has`.
- **No schema, no entity store.** Policies are not validated against a Cedar
  schema, and the only entity is the resource. `principal in Group::"..."`
  and other hierarchy checks never match, because the engine does not load
  entity parents.
- **No downgrade to read only.** YAML's `downgrade_to_read_only_if_confidence_below`
  has no Cedar counterpart. The engine's confidence gate still runs before
  the policy, as it does for Rego.
- **Delegation** (`/v1/delegate`) is not decided by Cedar. The engine checks
  `can_delegate` rules of a YAML policy, and with a Cedar policy loaded there
  are none, so delegation is denied.
- **`PUT /v1/policy` is refused** (409) while a Cedar policy is active: it
  takes YAML, and would otherwise overwrite the `.cedar` file. Change the
  file through your deployment and restart the engine. `GET /v1/policy`
  reports the Cedar file's SHA-256 digest, which decisions also record.
- **Tool listing**: with Cedar, as with Rego, no tool is hidden from the MCP
  tool list as "always denied", because decisions depend on the request.
- **Replay**: `policy replay` cannot faithfully replay a Cedar policy that reads
  `context.args` (or `code_args`), because the audit log does not record
  arguments, and marks those decisions not replayable. A policy that reads the
  resource replays only from a log written with full payloads.
