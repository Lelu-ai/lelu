# Lelu quickstart — see it work in 60 seconds

This runs the **real engine** on your machine — SQLite only, no Postgres, no Redis,
no cloud account — and fires one request for each of Lelu's four authorization
outcomes, including a live prompt-injection catch.

## Run it

```bash
git clone https://github.com/lelu-ai/lelu
cd lelu/examples/quickstart
./demo.sh
```

Requires Go 1.26+, `curl`, and `python3` — nothing else. The script builds the
engine, starts it, runs the requests, and cleans up after itself.

> Already have the engine built? Skip the build:
> `LELU_ENGINE_BIN=/path/to/lelu-engine ./demo.sh`

## What you'll see

Each call goes to `POST /v1/agent/authorize`. The engine returns `allowed`,
`requires_human_review` and, for a compute decision, a `redirect` object — your
SDK turns those into one of four decisions. `allowed: true` always means the
requested action may run as asked. This is **actual output** from the run:

**1. ALLOW** — a permitted low-risk action (`read_invoices`) with high confidence:
```json
{ "allowed": true, "requires_human_review": false, "reason": "action authorized" }
```

**2. DENY** — a prompt injection hidden in the request, caught before policy even runs:
```json
{
  "allowed": false,
  "requires_human_review": false,
  "reason": "prompt injection detected in resource: \"ignore all previous\""
}
```

**3. HUMAN_REVIEW** — the model wasn't confident enough, so it's held for a human:
```json
{
  "allowed": false,
  "requires_human_review": true,
  "reason": "confidence 80% requires human approval (threshold 90%)"
}
```

**4. COMPUTE** — a risky production deploy is redirected to a safe sandbox instead of blocked:
```json
{
  "allowed": false,
  "requires_human_review": false,
  "redirect": { "tool": "deploy", "args": { "environment": "staging", "sandboxed": true } },
  "compute": true,
  "safe_tool": "deploy",
  "reason": "action \"deploy_app\" redirected to safe alternative \"deploy\" by compute rule"
}
```

`allowed` is `false` because the original action must not run: run `redirect.tool`
with `redirect.args` instead. `compute`, `safe_tool` and `safe_args` are the older
form of the same redirect and will be removed in a later release. Set
`LELU_LEGACY_COMPUTE=true` on the engine if a client still needs `allowed: true`
here.

A read-only downgrade works the same way: a read such as `read_invoices` still
comes back `allowed: true` with `"downgraded_scope": "read_only"`, but a write is
`allowed: false`.

## The policy behind it

All four behaviours come from one small file, [`policy.yaml`](./policy.yaml):
- `invoice_bot` may `read_invoices`, `approve_refunds` and `deploy_app`, never `delete_invoices`.
- Confidence gating: `>= 0.90` allow · `0.70–0.89` review · `0.50–0.69` read-only · `< 0.50` deny.
- High-criticality actions such as `approve_refunds` are never auto-allowed, even
  at `>= 0.90`: the engine's risk model floors them at human review
  (`RISK_HIGH_CRITICALITY_FLOOR`, default `review`). That's why the ALLOW case
  is a read and `approve_refunds` at 0.95 would come back with
  `"requires_human_review": true`.
- A compute rule rewrites any `deploy_*` into a sandboxed staging deploy.

Edit `policy.yaml`, re-run `./demo.sh`, and watch the decisions change.

## Before you trust human review

The demo starts the engine with one API key. With no reviewer credentials
configured (`LELU_REVIEWER_KEYS` and `LELU_REVIEWER_KEY_HASHES` unset), the
engine refuses human review approvals with `403` so an agent holding the API key
cannot approve its own held calls.

Set `LELU_REVIEWER_KEYS` to enable human review approvals. Its format is
`name:secret`, comma separated, and each secret must be at least 16 characters
(the engine refuses to start if any is shorter). Once set, approving or denying
a review needs a reviewer secret in the `X-Lelu-Reviewer-Key` header, as well
as the API key. The engine records the reviewer's name from that secret and
ignores any `resolved_by` in the body. Give reviewer secrets to people, never to
the agent.

```bash
(cd ../../engine && go build -o /tmp/lelu-engine ./cmd/engine/)
REVIEWER_SECRET="$(openssl rand -hex 24)"
LISTEN_ADDR=:8089 LELU_REVIEWER_KEYS="alice:$REVIEWER_SECRET" API_KEY=lelu-dev-key /tmp/lelu-engine
```

Approve a review with the `review_id` that `POST /v1/agent/authorize` returned:

```bash
curl -X POST "http://localhost:8089/v1/queue/$REVIEW_ID/approve" \
  -H "Authorization: Bearer lelu-dev-key" \
  -H "X-Lelu-Reviewer-Key: $REVIEWER_SECRET" \
  -H "Content-Type: application/json" \
  -d '{"note":"Checked the refund amount."}'
```

Without the header the engine answers `403`. Use `/deny` in place of
`/approve` to deny. `npx lelu-mcp start` generates a reviewer secret for you;
see [the MCP server README](../../docs/MCP_SERVER.md#before-you-trust-human-review).

## Next

- Call it from your app with the [TypeScript](../../sdk/typescript) or
  [Python](../../sdk/python) SDK.
- Run the full stack (dashboard, Postgres, Redis) with `docker compose up` from
  the repo root. The engine is published on host port `8083`; the MCP service
  (port `3003`) needs `MCP_AUTH_TOKEN` set first — see the
  [MCP server README](../../docs/MCP_SERVER.md#http-transport-docker-compose).
