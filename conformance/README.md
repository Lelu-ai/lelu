# Decision Conformance Suite

`conformance/decisions/` is the single source of truth for how the Lelu engine
and every SDK (Go, TypeScript, Python, and MCP) agree on authorization decision
semantics.

## Why this exists

Historically, the engine and each SDK maintained separate unit tests with
hand-written response fixtures. When decision semantics changed (for example,
read-only scope downgrades in `#114` or compute redirects returning
`allowed: false` plus `redirect` in `#115`), SDKs could drift silently from the
engine or from each other.

Every case in `conformance/decisions/*.json` is executed by all five targets:

| Target | Runner | What it verifies |
|---|---|---|
| Go engine | `engine/internal/server/conformance_test.go` | Loads each case's YAML `policy` and `engine_config` into a real `httptest.Server`, sends `POST /v1/agent/authorize`, checks HTTP status and every `expected` field, and verifies `engine_response` matches the real engine's wire output. |
| Go SDK | `sdk/go/conformance_test.go` | Runs `Client.Authorize` against a test HTTP server serving each case's verified `engine_response` and checks `AuthDecision` (`Decision`, `Allowed()`, `RequiresHumanReview()`, `Computed()`, `SafeTool`, `SafeArgs`, `DowngradedScope`, `ReviewID`, error propagation). |
| TypeScript SDK | `sdk/typescript/src/conformance.test.ts` | Runs `LeluClient.authorize` against a test HTTP server and checks `AuthDecision` (`decision`, `allowed`, `computed`, `safeTool`, `safeArgs`, `downgradedScope`, `reviewId`, error propagation). |
| Python SDK | `sdk/python/tests/test_conformance.py` | Runs `LeluClient.authorize` against a test HTTP server and checks `AuthDecision` (`decision`, `allowed`, `requires_human_review`, `computed`, `safe_tool`, `safe_args`, `downgraded_scope`, `review_id`, error propagation). |
| MCP SDK | `sdk/mcp/src/conformance.test.ts` | Runs `lelu_agent_authorize` through `createLeluMcpServer` + MCP `Client` against a test HTTP server and checks `status`, `allowed`, `requires_human_review`, `compute`, `safe_tool`, `safe_args`, `downgraded_scope`, `review_id`, `provider_signal_present`, and error handling. |

## Adding a new decision feature

**New decision features add cases here first.**

1. Add a case to the relevant suite file in `conformance/decisions/` (or create
   a new `*.json` file conforming to [`decisions/schema.json`](decisions/schema.json)).
2. Specify:
   - `id`: unique kebab-case identifier
   - `description`: what invariant the case proves
   - `policy`: YAML policy loaded into the engine
   - `engine_config` (optional): engine flags (`allow_unverified_confidence`,
     `missing_signal_mode`, `legacy_compute`, `strict_request_fields`)
   - `request` (or `raw_body` for malformed JSON): payload sent to
     `POST /v1/agent/authorize`
   - `expected`: `http_status`, semantic `decision` (`allow` | `deny` |
     `human_review` | `compute` | `error`), `allowed`, `requires_human_review`,
     `computed`, `downgraded_scope`, `review_id_present`, `redirect`,
     `reason_contains` / `error_contains`
   - `engine_response`: canonical engine wire JSON verified against the real
     engine in `engine/internal/server/conformance_test.go`
3. Run the conformance tests across the engine and all four SDKs:

```bash
cd engine && go test -race -count=1 ./internal/server -run TestDecisionConformance
cd sdk/go && go test -race -count=1 -run TestDecisionConformance ./...
cd sdk/typescript && npm test -- src/conformance.test.ts
cd sdk/python && pytest tests/test_conformance.py
cd sdk/mcp && npm test -- src/conformance.test.ts
```

## Suite files

- [`decisions/core-decisions.json`](decisions/core-decisions.json) — `allow`,
  `deny`, `human_review`, confidence floors/bands, missing signal, provider signal.
- [`decisions/downgrade-and-redirects.json`](decisions/downgrade-and-redirects.json) —
  `read_only` scope downgrade (`#114`) and `compute` redirects in modern,
  legacy, and agent-scope forms (`#115`).
- [`decisions/validation-errors.json`](decisions/validation-errors.json) —
  missing/misnamed fields, malformed JSON, and strict field validation.
- [`decisions/schema.json`](decisions/schema.json) — JSON Schema for suite files.
