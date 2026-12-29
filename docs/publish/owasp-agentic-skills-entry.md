# OWASP Agentic Skills Top 10: entry for `solutions.md`

Draft, not submitted. Target: a pull request to
[OWASP/www-project-agentic-skills-top-10](https://github.com/OWASP/www-project-agentic-skills-top-10),
changing `solutions.md` only. The entry follows the template at the bottom of
that file. Contributions there are licensed CC-BY-SA-4.0.

**PR title:** `docs(solutions): add Lelu (authorization and approval for agent tool calls)`

## 1. Summary table row

Goes between AgentMint and Nobulex.

```markdown
| [Lelu](https://github.com/Lelu-ai/lelu)| MIT     | AST03, AST09                                    | Go, TypeScript, Python |
```

## 2. Entry

Goes between the AgentMint and Nobulex sections.

```markdown
## Lelu

**Description:** Authorization engine for AI agent tool calls. It checks each call against a policy and returns allow, deny, human review, or a redirect to another tool. It is used through a hook for Claude Code and Codex CLI, a proxy in front of MCP servers, or SDKs. A separate OpenClaw plugin applies a built-in rule set.

**License:** MIT  
**Repository:** [https://github.com/Lelu-ai/lelu](https://github.com/Lelu-ai/lelu)  
**Install:** `npx -y lelu-mcp setup` (Claude Code and Codex CLI hook), `npx -y lelu-mcp proxy -- <server command>` (MCP proxy) or `openclaw plugins install lelu-openclaw` (OpenClaw)  
**Dependencies:** 3 direct npm dependencies for `lelu-mcp` (@modelcontextprotocol/sdk, undici, zod). It downloads a prebuilt Go binary from the project's GitHub releases and verifies its checksum. Node.js 20 or later.

### AST Risks Addressed

**AST03 — Over-Privileged Skills:** Applies a policy at runtime to the tool calls an agent makes, whichever skill or instruction caused them. The hook asks before reading credential files, fetching from hosts that are not on an allowlist, or running commands that cannot be undone, and denies recursive deletes of protected paths. After a sensitive read, later egress in the same session goes to review. In the engine and proxy, rules can match a call's arguments, and a human approval is bound to the exact call and used once.

**AST09 — No Governance:** The engine writes each decision to a signed, hash-chained audit log that can be verified offline with `lelu-cli audit verify`. Reviews can require named reviewers or a quorum. Agents can be registered, suspended and revoked, and unregistered agents that call the engine are flagged.

### Risks Not Addressed

**AST01 — Malicious Skills:** Partial. It can block or hold an action that a malicious skill causes. It does not scan, classify or vet skills.  
**AST02 — Supply Chain Compromise:** Not addressed. It does not verify the provenance of skills or their dependencies.  
**AST04 — Insecure Metadata:** Not addressed. It does not read skill manifests or frontmatter.  
**AST05 — Untrusted External Instructions:** Partial. The MCP proxy scans tool output for injected instructions and marks it as untrusted. Content an agent fetches by other means is not scanned.  
**AST06 — Weak Isolation:** Not addressed. It is not a sandbox or container.  
**AST07 — Update Drift:** Not addressed for skills. It pins MCP tool definitions and holds changed ones for review, but does not pin or re-verify skill versions.  
**AST08 — Poor Scanning:** Not addressed. It is not a skill scanner.  
**AST10 — Cross-Platform Reuse:** Not addressed. It does not define or validate a skill format.

### Known Limitations

- Policy applies to agents and tool calls, not to individual skills. It does not know which skill caused a call, and it keeps no inventory of installed skills.
- It only sees calls routed through the hook, the proxy or an SDK. An SDK or REST client can ignore the decision.
- The hook starts in shadow mode, which records and does not block, until the user turns enforcement on.
- The hook makes its decisions locally, without the engine. Its ledger is not signed, and it allows MCP tool calls except after a sensitive read; the proxy covers those.
- The OpenClaw plugin matches known dangerous patterns, so a command written to avoid them can get through. It does not connect to the engine and has no signed audit log.
- The hook's shell analysis does not see inside script files or code in other languages, such as `python -c`.
- The built-in injection scan uses phrases and heuristics, and can be evaded by paraphrasing.
- The engine runs as a single process, without high availability.

### Framework Integration

Hook for Claude Code and Codex CLI on Linux and macOS. Codex hooks cannot ask the user, so calls that would need approval are blocked there. The OpenClaw plugin runs before each tool call and blocks it or asks for approval in chat. The MCP proxy runs in front of local (stdio) or remote (HTTP) MCP servers. TypeScript, Python and Go SDKs, with examples for LangChain, CrewAI, Semantic Kernel, Strands Agents and Amazon Bedrock. A hosted version of the engine is also available.

---
```

## 3. Pull request description

```markdown
## Description
Adds Lelu (MIT), an authorization engine for AI agent tool calls, to the open source tools catalogue. I maintain Lelu. The entry lists AST03 and AST09 as addressed, AST01 and AST05 as partial, and the other risks as not addressed.

## Type of Change
- [x] Documentation update

## Changes Made
- `solutions.md`: one row in the summary table and one section, between AgentMint and Nobulex.
- No other files changed.

## AST Impact
- **AST Numbers Affected**: AST03, AST09 (addressed); AST01, AST05 (partial)
- **Risk Areas**: Over-Privileged Skills, No Governance
- **Severity Changes**: none

## Additional Notes
Lelu acts on tool calls at runtime. It does not scan skills, attribute a call to a skill or keep a skill inventory; the entry says so under Known Limitations. Happy to revise any wording.

By submitting this pull request, you agree that your contributions will be licensed under the CC-BY-SA-4.0 license.
```

Fill in the template's Testing and Checklist boxes yourself, ticking only what
you have done.
