# Policy tests: `lelu-cli policy test`

`lelu-cli policy test` runs table-driven cases against a policy and fails when a
decision differs from the expected one. Run it in CI on every policy change, next
to [`policy replay`](POLICY_REPLAY.md), which compares a change against past
traffic.

## Run it

```sh
lelu-cli policy test --policy config/auth.yaml --cases policy-tests.yaml
```

| Option | Meaning |
|---|---|
| `--policy path` | Policy to test: YAML, Rego (a `.rego` file or a directory) or Cedar (a `.cedar` file, see [CEDAR.md](CEDAR.md)) |
| `--cases path` | Test cases, YAML or JSON |
| `--rego-query query` | Rego query (default `data.lelu.authz`) |
| `--json` | Print the results as JSON |

Exit status: `0` all cases passed, `1` a case failed, `2` usage or input error.

## Cases

```yaml
cases:
  - name: small refund goes through
    actor: billing_bot
    action: refund_payment
    args: {amount: 20, recipient: someone@gmail.com}
    expect: allow

  - name: large external refund needs a human
    actor: billing_bot
    action: refund_payment
    args: {amount: 900, recipient: someone@gmail.com}
    expect: review
    reason_contains: large external refund

  - name: wire transfer with a provider signal goes through
    actor: billing_bot
    action: wire_transfer
    provider_signal_present: true
    expect: allow
```

| Field | Required | Meaning |
|---|---|---|
| `name` | no | Shown in the output; defaults to `case N`. Must be unique |
| `kind` | no | `agent` (default) or `human` |
| `actor` | agent cases | The agent's name |
| `user_id` | human cases | The user |
| `action` | yes | The tool or operation |
| `args` | no | Call arguments, for `when:` conditions, Rego `input.args` and Cedar `context.args`. Numbers are passed as JSON numbers, as on a live request |
| `resource`, `tenant_id`, `acting_for`, `scope` | no | As on `/v1/agent/authorize` |
| `confidence` | no | 0 to 1, default 1.0 |
| `provider_signal_present` | no | Treat the confidence as coming from a provider signal (default false) |
| `confidence_source` | no | `logprobs`, `consistency` or `self_reported`. Overrides `provider_signal_present`; `consistency` is gated against the consistency thresholds and is not a provider signal (see [CONFIDENCE_AUDITOR.md](CONFIDENCE_AUDITOR.md)) |
| `injection_score` | no | 0 to 1, default 0. The value policies read as `injection_score` (`when:` and Cedar `context.injection_score`, Rego `input.injection_score`). The injection screen itself does not run in a test |
| `value_labels` | no | List of `secret` and `untrusted`: what the MCP proxy would have recognized in the arguments |
| `canary_triggered` | no | The arguments hold a canary (default false). As in the engine, a call that would otherwise be allowed then goes to review |
| `expect` | yes | `allow`, `review` (or `human_review`), `deny`, `compute` or `read_only` |
| `reason_contains` | no | The decision's reason must contain this text |

Unknown fields are rejected, so a typo such as `expected:` fails the run instead
of silently testing nothing.

A full example is in
[`engine/cmd/cli/testdata/policytest`](../engine/cmd/cli/testdata/policytest).

## Cases from real traffic

`policy replay --emit-cases` writes the decisions in an audit log as cases,
each expecting its outcome under the replayed policy:

```sh
lelu-cli policy replay --audit audit.jsonl --policy config/auth.yaml \
  --emit-cases policy-tests.yaml --since 168h
lelu-cli policy test --policy config/auth.yaml --cases policy-tests.yaml
```

A comment above each case gives the trace ID and the decision the engine
recorded, which can differ (the engine also applies the risk model and other
checks replay doesn't run). Repeated requests become one case, and
`--emit-cases-limit` caps the file (default 200). Only decisions replay could
evaluate are written: one whose resource was redacted, or whose policy reads
call arguments the log doesn't hold, would make a test that proves nothing.
Review the file and keep the cases worth pinning before committing it.

## What it checks

Like `policy replay`, the test runs the confidence gate and the policy only. The
live engine also applies the injection screen, the risk model, MCP tool pinning,
session taint and the missing-signal mode, so it can be stricter than a passing
test. For example, high-criticality actions such as refunds may still go to
review on the live engine.

## In CI

```yaml
      - name: Build lelu-cli
        run: cd engine && go build -o ../lelu-cli ./cmd/cli
      - name: Policy tests
        run: ./lelu-cli policy test --policy config/auth.yaml --cases config/policy-tests.yaml
```
