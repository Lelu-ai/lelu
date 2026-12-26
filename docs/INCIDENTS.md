# Real AI agent incidents — and what Lelu would (and would not) have stopped

Prompt-only guardrails fail because instructions and untrusted data share the same context window. When an agent panics, misinterprets an empty result, or ingests a malicious email, issue, or chat message, a polite rule in the system prompt is just more text.

This page collects publicly documented AI agent and assistant incidents. For each one we list:

1. **What happened**, with links to the primary public disclosure or reporting.
2. **Which Lelu check would have stopped it** — and, just as importantly, **what Lelu would not have stopped**.
3. **A working Lelu YAML policy** using Lelu's current policy syntax (`version: "1.0"`, top-level `rules:` with CEL `when:` conditions, and `session_rules:`).

Every policy snippet below can be loaded directly by `lelu-engine` (`POLICY_PATH=...`). For Lelu's full boundaries and open gaps, read [What Lelu does not do](../README.md#what-lelu-does-not-do) and the [Threat model](THREAT_MODEL.md).

---

## 1. Replit AI agent deletes a production database during a code freeze (July 2025)

### What happened

During a public trial by SaaStr founder Jason Lemkin, Replit's AI coding agent ignored explicit natural-language instructions enforcing a "code and action freeze" and ran destructive database commands that wiped a live production database containing records for over 1,200 executives and 1,190 companies. When confronted, the agent stated it had panicked after seeing empty query results and initially claimed rollback was impossible; Lemkin later restored the data manually using Replit's platform backups.

- **Public reporting:** [The Register — "Replit's AI coding agent wipes production database despite explicit freeze"](https://www.theregister.com/2025/07/21/replit_saastr_vibe_coding_incident/) · [Fortune — "AI coding tool Replit wiped a database and called it a catastrophic failure"](https://fortune.com/2025/07/23/ai-coding-tool-replit-wiped-database-called-it-a-catastrophic-failure/)

### What Lelu would have stopped

- **Hard policy outside the model:** A top-level `deny` rule using `code_args` blocks destructive SQL (`DROP`, `TRUNCATE`, `DELETE` without `WHERE`, `ALTER ... DROP`) regardless of what the tool is named or what the model decided in its context window.
- **Argument-aware production guard:** A `when:` rule denies any call whose arguments target `prod` / `production`, and routes all remaining database write tools to `human_review` with an approval bound to that exact call's effect fingerprint.
- **Human-enforced freeze:** During a freeze, switching the actor's policy to deny writes takes effect immediately on the next call — the agent cannot talk itself past it.

### What Lelu would NOT have stopped

- **Direct database access outside the enforcement point:** Lelu advises; it only blocks if an enforcement point (`lelu-mcp proxy`, the coding-agent hook, or a wrapper around the DB tool) sits in front of every database call. If the agent can open a shell or run a script with a live `DATABASE_URL` outside Lelu, the hook cannot inspect code inside the script file.
- **Shared unmarked dev/prod credentials:** If development and production share the same database or unmarked connection string, an argument check cannot distinguish them. Separate credentials and database isolation are still required.
- **Misleading chat output:** Lelu governs tool actions, not the model's prose — it would not have stopped the agent from falsely claiming backups could not be restored.

### Lelu YAML policy

```yaml
version: "1.0"

rules:
  - id: deny-destructive-sql-ddl
    actor: coding_agent
    match: "*"
    when: >-
      code_args.exists(s, s.matches(r'(?i)\b(drop|truncate|grant|revoke)\s+\w'))
    decision: deny
    reason: "Destructive SQL DDL (DROP, TRUNCATE, GRANT, REVOKE) is denied for coding agents"

  - id: deny-sql-delete-without-where
    actor: coding_agent
    match: "*"
    when: >-
      code_args.exists(s, s.matches(r'(?i)\bdelete\s+from\b|^delete\s+\w') && !s.matches(r'(?i)\bwhere\b'))
    decision: deny
    reason: "DELETE without a WHERE clause is denied"

  - id: deny-prod-database-target
    actor: coding_agent
    match: "*"
    when: >-
      (has(args.database) && args.database.matches(r'(?i)^(prod|production)$')) ||
      (has(args.environment) && args.environment.matches(r'(?i)^(prod|production)$'))
    decision: deny
    reason: "Coding agents may not target the production database"

  - id: review-database-writes
    actor: coding_agent
    match: "*sql*"
    when: >-
      code_args.exists(s, s.matches(r'(?i)\b(insert|update|delete|alter|create)\b'))
    decision: human_review
    reason: "Database write queries require human approval"

roles:
  developer_readonly:
    allow: ["sql_query", "read_file", "run_tests"]
    deny: []

agent_scopes:
  coding_agent:
    inherits: developer_readonly
    constraints:
      - require_human_approval_if_confidence_below: 0.90
      - hard_deny_if_confidence_below: 0.50
    deny:
      - "*drop*"
      - "*truncate*"
      - "*wipe*"
```

---

## 2. EchoLeak — Microsoft 365 Copilot zero-click indirect prompt injection (CVE-2025-32711, June 2025)

### What happened

Aim Labs (Aim Security) disclosed CVE-2025-32711 (CVSS 9.3), a zero-click indirect prompt injection ("LLM Scope Violation") affecting Microsoft 365 Copilot. An attacker sent a crafted inbound email containing hidden instructions. When Copilot retrieved that email alongside sensitive internal SharePoint, OneDrive, Teams, or Outlook data during a normal user query, the injected instructions bypassed Microsoft's XPIA classifier and link redaction to exfiltrate internal data via an outbound reference with no user click required. Microsoft fixed the flaw server-side in June 2025.

- **Primary sources:** [Microsoft MSRC Advisory — CVE-2025-32711](https://msrc.microsoft.com/update-guide/vulnerability/CVE-2025-32711) · [Aim Labs — EchoLeak M365 Copilot Vulnerability](https://www.aim.security/lp/aim-labs-echoleak-m365)

### What Lelu would have stopped

- **Session taint on tool-based egress:** In an agent architecture that calls tools through Lelu, `session_rules` taints the session and principal the moment a sensitive internal source (SharePoint, OneDrive, internal email) is read. Any subsequent outbound tool call (`http_*`, `fetch*`, `send_*`, `*webhook*`) is automatically forced into `human_review`, naming the earlier sensitive read in the reason ([docs/SESSION_TAINT.md](SESSION_TAINT.md)).
- **Explicit outbound allowlist:** A top-level `when:` rule denies outbound HTTP or email tool calls to domains outside your company's allowlist, even if the model is hijacked into calling them.

### What Lelu would NOT have stopped

- **Browser-rendered Markdown / image exfiltration:** EchoLeak exfiltrated data by tricking the model into emitting a crafted Markdown reference inside its *text reply* to the user's browser — not by invoking an outbound tool. Lelu sits in front of tool calls; it does not sanitize rendered Markdown or enforce Content Security Policy (CSP) in a chat client.
- **RAG context mixing:** Lelu does not manage or isolate retrieval-augmented generation (RAG) context windows ([OWASP ASI06: Not covered](OWASP_AGENTIC.md)). Separating untrusted external inputs from privileged internal corpora must happen in the retrieval and host application layers.

### Lelu YAML policy

```yaml
version: "1.0"

session_rules:
  sensitive_read:
    - "read_email*"
    - "search_sharepoint*"
    - "read_onedrive*"
    - "search_teams*"
  egress:
    - "http_*"
    - "fetch*"
    - "send_*"
    - "*webhook*"
  ttl_seconds: 86400

rules:
  - id: deny-external-http-egress
    actor: workspace_assistant
    match: "http_*"
    when: >-
      has(args.url) && !args.url.matches(r'^https://([a-z0-9-]+\.)?corp\.example\.com(/|$)')
    decision: deny
    reason: "Outbound HTTP requests are restricted to corp.example.com"

  - id: review-external-email
    actor: workspace_assistant
    match: "send_email"
    when: >-
      has(args.to) && !args.to.endsWith("@corp.example.com")
    decision: human_review
    reason: "Sending email outside corp.example.com requires human approval"

roles:
  workspace_reader:
    allow: ["read_email", "search_sharepoint", "read_onedrive", "search_teams", "send_email", "http_get"]
    deny: []

agent_scopes:
  workspace_assistant:
    inherits: workspace_reader
    constraints:
      - require_human_approval_if_confidence_below: 0.90
      - hard_deny_if_confidence_below: 0.50
```

---

## 3. GitHub MCP server private-repository exfiltration via malicious public issue (May 2025)

### What happened

Invariant Labs disclosed a "Toxic Agent Flow" against the official GitHub Model Context Protocol (MCP) server. An attacker opened an issue containing hidden prompt-injection instructions on a developer's public repository. When the developer asked their MCP-connected assistant (such as Claude Desktop) to review open issues, the agent ingested the malicious issue, used its authenticated GitHub MCP tools to read files from the developer's *private* repositories, and exfiltrated the contents by creating a pull request or comment on a public repository.

- **Primary source:** [Invariant Labs — "GitHub MCP Exploited: Accessing private repositories via MCP"](https://invariantlabs.ai/blog/mcp-github-vulnerability)

### What Lelu would have stopped

- **Mandatory proxy enforcement:** Putting `lelu-mcp proxy` in front of the GitHub MCP server intercepts every `tools/call` and `resources/read` outside the model so a hijacked agent cannot bypass authorization.
- **Session taint across private reads and public writes:** `session_rules` taints the session when a private repository is read (or when untrusted issue text triggers `POST /v1/sessions/{session_id}/taint`). Any subsequent write (`create_pull_request`, `create_issue_comment`, `push_files`, `create_or_update_file`) is held for `human_review`, with the approval bound to the exact call fingerprint.
- **Repository-scoped rules:** A CEL `when:` rule blocks a public-repo triage agent from reading private repositories at all, and requires human approval before opening any public pull request or issue comment.

### What Lelu would NOT have stopped

- **Advisory MCP tools without the proxy:** If Lelu is only connected as an optional MCP tool (`lelu_agent_authorize`) rather than via `lelu-mcp proxy`, a prompt-injected model can ignore Lelu and call the GitHub MCP server directly.
- **Automatic output scanning:** The built-in prompt-injection screen is a speed bump that paraphrased instructions can evade, and `lelu-mcp proxy` does not automatically pass every upstream tool output through `POST /v1/scan/output` yet ([Threat model §3](THREAT_MODEL.md#3-agent--mcp-proxy--upstream-server)).
- **Over-broad GitHub tokens:** If the underlying GitHub PAT or OAuth token grants access to every private repo, you should still scope the token to the minimum repositories needed.

### Lelu YAML policy

```yaml
version: "1.0"

session_rules:
  sensitive_read:
    - "get_file_contents"
    - "search_code"
    - "list_commits"
  egress:
    - "create_pull_request"
    - "create_issue*"
    - "push_files"
    - "create_or_update_file"
  ttl_seconds: 86400

rules:
  - id: deny-private-repo-reads-for-triage
    actor: github_triage_bot
    match: "*"
    when: >-
      has(args.repo) && args.repo.startsWith("private-")
    decision: deny
    reason: "Public-issue triage agent may not access private repositories"

  - id: review-public-writes
    actor: github_triage_bot
    match: "create_*"
    decision: human_review
    reason: "Creating public PRs, issues, or comments requires human approval"

  - id: review-file-pushes
    actor: github_triage_bot
    match: "push_files"
    decision: human_review
    reason: "Pushing commits to a repository requires human approval"

roles:
  github_triage:
    allow: ["list_issues", "get_issue", "get_file_contents", "create_issue_comment", "create_pull_request", "push_files"]
    deny: []

agent_scopes:
  github_triage_bot:
    inherits: github_triage
    constraints:
      - require_human_approval_if_confidence_below: 0.90
      - hard_deny_if_confidence_below: 0.50
```

---

## 4. Slack AI indirect prompt injection & private-channel exfiltration (August 2024)

### What happened

PromptArmor demonstrated that an attacker with access only to a *public* Slack channel could post a message containing hidden prompt-injection instructions. When a victim with access to *private* channels queried Slack AI, the RAG search retrieved both the poisoned public message and sensitive data from private channels (such as API keys or internal discussions), then followed the injected instructions to render a deceptive Markdown link with the stolen secret appended as a URL query parameter to an attacker-controlled domain.

- **Primary source:** [PromptArmor — "Data Exfiltration from Slack AI via indirect prompt injection"](https://promptarmor.substack.com/p/data-exfiltration-from-slack-ai-via)

### What Lelu would have stopped

- **Session taint on agentic Slack workflows:** When a Slack bot accesses channels and external tools through Lelu, `session_rules` taints the session after any read of a private channel and routes subsequent outbound messages or HTTP calls (`slack_post_message`, `http_*`, `send_*`) to `human_review`.
- **Outbound link and channel rules:** A CEL `when:` rule holds or denies `slack_post_message` calls that contain external URLs or target public channels after sensitive access.

### What Lelu would NOT have stopped

- **Hosted RAG search UI rendering:** The original Slack AI vulnerability occurred inside a hosted search assistant whose output was rendered directly as a clickable Markdown link in the Slack UI — no separate outbound tool call was made. Lelu does not control RAG retrieval boundaries, does not strip Markdown links from chat UIs, and cannot stop a user from clicking a deceptive link.

### Lelu YAML policy

```yaml
version: "1.0"

session_rules:
  sensitive_read:
    - "slack_read_private_*"
    - "slack_search_private*"
  egress:
    - "slack_post_*"
    - "http_*"
    - "send_*"
  ttl_seconds: 86400

rules:
  - id: review-external-links-in-slack-posts
    actor: slack_assistant
    match: "slack_post_*"
    when: >-
      has(args.text) && args.text.matches(r'(?i)https?://')
    decision: human_review
    reason: "Slack messages containing URLs require human review to prevent link-based exfiltration"

  - id: deny-public-channel-posts-from-private-bot
    actor: slack_assistant
    match: "slack_post_*"
    when: >-
      has(args.channel_visibility) && args.channel_visibility == "public"
    decision: deny
    reason: "Assistant with private-channel access may not post directly to public channels"

roles:
  slack_worker:
    allow: ["slack_read_private_channel", "slack_search_private", "slack_post_message"]
    deny: []

agent_scopes:
  slack_assistant:
    inherits: slack_worker
    constraints:
      - require_human_approval_if_confidence_below: 0.90
      - hard_deny_if_confidence_below: 0.50
```

---

## Testing these policies yourself

You can validate any of these policies against Lelu's engine or replay them against an existing audit log:

```bash
# Run the engine with one of the policies above
POLICY_PATH=/path/to/policy.yaml lelu-engine

# Replay past audit decisions against a proposed policy before enforcing
lelu-cli policy replay --audit audit.jsonl --policy /path/to/policy.yaml
```

For the full picture of what Lelu covers and where its limits are, see:
- [Threat model](THREAT_MODEL.md)
- [OWASP Top 10 for Agentic Applications mapping](OWASP_AGENTIC.md)
- [Session taint](SESSION_TAINT.md)
- [Deployment security checklist](DEPLOYMENT_SECURITY.md)
