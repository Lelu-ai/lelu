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

The controls depend on configuration. A deployment without
`LELU_REVIEWER_KEYS`, or with the engine reachable only through an MCP tool the
model may skip, gets much less than this table says. See
[What Lelu does not do](../README.md#what-lelu-does-not-do),
[DEPLOYMENT_SECURITY.md](DEPLOYMENT_SECURITY.md) and the
[threat model](THREAT_MODEL.md).

| Risk | Status | What Lelu does | Limits |
|---|---|---|---|
| **ASI01 Agent Goal Hijack** | Partly covered | Lelu cannot stop a hijack; it limits what a hijacked agent can do. Policy, human review and session taint apply whatever the agent's goal is. A phrase-based injection screen checks the request, its arguments and its scope and can only make a decision stricter. | The injection screen is a speed bump: English phrases only, easy to paraphrase or encode (README). Tool output is not screened by the MCP proxy (`POST /v1/scan/output` exists but nothing calls it automatically). |
| **ASI02 Tool Misuse & Exploitation** | Covered (the core of Lelu), with limits | Every tool call is authorized against policy before it runs: allow, deny, human review or a redirect to a safer tool. Enforcement points the model cannot skip: the [Claude Code and Codex hooks](../plugin-claude-code), [`lelu-mcp proxy`](../docs/MCP_SERVER.md#enforce-on-another-mcp-server-lelu-mcp-proxy), gateways. Argument-aware rules in Rego. [Session taint](SESSION_TAINT.md) reviews egress after a sensitive read. Approvals are [bound to the exact call](APPROVALS.md). | YAML rules match action names; argument conditions in YAML are [#143](https://github.com/Lelu-ai/lelu/issues/143). The engine advises: a client calling the REST API directly can ignore the answer. |
| **ASI03 Identity & Privilege Abuse** | Partly covered | Workload tokens (`X-Lelu-Agent-Token`, RS256) verify an agent's identity; agents can be registered, suspended and revoked (`/v1/agents`). Short-lived scoped tokens can be minted and revoked (`/v1/tokens`). Reviewer secrets separate approval from the agent's key. Grants and approvals record who granted what. | Without a workload token the actor name is self-asserted ([#128](https://github.com/Lelu-ai/lelu/issues/128)). In the default single-key mode the agent's key can also change policy and approve reviews ([#127](https://github.com/Lelu-ai/lelu/issues/127)). The OAuth token vault is experimental. |
| **ASI04 Agentic Supply Chain Vulnerabilities** | Partly covered | MCP tool definitions are pinned; changed descriptions or schemas are flagged as drift; descriptions are scanned for injected instructions; server names are checked for typosquats ([mcptools](../engine/internal/mcptools)). Lelu's own releases ship checksums and build provenance ([security roadmap](SECURITY_ROADMAP.md#4-supply-chain)). | Pinning applies to calls that carry the tool definition (the MCP proxy does; a bare SDK call may not). [#147](https://github.com/Lelu-ai/lelu/issues/147) is still open. Lelu does not vet models, packages or plugins the agent itself uses. |
| **ASI05 Unexpected Code Execution (RCE)** | Partly covered | The starter policies deny shell, code and SQL execution by default. The plugin hook analyses shell commands after expansion (`rm -rf $HOME`, reordered flags) and asks or blocks; package installs go to review. | Lelu is not a sandbox. The shell analyzer does not look inside `bash -c '…'` strings or script files, and cannot see what a program does once it runs. |
| **ASI06 Memory & Context Poisoning** | Not covered | — | Lelu does not manage or inspect agent memory or retrieved context. The injection screen sees only what is sent to the engine. |
| **ASI07 Insecure Inter-Agent Communication** | Not covered | Workload tokens let the engine tell agents apart. | Lelu does not authenticate or protect messages between agents, and delegation chains between agents are not modelled yet. |
| **ASI08 Cascading Failures** | Partly covered | Per-tenant rate limits; the plugin's retry-storm detection and session budget stop runaway sessions; behavioural anomaly detection flags denial spikes; enforcement points fail closed when the engine or daemon is unreachable. | No circuit breaker between agents. The review queue can be flooded ([#112](https://github.com/Lelu-ai/lelu/issues/112)). Codex runs the tool if the hook itself crashes unless the hook sets `onFailure: "block"`. |
| **ASI09 Human-Agent Trust Exploitation** | Partly covered | The approval a person gives is bound to the exact call (effect fingerprint) and redeemed once, so an agent cannot get one thing approved and run another. Reviewer identity comes from a reviewer secret, not the request; two-person rules need two distinct reviewers; standing grants are bounded and revocable. | The review item shows the payload fingerprint, not the arguments, so a reviewer can be shown a misleading reason and cannot check it (no issue yet). Without `LELU_REVIEWER_KEYS`, review is self-service. |
| **ASI10 Rogue Agents** | Partly covered | Shadow-agent detection and an inventory of non-human identities ([nhi](../engine/internal/nhi), experimental); behavioural baselines and reputation; agents can be suspended or revoked; every decision is in a signed, hash-chained audit log that `lelu-cli audit verify` checks. | Detection is heuristic. An unregistered agent using a shared API key looks like any other caller until [#127](https://github.com/Lelu-ai/lelu/issues/127) and [#128](https://github.com/Lelu-ai/lelu/issues/128) land. |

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
