# Approvals: grants, quorums, escalation and execution receipts

A `human_review` decision pauses an action until a person resolves it. This
page covers what you can do beyond a single approve or deny.

All of it is strongest with reviewer credentials. Set `LELU_REVIEWER_KEYS`
(`name:secret`, comma separated, each secret at least 16 characters) and send
the secret in `X-Lelu-Reviewer-Key` when you approve or deny. Standing grants
and multi-reviewer approval refuse to work without it.

## The lifecycle of a review

```
proposed ──► approved ──► redeemed ──► executed
   │            │
   └─► denied   └─► expired (no decision within 7 days)
```

1. **Proposed.** `POST /v1/agent/authorize` returns `human_review` and a
   `review_id`. The engine stores a fingerprint of the call (actor, action,
   resource, args, acting_for, scope).
2. **Approved.** A reviewer calls `POST /v1/queue/{id}/approve`.
3. **Redeemed.** The agent calls `POST /v1/queue/{id}/redeem` with the exact
   call it is about to run. It must match the fingerprint, and an approval can
   be redeemed once, within 15 minutes.
4. **Executed.** The agent reports what happened with
   `POST /v1/queue/{id}/executed`.

Each step is written to the signed audit log. The `human_review` decision, the
verdict, the redemption and the execution all carry the `review_id`, and the
verdict also carries the `payload_fingerprint` of the call it was about.

The item's `status` holds only the reviewer's side: `pending`, `approved`,
`denied` or `expired`. It stays `approved` after the call is redeemed and run.
`execution` on the item shows that the agent reported a result, and so does
`redeemed_at` for the redemption, except when the queue is in Redis, which
doesn't show it on the item.

## Queue limits

- **Repeats share one review.** While a review is pending, an identical
  request gets the same `review_id` instead of a new queue item. Identical
  means same account, actor and fingerprint, and the same approval terms
  (agent credential, verified actor, `approvals_required`, grant
  eligibility). Once the review is approved, denied or expired, the next
  request opens a new one. Callers that share a review share its single
  redemption: the first redeem runs, later ones get `approval has already
  been redeemed` and must ask again.
- **Pending reviews are capped per actor.** An actor may have
  `LELU_QUEUE_MAX_PENDING_PER_ACTOR` reviews (default `100`, `0` for no
  limit) pending in one account. Past that, a request that would need a new
  review is denied, with a reason naming the limit, and the denial is
  audited like any other. A repeat of a review already pending still gets
  its `review_id`.

- **And per credential.** An unverified actor is only a name the caller sent,
  so the reviews of all the unverified actors using one agent key are also
  capped together, at `LELU_QUEUE_MAX_PENDING_PER_CREDENTIAL` (default `500`,
  or the per-actor limit if that is higher; `0` for no limit, which is also
  the default when the per-actor limit is `0`). Callers without a named agent
  key are counted per account. Actors verified by a token or key
  (`LELU_REQUIRE_VERIFIED_ACTOR=true`) are not counted here. Raise it if many
  agents share one key.

## What a reviewer sees

A reviewer key lists every pending review, whatever its `tenant_id`, because
it can approve any of them. Add `?tenant_id=acme` to `GET /v1/queue/pending`
to list one tenant's; `default` also matches reviews with no tenant.

`GET /v1/queue/pending` and `GET /v1/queue/{id}` return the call the
approval is for: `actor`, `action`, `resource`, `acting_for`, `reason`, and
the call's `args` and `scope`. The `payload_fingerprint` is a hash of exactly
those fields (plus `tenant_id`, and `mcp_tool` for a call made through a
pinned MCP tool), so what you see is what an approval binds: the agent can
only redeem the approval with that call. Two calls that differ only in
arguments, such as an email to one customer and an email to the whole
customer list, are two items with different `args` and different
fingerprints.

Numbers in `args` keep every digit they were sent with. If `args` holds a
number a double can't carry, such as an integer above 2^53, the item also has
`args_exact`: the same arguments as JSON text. Show that text to a reviewer,
because JavaScript's `JSON.parse` rounds the number in `args`.

```json
{
  "id": "4f1c…",
  "actor": "mailer",
  "action": "send_customer_email",
  "resource": {"campaign": "renewals"},
  "acting_for": "user_7",
  "scope": "outbound",
  "args": {"to": "pat@example.com", "subject": "Your renewal"},
  "payload_fingerprint": "9b2e…",
  "status": "pending"
}
```

### Why the call was held

The item's `why` says which checks asked for the review and what the decision
was based on, so a reviewer can tell a policy rule from a low confidence
score, a risky action or a tainted session:

```json
"why": {
  "checks": [
    {"check": "policy", "outcome": "review", "reason": "reports go out only after a person checks them"},
    {"check": "session_taint", "outcome": "review", "reason": "egress after a sensitive read in this session"}
  ],
  "confidence": 0.94,
  "provider_signal_present": false,
  "confidence_source": "self_reported",
  "risk_score": 0.31,
  "risk_criticality": 0.6
}
```

`checks` lists every layer that returned something stricter than allow:
`confidence`, `policy`, `risk`, `mcp_tool`, `session_taint`, `injection`, or
`missing_signal` when the call sent no confidence (then `confidence_missing`
is `true`). Each `outcome` is what that check alone asked for; the item exists
because the strictest of them, after standing grants, was a review.
`provider_signal_present` is `false` when the agent reported its confidence
itself or sent a consistency signal; `confidence_source` says which:
`logprobs`, `consistency` (lower assurance, see
[CONFIDENCE_AUDITOR.md](CONFIDENCE_AUDITOR.md)), `self_reported` or `none`. A reason is engine text but can quote the call, so render it as
untrusted. Items enqueued before this field existed, and tool-definition
reviews, have no `why`.

Two things can change the view, never the binding:

- **Large arguments.** If the args are more than 64 KiB of JSON, the item
  stores a preview: still valid JSON, with long strings cut, long arrays and
  objects shortened, and each cut marked `[truncated …]`.
  `args_truncated` is `true` and `args_bytes` is the size of the full args.
  The fingerprint still covers the full args, so the item can be approved,
  but you are approving something you have only partly seen. Every rendering
  says so; ask the agent's owner for the full payload if the cut part
  matters.
- **Payload privacy.** With `LELU_AUDIT_PAYLOAD_MODE=redact` or `hash`, the
  item's `args` are redacted before they are stored: values under keys on
  `LELU_AUDIT_REDACT_KEYS` become `"[redacted]"`, and secret shapes (bearer
  tokens, API keys, AWS key IDs, private keys, email addresses) become
  `"[redacted:…]"`, with `args_redacted: true`. Everything else stays visible.
  Once the item is approved, denied or expires, `args` are dropped
  (`args_cleared: true`); the audit log keeps the call in its own mode. In
  `full` mode the item keeps the args as sent. Note that a redacted value
  looks the same on two items, so in these modes two calls that differ only
  in a redacted value (two email addresses, for example) are not told apart
  by their `args`; only by their fingerprints.

Items enqueued before args were stored have no `args` field. A tool-definition
review (MCP drift or typosquatting) has no call args; its `mcp_tool` names
the definition being approved.

### In Slack, Teams and PagerDuty

| Variable | Meaning |
|---|---|
| `INCIDENT_WEBHOOK_URL` | Where events are posted. For PagerDuty use `https://events.pagerduty.com/v2/enqueue` |
| `INCIDENT_WEBHOOK_SLACK_MODE=true` | Post Slack messages |
| `INCIDENT_WEBHOOK_TEAMS_MODE=true` | Post Teams Adaptive Cards |
| `INCIDENT_WEBHOOK_PAGERDUTY_MODE=true` | Post PagerDuty Events v2; needs `PAGERDUTY_ROUTING_KEY` |
| `INCIDENT_WEBHOOK_EVENTS` | Comma-separated event types to send, for example `authorization.review_required,review.escalated`. Unset sends all of them, including one per denied call |
| `LELU_DASHBOARD_URL` | Base URL of a self-hosted dashboard with the [review queue page](#in-the-dashboard-self-hosted) on. Review messages then get an "Open review" link to it |

Turn on one format at most; with none, events are posted as plain JSON. The
engine logs a warning at startup for a setting it would otherwise ignore, such
as two formats at once or PagerDuty without a routing key.

A post that gets no answer, a 429 or a 5xx is tried up to three times within
the few seconds the engine gives each event, so a receiver that answers too
late can get an event twice. After that the event is logged as failed and
dropped.

In PagerDuty, all events about one review share an incident: an escalation
re-triggers it, and approving or denying the review resolves it. A review that
expires with no decision leaves its incident open.

The `authorization.review_required` and `review.escalated` incident events
carry `review_id`, `scope` and `args` (`args_truncated` when the stored copy
is a preview). Slack, Teams and PagerDuty messages show the args as compact
JSON, cut to 1,500 characters with a note pointing at the full item
(`GET /v1/queue/{id}`) when cut. In `hash` mode the args are left out of the message and `args_note`
says to open the item; in `redact` mode they are redacted as above.

Everything in these messages that the agent controls (actor, action, scope,
reason, args) is treated as untrusted. It is escaped for the target format,
so it can't add Slack mentions, links or a fake code block, and characters a
reader would not see are written out as `[U+XXXX]`: zero-width characters,
bidi controls such as U+202E, Unicode tag characters (U+E0000–U+E007F) and
other format or control characters. An address shown as
`pat@example.com[U+200B]…` is not `pat@example.com`.

#### Approving from Slack

By default a Slack review message has no Approve and Deny buttons, only an
"Open review" link when `LELU_DASHBOARD_URL` is set. With a Slack app it gets
buttons that decide the review where it was posted:

1. Create a Slack app. Under **Interactivity & Shortcuts**, turn
   interactivity on and set the Request URL to
   `https://<your engine>/integrations/slack/interactions`. The engine must be
   reachable from Slack.
2. Under **Incoming Webhooks**, add a webhook for the review channel and set
   it as `INCIDENT_WEBHOOK_URL`, with `INCIDENT_WEBHOOK_SLACK_MODE=true`.
3. Set `LELU_SLACK_SIGNING_SECRET` to the app's signing secret (**Basic
   Information**). This turns the buttons on.
4. Map Slack users to reviewers: `LELU_SLACK_REVIEWERS=U012ABC=alice,U034DEF=bob`,
   where each name is a reviewer in `LELU_REVIEWER_KEYS` or
   `LELU_REVIEWER_KEY_HASHES`. Find a user's ID in their Slack profile under
   **Copy member ID**.
5. Optionally set `LELU_SLACK_TEAM_ID` so clicks from any other workspace are
   refused.

What happens on a click:

- The engine checks Slack's request signature and refuses requests older than
  five minutes, so a click can't be forged or replayed.
  `/integrations/slack/interactions` needs no Lelu key, and answers 404 when
  `LELU_SLACK_SIGNING_SECRET` is unset.
- The click counts as the mapped reviewer's decision, exactly as if that
  reviewer had called `POST /v1/queue/{id}/approve` or `deny` with their key:
  the audit log, quorum (`approvals_required`) and reputation all apply. The
  note records the Slack user ID.
- A Slack user who isn't mapped, or is in another workspace, gets a message
  only they can see, and nothing is decided.
- Each button asks for confirmation. Once the review is decided, the buttons
  are replaced with who decided it and when. A quorum vote keeps them for the
  next reviewer.
- Slack approves with scope `once`; use the API to create a standing grant.
- The engine only posts message updates to `hooks.slack.com`.

#### Approving from Microsoft Teams

A card posted through a Teams incoming webhook or Workflow can't call back
into the engine, so by default a Teams review card has only the "Open review"
link. With a Bot Framework bot, review cards are posted by the bot and carry
Approve and Deny buttons (`Action.Execute`) that decide the review in Teams.

Set up the bot in Azure:

1. In the Azure portal, create an **Azure Bot** resource. Choose
   **Single Tenant** and let it create a new Microsoft App ID. Note the
   **Microsoft App ID** and your **tenant ID** (Microsoft Entra ID,
   **Overview**).
2. In the bot's **Configuration**, set the **Messaging endpoint** to
   `https://<your engine>/integrations/teams/messages`. The engine must be
   reachable from the Bot Framework over HTTPS.
3. Under **Manage Password** (the app registration's **Certificates &
   secrets**), create a client secret. This is `LELU_TEAMS_APP_PASSWORD`.
4. Under **Channels**, add the **Microsoft Teams** channel.
5. Make a Teams app for the bot: in the Teams Developer Portal, create an app,
   add a **Bot** feature with the App ID above and the **Team** scope, then
   install it into the team whose channel should get review cards (or upload
   the app package through Teams admin).
6. In that channel, mention the bot once (`@Lelu hi`). The engine logs
   `teams approvals: activity from conversation "19:...@thread.tacv2"`: that
   is the channel's conversation ID. The same line gives the tenant ID.

Then configure the engine:

| Variable | Value |
|----------|-------|
| `LELU_TEAMS_APP_ID` | The Microsoft App ID. Turns on `/integrations/teams/messages`. |
| `LELU_TEAMS_APP_PASSWORD` | The client secret, used to get a Bot Connector token from `login.microsoftonline.com` (client credentials). A secret. |
| `LELU_TEAMS_TENANT_ID` | Your tenant ID. Clicks from any other tenant are refused, and the bot's token comes from this tenant. Unset only for a (legacy) multi-tenant bot, which gets its token from `botframework.com` and accepts any tenant. |
| `LELU_TEAMS_REVIEWERS` | `ENTRA_OBJECT_ID=reviewer_name,...`. Each name is a reviewer in `LELU_REVIEWER_KEYS` or `LELU_REVIEWER_KEY_HASHES`. Find a user's object ID in the Entra admin center under **Users** → the user → **Object ID**. |
| `LELU_TEAMS_CONVERSATION_ID` | The channel's conversation ID from step 6. With this and the password set, review cards go through the bot. |
| `LELU_TEAMS_SERVICE_URL` | Optional. The Bot Connector URL to send to until the channel has been heard from; default `https://smba.trafficmanager.net/teams/`. The engine then uses the `serviceUrl` of verified activities from that channel. |

When the bot sends cards, it replaces a Teams webhook
(`INCIDENT_WEBHOOK_TEAMS_MODE`), which would post every card a second time
without buttons. A webhook in another format (Slack, PagerDuty, JSON) keeps
working alongside the bot. `INCIDENT_WEBHOOK_EVENTS` applies to the bot too.
Without `LELU_TEAMS_APP_ID` nothing changes: the webhook works as before.

What happens on a click:

- Every call to `/integrations/teams/messages` must carry a Bot Framework JWT,
  and the engine checks it the way the Bot Framework SDKs do: signed (RS256)
  by a key from Microsoft's OpenID metadata
  (`https://login.botframework.com/v1/.well-known/openidconfiguration`, keys
  cached for a day and refetched, at most every five minutes, when a token
  names an unknown key), issuer `https://api.botframework.com`, audience the
  App ID, not expired (five minutes of clock skew), its `serviceurl` claim
  equal to the activity's `serviceUrl`, and the key endorsed for `msteams`.
  Anything else gets 401 and is not looked at. The route needs no Lelu key,
  and answers 404 when `LELU_TEAMS_APP_ID` is unset.
- The click counts as the mapped reviewer's decision, exactly as if that
  reviewer had called `POST /v1/queue/{id}/approve` or `deny` with their key:
  the audit log, quorum (`approvals_required`) and reputation all apply. The
  note records the user's Entra object ID.
- A Teams user who isn't mapped, or is in another tenant, gets a message only
  they see, and nothing is decided.
- The card is refreshed to say who decided and when, and the buttons are
  removed. A quorum vote keeps them for the next reviewer. The refreshed card
  follows `LELU_AUDIT_PAYLOAD_MODE` like the original.
- Teams buttons have no confirmation step, unlike Slack's.
- Teams approves with scope `once`; use the API to create a standing grant.
- The bot's access token is only ever sent to an `https` service URL: the
  configured one, or one from an activity whose token validated.
- A review decided elsewhere (API, dashboard, Slack) doesn't update the Teams
  card; a click on it then says the review was already resolved.

### In the dashboard (self-hosted)

A self-hosted dashboard can show the queue at `/reviews`: each pending call,
why it was held (`why`), its deadline (`due_at`, and "Overdue" once
`sla_breached`), and its arguments, with Approve once and Deny buttons. It is
off by default:

| Variable | Meaning |
|---|---|
| `LELU_DASHBOARD_REVIEW_QUEUE=on` | Turns the page and its API (`/api/reviews`) on. Only dashboard admins (`ADMIN_EMAILS`, or the SSO admin role) can open it; everyone else gets a 404 |
| `LELU_API_KEY` | The engine's static admin key, which the dashboard already uses. It lists every tenant's reviews, which is why the page is admin-only |
| `LELU_DASHBOARD_REVIEWER_KEY` | A reviewer key from the engine's `LELU_REVIEWER_KEYS`. Approvals and denials are sent with it, so the engine records that reviewer as the resolver; the note says which admin clicked. Without it the page is read-only |

Keep it off on a multi-tenant deployment: the page shows every tenant's
queue to the dashboard's admins. A multi-tenant dashboard uses the hosted
mode below instead.

Everything the agent controls is shown as text, never markup, and characters
a reader wouldn't see (zero-width, bidi controls, Unicode tags) are written
out as `[U+XXXX]`, with a warning on the item, as in the chat messages above.
Long arguments are collapsed. The dashboard approves with scope `once` only;
use the API to create a standing grant.

### On the hosted cloud

The hosted cloud (lelu-ai.com) serves `/v1/queue/pending`, `/v1/queue/{id}`,
`/wait`, `/approve`, `/deny`, `/redeem` and `/executed` with the same request
and response bodies as the engine, so the SDKs' `waitAndRedeem`,
`wait_and_redeem`, `WaitAndRedeem`, `approveQueueItem` and the rest work
against it unchanged. The queue is still the engine's: the cloud forwards to
the engine its authorize calls go to (`platform/ui/lib/hosted-review-queue.ts`).
What the cloud adds:

- **One account's reviews only.** Every item carries the `tenant_id` the
  cloud set from the API key at authorize time. Each route loads the item
  first and answers 404, as for a missing one, when it belongs to another
  account; the pending list is filtered by tenant and checked again.
- **A person decides.** `/approve` and `/deny` take a *reviewer key*
  (`lelu_rk_…`, created on the dashboard's Reviews page, sent as
  `X-Lelu-Reviewer-Key` or alone as Bearer) or a signed-in dashboard session.
  The account's API keys can list, read, wait on, redeem and report, never
  resolve, so an agent can't approve its own call.
- **Who decided is recorded** in the response's `resolved_by`, in
  `resolution_note` (the cloud appends `[hosted reviewer: <name> (<how>,
  account <id>)]`), in `lelu_review_decisions`, and as `review:approve`,
  `review:deny` and `review:redeem` events in the account's signed audit log
  (mode `review`; not counted as authorize calls). The engine itself names
  the cloud's reviewer credential as the resolver.
- **Redeem is bound to the call.** The redeem body is shaped exactly like an
  authorize call (actor, `tenant_id` and `acting_for` come from the key, never
  the body), so the engine's fingerprint check and single redemption apply.

Not on the hosted cloud yet: standing grants (`scope` other than `once`,
`/v1/grants` answers 501), rules needing several reviewers, and Slack or
Teams buttons (they are configured per engine, not per account).

Operator setup: add a reviewer to the engine, `LELU_REVIEWER_KEYS=lelu-cloud:<secret>`,
and give the cloud the same secret as `LELU_HOSTED_REVIEWER_KEY`. Without it
every `/v1/queue/...` route answers 501 as before. The engine keeps the queue
in memory unless `REDIS_ADDR` (or SQLite) is set, so reviews pending during
an engine restart are lost; their redeem then fails closed.

## Standing grants: approve once, for a while

Approving every call one by one doesn't scale. When you approve, you can also
create a standing grant:

```bash
curl -X POST "$LELU/v1/queue/$REVIEW_ID/approve" \
  -H "Authorization: Bearer $API_KEY" \
  -H "X-Lelu-Reviewer-Key: $REVIEWER_SECRET" \
  -H "Content-Type: application/json" \
  -d '{"note": "fine for this afternoon", "scope": "action", "ttl_seconds": 3600}'
```

| `scope` | What it covers |
|---|---|
| `once` (default) | This call only. No grant |
| `same_call` | Later calls with the same fingerprint: same actor, action, resource, args, acting_for and scope |
| `action` | Later calls by the same actor to the same action, with any arguments |

While a grant is active, a call it covers that would otherwise come back
`human_review` comes back allowed, with the reason
`standing grant <id> by <reviewer> …`. That decision is in the audit log like
any other, and so is the grant's creation and revocation.

Rules:

- A grant only replaces a review. It never turns a deny, a read-only
  downgrade or a compute redirect into an allow.
- `ttl_seconds` is required and capped by `LELU_MAX_GRANT_TTL` (default `24h`).
- Creating a grant — and approving any review, including `scope: once` —
  requires an authenticated reviewer (`LELU_REVIEWER_KEYS`, minimum 16-character
  secrets; shorter entries fail startup). Engines with only `API_KEY` refuse
  approvals with `403`.
- A grant made for a token-verified agent (`X-Lelu-Agent-Token`) only covers
  calls that present the token too. A grant for an unverified actor name covers
  any caller that sends that name, just as the policy does.
- Grants never change the policy file.

**Reviews a grant can't cover.** Some reviews exist because something looks
wrong with this call, not because the action needs a person in general. A
grant can't be created from these reviews, and an existing grant doesn't
apply to them:

- an MCP tool check flagged the call: the tool's definition drifted from its
  pin, the server name looks like a typosquat, the tool is annotated
  destructive, or its description contains injected instructions
- the actor is in a denial spike (behavioural anomaly)
- the matched rule needs more than one reviewer (`approvals_required` > 1)

Prompt injection in the request is already a deny, so it never reaches review.

Manage grants:

```bash
curl "$LELU/v1/grants?active=true" -H "Authorization: Bearer $API_KEY"
curl -X DELETE "$LELU/v1/grants/$GRANT_ID" -H "Authorization: Bearer $API_KEY"
```

Revoking only narrows what an agent can do, so any key for the account can
revoke.

## Several reviewers: `approvals_required`

A rule can ask for more than one reviewer:

```yaml
rules:
  - id: large-wires
    match: "wire_*"
    decision: human_review
    approvals_required: 2
    reason: Wires need two people
```

- The item is approved only when that many **different** reviewers have
  approved. Each approval is recorded on the item (`approvals`) and in the audit
  log. Until then, approve answers `"status": "pending"` and redeem refuses.
- The same reviewer approving twice gets `409`.
- One deny from anyone denies the item.
- Without `LELU_REVIEWER_KEYS`, no review (single or multi-reviewer) can be
  approved (`403`). It can still be denied, and it expires after 7 days.
- `approvals_required` must be between 1 and 10 and only applies to
  `decision: human_review`; the policy is rejected otherwise.
- The quorum holds even when the caller sends no confidence signal.

## Auto-approving calls the user asked for: `auto_approve`

A `human_review` rule can let the engine approve a held call without a
reviewer when the call is low risk, nothing else flagged it, and its action and
arguments appear in the user's original request (sent as `original_request`):

```yaml
rules:
  - id: issue-reads
    match: "github.list_issues"
    decision: human_review
    auto_approve: task_aligned
```

It is off unless a rule opts in, never applies to a quorum, a deny, a tainted
session, an injection hit, MCP tool drift, a destructive or non-low-criticality
action, or a confidence that is not from provider log-probs, and every decision
is recorded in the audit log and on the review item. The original request is a
claim by the caller; read the threat model in
[TASK_ALIGNED_AUTO_APPROVE.md](TASK_ALIGNED_AUTO_APPROVE.md) before turning it
on.

## Escalation and review deadlines

A review can have a deadline. A `human_review` rule sets its own with
`review_sla`, a duration from `1m` to under `168h`:

```yaml
rules:
  - id: payments
    match: "pay_*"
    decision: human_review
    review_sla: 30m
```

Without one, the item uses `LELU_REVIEW_ESCALATE_AFTER` (a duration such as
`2h`), the engine-wide default. With neither, it has no deadline.

- The item carries `due_at`, set when it is enqueued, and `sla_breached: true`
  while it is still pending past `due_at`.
- Once past `due_at`, the engine raises one `review.escalated` incident event
  for the item, to the configured incident webhook (Slack, Teams, PagerDuty)
  and the audit log, and counts it in `lelu_review_sla_breaches_total`.
- The engine checks about every 15 seconds, so an escalation can arrive up to
  that long after the deadline.
- Items enqueued before `due_at` existed fall back to enqueue time plus
  `LELU_REVIEW_ESCALATE_AFTER`.

Reviews still expire after 7 days with no decision, which is the auto-deny.
`review_sla` is read from YAML rules; Rego decisions use the default.

## Execution receipts

After running a redeemed call, report the outcome:

```bash
curl -X POST "$LELU/v1/queue/$REVIEW_ID/executed" \
  -H "Authorization: Bearer $API_KEY" -H "Content-Type: application/json" \
  -d '{"status": "succeeded", "output_hash": "sha256:…"}'
```

- `status` is `succeeded` or `failed`. `output_hash` (up to 256 characters) is
  whatever hash of the result you want on record, never the result itself.
  `error` is kept up to 2000 characters.
- Accepted once, only after a successful redeem (`409` otherwise), and only from
  the account that owns the review.
- The audit event names the review, the approvers, the redeemed fingerprint and
  the outcome. The item's `execution` field holds the report.

This is the agent's own report. It shows what the agent says happened; it
doesn't prove it.

SDKs: `reportExecution(review, { status, outputHash, error })` in TypeScript,
`report_execution(review, status, output_hash=..., error=...)` in Python and
`ReportExecution(ctx, reviewID, ExecutionReport{...})` in Go. Call it yourself
after the action runs: `waitAndRedeem` returns before the action does, so it
can't report for you.

| | TypeScript | Python | Go |
|---|---|---|---|
| Approve with a grant | `approveQueueItem(id, by, note, { reviewerKey, scope, ttlSeconds })` | `approve_review_detail(id, by, note, reviewer_key=..., scope=..., ttl_seconds=...)` | `ApproveReview(ctx, id, ApproveOptions{...})` |
| List grants | `listGrants({ activeOnly })` | `list_grants(active_only=...)` | `ListGrants(ctx, activeOnly)` |
| Revoke a grant | `revokeGrant(id)` | `revoke_grant(id)` | `RevokeGrant(ctx, id)` |
| Report execution | `reportExecution(review, report)` | `report_execution(review, status, ...)` | `ReportExecution(ctx, id, report)` |

Python's `approve_review` takes the same arguments as `approve_review_detail`
and returns only whether the approval was recorded.

## Reviewer metrics

`/metrics` (authenticated unless `LELU_METRICS_PUBLIC=true`) reports reviewer
workload:

| Metric | Type | What it shows |
|---|---|---|
| `lelu_review_queue_pending` | gauge | Items waiting for a decision, all tenants, read from the queue when scraped |
| `lelu_review_decisions_total{decision,reviewer}` | counter | Final decisions (`approved`, `denied`) per reviewer |
| `lelu_review_time_to_decision_seconds{decision}` | histogram | Time from the call being held to its final decision |
| `lelu_review_sla_breaches_total` | counter | Reviews escalated for passing their deadline (see [Escalation and review deadlines](#escalation-and-review-deadlines)) |

`reviewer` is the name of the reviewer credential that resolved the item
(`LELU_REVIEWER_KEYS` / `LELU_REVIEWER_KEY_HASHES`). A resolver named only in
the request's `resolved_by` is counted as `unauthenticated`, so request bodies
can't create new series. A quorum item counts once, when its last required
approval arrives; earlier votes don't count. Items that expire undecided are
not counted as decisions.

Example alert on a growing queue: `lelu_review_queue_pending > 20 for 15m`.
Median time to decision:
`histogram_quantile(0.5, sum by (le) (rate(lelu_review_time_to_decision_seconds_bucket[1h])))`.

## Limits

- Redis-backed queues use a short per-item lock for quorum votes; the Redis
  paths are not covered by the test suite (no Redis in CI).
- Grant lookup scans the stored grants on every review outcome. That is fine for
  hundreds of grants, not for millions.
