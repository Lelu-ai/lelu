# Observed Confidence (LLM Proxy & Signed Receipts)

`provider_signal_present: true` (`confidence_source: "logprobs"`) only proves that the caller submitted a well-formed `confidence_signal`. An agent can still fabricate `token_logprobs` in its request body.

**Observed confidence** (`confidence_source: "observed"`) closes that gap by computing the confidence score from the real upstream LLM provider response outside the agent's control, and attesting to it with a short-lived, cryptographically signed receipt ([#377](https://github.com/Lelu-ai/lelu/issues/377)).

## How It Works

```
Agent ──► Lelu LLM Proxy ──► OpenAI / AWS Bedrock
              │
              │ 1. Reads real token logprobs from upstream 2xx JSON response
              │ 2. Computes confidence via internal/confidence
              │ 3. Signs ObservedReceipt with HMAC-SHA256 (LELU_LLM_PROXY_SECRET)
              │ 4. Attaches X-Lelu-Observed-Confidence header (body unmodified)
              ▼
Agent ──► POST /v1/agent/authorize { observed_confidence_receipt: "..." }
              │
              │ 1. Verifies HMAC-SHA256 (constant-time), version, expiry, bounds
              │ 2. Rejects forged, tampered, or expired receipts (400 Bad Request)
              │ 3. Sets confidence_source = "observed" and provider_signal_present = true
              ▼
Policy Evaluator (YAML when:, Rego, Cedar)
```

Because `LELU_LLM_PROXY_SECRET` is shared only between the Lelu LLM proxy and the Lelu engine — never given to the agent — the agent can forward the receipt it received from the proxy, but cannot forge, inflate, or extend a receipt.

## Supported Providers

The `engine/internal/llmproxy` reverse proxy supports:

- **OpenAI** (`/v1/chat/completions`, `/v1/completions`): extracts `choices[].logprobs.content[].logprob` (and legacy `choices[].logprobs.token_logprobs`).
- **AWS Bedrock** (`/model/{modelId}/converse`, `/model/{modelId}/invoke`): extracts Converse `output.message.logprobs`, `logprobs.content`, `token_logprobs`, `generation_token_logprobs`, Cohere `generations[].token_likelihoods[].likelihood`, and `token_probabilities`.
- **Provider-signed completion receipts**: `llmproxy.ReceiptVerifier` also supports optional `ProviderReceiptVerifier` implementations (including the built-in `Ed25519ProviderVerifier`) for natively signed provider completion receipts.

## Configuration

Set the shared signing secret on both the LLM proxy and the Lelu engine:

```bash
export LELU_LLM_PROXY_SECRET="$(openssl rand -hex 32)"
```

When `LELU_LLM_PROXY_SECRET` is unset on the engine, any `observed_confidence_receipt` (or `confidence_receipt`) submitted to `POST /v1/agent/authorize` fails closed with `400 Bad Request`.

## Request & Response Wire Format

1. The LLM proxy attaches a base64url-encoded `ObservedReceipt` in the `X-Lelu-Observed-Confidence` HTTP response header.
2. The agent forwards that string in `POST /v1/agent/authorize`:

```json
{
  "actor": "finance_bot",
  "action": "wire_transfer",
  "observed_confidence_receipt": "<X-Lelu-Observed-Confidence header value>"
}
```

(`confidence_receipt` is accepted as an alias.)

The engine determines `confidence_source` strictly on the server:

| `confidence_source` | Meaning |
| --- | --- |
| `observed` | Cryptographically verified receipt from the Lelu LLM proxy or a configured provider receipt verifier. |
| `logprobs` | Caller-submitted token-level `confidence_signal` (not cryptographically attested). |
| `consistency` | Caller-submitted self-consistency or verifier block (lower assurance). |
| `self_reported` | Bare `confidence` number (only when `CONFIDENCE_ALLOW_UNVERIFIED=true`). |
| `none` | No confidence supplied. |

A client-supplied `"confidence_source": "observed"` field in the request body is never trusted (ignored by default, rejected under `LELU_STRICT_REQUEST_FIELDS=true`).

## Policy Rules

### YAML (`when:`)

Require proxy-observed confidence for high-risk actions:

```yaml
version: "1.0"
rules:
  - id: wire-transfer-requires-observed
    match: "wire_transfer"
    when: 'context.confidence_source != "observed"'
    decision: human_review
    reason: "High-risk actions require proxy-observed confidence"
```

### Rego

```rego
package lelu

import rego.v1

authz := {"allowed": false, "requires_human_review": true, "reason": "observed confidence required"} if {
    input.action == "wire_transfer"
    input.confidence_source != "observed"
}
```

### Cedar

```cedar
forbid (
    principal,
    action == Action::"wire_transfer",
    resource
) unless {
    context.confidence_source == "observed"
};
```

## Security Properties

- **Non-forgeable**: Receipts are authenticated with HMAC-SHA256 using `LELU_LLM_PROXY_SECRET` (or Ed25519 for provider-signed receipts) and verified using `crypto/subtle.ConstantTimeCompare`.
- **Fail-closed**: Forged, tampered, expired, future-dated, out-of-range, or unconfigured receipts are rejected with `400 Bad Request` rather than silently downgraded.
- **Anti-spoofing**: The proxy strips any upstream-supplied `X-Lelu-Observed-Confidence` header before inspecting the response body.
- **Server-authoritative source**: `confidence_source` is always computed by the engine and never read from the request body.
- **Short-lived**: Receipts expire after `DefaultReceiptTTL` (5 minutes by default).
