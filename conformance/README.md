# Decision conformance cases

Shared cases that the engine and every SDK run, so they agree on what a request
produces and how the answer is reported (#150). **A new decision feature, or a
change to how a decision is reported, adds a case here first**, then makes the
engine and each SDK pass it.

## A case

Each directory under `cases/` is one case:

- `policy.yaml`: the policy, in the engine's policy format.
- `case.json`:

  | Field | Meaning |
  |---|---|
  | `description` | What the case shows. |
  | `request` | The body sent to `POST /v1/agent/authorize`. Cases send a self-reported `confidence`, as SDK callers do. |
  | `expect.decision` | `allow`, `deny`, `human_review` or `compute`. |
  | `expect.allowed` | The `allowed` value: `true` only when the requested action may run as asked. |
  | `expect.reason_contains` | Text the reason must contain. The engine has no machine-readable reason code, so cases match on the reason text. |
  | `expect.downgraded_scope` | Optional. `read_only` for a confidence downgrade (#114). |
  | `expect.redirect` | Optional. `{tool, args}` for a compute redirect (#115). |
  | `engine_response` | The decision fields of the engine's answer: `allowed`, `reason`, `requires_human_review`, and any of `downgraded_scope`, `effective_scope`, `redirect`, `compute`, `safe_tool`, `safe_args` the engine sends. Leave out per-call values such as `trace_id` and hashes. |

The decision is derived from the engine's answer the same way everywhere: a
`redirect` (or the older `compute: true`) naming a safe tool is `compute`, one
naming no tool is `deny`; otherwise `requires_human_review` is `human_review`,
`allowed` is `allow`, and anything else is `deny`.

## Who runs them

| Where | Test | How |
|---|---|---|
| Engine | `engine/internal/server/conformance_test.go` | Loads the policy into a real engine handler, sends `request`, and checks `expect`. It also checks that every field in `engine_response` is exactly what the engine sent. |
| TypeScript SDK | `sdk/typescript/src/conformance.test.ts` | `LeluClient.authorize()` against a stubbed `fetch` that answers with `engine_response`. |
| Python SDK | `sdk/python/tests/test_conformance.py` | `LeluClient.authorize()` against a mocked HTTP transport (`pytest-httpx`). |
| Go SDK | `sdk/go/conformance_test.go` | `Client.Authorize()` against an `httptest` server. |
| MCP server | `sdk/mcp/src/conformance.test.ts` | The `lelu_authorize` tool's `formatAgentDecision()`. |

The SDKs do not start an engine per case. They map the stored
`engine_response`, and the engine test keeps that response honest: if the
engine's answer changes, the engine test fails until the case is updated, and
then every SDK runs against the new answer. The SDK tests also check that the
SDK sends `request` as written.

All of them run in CI (`.github/workflows/ci.yml`).

Go's test cache does not notice changes to files outside a module, and these
cases sit outside both the engine and the Go SDK modules. After editing a case,
run the Go tests with `-count=1`:

```bash
(cd engine && go test -count=1 -run TestConformanceCases ./internal/server)
(cd sdk/go && go test -count=1 -run TestConformanceCases .)
```
