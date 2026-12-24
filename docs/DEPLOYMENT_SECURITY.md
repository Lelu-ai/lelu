# Deployment security settings

Several of Lelu's controls are only controls if they are configured. This page
lists the settings that decide whether a given guarantee actually holds, what
happens when each is left unset, and how to check the running system rather
than the config.

It exists because a recurring failure mode in this codebase was a control that
was off by default and said nothing about it — the operator had no way to tell
a protected deployment from an unprotected one.

## Check the running system first

```bash
curl -s -H "Authorization: Bearer $API_KEY" http://127.0.0.1:8083/healthz | jq
```

`/healthz` reports what is actually running: whether reviewer credentials are
configured, whether rate limiting is on, whether the identity registry and MCP
OAuth server came up, whether the deployment is single-static-admin, and
whether the audit pipeline has lost anything. A deployment reporting
`"status": "degraded"` with a non-zero `audit.events_dropped` is answering
authorization requests while losing the record of them.

Only a caller with a valid key (agent, reviewer, admin, `API_KEY` or
`lelu_sk_`) sees that detail. Without one, or with an invalid one, `/healthz`
returns just `{"status":"ok"}` or `{"status":"degraded"}`, with the same
status code (200 or 503), so container and load-balancer health checks need
no key and do not start failing on a stale one.

The startup log states the authentication mode and the review-credential mode
explicitly, in both the configured and unconfigured cases.

## Settings

| Variable | Default | What it decides |
|---|---|---|
| `LELU_AGENT_KEYS` | unset | Comma-separated `name:secret` pairs (minimum 16-character secrets) for AI agents. Agents can authorize actions, report taint/output scans, read/wait/redeem their own reviews, and mint/revoke their own short-lived non-privileged JIT tokens. |
| `LELU_REVIEWER_KEYS` | unset | Comma-separated `name:secret` pairs (minimum 16-character secrets; shorter or malformed entries stop the engine at startup). Presented as a standalone `Authorization: Bearer <secret>` token or in `X-Lelu-Reviewer-Key`. **Required for all human-review approvals** — engines without `LELU_REVIEWER_KEYS` (including `API_KEY`-only deployments) refuse all approvals with `403`. Admin keys do not implicitly inherit reviewer permissions. |
| `LELU_REVIEWER_KEY_HASHES` | unset | Comma-separated `name:<digest>` pairs: reviewers configured by a digest of their secret, in one of two forms. `name:<sha256 hex>` is the SHA-256 of the secret (`printf %s "$SECRET" \| sha256sum`); it is unsalted and fast, so it only protects a random, high-entropy secret. `name:scrypt$N$r$p$<salt hex>$<key hex>` is a salted scrypt digest, for a secret that may be guessable: N, r and p are decimal, the salt is 16–64 random bytes and the key 32–64 bytes, both hex (`python3 -c 'import hashlib,os,sys; s=os.urandom(16); print("scrypt$131072$8$1$"+s.hex()+"$"+hashlib.scrypt(sys.argv[1].encode(),salt=s,n=131072,r=8,p=1,maxmem=2**28,dklen=32).hex())' "$SECRET"`). The engine refuses scrypt parameters outside N a power of two from 2^14 to 2^17, r = 8, p 1–4 with N·p ≤ 2^17, and more than 8 scrypt entries. A scrypt reviewer must present the secret in `X-Lelu-Reviewer-Key`, not as a Bearer token: Bearer resolution runs on every request and never computes scrypt. Quote the value (`'...'`) in a shell and write `$$` for each `$` in Docker Compose. Reviewers still present the secret itself; the engine keeps only the digest, so its environment and config hold nothing that approves a review. Combines with `LELU_REVIEWER_KEYS` (a name may appear in only one) and satisfies `LELU_STRICT_AUTH`. Engines up to 0.4.2 ignore the variable, and engines up to 0.4.4 refuse the scrypt form. |
| `LELU_ADMIN_KEY` | unset | Minimum 16-character secret for administrative operations (policy management, vault, agent registry, analytics, NHI, simulator/shadow, OAuth client admin, `/metrics`). Does not grant reviewer approval rights. |
| `LELU_REQUIRE_VERIFIED_ACTOR` | unset | `deny` (or `true`) rejects (403) every agent request whose `actor` isn't proven: send an agent token (`X-Lelu-Agent-Token`, from a trusted OIDC issuer or the engine's registry), or authenticate with an agent key from `LELU_AGENT_KEYS` whose name equals the actor (`LELU_AGENT_KEYS="billing_bot:<secret>"` may only act as `billing_bot`). `review` sends such a request to human review instead (a policy deny stays a deny). Unset, an actor that matches its key's name is marked `actor_verified`, and other actors are accepted unverified as before. Any other value stops the engine at startup. A registered agent with `metadata.policy_scope` is evaluated under that `agent_scopes` name, and a token from another tenant's agent is refused. See [#128](https://github.com/Lelu-ai/lelu/issues/128). |
| `LELU_OIDC_ISSUERS_FILE` / `LELU_OIDC_ISSUERS` | unset | Trusted OIDC issuers whose tokens prove an agent's identity in `X-Lelu-Agent-Token`: GitHub Actions, Kubernetes projected service account tokens, SPIFFE JWT-SVIDs, cloud workload identity, agent identity providers. A file path, or the same YAML inline. Each issuer needs `audiences`; only asymmetric algorithms are accepted; claims map to the actor, policy scope and tenant. See [AGENT_IDENTITY.md](AGENT_IDENTITY.md) ([#230](https://github.com/Lelu-ai/lelu/issues/230)). |
| `X-Lelu-User-Token` (header) | — | The verified user an agent acts for: a JWT from an issuer configured with `use: [user]`. Sets `acting_for` (a mismatching one is `403`), exposes `user.*` to policy, applies `user_permissions` so a call needs both the agent's and the user's permission, and records the delegation chain in the audit log. An invalid token is `401`. See [ON_BEHALF_OF.md](ON_BEHALF_OF.md) ([#231](https://github.com/Lelu-ai/lelu/issues/231)). |
| `LELU_STRICT_AUTH` | `false` | When `true`, enforces role-separated credentials (`LELU_AGENT_KEYS`, `LELU_REVIEWER_KEYS`, `LELU_ADMIN_KEY`), disables legacy `API_KEY` fallback and `LELU_DEV_INSECURE`, and applies default-deny route authorization. In non-production with no keys configured, the engine auto-generates `0600` role-separated keys (falling back to a user-writable config dir such as `~/.config/lelu` if `/var/lib/lelu` is not writable). |
| `LELU_INJECTION_DETECTORS` | `heuristic` | Which prompt-injection backends score each authorize request, comma-separated. `heuristic` is the built-in layered screen (normalization, phrase, context, decoding, split-payload and heuristic layers). `http` sends the request's text to a classifier service you run (`LELU_INJECTION_HTTP_URL`; [`classifier/`](../classifier) is one, see [INJECTION_CLASSIFIER.md](INJECTION_CLASSIFIER.md)); use `heuristic,http` so an unreachable classifier only loses its own score. `gemini` asks Google's Gemini API (`LELU_INJECTION_GEMINI_API_KEY`), which sends the request's text to Google. With several backends the highest score wins. An unknown name stops the engine at startup. See [#217](https://github.com/Lelu-ai/lelu/issues/217). |
| `LELU_INJECTION_DENY_SCORE` | `0.9` | Injection score (0–1) at or above which the request is denied before the policy runs. |
| `LELU_INJECTION_REVIEW_SCORE` | `0.5` | Injection score at or above which (and below the deny score) the request needs human review at least; the policy can still deny. Must be above 0 and at most the deny score. With the defaults and the `heuristic` backend, decisions are the same as before scores existed. |
| `LELU_INJECTION_HTTP_URL` | unset | Classifier endpoint for the `http` backend. The engine POSTs `{"text", "normalized", "fields": [{"source", "text", "key"}]}` (bounded to 64 KiB) and expects `{"score": 0–1, "label", "reason"}`. Redirects are not followed. The request's text leaves the engine, so point it only at a service you run or trust. |
| `LELU_INJECTION_HTTP_TOKEN` | unset | Optional bearer token sent to the classifier. |
| `LELU_INJECTION_HTTP_TIMEOUT` | `2s` | Classifier timeout. A timeout or error is logged and the backend's score is left out. |
| `LELU_INJECTION_HTTP_MAX_SCORE` | `0.89` | Highest score the classifier can give. The default sits just under the deny score, so a classifier hit sends the call to review and only the heuristic layers deny. Measured open models gave benign text that quotes an attack 0.98–1.0. Set `1` to let the classifier deny on its own. Must be above 0 and at most 1. See [INJECTION_CLASSIFIER.md](INJECTION_CLASSIFIER.md). |
| `LELU_INJECTION_GEMINI_API_KEY` | unset | Gemini API key, required by the `gemini` backend. The text of every agent authorize request (bounded to 64 KiB) is sent to Google. On the free tier Google uses it to improve its products, so use a paid-tier key for real data. See [INJECTION_CLASSIFIER.md](INJECTION_CLASSIFIER.md#use-gemini-instead). |
| `LELU_INJECTION_GEMINI_MODEL` | `gemini-3.5-flash-lite` | Gemini model ID. |
| `LELU_INJECTION_GEMINI_TIMEOUT` | `5s` | Gemini timeout. A timeout or error is logged and the backend's score is left out. |
| `LELU_INJECTION_GEMINI_MAX_SCORE` | `0.89` | Highest score Gemini can give, as `LELU_INJECTION_HTTP_MAX_SCORE` above. |
| `RISK_INJECTION_WEIGHT` | `1.0` | How much the injection score raises the risk score, which is multiplied by `1 + weight × score`. At the default, a classifier score of 0.3 raises it by 30%, so a score below the review band still counts. It can raise a call to review at most, never to deny: only `LELU_INJECTION_DENY_SCORE` denies on the score. `0` turns it off; at most `4`. The response reports `injection_score` and `risk_injection_factor`, and policies read the score as `injection_score` (`when:` and Cedar `context.injection_score`, Rego `input.injection_score`), e.g. `when: "context.injection_score > 0.2"` → `human_review`. The `heuristic` backend scores 0 or at least 0.5, so this matters most with a classifier backend. See [#217](https://github.com/Lelu-ai/lelu/issues/217). |
| `TENANT_AUTH_RATE_LIMIT` | `6000`/min | Per-tenant authorize ceiling. `0` removes the ceiling, and a single credential can then saturate the audit writer. A negative or non-numeric value is ignored with a logged warning and the default applies. |
| `TENANT_MINT_RATE_LIMIT` | `600`/min | Per-tenant token-mint ceiling. `0` removes it; invalid values are handled the same way. With both at `0` the limiter is never constructed. |
| `LELU_AUDIT_STATE_PATH` | `<db dir>/audit-chain.json` | Receipt-chain continuity across restarts. Unset, every process start opens a fresh genesis and deleting one process lifetime of events leaves a log that still verifies. |
| `LELU_AUDIT_LOG_PATH` | unset (stdout) | Writes audit events to this file, not to stdout. The file is created `0600`, appended to across restarts and locked, so a second engine pointed at it exits at startup (no lock on Windows; the engine warns). The engine also exits at startup if the file cannot be opened. Use it when something sits between the engine's stdout and the place the log is kept. See [AUDIT_RECEIPTS.md](AUDIT_RECEIPTS.md#writing-the-log-to-a-file). |
| `LELU_AUDIT_CHECKPOINT_PATH`, `LELU_AUDIT_CHECKPOINT_URL` | unset (off) | Publish signed Merkle checkpoints of the audit log to an append-only file or a webhook, every `LELU_AUDIT_CHECKPOINT_EVERY` events (default `1000`) or `LELU_AUDIT_CHECKPOINT_INTERVAL` (default `60s`). Held outside the engine, they let `lelu-cli audit verify --checkpoints` detect a log that was truncated or rewritten and re-signed with the engine's own key. See [AUDIT_RECEIPTS.md](AUDIT_RECEIPTS.md#checkpoints). |
| `LELU_AUDIT_BLOCK_ON_FULL` | `true` | Applies backpressure instead of dropping audit events, so a decision cannot be returned to a caller without its record being queued. Costs hot-path latency under load. `false` drops events when the queue is full; use it only where the log is telemetry rather than evidence. |
| `LELU_AUDIT_PAYLOAD_MODE` | `full` | How much of each tool call's payload the audit log keeps. `full` stores the resource map and reasons as received. `redact` keeps the keys but replaces values of keys matching `LELU_AUDIT_REDACT_KEYS` with `"[redacted]"` and scrubs bearer tokens, AWS key IDs, `sk-`/`lelu_sk_` keys, PEM private keys and email addresses. `hash` stores no payload values, only `payload_hash` (SHA-256 of the canonical args and resource) and `payload_keys`. Applied before signing, so `lelu-cli audit verify` works in every mode; also applied to the SIEM copy and incident webhooks. The review queue shows reviewers the call's args: in `redact` and `hash` modes they are redacted on the review item and dropped once it is resolved (see [APPROVALS.md](APPROVALS.md#what-a-reviewer-sees)). An unknown value stops the engine at startup. See [AUDIT_RECEIPTS.md](AUDIT_RECEIPTS.md#payload-privacy). |
| `LELU_AUDIT_REDACT_KEYS` | see [AUDIT_RECEIPTS.md](AUDIT_RECEIPTS.md#payload-privacy) | `redact` mode only: comma-separated, case-insensitive key globs, e.g. `*password*,*token*,*secret*,*key*,authorization,email,ssn`. Replaces the built-in list. |
| `LELU_SIEM_URL` | unset | Sends a copy of every audit event to a SIEM (`LELU_SIEM_FORMAT`: `ocsf`, `splunk_hec` or `elastic`). Requires https unless the host is loopback or `LELU_SIEM_ALLOW_HTTP=true`. The copy is best effort: it drops rather than blocks, and `LELU_AUDIT_BLOCK_ON_FULL` does not apply to it. Keep the primary log (stdout, or the `LELU_AUDIT_LOG_PATH` file) as the evidence. See [SIEM_EXPORT.md](SIEM_EXPORT.md). |
| `LELU_OTLP_LOGS_ENDPOINT` | unset | Same, as OTLP/HTTP JSON logs to an OpenTelemetry collector. Headers from `OTEL_EXPORTER_OTLP_LOGS_HEADERS` or `OTEL_EXPORTER_OTLP_HEADERS`. |
| `LELU_SIEM_TOKEN`, `LELU_SIEM_HEADERS` | unset | Credentials for the SIEM. Never logged. Treat like any other secret. |
| `LELU_SIEM_INSECURE_SKIP_VERIFY` | `false` | Turns off TLS certificate checks for the SIEM and OTLP exporters. Testing only. |
| `LELU_ADVERTISE_AUTH_SERVER` | `false` | Publishes `/.well-known/oauth-authorization-server` and `openid-configuration`. Only turn this on if you intend third-party MCP resource servers to trust tokens this engine signs. There is no resource-owner consent step; scope is bounded by the client's registration, not by a human's decision. `/.well-known/jwks.json` is always published — audit receipts are unverifiable without it. |
| `LELU_OAUTH_PURGE_INVALID_CLIENTS` | `false` | At every start the engine checks the stored `redirect_uris` of each OAuth client and logs a warning naming each client (by `client_id`, never its secret) that holds a URI registration now refuses: `javascript:`/`data:`/`file:`-style schemes, plain `http` to a non-loopback host, wildcards and fragments. `/oauth/authorize` refuses such a URI with `400` and never redirects to it, whatever this setting says. `true` also deletes those clients at start, along with their pending authorization codes, and revokes their tokens. Revoked clients are skipped. See [#123](https://github.com/Lelu-ai/lelu/issues/123). |
| `LELU_ISSUER` | `LELU_ENGINE_PUBLIC_URL` | Published verbatim in the discovery documents as the authorization, registration and JWKS endpoints. Set it to a URL your clients can actually reach. |
| `LELU_METRICS_PUBLIC` | `false` | `/metrics` names agents, actions and volumes. Authenticated unless this is `true`. |
| `LELU_SLACK_SIGNING_SECRET` | unset | A Slack app's signing secret. Set, Slack review messages get Approve and Deny buttons that post to `/integrations/slack/interactions`, authenticated by Slack's signature. See [APPROVALS.md](APPROVALS.md#approving-from-slack). |
| `LELU_SLACK_REVIEWERS` | unset | `SLACK_USER_ID=reviewer_name,...`. Only these Slack users can decide, each as the named reviewer credential. |
| `LELU_SLACK_TEAM_ID` | unset | When set, clicks from any other Slack workspace are refused. |
| `LELU_TEAMS_APP_ID` | unset | An Azure Bot's Microsoft App ID. Set, the engine serves the bot at `/integrations/teams/messages`, authenticated by the Bot Framework JWT (signature from Microsoft's keys, issuer, audience = this ID, expiry, `serviceurl`). See [APPROVALS.md](APPROVALS.md#approving-from-microsoft-teams). |
| `LELU_TEAMS_APP_PASSWORD` | unset | The bot's client secret, for sending review cards. A secret. |
| `LELU_TEAMS_TENANT_ID` | unset | When set, clicks from any other Microsoft Entra tenant are refused, and the bot's token comes from this tenant. |
| `LELU_TEAMS_REVIEWERS` | unset | `ENTRA_OBJECT_ID=reviewer_name,...`. Only these Teams users can decide, each as the named reviewer credential. |
| `LELU_TEAMS_CONVERSATION_ID` | unset | The Teams channel review cards are posted to through the bot (with `LELU_TEAMS_APP_PASSWORD`). Replaces a Teams-format incident webhook. |
| `LELU_TEAMS_SERVICE_URL` | `https://smba.trafficmanager.net/teams/` | The Bot Connector URL used until the channel has been heard from. |
| `LELU_DASHBOARD_REVIEW_QUEUE` | off | Dashboard only. `on` serves the review queue page (`/reviews`) to dashboard admins. It lists every tenant's reviews, so leave it off on a multi-tenant deployment. See [APPROVALS.md](APPROVALS.md#in-the-dashboard-self-hosted). |
| `LELU_HOSTED_REVIEWER_KEY` | unset | Hosted (multi-tenant) dashboard only. A reviewer secret from the engine's `LELU_REVIEWER_KEYS`. Set, it serves `/v1/queue/...` and the `/reviews` page per account, each account seeing only its own reviews. Unset, `/v1/queue/...` answers 501. See [APPROVALS.md](APPROVALS.md#on-the-hosted-cloud). |
| `LELU_DASHBOARD_REVIEWER_KEY` | unset | Dashboard only. A reviewer key the review queue page approves and denies with. Unset leaves the page read-only. |
| `LELU_ALLOWED_IMAGE_HOSTS` | empty | Comma-separated trusted image hostnames (use `.example.com` for subdomains; suffix spoofing is rejected). Applies to image URLs in **tool arguments only** — not a global URL allowlist. When empty, all external image hosts are checked for short/templated query, fragment, or placeholder exfiltration. Allowlisted hosts waive only the short/templated heuristic; long/opaque secret detection remains active for all hosts. |
| `MCP_AUTH_TOKEN` | required for HTTP | The MCP server holds the engine's API key and mints agent tokens on its callers' behalf. The HTTP/SSE transport refuses to start without this. Not used by the stdio transport, where the peer is the process that spawned it. |
| `MCP_BIND_ADDR` | `127.0.0.1` | Bind address for the MCP HTTP transport. |
| `LELU_DEV_INSECURE` | unset | Local development only. Runs with no authentication at all. |

These ceilings are **per tenant in `PLATFORM_URL` mode** (keyed on the verified account). With a single static `API_KEY`, all traffic shares one fixed budget regardless of the `tenant_id` in the request body — the caller cannot mint a fresh budget by relabeling that field. Deployments that need per-tenant limits with a shared key are not supported; use account-bound `lelu_sk_` keys instead.

## Things a stock deployment needs to get right

**A writable `/var/lib/lelu`.** Without it the engine cannot persist its RSA
signing key, so every restart signs audit receipts with a fresh key; it cannot
open its database, so the identity registry, JWKS endpoint, vault and analytics
never start; and it cannot persist the chain state. The shipped image creates
the directory and the compose file mounts a volume. If you write your own,
carry both across.

**A cgo-enabled build.** `CGO_ENABLED=0` compiles `go-sqlite3` to a stub. The
database is what the identity registry needs, and the identity registry is what
serves the public half of the receipt signing key — so a no-cgo build produces
receipts nobody can ever verify and reports that only as a warning at boot.

**Redis actually reachable.** The engine falls back to an in-memory review
queue when Redis is unreachable, not only when `REDIS_ADDR` fails to parse.
Both cases now log the warning; check for it.

**Policy directory mounted read-only** is a safe default, and `PUT /v1/policy`
reports `501` rather than failing at write time. Mount it writable only if you
intend that endpoint to work.