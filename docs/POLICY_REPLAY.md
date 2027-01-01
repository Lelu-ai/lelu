# Policy replay: `lelu-cli policy replay`

`lelu-cli policy replay` runs the decisions in an audit log through a proposed
policy and reports what would change. Use it to:

- Move from shadow mode to enforcement. In shadow mode the engine records its
  real decision in the audit log and only then lets the call through, so the
  log shows exactly what enforcement would have blocked. Those events carry
  `"shadow_mode": true`.
- Review a policy change before it ships, by hand or in CI.

## Run it

Build the CLI from `engine/`:

```bash
go build -o lelu-cli ./cmd/cli
```

Capture the engine's audit output (its standard output) to a file, then:

```bash
lelu-cli policy replay --audit audit.jsonl --policy policy.proposed.yaml
```

| Flag | Meaning |
|---|---|
| `--audit <file\|->` | The audit log, one JSON event per line. `-` reads standard input. |
| `--policy <path>` | The proposed policy: YAML, Rego (a `.rego` file or a directory) or Cedar (a `.cedar` file, see [CEDAR.md](CEDAR.md)). |
| `--current <path>` | The current policy. "Before" is then evaluated with it instead of taken from the log. See [Recorded or current](#recorded-or-current). |
| `--rego-query <q>` | Query for Rego policies. Default `data.lelu.authz`. |
| `--since <t>` | Only events at or after `t`: an RFC 3339 time, or a duration such as `720h` meaning that long ago. |
| `--actor <name>` | Only events with this actor. |
| `--action <glob>` | Only events whose action matches, for example `send_*`. |
| `--verify --jwks <file\|url>` | Check the log's signatures and hash chain first, as `lelu-cli audit verify` does. A damaged log is still replayed, and the exit status is 1. |
| `--fail-on-new-deny` | Exit 1 if any decision would become `deny`. |
| `--json` | Print the full result, including every event, as JSON. |
| `--emit-cases <path>` | Also write the replayed decisions as test cases for [`lelu-cli policy test`](POLICY_TEST.md), each expecting its outcome under `--policy`. Repeated requests become one case. |
| `--emit-cases-limit <n>` | At most `n` cases. Default 200. |

Exit status: `0` the replay ran; `1` new denials with `--fail-on-new-deny`,
or a log that failed `--verify`; `2` a usage or input error.

## Example

The test fixture in `engine/cmd/cli/testdata/replay` was recorded by an engine
running in shadow mode. The proposed policy denies outbound email, which was
going to human review, and stops letting the bot close tickets:

```
$ lelu-cli policy replay --audit testdata/replay/shadow-audit.jsonl --policy testdata/replay/proposed.yaml
Policy replay: testdata/replay/shadow-audit.jsonl against testdata/replay/proposed.yaml
Before: the decision the engine recorded

Decisions:      15
Replayed:       12
  Unchanged:    8
  Changed:      4
    newly deny:   4
    newly review: 0
    newly allow:  0
Not replayable: 3

Outcomes (recorded → under the proposed policy):
  allow      7  →  5
  read_only  1  →  1
  compute    0  →  0
  review     4  →  2
  deny       3  →  7
Stopped or held (deny, review, compute): 7 recorded, 9 under the proposed policy.
For a log written in shadow mode, the recorded column is what enforcement would have done.

Changes by action:
  ACTION        BEFORE  AFTER  COUNT  EXAMPLE TRACE IDS
  close_ticket  allow   deny   2      34df460a-…, fa14eb61-…
  send_email    review  deny   2      0ddd0c19-…, 1e3f8e58-…

Not replayable (counted with their recorded outcome):
  2 × decided outside the policy pipeline (prompt-injection screen, missing confidence signal) or a human /v1/authorize call; the audit record does not say which
  1 × max_refund_amount reads args.amount, which the audit log does not record
```

Outcomes are `allow`, `read_only` (scope downgraded: reads run, writes are
denied), `compute` (redirected to a safe tool), `review` and `deny`. Look up an
example trace ID in the audit log to see the full record.

## Recorded or current

Without `--current`, "before" is the decision the engine recorded. That
decision went through the whole pipeline: the prompt-injection screen, the
confidence gate, policy, the risk model and MCP tool pinning. Replay runs only
the confidence gate and policy, the same as `POST /v1/simulator/replay`. So a
change can come from the risk model rather than from your policy edit. For
example, a high-criticality action such as a refund is recorded as `review` by
the risk model's floor even when policy allows it.

With `--current`, both sides are evaluated the same way, so every change comes
from the policy edit. Use `--current` to review a policy change, and the
recorded decisions to see what enforcement would do.

## What can't be replayed

An event is reported as not replayable, and counted with its recorded outcome,
when the audit record doesn't hold what the decision depended on:

- **Call arguments.** The audit log keeps a hash of the request, not its
  arguments. Replay therefore skips actions that a policy decides on
  arguments: every action under a Rego policy that reads `input.args` or a Cedar policy
  that reads `context.args`, actions
  matched by a YAML rule with a `when:` condition on `args` or `context`, and
  refund actions when an agent scope sets `max_refund_amount`.
- **Decisions made before policy ran.** A prompt-injection denial, a decision
  made because no confidence was sent, and a human `/v1/authorize` call are
  logged without an `input_hash`, and the record does not say which it was.
- **Other request fields.** `acting_for` and `scope` are not in the audit
  record. Replay evaluates without them, so a policy keyed on a scope name
  rather than the actor name may replay differently.
- **Delegations.** A call made with a delegation token is replayed under the
  calling agent's own policy only, so one the delegation denied may replay as
  allowed ([DELEGATION.md](DELEGATION.md)).

Review resolutions, redemptions, policy updates, delegation checks and
shadow-agent records are not authorization decisions and are skipped. So are
events imported from a hosted assistant; replay those with
[`lelu-cli import --policy`](HOSTED_ASSISTANT_COMPLIANCE.md#replay).

## In CI

Run the replay on every pull request that changes the policy. This GitHub
Actions job replays the last 30 days of a captured audit log and fails if the
change would deny anything that was allowed, held or redirected before:

```yaml
name: Policy replay
on:
  pull_request:
    paths: ["config/auth.yaml"]

jobs:
  replay:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0
      - uses: actions/setup-go@v5
        with:
          go-version-file: engine/go.mod
      - name: Build lelu-cli
        run: cd engine && go build -o ../lelu-cli ./cmd/cli
      - name: Fetch the current policy and a recent audit log
        run: |
          git show origin/${{ github.base_ref }}:config/auth.yaml > current.yaml
          # Fetch the log from wherever your engine's audit sink writes it.
          aws s3 cp s3://example-audit-bucket/lelu/audit-latest.jsonl audit.jsonl
      - name: Replay
        run: |
          ./lelu-cli policy replay --audit audit.jsonl \
            --policy config/auth.yaml --current current.yaml \
            --since 720h --fail-on-new-deny
```

Add `--verify --jwks <url>` to check the log before trusting it.

To pin specific decisions rather than compare against past traffic, write
table-driven cases and run `lelu-cli policy test`; see
[POLICY_TEST.md](POLICY_TEST.md).

