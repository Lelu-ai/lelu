# Lelu and the OWASP Top 10 for Agentic Applications

The [OWASP Top 10 for Agentic Applications](https://genai.owasp.org/resource/owasp-top-10-for-agentic-applications/)
(2026 edition, published by the OWASP GenAI Security Project on
[9 December 2025](https://genai.owasp.org/2025/12/09/owasp-top-10-for-agentic-applications-the-benchmark-for-agentic-security-in-the-age-of-autonomous-ai/))
lists ten risks, ASI01 to ASI10. This page says, for each one, how much of it
Lelu addresses and where the limits are.

Lelu is an authorization and approval layer: it decides whether an agent's
action may run, asks a person when policy says so, and keeps a signed record.
Several of the ten risks are about things Lelu does not touch (model behaviour,
memory, agent-to-agent messaging). Those are marked **not covered**. "Covered"
never means "solved"; it means Lelu has a control aimed at the risk, with the
limits listed.

The controls depend on configuration. A deployment where the agent holds the
only API key, or where the engine is reachable only through an MCP tool the
model may skip, gets much less than this table says. Human reviews cannot be
approved at all until reviewer credentials are configured. See
[What Lelu does not do](../README.md#what-lelu-does-not-do),
[DEPLOYMENT_SECURITY.md](DEPLOYMENT_SECURITY.md) and the
[threat model](THREAT_MODEL.md). Last checked against `main` on
29 December 2026.

| Risk | Status | What Lelu does | Limits |
|---|---|---|---|
| **ASI01 Agent Goal Hijack** | Partly covered | Lelu cannot stop a hijack; it limits what a hijacked agent can do. Policy, human review and [session taint](SESSION_TAINT.md) apply whatever the agent's goal is. An injection screen checks the request, its arguments and its scope, after undoing common encodings; it can only make a decision stricter. You can add a [classifier](INJECTION_CLASSIFIER.md) to it. [`lelu-mcp proxy`](MCP_SERVER.md#what-the-proxy-screens-on-the-way-back) also scans tool output, resources and prompts by default, wraps tool output and resources as untrusted, and taints the session when a scan is flagged. | The injection screen is a speed bump, not a security boundary: paraphrase, or a language it has no phrases for, gets past it. Flagged tool output is marked, not removed (flagged `structuredContent` is removed). The proxy does not scan resource and prompt listings ([#226](https://github.com/Lelu-ai/lelu/issues/226)). Tool output is scanned only for servers behind the proxy. |
| **ASI02 Tool Misuse & Exploitation** | Covered (the core of Lelu), with limits | Tool calls are authorized against policy before they run: allow, deny, human review or a redirect to a safer tool. Enforcement points outside the model: the [Claude Code and Codex hooks](../plugin-claude-code), [`lelu-mcp proxy`](MCP_SERVER.md#enforce-on-another-mcp-server-lelu-mcp-proxy), gateways. Rules can check arguments with `when:` conditions in YAML ([example](../config/argument-conditions.yaml)), Rego or [Cedar](CEDAR.md). [Session taint](SESSION_TAINT.md) reviews egress after a sensitive read. Approvals are [bound to the exact call](APPROVALS.md). | The engine advises: a client calling the REST API directly can ignore the answer. A YAML rule without a `when:` condition matches the action name only. The hooks start in shadow mode, which records and does not block, until you turn enforcement on. The hooks allow MCP tool calls except after a sensitive read; put the proxy in front of a server to check each call. |
| **ASI03 Identity & Privilege Abuse** | Partly covered | Agents, reviewers and admins have separate credentials (`LELU_AGENT_KEYS`, `LELU_REVIEWER_KEYS`, `LELU_ADMIN_KEY`); an agent key cannot change policy or approve reviews. An agent proves its identity with a workload token (`X-Lelu-Agent-Token`, from the engine or an [OIDC issuer you trust](AGENT_IDENTITY.md)) or an agent key named after it, and `LELU_REQUIRE_VERIFIED_ACTOR=deny` refuses the rest. [On-behalf-of checks](ON_BEHALF_OF.md) allow a call only if both the agent and the verified user may make it. Agents can be registered, suspended and revoked (`/v1/agents`); short-lived scoped tokens can be minted and revoked (`/v1/tokens`). | These are settings, not defaults. With only `API_KEY` set, the key the agent holds is an admin key and can change policy (it still cannot approve a review). Unless `LELU_REQUIRE_VERIFIED_ACTOR` is set, an unproven actor name is accepted and recorded as unverified. The OAuth token vault is experimental. |
| **ASI04 Agentic Supply Chain Vulnerabilities** | Partly covered | MCP tool definitions are pinned, including schemas and annotations; a changed definition goes to human review until someone accepts it. Definitions are scanned for injected instructions, and server names are checked for typosquats ([mcptools](../engine/internal/mcptools)). The MCP proxy hides tools that fail these checks from the model. Lelu's own releases ship checksums and build provenance ([security roadmap](SECURITY_ROADMAP.md#4-supply-chain)). | The first definition seen is trusted if its scan is clean, so a server that is malicious from the start can be pinned. Pinning applies to calls that carry the tool definition (the MCP proxy does; a bare SDK call may not). Lelu does not vet models, packages, skills or plugins the agent itself uses. |
| **ASI05 Unexpected Code Execution (RCE)** | Partly covered | The `lelu-mcp` starter policies deny shell, code and SQL execution by default; the coding-agent preset sends package installs to review. The plugin hook analyses shell commands after expansion (`rm -rf $HOME`, reordered flags), including the command inside `bash -c '…'`, `sh -c` and `eval` and those run by `find -exec` and `xargs`, and asks or blocks. A script built at run time (`bash -c "$(curl …)"`) goes to review. | Lelu is not a sandbox. The shell analyzer does not look inside script files, `ssh host '…'`, `docker exec` (except for the database commands it knows) or other languages (`python -c`), and cannot see what a program does once it runs. |
| **ASI06 Memory & Context Poisoning** | Not covered | — | Lelu does not manage or inspect agent memory or a retrieval store. The MCP proxy scans what a server returns before it enters the context (see ASI01), which does not protect anything already stored. |
| **ASI07 Insecure Inter-Agent Communication** | Not covered | Workload tokens let the engine tell agents apart. One agent can delegate to another only if a `can_delegate` policy rule allows it, and gets a short-lived token (`POST /v1/agent/delegate`). Calls made with it are held to the granted actions and to what the delegating agent may do itself ([DELEGATION.md](DELEGATION.md)). | Lelu does not authenticate or protect messages between agents. A sub-agent that leaves its delegation token out is limited only by its own policy. Unless `LELU_REQUIRE_VERIFIED_ACTOR` is set, a delegator nothing proves is accepted and recorded as unverified. |
| **ASI08 Cascading Failures** | Partly covered | Per-tenant rate limits; identical pending reviews are merged and [pending reviews are capped](APPROVALS.md#queue-limits) per actor and per credential, so an agent cannot flood reviewers without limit; the plugin's loop detection and session time budget ask a person to check in on a runaway session; behavioural anomaly detection flags denial spikes; the MCP proxy, and the hooks in enforce mode, do not let a call through unchecked when the engine or daemon is unreachable. | No circuit breaker between agents. In shadow mode the hooks let calls through when the daemon is unreachable. Codex runs the tool if the hook itself crashes unless the hook sets `onFailure: "block"`. The engine is a single process ([#228](https://github.com/Lelu-ai/lelu/issues/228)). |
| **ASI09 Human-Agent Trust Exploitation** | Partly covered | A reviewer sees the call itself (action, resource, arguments) and [which checks held it](APPROVALS.md#why-the-call-was-held), not only the agent's description. The approval is bound to that exact call (effect fingerprint) and redeemed once, so an agent cannot get one thing approved and run another. Approving needs a reviewer credential, and the reviewer's identity comes from it, not the request; two-person rules need two distinct reviewers; standing grants are bounded and revocable. | Lelu cannot make a reviewer read carefully. Arguments over 64 KiB are shown as a marked preview, and redaction can hide values. On a local install the reviewer key is by default a file that an agent with shell access as the same user can read. The hooks' own prompts are the agent host's permission prompts, without reviewer credentials. |
| **ASI10 Rogue Agents** | Partly covered | [Shadow-agent detection](SHADOW_AGENT_DETECTOR.md) and an inventory of non-human identities ([nhi](../engine/internal/nhi), experimental), which also flags agents whose tools together [could leak data](POLICIES.md#risky-tool-combinations-combo-01); behavioural baselines and reputation; agents can be suspended or revoked; every engine decision is in a signed, hash-chained audit log that `lelu-cli audit verify` checks. | Detection is heuristic, and only sees agents that call Lelu. An unregistered agent using a shared API key looks like any other caller unless `LELU_REQUIRE_VERIFIED_ACTOR` is set. The hooks' local ledger is not signed. |

## Producing evidence

`lelu-cli audit evidence` turns an audit log into a bundle for reviewers: chain
verification, decision counts, every human review with its reviewers, standing
grants, redemptions, execution receipts and policy versions. See
[EVIDENCE.md](EVIDENCE.md).

## Sources

- OWASP GenAI Security Project, [OWASP Top 10 for Agentic Applications](https://genai.owasp.org/resource/owasp-top-10-for-agentic-applications/).
- OWASP GenAI Security Project, [announcement, 9 December 2025](https://genai.owasp.org/2025/12/09/owasp-top-10-for-agentic-applications-the-benchmark-for-agentic-security-in-the-age-of-autonomous-ai/).

Check the OWASP document for the exact wording of each risk; the names above
follow it as published.
