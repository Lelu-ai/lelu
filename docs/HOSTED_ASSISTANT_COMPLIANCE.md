# Importing Hosted Assistant Compliance Logs (Claude & ChatGPT Enterprise)

> **Observation and replay only:** Compliance API imports are strictly **post-hoc observation and policy replay**. They **never** intercept, delay, or block calls made inside hosted assistants (Claude Enterprise or ChatGPT Enterprise). Every imported record is tagged with `source: "<vendor>"` and `enforced: false` so it is never confused with inline-enforced Lelu authorization decisions in the audit log, dashboard, or SIEM export.

Organizations running hosted enterprise assistants alongside self-hosted agents often want a single audit trail and a way to evaluate hosted assistant tool/connector usage against their Lelu policies. `lelu-cli import` converts compliance exports from **Claude Enterprise** and **ChatGPT Enterprise** into Lelu `audit.Event` JSONL records, applies `LELU_AUDIT_PAYLOAD_MODE`, and optionally replays them against your Lelu YAML, Cedar, or Rego policy to highlight calls that would have been `denied` or routed to `human_review`.

---

## 1. Claude Enterprise Compliance API (`claude_compliance`)

**Scope:** Observation and replay only — this API returns historical activity after the fact and cannot block or modify Claude Enterprise tool calls.

### What It Exposes

- **Conversations & messages:** Chat metadata (`conversation_id`, `created_at`, `model`), message turns, and content blocks.
- **Tool, MCP, and connector calls:** `tool_use` and `mcp_tool_use` content blocks (tool/connector name, structured `input` arguments, call ID) and integration activity records.
- **Files & artifacts:** Uploaded or generated file references (`file_id`, `file_name`).
- **Users & organization:** Organization ID (`organization_id`), user UUID (`user.id` / `account.uuid`), and email (`user.email` / `account.email_address`).

### Authentication Model

- **Credential:** Organization-scoped Compliance API key provisioned by a Claude Enterprise Primary Owner / Owner.
- **Headers:** `x-api-key: <compliance_api_key>` and `anthropic-version: <version>`.
- **Least privilege:** Store the Compliance API key in a dedicated secret manager; it has read access to enterprise conversation and tool-call logs and should never be shared with agent runtime credentials.

### Pagination & Rate Limits

- **Pagination:** Cursor-based pagination using `limit` and `page` / `after_id` / `next_page` with `has_more` indicating additional pages.
- **Rate limits:** Subject to Anthropic organization API rate limits. Collectors should honor HTTP `429 Too Many Requests` and the `Retry-After` response header with exponential backoff.

### Export Mapping to Lelu `audit.Event`

| Claude Compliance Field | Lelu `audit.Event` Field | Notes |
|---|---|---|
| *(constant)* | `source` | `"claude_compliance"` |
| *(constant)* | `enforced` | `false` (explicitly non-enforced) |
| *(constant)* | `decision` | `"observed"` |
| `organization_id` / `org_id` | `tenant_id` | Falls back to `--tenant` |
| `tool_use.id` / `id` / `message_id` / `conversation_id` | `trace_id` | Generated UUID if absent |
| `timestamp` / `created_at` / `updated_at` | `timestamp` | RFC 3339 or Unix epoch |
| `actor` / `actor_id` / `agent` / `user.id` / `account.uuid` | `actor` | Defaults to `"claude_assistant"` |
| `tool_use.name` / `tool_name` / `action` / `type` | `action` | Tool or connector operation name |
| `conversation_id`, `message_id`, `connector`, `model`, `file_id`, `file_name`, `user_id`, `user_email`, scalar `tool_input` fields | `resource` | Scrubbed/redacted/hashed per `LELU_AUDIT_PAYLOAD_MODE` |
| `tool_use.input` / `tool_input` / `input` | *(replay input + payload hash)* | Never written raw to JSONL; used for `when:` replay and `payload_hash` |

---

## 2. ChatGPT Enterprise Compliance API (`chatgpt_enterprise`)

**Scope:** Observation and replay only — this API exports completed workspace activity and cannot block or modify ChatGPT Enterprise tool or connector calls.

### What It Exposes

- **Conversations & messages:** Workspace conversations (`id`, `workspace_id`, `created_at`), message lists (`messages.data[]`), and model metadata.
- **Custom GPTs, connectors, and tool calls:** Assistant `tool_calls[]` (`function.name`, JSON-encoded `function.arguments`), Custom GPT identifiers (`gpt_id`, `gpt_name`), and connector actions.
- **Files:** Uploaded and generated file metadata (`file_id`, `file_name`).
- **Users:** Workspace user IDs (`user_id`) and emails (`user_email`).

### Authentication Model

- **Credential:** Enterprise Workspace Compliance API bearer token provisioned by OpenAI / Workspace Admin.
- **Header:** `Authorization: Bearer <compliance_api_key>` scoped to `https://api.chatgpt.com/v1/compliance/workspaces/{workspace_id}/...`.
- **Least privilege:** Keep the compliance token isolated to your export/collector job; do not expose it to agent workloads.

### Pagination & Rate Limits

- **Pagination:** Cursor-based pagination with `after`, `limit`, `last_id`, `has_more`, and time-window filtering (`since_timestamp`).
- **Rate limits:** Subject to OpenAI Compliance API rate limits. Collectors should handle HTTP `429 Too Many Requests` using `Retry-After` and bounded retries.

### Export Mapping to Lelu `audit.Event`

| ChatGPT Enterprise Field | Lelu `audit.Event` Field | Notes |
|---|---|---|
| *(constant)* | `source` | `"chatgpt_enterprise"` |
| *(constant)* | `enforced` | `false` (explicitly non-enforced) |
| *(constant)* | `decision` | `"observed"` |
| `workspace_id` / `organization_id` | `tenant_id` | Falls back to `--tenant` |
| `tool_call.id` / `id` / `conversation_id` | `trace_id` | Generated UUID if absent |
| `created_at` / `timestamp` | `timestamp` | Unix epoch (seconds or ms) or RFC 3339 |
| `actor` / `gpt_id` / `gpt_name` / `assistant_id` / `user_id` | `actor` | Defaults to `"chatgpt_assistant"` |
| `function.name` / `tool_name` / `action` / `type` | `action` | Tool, Custom GPT action, or connector call |
| `conversation_id`, `message_id`, `gpt_id`, `connector`, `model`, `file_id`, `file_name`, `user_id`, `user_email`, scalar `arguments` fields | `resource` | Scrubbed/redacted/hashed per `LELU_AUDIT_PAYLOAD_MODE` |
| `function.arguments` / `arguments` | *(replay input + payload hash)* | Parsed from JSON string or object; never written raw to JSONL |

---

## 3. CLI Usage (`lelu-cli import`)

`lelu-cli import` accepts vendor JSON envelopes (`{"data": [...]}`), JSON arrays, single JSON objects, or JSONL (newline-delimited JSON).

### Import to Lelu Audit JSONL

```bash
# Import a Claude Enterprise compliance export with payload redaction
LELU_AUDIT_PAYLOAD_MODE=redact \
  lelu-cli import --source claude --input claude-export.json --out audit-claude.jsonl

# Import a ChatGPT Enterprise compliance export with payload hashing
LELU_AUDIT_PAYLOAD_MODE=hash \
  lelu-cli import --source chatgpt --input chatgpt-export.jsonl --out audit-chatgpt.jsonl
```

### Import and Replay Against a Lelu Policy

Evaluate historical hosted-assistant tool calls against your current Lelu policy to see which calls would have been **denied** or sent to **human_review**:

```bash
LELU_AUDIT_PAYLOAD_MODE=redact \
  lelu-cli import \
    --source chatgpt \
    --input chatgpt-export.jsonl \
    --out audit-chatgpt.jsonl \
    --policy config/auth.yaml \
    --replay
```

Add `--json` for machine-readable output or `--fail-on-violation` to exit with status `1` in CI when any imported call violates the policy.

---

## 4. Payload Privacy (`LELU_AUDIT_PAYLOAD_MODE`)

`lelu-cli import` uses the exact same `audit.PayloadPolicy` as the Lelu engine:

- `full` (default): keeps scalar resource attributes; raw `args` are never serialized to JSONL.
- `redact`: replaces values under sensitive keys (`*password*`, `*secret*`, `*token*`, `*key*`, `*email*`, etc., configurable via `LELU_AUDIT_REDACT_KEYS`) with `[redacted]` and scrubs secret shapes (API keys, bearer tokens, AWS keys, PEM keys, emails) from all remaining fields and replay reasons.
- `hash`: drops `resource` values completely and records only `payload_hash` (SHA-256 of canonical `(args, resource)`) and sorted `payload_keys`.

---

## 5. Audit Integrity & SIEM Separation

Imported compliance events are structurally separated from inline-enforced Lelu decisions everywhere in the pipeline:

- **Audit JSONL & Signed Receipts:** `source` and `enforced` are optional (`omitempty`) fields on `audit.Event` and `receiptCore`. Existing enforced events omit both fields, preserving 100% backward compatibility with existing logs and receipt signatures. When an imported event is signed by an audit writer, `source` and `enforced: false` are covered by the RS256 signature—attempting to flip `enforced` to `true` or remove it breaks chain verification.
- **SIEM Export (OCSF & OTLP):**
  - **OCSF:** Any event with `enforced: false` is mapped to `action_id: 99 ("Other")` and `disposition_id: 17 ("Logged")` (never `Allowed` or `Blocked`), with `unmapped.lelu.source` and `unmapped.lelu.enforced: false`.
  - **OTLP:** Exports `lelu.source` and `lelu.enforced: false` log attributes.
