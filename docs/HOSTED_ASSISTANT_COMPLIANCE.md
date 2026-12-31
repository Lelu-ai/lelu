# Hosted assistant logs: `lelu-cli import`

Lelu can't sit in front of the calls made inside a hosted assistant such as
Claude or ChatGPT Enterprise. Their vendors do offer compliance APIs that
report the activity afterwards. `lelu-cli import` turns such an export into
Lelu audit events, and can replay its tool calls against a Lelu policy.

**This is observation and replay only.** Importing never blocks, delays or
changes a hosted assistant's call. Every imported event is marked
`source: "claude_compliance"` and `enforced: false`.

| Vendor | Import |
|---|---|
| [Claude](#claude-compliance-api) | Supported |
| [ChatGPT Enterprise](#chatgpt-enterprise-compliance-api) | Not yet: the record format could not be confirmed |

## Run it

Lelu does not call the vendor's API. Export the records with your own job, then
import the files. For one Claude chat:

```bash
curl -sS "https://api.anthropic.com/v1/compliance/apps/chats/$CHAT_ID/messages?tool_use_input_max_chars=-1" \
  -H "x-api-key: $ANTHROPIC_COMPLIANCE_ACCESS_KEY" \
  -H "anthropic-version: 2026-10-21" >> claude-export.jsonl

lelu-cli import --source claude --input claude-export.jsonl \
  --out claude-audit.jsonl --policy config/auth.yaml
```

Pass `tool_use_input_max_chars=-1`. By default the API cuts each tool input at
10,000 characters, and a call with a cut input can't be replayed.

The input can be chat messages responses, Activity Feed pages or single
activities, in one JSON document, in JSONL, or saved one after another. If any
record can't be read, or has no valid time, the command stops with exit status
2 and imports nothing.

| Flag | Meaning |
|---|---|
| `--source claude` | The export format. Required. |
| `--input <file\|->` | The export. `-` reads standard input. Required. |
| `--out <file\|->` | Write the events to a new file with mode `0600`. An existing file is never overwritten. Without `--policy` the default is standard output. |
| `--policy <path>` | Replay the tool calls against this policy: YAML, Rego or Cedar. |
| `--rego-query <q>` | Query for Rego policies. Default `data.lelu.authz`. |
| `--actor <name>` | Evaluate every call as this agent. See [Which agent](#which-agent-the-calls-are-evaluated-as). |
| `--tenant <id>` | `tenant_id` for records that name no organization. |
| `--fail-on-violation` | Exit 1 if a call would have been denied or sent to review, or could not be evaluated. |
| `--json` | Print the replay report as JSON. |

## Replay

The report lists each tool call the policy would have denied or sent to human
review. Tool calls are the only records evaluated: activities are imported and
counted as skipped, and a chat with no tool call adds no event.

A call is reported as **not evaluable** when the export doesn't hold its
arguments in full (`truncated: true`, missing, or not a JSON object). A rule on
arguments could have denied it, so it is never reported as allowed.

Only the policy runs. The prompt-injection screen, the risk model and the
confidence gate do not. The export has no confidence signal, so calls are
evaluated with a confidence of 1 that did not come from a provider signal. It
has no verified user either, so a policy with `user_permissions` applies its
`absent_user` setting.

### Which agent the calls are evaluated as

An imported event's `actor` is the vendor's user ID. A policy's `agent_scopes`
name agents, so a call that no top-level rule matches is denied with `unknown
agent scope`. To see what the policy would say for one of your agents, add that
agent's scope name with `--actor`:

```bash
lelu-cli import --source claude --input claude-export.jsonl \
  --policy config/auth.yaml --actor hosted_assistant
```

`--actor` changes the replay only. The events written keep the user ID.

### Why not `policy replay`

`lelu-cli policy replay` reads an audit log, which does not hold call
arguments, and it skips imported events. Replay an export with
`import --policy`, which still has the arguments.

## Imported events

| Event field | Tool call | Activity |
|---|---|---|
| `source`, `enforced`, `decision` | `claude_compliance`, `false`, `observed` | same |
| `tenant_id` | `organization_uuid`, or the deprecated `organization_id`, or `--tenant` | same |
| `trace_id` | `tool_use.id` | activity `id` |
| `timestamp` | the message's `created_at` | `created_at` |
| `actor` | `user.id`, or `unknown_user` when the API returns no user | the actor's ID (`user_id`, `api_key_id`, `admin_api_key_id`, `directory_id` or `service`), or its `type` |
| `action` | `tool_use.name` | activity `type` |
| `resource` | `chat_id`, `message_id`, `project_id`, `model`, `user_email`, `connector` (`integration_name`), `mcp_server_url` | every other string, number and boolean in the record; the actor's are prefixed with `actor_` |

A policy condition can read the tool call's `resource` fields above, and its
arguments as `args`. Message text, tool results and argument values are never
written to the events, in any payload mode. `hash` mode adds the call's
`payload_hash` and argument names.

`LELU_AUDIT_PAYLOAD_MODE` and `LELU_AUDIT_REDACT_KEYS` apply as they do in the
engine ([AUDIT_RECEIPTS.md](AUDIT_RECEIPTS.md#payload-privacy)), to both the
events and the replay report. The default, `full`, keeps email and IP
addresses. `redact` removes email addresses but not IP addresses; add
`*ip_address*` to your key list to remove those too. `hash` keeps no
`resource` values.

### Keeping them apart from Lelu's decisions

- **Audit log.** The events are **not signed**, so `lelu-cli audit verify` fails
  on them. Keep them in their own file; don't append them to an engine's log,
  which would break its chain.
- **Dashboard.** The import writes a file and sends nothing to the dashboard, so
  the dashboard shows only decisions Lelu made.
- **SIEM.** If you ship the file yourself, filter on `source` or `enforced`. The
  engine's OCSF encoder maps any event with `enforced: false` to `Logged`,
  never `Allowed` or `Blocked` ([SIEM_EXPORT.md](SIEM_EXPORT.md)).
- **Evidence.** `lelu-cli audit evidence` gives them the kind `imported` and
  leaves them out of its decision counts.

## Claude Compliance API

Checked on 2026-12-31 against the
[overview](https://platform.claude.com/docs/en/manage-claude/compliance-api),
the [Activity Feed guide](https://platform.claude.com/docs/en/manage-claude/compliance-activity-feed)
and the [chat messages reference](https://platform.claude.com/docs/en/api/compliance/apps/chats/messages/list).

- **What it exposes.** `GET /v1/compliance/activities` lists activities such as
  `claude_chat_created`, each with an actor.
  `GET /v1/compliance/apps/chats/{claude_chat_id}/messages` returns a chat's
  user, messages, files and artifacts. Its `tool_use` blocks carry the tool
  name, the input as a JSON string, and the connector (`integration_name`,
  `mcp_server_url`). We found no activity type for a single tool call, so
  replay needs the chat messages.
- **Authentication.** A Compliance Access Key or an Admin API key, in
  `x-api-key`, with an `anthropic-version` header. The Activity Feed needs the
  `read:compliance_activities` scope. The chat messages page shows the key in
  `Authorization: Bearer` in its example and lists `x-api-key` as a parameter;
  we have not tested either against a live organization.
- **Rate limit.** 600 requests per minute for each parent organization, shared
  by all `/v1/compliance/*` endpoints.
- **Paging.** Follow `last_id` with `after_id` until `has_more` is `false`. An
  Activity Feed page holds 100 records by default and 5,000 at most. Chat
  messages come in one response unless you set `limit`.
- **History.** Activities can usually be queried within a minute and are kept
  for 6 years. Recording starts when the API is first enabled; earlier activity
  is not added.

## ChatGPT Enterprise Compliance API

Checked on 2026-12-31 against OpenAI's
[help article](https://help.openai.com/en/articles/9261474-compliance-apis-for-enterprise-customers)
and an archived
[cookbook recipe](https://developers.openai.com/cookbook/examples/chatgpt/compliance_api/logs_platform)
from December 2025.

- **What it exposes.** A Compliance Logs Platform with append-only log events,
  and a Stateful Compliance API that returns the state at the time of the
  request. The old stateful conversation route was removed on June 5, 2026;
  conversation messages now come from the logs platform.
- **Authentication.** A workspace-scoped Admin key made by a workspace owner or
  admin. Only an owner can grant the Conversation messages permission. The
  recipe sends the key as `Authorization: Bearer`.
- **Access.** The recipe lists log files with
  `GET https://api.chatgpt.com/v1/compliance/workspaces/{id}/logs`, passing
  `event_type`, `limit` and `after`, and downloads each one from
  `/logs/{log_id}`.
- **History.** The logs platform keeps data for 30 days, so an importer needs a
  job that downloads it continuously.
- **Rate limit.** Not stated on either page.

**Why there is no importer yet.** The help article points to the Admin API
reference for the event formats, and that page was not publicly readable (HTTP
403). We won't guess how a conversation message or a tool call is laid out: a
wrong guess would report calls as absent or allowed. If you have access, a
sample record with fake values on
[#478](https://github.com/Lelu-ai/lelu/issues/478) is enough to add it.
