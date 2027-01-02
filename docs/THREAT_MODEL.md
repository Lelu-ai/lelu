# Threat model

This page describes what Lelu protects, where the trust boundaries are, and,
for each boundary, the threats we know about and what answers them: a control
in the code, a setting you have to turn on, or an open issue. It is written in
the same spirit as [What Lelu does not do](../README.md#what-lelu-does-not-do):
a threat with no control is listed as open, not left out.

It covers the engine, the Claude Code and Codex hook plugin, `lelu-mcp` (the
MCP server and the enforcing proxy), the SDKs and the dashboard/platform. It
does not yet cover `lelu-mcp gateway`, the OpenClaw plugin, or approving from
Slack or Teams. It was last checked against `main` on 29 December 2026. The
threats use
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

1. agent ↔ engine (`/v1/agent/authorize`, review, redeem, delegate, tokens)
2. agent ↔ plugin hook and daemon (local, per machine)
3. agent ↔ MCP proxy ↔ upstream MCP server
4. reviewer ↔ engine (approve, deny, grants)
5. engine ↔ dashboard / platform / control plane
6. engine ↔ audit sink

## 1. Agent ↔ engine

| | Threat | Answer | Status |
|---|---|---|---|
| S | The agent claims another actor's name to get its policy or reputation. | A workload token in `X-Lelu-Agent-Token` makes the actor verified ([identity](../engine/internal/identity)); without one, `actor_verified` is false in the response and the audit record. | **Mitigated** with `LELU_REQUIRE_VERIFIED_ACTOR=deny` (or `true`; `review` routes to a human instead) ([#128](https://github.com/Lelu-ai/lelu/issues/128), [#230](https://github.com/Lelu-ai/lelu/issues/230)): the actor must come from an agent token (the engine's own, or an OIDC token from a trusted workload or agent identity issuer, [AGENT_IDENTITY.md](AGENT_IDENTITY.md)) or equal the name of the agent key that authenticated the call; a token from another tenant is refused. Without the flag, unverified actors are still accepted with `actor_verified=false`. |
| E | One agent claims another's name to use its delegation rights (`POST /v1/agent/delegate`). | The delegator is proven the same way as the actor above, and `can_delegate` rules are looked up under the proven agent. A delegator that names someone other than the agent token's agent is always refused, and refusals are audited under the calling credential ([`resolveDelegator`](../engine/internal/server/delegate.go)). | **Mitigated** with `LELU_REQUIRE_VERIFIED_ACTOR=deny`, `true` or `review` (all three refuse: a delegation can't be held for a reviewer). Without the flag, a name nothing proves is still accepted, with `delegator_verified: false` in the response and no `actor_verified` in the audit event. |
| S | The agent sends a fabricated confidence signal (fake log-probs) to loosen a decision. | The engine checks only that the signal is well formed ([confidence](../engine/internal/confidence)); confidence can only make a decision stricter than the policy at full confidence. Signals named for Anthropic are rejected. | **Open**: needs a signal from something the agent does not control, such as an LLM gateway. Documented in the README FAQ. |
| S | The agent sends a new `session_id` on every call, or none, so session taint never applies. | A call with no `session_id` gets a default session derived from tenant, credential and actor, and every sensitive read also taints that principal, so a fresh `session_id` is still reviewed ([SESSION_TAINT.md](SESSION_TAINT.md)). The plugin takes the session id from the agent host, not the model. | **Partly** (engine): a caller that also changes an unverified `actor` name is not linked; a verified agent token closes that. |
| T | The agent gets one payload approved and runs a different one under the same approval. | Redemption recomputes the effect fingerprint and requires it to match the approved one, once ([`handleQueueRedeem`](../engine/internal/server/server.go), [`effectFingerprint`](../engine/internal/server/server.go)). The MCP proxy always redeems. | Covered **if the caller redeems**. A caller that acts on `status: approved` without redeeming bypasses this; the SDK helpers and the proxy redeem. |
| E | A sub-agent does more than was delegated to it, or an agent delegates an action it may not do itself. | A call with `X-Lelu-Delegation-Token` must pass the sub-agent's own policy, the actions granted by every delegation in the chain, and every delegator's own policy for that call ([`checkDelegation`](../engine/internal/server/delegation.go), [DELEGATION.md](DELEGATION.md)). Revoking a delegation ends those made from it. | **Partly**: a sub-agent that leaves the header out is limited only by its own policy, and can delegate under its own rules. |
| T | The agent renames an action (`tidy_all_records` for `delete_all_records`) to dodge a name-based deny. | YAML `when:` conditions on arguments ([#143](https://github.com/Lelu-ai/lelu/issues/143)), Rego or [Cedar](CEDAR.md); the risk model's criticality floor by keyword; the `lelu-mcp` starter policies deny an action no rule names. | **Partly**: a YAML rule without a `when:` condition matches the name only. |
| T | The client ignores the decision and runs the action anyway. | The engine advises; it does not enforce. Enforcement needs a point the model cannot skip: the plugin hook, `lelu-mcp proxy`, or a gateway ([agentgateway example](../examples/agentgateway)). | **By design.** README: "It advises; it does not enforce on its own." |
| T | A client that checks only `allowed` runs a downgraded write or a redirected original. | `allowed` is false for both ([#114](https://github.com/Lelu-ai/lelu/issues/114), [#115](https://github.com/Lelu-ai/lelu/issues/115)). | Covered. |
| T | A client that checks `allowed === false` treats an HTTP 429 or other error (no `allowed` field) as permission. | A 429 carries `allowed: false`, `decision: "deny"`, `rate_limited: true` and `Retry-After` ([#239](https://github.com/Lelu-ai/lelu/issues/239)). The SDKs throw on non-2xx. | **Partly**: other error bodies (400, 401, 5xx) still carry no decision fields, so raw HTTP callers must treat any non-2xx as a denial. |
| R | The agent denies having made a request. | Every decision is audited with trace id, input hash, policy digest and actor; receipts are signed and chained. | Covered, with the actor caveat above. |
| I | `/healthz` tells anonymous callers how the deployment is configured. | Anonymous callers get only `{"status":"ok"}` or `"degraded"`; version and dependency details need a valid key ([#82](https://github.com/Lelu-ai/lelu/issues/82)). | Covered. |
| I | `/metrics` names agents and actions. | Authenticated unless `LELU_METRICS_PUBLIC=true`. | Covered by default. |
| D | The agent floods authorize calls to saturate the audit writer. | Per-tenant rate limit (6000/min default) on the credential, not a body field ([#113](https://github.com/Lelu-ai/lelu/issues/113)). Body size limit ([#12](https://github.com/Lelu-ai/lelu/issues/12)). | Covered for authorize, taint reports and token minting. An operator can remove the limit by setting it to `0`. **Open**: `POST /v1/agent/delegate`, which also mints a token and writes an audit event, has no rate limit (no issue yet). |
| D | The agent floods the review queue so reviewers miss the real item. | Identical pending reviews share one item, and pending reviews are capped per actor (100 by default) and, for unverified actors, per credential (500) ([#112](https://github.com/Lelu-ai/lelu/issues/112), [APPROVALS.md](APPROVALS.md#queue-limits)). | Covered up to the caps: an agent can still queue that many different calls. |
| E | The agent uses its API key to rewrite the policy (`PUT /v1/policy`), approve its own reviews, or mint tokens. | Separate agent, reviewer and admin keys ([#127](https://github.com/Lelu-ai/lelu/issues/127)): an agent key can't change policy or approve, and may mint only short-lived tokens without privileged scopes. Approving always needs a reviewer credential. The policy file can be mounted read-only (PUT then returns 501). | Covered with `LELU_AGENT_KEYS` and `LELU_STRICT_AUTH=true`. **Open** if the agent holds the single `API_KEY`: that is an admin key, so it can change policy, though it still can't approve. |
| E | A prompt-injected request is allowed. | Injection screen on the request, its arguments (keys too) and its scope: a 0–1 score from a pluggable detector, denied at 0.9 and up, reviewed from 0.5; it can only make a decision stricter. | **Partly**: a speed bump, not a defence (README). |

## 2. Agent ↔ plugin hook and daemon

| | Threat | Answer | Status |
|---|---|---|---|
| T | The agent edits the plugin's own files, its hook settings or `.codex/hooks.json` to switch the hook off. | Guarded paths in [`policies/defaults.json`](../plugin-claude-code/policies/defaults.json) and self-protection checks ([#118](https://github.com/Lelu-ai/lelu/issues/118)); plugin files are checked at session start ([#145](https://github.com/Lelu-ai/lelu/issues/145)). | Covered for the hooked tools. |
| T | The agent uses a tool the hook does not see (`MultiEdit`, `NotebookEdit`) or reads a secret with `Read`. | Every tool is hooked and unknown tools ask ([#145](https://github.com/Lelu-ai/lelu/issues/145)); `Read`, `Grep` and `Glob` on credential, key and env files ask ([#119](https://github.com/Lelu-ai/lelu/issues/119)). | Covered for the listed paths. MCP tool calls are allowed except after a sensitive read; put `lelu-mcp proxy` in front of a server to check them. |
| T | A shell command hides a destructive operation (`rm -rf $HOME`, reversed flags, `bash -c '…'`). | Expansion-aware shell analysis ([expand.go](../plugin-claude-code-src/daemon/expand.go)), including the command inside `bash -c`, `sh -c` and `eval`, and those run by `find -exec` and `xargs`. A script built at run time goes to review. | **Partly**: the analyzer does not look inside script files, `ssh host '…'` or other languages (`python -c`). |
| T | Data leaves after a secret was read, each step allowed alone. | Session taint ([SESSION_TAINT.md](SESSION_TAINT.md)). | **Partly**: egress done by a program (`python -c 'requests…'`) is not seen. |
| D | The daemon is down, so the hook cannot ask. | In enforce mode the Claude Code hook fails closed ([#144](https://github.com/Lelu-ai/lelu/issues/144)); shadow mode only warns. | Covered for Claude Code. **Codex** runs the tool if the hook itself crashes or times out unless the hook entry sets `onFailure: "block"`. |
| E | Another local user talks to the daemon socket. | The socket lives in a `0700` data directory ([daemon.go](../plugin-claude-code-src/daemon/internal/daemonmain/daemon.go)). | Covered against other users; not against the same user. |
| R | No record of what the agent tried. | The daemon writes a local ledger. | Covered locally; the ledger is not signed. |

## 3. Agent ↔ MCP proxy ↔ upstream server

| | Threat | Answer | Status |
|---|---|---|---|
| T | The model calls an MCP tool directly, skipping the authorize tool. | `lelu-mcp proxy` sits in front of the server; every `tools/call` and `resources/read` is authorized first ([proxy.ts](../sdk/mcp/src/proxy.ts)). | Covered when the proxy is used. The plain `lelu_agent_authorize` tool is advisory. |
| T | The upstream server changes a tool's description or schema after it was trusted (rug pull), or hides instructions in it. | Tool definitions are pinned, including schemas and annotations, and a changed one goes to review; definitions are scanned for injected instructions; server names are checked for typosquats ([mcptools](../engine/internal/mcptools), [#147](https://github.com/Lelu-ai/lelu/issues/147)). The proxy leaves tools that fail out of the tool list. | Covered for calls through the proxy, which sends the definition with every call. **Partly** for a server that is malicious from the start: the first definition seen is pinned if its scan is clean. |
| S | The upstream server reads the engine API key from its environment. | The proxy starts the server without `LELU_*` variables. | Covered for the environment. A server that can read files can still read `~/.lelu`. |
| I | A tool result carries instructions back to the model (indirect injection). | The proxy sends results, resources and prompts to `POST /v1/scan/output`, wraps them as untrusted data, and taints the session when one is flagged. | Partly: the scan is heuristic, and output is passed on with a note if the scan fails. **Open**: resource and prompt listings and `resource_link` blocks are not scanned ([#226](https://github.com/Lelu-ai/lelu/issues/226)). |
| I | A tool result holds a credential or personal data the model doesn't need. | The proxy replaces known secret formats, and with `--redact-output all` personal data, before the model or the engine sees them ([sensitive.ts](../sdk/mcp/src/sensitive.ts)). | Partly: matched by format and name, so unusual or encoded secrets pass. |
| I | The model sends data from one tool's output out through another tool. | The proxy marks wrapped output with canaries and fingerprints secrets and text, and reports arguments that repeat them; a canary goes to review, and policy can act on the labels ([dataflow.ts](../sdk/mcp/src/dataflow.ts), [#219](https://github.com/Lelu-ai/lelu/issues/219)). | Partly: only copies are recognized, not paraphrased or split text, and no shipped policy uses the labels yet. |
| D | A call held for review times out in the host. | Progress notifications while held; `--review-timeout`. | Partly: hosts with short tool timeouts give up first. |

## 4. Reviewer ↔ engine

| | Threat | Answer | Status |
|---|---|---|---|
| S | The agent (holding the API key) approves its own review under a reviewer's name. | Approving needs a reviewer secret (`X-Lelu-Reviewer-Key`, or as a Bearer token) and the name comes from the secret ([reviewer.go](../engine/internal/server/reviewer.go)); `lelu-mcp start` generates one ([#87](https://github.com/Lelu-ai/lelu/issues/87)). | Covered: without reviewer credentials every approval is refused with `403`, and the engine warns at boot. **Partly** on a local install: in `lelu-mcp start`'s default mode an agent with shell access as the same user can read `~/.lelu/engine.reviewer.key`, and `lelu-mcp start` warns about it; after `lelu-mcp reviewer-key` only the secret's digest is on the machine (`LELU_REVIEWER_KEY_HASHES`) ([#220](https://github.com/Lelu-ai/lelu/issues/220)). A SHA-256 digest of a guessable secret can be reversed offline; a salted scrypt digest (`--format scrypt`) makes that slow ([#340](https://github.com/Lelu-ai/lelu/issues/340)). An agent that can write as that user can still change `~/.lelu` for the next start. |
| S | One reviewer approves twice to meet a two-person rule. | Quorum counts distinct authenticated reviewer names; a repeat vote gets 409 ([APPROVALS.md](APPROVALS.md)). | Covered with reviewer keys; without them quorum approvals are refused. |
| T | The reviewer approves something other than what will run. | Approval binds to the effect fingerprint; redemption must match. The review item shows the call's arguments and scope, which the fingerprint covers ([APPROVALS.md](APPROVALS.md#what-a-reviewer-sees)). | Covered. Arguments over 64 KiB are shown as a preview marked `args_truncated`, and values hidden by `LELU_AUDIT_PAYLOAD_MODE` are marked redacted; the fingerprint still covers them. |
| E | A standing grant outlives its purpose or covers more than intended. | Grants need an authenticated reviewer, have a capped TTL (`LELU_MAX_GRANT_TTL`), can be revoked, never override a deny, and are refused for MCP-flagged calls, calls whose arguments carry a canary or a known secret, actors in a denial spike and quorum rules. | Covered. Grants are matched by a linear scan (fine for hundreds). |
| R | A reviewer denies having approved. | Votes, verdicts, grants, redemptions and execution receipts are audited with the reviewer's name. | Covered with reviewer keys. |
| I | Review notifications (Slack, Teams, PagerDuty) leak request details. | Notifications carry the actor, action, reason and arguments (cut to 1,500 characters in chat messages). `LELU_AUDIT_PAYLOAD_MODE=redact` redacts the arguments, and `hash` leaves them out. | Accepted in the default `full` mode: choose channels accordingly. |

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
| R | Decisions happen without a record under load. | Sequence numbers make drops visible; `LELU_AUDIT_BLOCK_ON_FULL` (default `true`) applies backpressure instead of dropping. | Covered, unless an operator sets `LELU_AUDIT_BLOCK_ON_FULL=false`. An outside review measured 41% of events dropped under load with the old drop-on-full default. |
| R | Security-relevant events are never audited. | Failed authentication, rate-limit rejections, token mints and revocations, agent registry changes and vault access are audited ([#117](https://github.com/Lelu-ai/lelu/issues/117), [security_audit.go](../engine/internal/server/security_audit.go)). Repeated authentication failures and rate-limit rejections from one source are written as a first event and a count. | Covered, except a policy synced from the control plane (see section 5). |
| R | A wrapper corrupts audit lines on the way to storage. | `lelu-mcp start` relays whole lines ([#196](https://github.com/Lelu-ai/lelu/issues/196)). `--audit-file` or `LELU_AUDIT_LOG_PATH` makes the engine write audit events to their own file, apart from its logs. | Covered with an audit file. By default `lelu-mcp start` still mixes audit events with log lines on stderr. |
| I | The audit log holds sensitive request data. | Arguments are never stored, only hashed; external evidence only as a reference and digest. `LELU_AUDIT_PAYLOAD_MODE=redact` or `hash` also covers the resource and reason ([AUDIT_RECEIPTS.md](AUDIT_RECEIPTS.md#payload-privacy)). | **Partly** by default: `full` mode stores the call's resource as received, and a reason can quote the call. |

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
