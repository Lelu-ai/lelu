# Threat model

This page describes what Lelu protects, where the trust boundaries are, and,
for each boundary, the threats we know about and what answers them: a control
in the code, a setting you have to turn on, or an open issue. It is written in
the same spirit as [What Lelu does not do](../README.md#what-lelu-does-not-do):
a threat with no control is listed as open, not left out.

It covers the engine, the Claude Code and Codex hook plugin, `lelu-mcp` (the
MCP server and the enforcing proxy), the SDKs and the dashboard/platform. It
was written against `main` in December 2026. The threats use
[STRIDE](https://learn.microsoft.com/en-us/azure/security/develop/threat-modeling-tool-threats):
**S**poofing, **T**ampering, **R**epudiation, **I**nformation disclosure,
**D**enial of service, **E**levation of privilege.

For the mapping to the OWASP Top 10 for Agentic Applications, see
[OWASP_AGENTIC.md](OWASP_AGENTIC.md). For the settings each control depends on,
see [DEPLOYMENT_SECURITY.md](DEPLOYMENT_SECURITY.md).

## What we are protecting

1. **The decision.** Whether an agent's action runs must follow the policy,
   not what the agent or its prompt wants.
2. **The human approval.** An approval must come from a person, cover exactly
   the call that person saw, and be usable once (or as a standing grant the
   person chose, for a bounded time).
3. **The record.** Every decision must be written down, and anyone holding the
   log must be able to tell whether it was edited, reordered or cut short.
4. **The secrets Lelu holds:** API keys, reviewer secrets, the receipt signing
   key, the token signing key and vault contents.

## Who we assume is hostile

- **The agent's input** (prompts, tool output, web pages, files) is untrusted.
  Prompt injection can make an honest agent ask for anything.
- **The agent process itself** may be hostile in some deployments (a
  compromised or malicious agent holding Lelu's API key). Several controls
  hold against this attacker only with settings turned on; this is called out
  per threat.
- **Upstream MCP servers** are untrusted: their tool descriptions and outputs
  can carry instructions, and their definitions can change.
- **Reviewers** are trusted to judge, but their channel to the engine is not.
- **The machine's own administrator** is trusted. Lelu does not defend
  against someone with root on the host running the engine.

## Trust boundaries

```
             prompts, tool output (untrusted)
                        │
                        ▼
  ┌────────── agent process ───────────┐
  │  model ── SDK / MCP tool / hook ───┼──(1)──► engine ◄──(4)── reviewer
  │                                    │            │  ▲
  │  Claude Code / Codex ──(2)──► plugin daemon     │  └──(5)── dashboard / control plane
  │                                    │            │
  │  MCP host ──(3)──► lelu-mcp proxy ─┼──► upstream MCP server
  └────────────────────────────────────┘            │
                                                    └──(6)──► audit sink (stdout, SIEM/OTLP)
```

1. agent ↔ engine (`/v1/agent/authorize`, review, redeem, tokens)
2. agent ↔ plugin hook and daemon (local, per machine)
3. agent ↔ MCP proxy ↔ upstream MCP server
4. reviewer ↔ engine (approve, deny, grants)
5. engine ↔ dashboard / platform / control plane
6. engine ↔ audit sink

## 1. Agent ↔ engine

| | Threat | Answer | Status |
|---|---|---|---|
| S | The agent claims another actor's name to get its policy or reputation. | A workload token in `X-Lelu-Agent-Token` makes the actor verified ([identity](../engine/internal/identity)); without one, `actor_verified` is false in the response and the audit record. | **Mitigated** with `LELU_REQUIRE_VERIFIED_ACTOR=deny` (or `true`; `review` routes to a human instead) ([#128](https://github.com/Lelu-ai/lelu/issues/128), [#230](https://github.com/Lelu-ai/lelu/issues/230)): the actor must come from an agent token (the engine's own, or an OIDC token from a trusted workload or agent identity issuer, [AGENT_IDENTITY.md](AGENT_IDENTITY.md)) or equal the name of the agent key that authenticated the call; a token from another tenant is refused. Without the flag, unverified actors are still accepted with `actor_verified=false`. |
| S | The agent sends a fabricated confidence signal (fake log-probs) to loosen a decision. | The engine checks only that the signal is well formed ([confidence](../engine/internal/confidence)); confidence can only make a decision stricter than the policy at full confidence. Signals named for Anthropic are rejected. | **Open**: needs a signal from something the agent does not control, such as an LLM gateway. Documented in the README FAQ. |
| S | The agent sends a new `session_id` on every call, or none, so session taint never applies. | A call with no `session_id` gets a default session derived from tenant, credential and actor, and every sensitive read also taints that principal, so a fresh `session_id` is still reviewed ([SESSION_TAINT.md](SESSION_TAINT.md)). The plugin takes the session id from the agent host, not the model. | **Partly** (engine): a caller that also changes an unverified `actor` name is not linked; a verified agent token closes that. |
| T | The agent gets one payload approved and runs a different one under the same approval. | Redemption recomputes the effect fingerprint and requires it to match the approved one, once ([`handleQueueRedeem`](../engine/internal/server/server.go), [`effectFingerprint`](../engine/internal/server/server.go)). The MCP proxy always redeems. | Covered **if the caller redeems**. A caller that acts on `status: approved` without redeeming bypasses this; the SDK helpers and the proxy redeem. |
| T | The agent renames an action (`tidy_all_records` for `delete_all_records`) to dodge a name-based deny. | Rego rules or YAML `when:` conditions on arguments; the risk model's criticality floor by keyword. | **Partly**: YAML rules match names. `when:` is [#143](https://github.com/Lelu-ai/lelu/issues/143). |
| T | The client ignores the decision and runs the action anyway. | The engine advises; it does not enforce. Enforcement needs a point the model cannot skip: the plugin hook, `lelu-mcp proxy`, or a gateway ([agentgateway example](../examples/agentgateway)). | **By design.** README: "It advises; it does not enforce on its own." |
| T | A client that checks only `allowed` runs a downgraded write or a redirected original. | `allowed` is false for both ([#114](https://github.com/Lelu-ai/lelu/issues/114), [#115](https://github.com/Lelu-ai/lelu/issues/115)). | Covered. |
| T | A client that checks `allowed === false` treats an HTTP 429 or other error (no `allowed` field) as permission. | A 429 carries `allowed: false`, `decision: "deny"`, `rate_limited: true` and `Retry-After` ([#239](https://github.com/Lelu-ai/lelu/issues/239)). The SDKs throw on non-2xx. | **Partly**: other error bodies (400, 401, 5xx) still carry no decision fields, so raw HTTP callers must treat any non-2xx as a denial. |
| R | The agent denies having made a request. | Every decision is audited with trace id, input hash, policy digest and actor; receipts are signed and chained. | Covered, with the actor caveat above. |
| I | `/healthz` tells anonymous callers how the deployment is configured. | Anonymous callers get only `{"status":"ok"}` or `"degraded"`; version and dependency details need a valid key ([#82](https://github.com/Lelu-ai/lelu/issues/82)). | Covered. |
| I | `/metrics` names agents and actions. | Authenticated unless `LELU_METRICS_PUBLIC=true`. | Covered by default. |
| D | The agent floods authorize calls to saturate the audit writer. | Per-tenant rate limit (6000/min default) on the credential, not a body field ([#113](https://github.com/Lelu-ai/lelu/issues/113)). Body size limit ([#12](https://github.com/Lelu-ai/lelu/issues/12)). | Covered. Setting `0` to disable it does not work: [#195](https://github.com/Lelu-ai/lelu/issues/195). |
| D | The agent floods the review queue so reviewers miss the real item. | — | **Open**: [#112](https://github.com/Lelu-ai/lelu/issues/112) (dedupe, per-actor cap). |
| E | The agent uses its API key to rewrite the policy (`PUT /v1/policy`), approve its own reviews, or mint tokens. | `LELU_REVIEWER_KEYS` separates approval; the policy file can be mounted read-only (PUT then returns 501). | **Open** in the default single-key mode: [#127](https://github.com/Lelu-ai/lelu/issues/127) (agent, reviewer and admin key classes). |
| E | A prompt-injected request is allowed. | Injection screen on the request, its arguments (keys too) and its scope: a 0–1 score from a pluggable detector, denied at 0.9 and up, reviewed from 0.5; it can only make a decision stricter. | **Partly**: a speed bump, not a defence (README). |

## 2. Agent ↔ plugin hook and daemon

| | Threat | Answer | Status |
|---|---|---|---|
| T | The agent edits the plugin's own files, its hook settings or `.codex/hooks.json` to switch the hook off. | Guarded paths in [`policies/defaults.json`](../plugin-claude-code/policies/defaults.json) and self-protection checks ([#118](https://github.com/Lelu-ai/lelu/issues/118)); plugin files are checked at session start ([#145](https://github.com/Lelu-ai/lelu/issues/145)). | Covered for the hooked tools. |
| T | The agent uses a tool the hook does not see (`MultiEdit`, `NotebookEdit`) or reads a secret with `Read`. | Every tool is hooked and unknown tools ask ([#145](https://github.com/Lelu-ai/lelu/issues/145)). | **Partly**: [#119](https://github.com/Lelu-ai/lelu/issues/119) is still open for the `Read` rule on secrets. |
| T | A shell command hides a destructive operation (`rm -rf $HOME`, reversed flags, `bash -c '…'`). | Expansion-aware shell analysis ([expand.go](../plugin-claude-code-src/daemon/expand.go)). | **Partly**: the analyzer does not look inside a `bash -c` string or a script file. |
| T | Data leaves after a secret was read, each step allowed alone. | Session taint ([SESSION_TAINT.md](SESSION_TAINT.md)). | **Partly**: egress done by a program (`python -c 'requests…'`) is not seen. |
| D | The daemon is down, so the hook cannot ask. | In enforce mode the Claude Code hook fails closed ([#144](https://github.com/Lelu-ai/lelu/issues/144)); shadow mode only warns. | Covered for Claude Code. **Codex** runs the tool if the hook itself crashes or times out unless the hook entry sets `onFailure: "block"`. |
| E | Another local user talks to the daemon socket. | The socket lives in a `0700` data directory ([daemon.go](../plugin-claude-code-src/daemon/internal/daemonmain/daemon.go)). | Covered against other users; not against the same user. |
| R | No record of what the agent tried. | The daemon writes a local ledger. | Covered locally; the ledger is not signed. |

## 3. Agent ↔ MCP proxy ↔ upstream server

| | Threat | Answer | Status |
|---|---|---|---|
| T | The model calls an MCP tool directly, skipping the authorize tool. | `lelu-mcp proxy` sits in front of the server; every `tools/call` and `resources/read` is authorized first ([proxy.ts](../sdk/mcp/src/proxy.ts)). | Covered when the proxy is used. The plain `lelu_agent_authorize` tool is advisory. |
| T | The upstream server changes a tool's description or schema after it was trusted (rug pull), or hides instructions in it. | Tool definitions are pinned and drift is flagged; descriptions are scanned for injected instructions; server names are checked for typosquats ([mcptools](../engine/internal/mcptools)). | Covered for calls through the proxy, which sends the definition with every call. [#147](https://github.com/Lelu-ai/lelu/issues/147) tracks the remaining work. |
| S | The upstream server reads the engine API key from its environment. | The proxy starts the server without `LELU_*` variables. | Covered for the environment. A server that can read files can still read `~/.lelu`. |
| I | A tool result carries instructions back to the model (indirect injection). | The proxy sends results, resources and prompts to `POST /v1/scan/output`, wraps them as untrusted data, and taints the session when one is flagged. | Partly: the scan is heuristic, and output is passed on with a note if the scan fails. |
| I | A tool result holds a credential or personal data the model doesn't need. | The proxy replaces known secret formats, and with `--redact-output all` personal data, before the model or the engine sees them ([sensitive.ts](../sdk/mcp/src/sensitive.ts)). | Partly: matched by format and name, so unusual or encoded secrets pass. |
| D | A call held for review times out in the host. | Progress notifications while held; `--review-timeout`. | Partly: hosts with short tool timeouts give up first. |

## 4. Reviewer ↔ engine

| | Threat | Answer | Status |
|---|---|---|---|
| S | The agent (holding the API key) approves its own review under a reviewer's name. | With `LELU_REVIEWER_KEYS` set, resolving needs a reviewer secret in `X-Lelu-Reviewer-Key` and the name comes from the secret ([reviewer.go](../engine/internal/server/reviewer.go)); `lelu-mcp start` generates one ([#87](https://github.com/Lelu-ai/lelu/issues/87)). | Covered **only with `LELU_REVIEWER_KEYS`**. Without it, `reviewer_authenticated` is false and the engine warns at boot. In `lelu-mcp start`'s default mode an agent with shell access as the same user can read `~/.lelu/engine.reviewer.key`, and `lelu-mcp start` warns about it; after `lelu-mcp reviewer-key` only the secret's digest is on the machine (`LELU_REVIEWER_KEY_HASHES`) ([#220](https://github.com/Lelu-ai/lelu/issues/220)). A SHA-256 digest of a guessable secret can be reversed offline; a salted scrypt digest (`--format scrypt`) makes that slow ([#340](https://github.com/Lelu-ai/lelu/issues/340)). An agent that can write as that user can still change `~/.lelu` for the next start. |
| S | One reviewer approves twice to meet a two-person rule. | Quorum counts distinct authenticated reviewer names; a repeat vote gets 409 ([APPROVALS.md](APPROVALS.md)). | Covered with reviewer keys; without them quorum approvals are refused. |
| T | The reviewer approves something other than what will run. | Approval binds to the effect fingerprint; redemption must match. | Covered for binding. **Open**: the review item shows the fingerprint, not the arguments, so the reviewer cannot see what they approve (no issue yet). |
| E | A standing grant outlives its purpose or covers more than intended. | Grants need an authenticated reviewer, have a capped TTL (`LELU_MAX_GRANT_TTL`), can be revoked, never override a deny, and are refused for MCP-flagged calls, actors in a denial spike and quorum rules. | Covered. Grants are matched by a linear scan (fine for hundreds). |
| R | A reviewer denies having approved. | Votes, verdicts, grants, redemptions and execution receipts are audited with the reviewer's name. | Covered with reviewer keys. |
| I | Review notifications (Slack, Teams, PagerDuty) leak request details. | Notifications carry action, actor and reason. | Accepted: choose channels accordingly. |

## 5. Engine ↔ dashboard, platform and control plane

| | Threat | Answer | Status |
|---|---|---|---|
| S | A caller presents a forged account key. | `lelu_sk_` keys are verified against the platform (`PLATFORM_URL`, [keyverify.go](../engine/internal/server/keyverify.go)); tenant comes from the verified account, not the body ([#25](https://github.com/Lelu-ai/lelu/issues/25)). | Covered. |
| T | Someone on the network path, or a compromised control plane, pushes a policy. | Policy sync verifies an HMAC signature **if `CP_HMAC_SECRET` is set** ([sync.go](../engine/internal/sync/sync.go)). | **Open**: without the secret an unsigned policy is accepted over whatever TLS the URL has. A synced policy writes no audit event (only `PUT /v1/policy` does). No issue yet. |
| S | A stolen or forged dashboard session. | Sessions are validated, not just checked for presence ([#23](https://github.com/Lelu-ai/lelu/issues/23)), and can be revoked server-side ([#24](https://github.com/Lelu-ai/lelu/issues/24)). OIDC tokens are verified when `OIDC_ISSUER_URL` is set. | Covered. SAML and SCIM are not supported. |
| I | The dashboard database (Postgres) leaks audit data. | Standard database controls; the engine does not depend on it. | Out of scope. |

## 6. Engine ↔ audit sink

| | Threat | Answer | Status |
|---|---|---|---|
| T | Someone edits, deletes or reorders audit events. | Every event is signed (RS256) and hash-chained, with a sequence number assigned before any drop; `lelu-cli audit verify` reports edits, gaps, reordering and (with a high-water mark) truncation ([AUDIT_RECEIPTS.md](AUDIT_RECEIPTS.md)). | Covered. Truncation needs the high-water mark (`audit-chain.json`) kept apart from the log. |
| S | A caller authorizes an action named like an engine record (`review:approve`) to fake an approval in the log. | Such actions are refused, and every event carries a signed `origin`; evidence bundles build reviews, grants and policy updates only from `engine` records ([EVIDENCE.md](EVIDENCE.md)). | Covered. Logs from before `origin` existed are checked by decision and reason instead. |
| T | Someone replaces the signing key and re-signs a forged log. | Receipts name their `kid`; the public key is served at `/.well-known/jwks.json`. | **Partly**: the key comes from the same engine. Record the `kid` and JWKS somewhere the engine cannot write. |
| R | Decisions happen without a record under load. | Sequence numbers make drops visible; `LELU_AUDIT_BLOCK_ON_FULL` (default `true`) applies backpressure instead of dropping. | **Yes**, unless an operator sets `LELU_AUDIT_BLOCK_ON_FULL=false`. An outside review measured 41% of events dropped under load with the old drop-on-full default. |
| R | Security-relevant events are never audited. | — | **Open**: [#117](https://github.com/Lelu-ai/lelu/issues/117) (failed authentication, rate-limit rejections, token mints, registry and vault events). |
| R | A wrapper corrupts audit lines on the way to storage. | Run the engine with stdout going straight to durable storage. | **Open**: `lelu-mcp start` splits lines under load ([#196](https://github.com/Lelu-ai/lelu/issues/196)); audit and logs share one stream there. |
| I | The audit log holds sensitive request data. | Arguments are stored only as a hash; external evidence only as a reference and digest. | Covered (and it is why replay and evidence cannot show arguments). |

## Out of scope

- An attacker with root on the engine host, or with the engine's signing keys.
- The correctness of the model's own judgement. Lelu decides whether an
  action may run; it does not decide whether the action is wise.
- Running more than one engine replica: not supported (the engine keeps state
  in SQLite and memory).

## Keeping this current

When a change adds a trust boundary, a credential or an endpoint, add or update
its rows here in the same pull request. A row that says "Open" should link an
issue.
