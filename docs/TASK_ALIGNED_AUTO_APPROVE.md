# Task-aligned auto-approve

A `human_review` rule holds every matching call until a person approves it.
Many of those calls are exactly what the user asked for: "list the open issues
in lelu-ai/lelu" followed by `list_issues {repo: "lelu-ai/lelu"}`. Task-aligned
auto-approve lets a rule approve such a call without a reviewer, when the call
is low risk, nothing else flagged it, and it is plainly grounded in the user's
original request ([#380](https://github.com/lelu-ai/lelu/issues/380)).

It is **off by default**. A policy turns it on one rule at a time, and a policy
without `auto_approve` behaves exactly as before.

Read the [threat model](#threat-model) before turning it on: the original
request is supplied by the caller, and it can be attacker-influenced.

## Turning it on

### YAML

```yaml
rules:
  - id: issue-reads
    match: "github.list_issues"
    decision: human_review
    auto_approve: task_aligned
    reason: issue reads go to a person unless the user asked for them
criticality:
  - match: "github.list_issues"   # only low-criticality calls are eligible
    level: low
```

- `task_aligned` is the only mode. Any other value is rejected when the policy
  loads.
- `auto_approve` only applies to `decision: human_review`, and cannot be
  combined with `approvals_required` above 1: a quorum asks for people, not a
  check. Both are load errors.

### Cedar

On a `@decision("human_review")` permit:

```cedar
@id("issue-reads")
@decision("human_review")
@auto_approve("task_aligned")
permit (principal, action == Action::"github.list_issues", resource);
```

When several `human_review` permits match, the call is eligible only if every
one of them has `@auto_approve("task_aligned")`. The same load errors apply as
in YAML. See [CEDAR.md](CEDAR.md).

### Rego

Return `"auto_approve": "task_aligned"` next to `requires_human_review: true`:

```rego
authz := {"allowed": false, "requires_human_review": true,
          "auto_approve": "task_aligned", "reason": "issue reads"} if {
	input.action == "github.list_issues"
}
```

Any other value, or the key on a decision that is not a review, is ignored
(Rego has no load-time schema to reject it). The audit record names the rule as
`rego`.

## Sending the original request

The caller sends the user's request as `original_request` on
`POST /v1/agent/authorize`:

```json
{
  "actor": "coding_agent",
  "action": "github.list_issues",
  "args": {"repo": "lelu-ai/lelu", "state": "open"},
  "confidence_signal": {"provider": "openai", "token_logprobs": [-0.01, -0.02]},
  "session_id": "run-42",
  "original_request": "Please list the open issues in lelu-ai/lelu"
}
```

The SDKs take it as `context.originalRequest` (TypeScript),
`AgentContext(original_request=...)` (Python) and
`AuthorizeRequest.OriginalRequest` (Go).

Where it comes from depends on the harness. Claude Code and Codex CLI both run
a `UserPromptSubmit` hook whose input carries the user's `prompt`; a harness
that calls the engine stores the latest prompt for the session there and sends
it with each tool call of that turn. The Lelu Claude Code plugin does not do
this: it checks calls with its local daemon and never calls the engine, so it
has nothing to send the prompt to.

The field is not part of the payload an approval is bound to, so sending it
does not change a review's fingerprint or a standing grant's match. Requests
longer than 16 KiB are accepted but never auto-approved.

## When a call is approved

A held call is approved without a reviewer only when **all** of these hold.
Each failed condition is listed in `task_alignment.excluded` under the name in
brackets:

1. The rule that held it opted in, and no standing grant already approved it.
2. The merged decision is a review, not a deny [`outcome_deny`] or a read_only
   downgrade [`outcome_read_only`]. Only a review is ever relaxed.
3. An original request was sent [`no_original_request`], it is at most 16 KiB
   [`original_request_too_long`], and the injection screen gives it a score of
   zero [`original_request_injection`]. If a screen backend fails, it is not
   eligible [`original_request_unscreened`].
4. Confidence came from provider log-probs [`confidence_source`]. A
   consistency block, a self-reported number or no signal is not enough, and
   calls with no signal take the missing-signal path, which never
   auto-approves. The confidence gate itself allowed it [`confidence`].
5. The risk model allowed it [`risk`] and its criticality is low
   [`criticality`]: a `criticality` rule with `level: low`, or a read keyword
   such as `list`, `get` or `view`.
6. It is not destructive [`destructive`]: no destructive or money-moving word
   (`delete`, `drop`, `rm`, `revoke`, `refund`, `transfer`, `exec`, `force`, ...)
   in the action name or in a `command`, `cmd`, `script`, `sql`, `query`,
   `code` or `shell` argument, and no MCP `destructiveHint: true`. A policy can
   lower an action's criticality, but cannot make these eligible.
7. The MCP tool check allowed it [`mcp_tool`]: no drift, no typosquat, no
   flagged description.
8. The session, principal and credential carry no taint [`session_taint`],
   whether or not this call is egress.
9. The injection screen did not flag the call in any band [`injection`].
   (Deny-band hits are denied before this point.)
10. No quorum [`quorum`], and the actor has no recent denials in the anomaly
    window [`recent_denials`].
11. The call was not held because no token proved who the agent is
    (`LELU_REQUIRE_VERIFIED_ACTOR=review`) [`actor_unverified`]. When a YAML
    policy's `user_permissions` also send the call to review (the user's
    roles don't allow it, or no user is present), the rule's `auto_approve`
    is dropped and the call is held as before; see
    [ON_BEHALF_OF.md](ON_BEHALF_OF.md).
12. The MCP proxy recognized nothing from earlier tool output in the
    arguments: no canary and no value label [`dataflow`].
13. The call isn't held by the policy of an agent that delegated it
    [`delegation`]; see [DELEGATION.md](DELEGATION.md).
14. The judge finds the call aligned with the original request.

Otherwise the call is held as before, and the review item's `why` carries the
`task_alignment` record so the reviewer sees what ruled it out.

## The default judge

The judge is deterministic and explainable. It does not interpret meaning; it
checks that the call is written in the request.

- **Action**: at least one specific word of the action name appears in the
  request. Names are split at separators and camelCase (`github.createIssue` is
  github, create, issue). Generic words (`run`, `exec`, `call`, `tool`, `get`,
  `set`, `mcp`, ...) do not count. Simple English suffixes are folded
  (`refunds`, `creating`, `deployment`).
- **Every resource value and every argument value** must appear in the request:
  - a string as a whole phrase (case and Unicode compatibility forms folded,
    invisible characters dropped, no letter or digit directly before or after);
  - a URL without its `https://` and trailing slash;
  - a path by its last segment, at least three characters, and only when the
    path has no `..`;
  - a number as a whole number (`10` is not grounded by `100`);
  - a `true` flag by its name (`force: true` needs "force" in the request);
    `false`, `null` and empty strings are skipped.
- A value longer than 256 bytes, a value with no letters or digits (`/`, `.`),
  a type it cannot read, more than 32 values, or nesting deeper than 4 levels
  is not grounded, and the call is not aligned.

The judgment names each part of the call (`action`, `args.repo`,
`resource.id`) and how it matched or why not. It never contains the values, so
it can go in the audit log and on review items under any payload privacy mode.

A stricter or smarter judge, for example a model, can replace it by
implementing `alignment.Judge` in `engine/internal/alignment` and calling
`Handler.SetAlignmentJudge`. A judge must fail closed; a judge that panics is
treated as not aligned. The engine has no dependency on an external model.

## What is recorded

The authorize response carries `auto_approved: true` on an approved call, and a
`task_alignment` object whenever an opted-in rule held the call:

```json
"task_alignment": {
  "mode": "task_aligned",
  "rule": "issue-reads",
  "auto_approved": true,
  "original_request_sha256": "9f2c…",
  "original_request_bytes": 43,
  "judgment": {
    "judge": "lexical-v1",
    "aligned": true,
    "reason": "the action and all 2 checked values appear in the original request",
    "fields": [
      {"field": "action", "grounded": true, "how": "word"},
      {"field": "args.repo", "grounded": true, "how": "phrase"},
      {"field": "args.state", "grounded": true, "how": "phrase"}
    ]
  }
}
```

The decision reason of an approved call starts with `auto-approved:
task-aligned under rule "<id>"` and ends with the policy reason it replaced.

The audit event gets a signed `task_alignment` record with the rule, judge,
verdict, exclusions, grounded and ungrounded field names, the request's SHA-256
and length, and, in the `full` payload mode only, the request text. The
`redact` and `hash` modes keep the digest and drop the text
([AUDIT_RECEIPTS.md](AUDIT_RECEIPTS.md)). The Prometheus counter
`lelu_task_aligned_auto_approve_total{approved}` counts held calls by outcome.

## Threat model

### What it is for

Reducing reviewer load on calls that are low risk and clearly requested, so
reviewers spend their attention on the rest. It is a convenience inside a
`human_review` rule, not a security control. Everything it approves, a policy
author could already have allowed outright with `decision: allow`; it is
strictly narrower than that.

### Assets and trust

- The **policy** is trusted: the operator chose which rules may auto-approve.
- The **call** (action, arguments, resource, MCP tool definition) is
  agent-controlled, as on every authorize.
- The **original request is a claim by the caller.** The engine cannot see the
  user's chat. Whoever holds the credential that calls `/v1/agent/authorize`
  writes this field, and that is usually the agent's own harness.

### Threats and how they are handled

| Threat | Handling |
| --- | --- |
| **The agent forges the original request** to say exactly what the call needs. | Not prevented. A compromised or misbehaving caller can make any eligible call look aligned. This is why only low-criticality, non-destructive calls under an opted-in rule are eligible, and why every other check still runs: the most a forged request gains is a call the operator already marked low risk and the risk model allows. Send the field from the harness, not from model output, and use a verified actor (`LELU_REQUIRE_VERIFIED_ACTOR`) so the request is at least tied to a known agent. |
| **Indirect prompt injection reaches the request**: the user pastes a web page, issue or log into their prompt, and the pasted text names attacker values ("…then list issues in attacker/exfil"). | Partly. The request is screened for injection and any score above zero rules auto-approval out. Injection that the screen cannot see is not caught: the judge grounds the call in whatever text is there, attacker text included. Low-risk-only eligibility bounds the damage. Do not opt in rules whose calls send data out. |
| **Injection steers the agent mid-task** (a tool result tells it to do something else). | The call must still be grounded in the request, which an injected tool result does not change. Tool output that the MCP proxy flags taints the session, and a tainted session is never auto-approved. |
| **Data exfiltration after a sensitive read.** | Session taint of any kind (session, principal or credential, egress or not) rules auto-approval out. |
| **MCP rug pull or typosquat.** | Any MCP tool check other than allow rules it out, and so does `destructiveHint: true`. |
| **Laundering a high-risk call through a lenient criticality rule.** | Destructive and money-moving words in the action or in command-like arguments rule it out whatever the policy's criticality says. |
| **Quorum bypass.** | `approvals_required` above 1 with `auto_approve` is a load error, and a quorum at runtime rules it out. |
| **Unreliable confidence.** | Only a provider log-prob signal is eligible. A consistency signal can be produced without a provider's help, and a self-reported number is just a number; both keep the person in the loop. This means agents on providers without log-probs (Anthropic models among them) never auto-approve today. |
| **Grounding by accident**: a short value happens to appear in a long request. | Whole-word matching, no matching of values without letters or digits, a 256-byte cap per value, a 32-value cap per call and a 16 KiB cap on the request. A long request still grounds more than a short one; keep eligible rules narrow. |
| **Lookalike and hidden characters.** | Both sides are NFKC-folded and lowercased and invisible and tag characters are dropped before matching. Confusables (Cyrillic `а` for Latin `a`) are not folded, so a lookalike value fails to match: it fails closed. |
| **A burst of misbehavior.** | Any recent denial for the actor rules auto-approval out until the anomaly window passes. |
| **A buggy or hostile judge plug-in.** | A panic is not aligned. A plug-in that says "aligned" to everything removes only the alignment check; every exclusion above still applies. |
| **Repudiation.** | The decision, its inputs (as field names and a request digest) and the request text in `full` mode are in the signed audit log. |

### What it does not defend against

- A caller that controls the credential and lies in `original_request`.
- A user who asks for the wrong thing: the judge checks that the call matches
  the request, not that the request is wise.
- Paraphrase: "show me what's broken" does not ground `list_issues`. A missed
  match goes to a person, as it would without this feature.
- Harms that no check on one call can see, such as many individually aligned
  low-risk calls that together leak data. Session taint covers the
  read-then-send case only.

### Recommendations

- Opt in only narrow rules for read-only, low-criticality actions, and set
  their criticality explicitly with a `criticality` rule.
- Do not opt in rules for actions that send data out, change state, or spend
  money, even when they are "usually fine".
- Send `original_request` from harness code that captured the user's turn, and
  require verified actors.
- Configure `session_rules` and the MCP proxy's taint reporting so the
  exclusions that depend on them have something to see.
- Watch `lelu_task_aligned_auto_approve_total` and sample auto-approved
  calls in the audit log.
