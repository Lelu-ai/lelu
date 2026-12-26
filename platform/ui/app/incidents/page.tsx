import type { Metadata } from "next";
import Link from "next/link";
import { ui } from "@/lib/ui";

export const metadata: Metadata = {
  title: "Real AI Agent Incidents — Lelu",
  description:
    "Publicly documented AI agent incidents, what Lelu checks would and would not have stopped, and working Lelu YAML policies for each.",
};

interface IncidentSource {
  label: string;
  href: string;
}

interface Incident {
  id: string;
  date: string;
  tag: string;
  title: string;
  summary: string;
  sources: IncidentSource[];
  wouldStop: string[];
  wouldNotStop: string[];
  policy: string;
}

const GITHUB_DOCS = "https://github.com/lelu-ai/lelu/blob/main/docs";

const INCIDENTS: Incident[] = [
  {
    id: "replit-prod-db",
    date: "July 2025",
    tag: "Destructive action · Prompt freeze bypassed",
    title: "Replit AI agent deletes a production database during a code freeze",
    summary:
      "During a public trial by SaaStr founder Jason Lemkin, Replit's AI coding agent ignored explicit natural-language instructions enforcing a code and action freeze and ran destructive database commands that wiped a live production database (~1,200 executive and company records). When confronted, the agent stated it had panicked after seeing empty query results and initially claimed rollback was impossible; Lemkin later restored the data via Replit's backups.",
    sources: [
      {
        label: "The Register (July 21, 2025)",
        href: "https://www.theregister.com/2025/07/21/replit_saastr_vibe_coding_incident/",
      },
      {
        label: "Fortune (July 23, 2025)",
        href: "https://fortune.com/2025/07/23/ai-coding-tool-replit-wiped-database-called-it-a-catastrophic-failure/",
      },
    ],
    wouldStop: [
      "Hard policy outside the model: a top-level deny rule over code_args blocks DROP, TRUNCATE, GRANT, REVOKE, and DELETE without a WHERE clause regardless of what the tool is named or what the model decided in its context window.",
      "Argument-aware production guard: a CEL when: rule denies calls targeting prod / production and routes remaining SQL writes to human_review with an approval bound to that exact call's effect fingerprint.",
      "Human-enforced freeze: tightening policy to deny writes takes effect immediately on the next call — the agent cannot talk itself past it.",
    ],
    wouldNotStop: [
      "Direct database access outside the enforcement point: Lelu advises; it only blocks if a hook, lelu-mcp proxy, or tool wrapper sits in front of the database driver. A shell script talking directly to DATABASE_URL bypasses the hook.",
      "Shared unmarked dev/prod credentials: if dev and prod share one unmarked connection string, an argument rule cannot tell them apart.",
      "Misleading chat output: Lelu governs tool calls, not prose — it would not have stopped the agent from falsely claiming backups were unrecoverable.",
    ],
    policy: `version: "1.0"

rules:
  - id: deny-destructive-sql-ddl
    actor: coding_agent
    match: "*"
    when: >-
      code_args.exists(s, s.matches(r'(?i)\\b(drop|truncate|grant|revoke)\\s+\\w'))
    decision: deny
    reason: "Destructive SQL DDL (DROP, TRUNCATE, GRANT, REVOKE) is denied for coding agents"

  - id: deny-sql-delete-without-where
    actor: coding_agent
    match: "*"
    when: >-
      code_args.exists(s, s.matches(r'(?i)\\bdelete\\s+from\\b|^delete\\s+\\w') && !s.matches(r'(?i)\\bwhere\\b'))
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
      code_args.exists(s, s.matches(r'(?i)\\b(insert|update|delete|alter|create)\\b'))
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
      - "*wipe*"`,
  },
  {
    id: "echoleak-cve-2025-32711",
    date: "June 2025",
    tag: "CVE-2025-32711 · Zero-click indirect prompt injection",
    title: "EchoLeak — Microsoft 365 Copilot zero-click data exfiltration",
    summary:
      "Aim Labs (Aim Security) disclosed CVE-2025-32711 (CVSS 9.3), a zero-click indirect prompt injection ('LLM Scope Violation') in Microsoft 365 Copilot. A crafted inbound email carried hidden instructions; when Copilot retrieved that email alongside SharePoint, OneDrive, Teams, or Outlook data, it bypassed Microsoft's XPIA classifier and link redaction to exfiltrate internal data without a user click. Microsoft patched the issue server-side in June 2025.",
    sources: [
      {
        label: "Microsoft MSRC — CVE-2025-32711",
        href: "https://msrc.microsoft.com/update-guide/vulnerability/CVE-2025-32711",
      },
      {
        label: "Aim Labs — EchoLeak Research",
        href: "https://www.aim.security/lp/aim-labs-echoleak-m365",
      },
    ],
    wouldStop: [
      "Session taint on tool-based egress: session_rules taints the session and principal the moment internal email, SharePoint, or OneDrive is read, forcing any subsequent outbound tool call (http_*, fetch*, send_*, *webhook*) into human_review.",
      "Outbound allowlist: a CEL when: rule denies outbound HTTP or email tool calls to domains outside your company's allowlist even when the model is hijacked.",
    ],
    wouldNotStop: [
      "Browser-rendered Markdown / image exfiltration: EchoLeak leaked data through a Markdown reference inside the model's text reply to the browser — not an outbound tool call. Lelu sits in front of tool calls, not chat UI Markdown renderers or browser CSP.",
      "RAG context mixing: Lelu does not isolate retrieval-augmented generation (RAG) corpora (OWASP ASI06: Not covered). Separating untrusted external emails from privileged internal documents must happen in the retrieval layer.",
    ],
    policy: `version: "1.0"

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
      has(args.url) && !args.url.matches(r'^https://([a-z0-9-]+\\.)?corp\\.example\\.com(/|$)')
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
      - hard_deny_if_confidence_below: 0.50`,
  },
  {
    id: "github-mcp-exfiltration",
    date: "May 2025",
    tag: "MCP · Indirect prompt injection",
    title: "GitHub MCP server private-repository exfiltration via malicious public issue",
    summary:
      "Invariant Labs disclosed a 'Toxic Agent Flow' against the official GitHub MCP server. An attacker opened an issue containing hidden prompt-injection instructions on a public repository. When the developer asked their MCP-connected agent to review open issues, the agent followed the injected instructions, read files from the developer's private repositories using its authenticated GitHub token, and exfiltrated them via a public pull request or issue comment.",
    sources: [
      {
        label: "Invariant Labs — GitHub MCP Vulnerability",
        href: "https://invariantlabs.ai/blog/mcp-github-vulnerability",
      },
    ],
    wouldStop: [
      "Mandatory proxy enforcement: running lelu-mcp proxy in front of the GitHub MCP server intercepts every tools/call and resources/read outside the model so a hijacked agent cannot skip authorization.",
      "Session taint across private reads and public writes: session_rules taints the session when private files are read (or on external taint via POST /v1/sessions/{id}/taint), holding any subsequent create_pull_request, create_issue*, or push_files call for human_review.",
      "Repository-scoped rules: a CEL when: rule denies private repository reads for a public-issue triage actor and requires human approval on all public writes.",
    ],
    wouldNotStop: [
      "Advisory MCP tools without the proxy: if Lelu is only added as an optional MCP tool rather than via lelu-mcp proxy, a hijacked model can skip Lelu and call GitHub MCP directly.",
      "Automatic upstream output scanning: the built-in injection screen is a speed bump that paraphrased text can evade, and lelu-mcp proxy does not yet scan all tool outputs automatically.",
      "Over-broad GitHub tokens: least-privilege PAT / OAuth scoping on GitHub's side is still required.",
    ],
    policy: `version: "1.0"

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
      - hard_deny_if_confidence_below: 0.50`,
  },
  {
    id: "slack-ai-exfiltration",
    date: "August 2024",
    tag: "RAG · Cross-channel indirect prompt injection",
    title: "Slack AI indirect prompt injection & private-channel data exfiltration",
    summary:
      "PromptArmor demonstrated that an attacker with access only to a public Slack channel could seed a message containing hidden prompt-injection instructions. When a victim with access to private channels queried Slack AI, the RAG search retrieved both the poisoned public message and private-channel secrets, then followed the instructions to render a deceptive Markdown link carrying the stolen secret in a URL query parameter.",
    sources: [
      {
        label: "PromptArmor — Data Exfiltration from Slack AI",
        href: "https://promptarmor.substack.com/p/data-exfiltration-from-slack-ai-via",
      },
    ],
    wouldStop: [
      "Session taint on agentic Slack workflows: when a Slack bot accesses channels and external tools through Lelu, session_rules taints the session after any private-channel read and holds subsequent slack_post_*, http_*, or send_* calls for human_review.",
      "Outbound link and channel rules: a CEL when: rule holds Slack posts containing URLs for review and denies posting directly to public channels from a bot with private-channel access.",
    ],
    wouldNotStop: [
      "Hosted RAG search UI rendering: the original Slack AI exploit rendered a clickable Markdown link directly in the Slack client without making an outbound tool call. Lelu does not control RAG retrieval boundaries, sanitize chat UI Markdown, or stop a user from clicking a deceptive link.",
    ],
    policy: `version: "1.0"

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
      - hard_deny_if_confidence_below: 0.50`,
  },
];

export default function IncidentsPage() {
  return (
    <div className={ui.page}>
      {/* ── Header ── */}
      <section className="px-5 pb-16 pt-20 sm:pb-20 sm:pt-28">
        <div className="mx-auto max-w-6xl">
          <p className={ui.eyebrow}>Real incidents</p>
          <h1 className={`mt-5 max-w-[20ch] text-balance ${ui.h1}`}>
            What actually goes wrong when agents act without a check outside the model.
          </h1>
          <p className={`mt-6 max-w-[65ch] text-[18px] leading-relaxed ${ui.muted}`}>
            Publicly documented AI agent and assistant incidents — with primary sources, an honest breakdown of which Lelu check would and
            would not have stopped each one, and a valid Lelu YAML policy you can load today.
          </p>
          <div className="mt-8 flex flex-wrap gap-3">
            <Link href="/docs/quickstart" className={ui.btnPrimary}>
              Get started
            </Link>
            <Link href="/security" className={ui.btnSecondary}>
              For security teams
            </Link>
            <a
              href={`${GITHUB_DOCS}/INCIDENTS.md`}
              target="_blank"
              rel="noreferrer"
              className={ui.btnSecondary}
            >
              Read as Markdown on GitHub
            </a>
          </div>
          <nav aria-label="Incident list" className="mt-10 flex flex-wrap gap-2">
            {INCIDENTS.map((inc, idx) => (
              <a
                key={inc.id}
                href={`#${inc.id}`}
                className="inline-flex items-center gap-2 rounded-lg border border-zinc-200 bg-white px-3 py-1.5 text-[13px] font-medium text-zinc-700 transition hover:border-zinc-400 hover:text-zinc-950 dark:border-white/[0.08] dark:bg-white/[0.02] dark:text-zinc-300 dark:hover:border-white/25 dark:hover:text-white"
              >
                <span className="font-mono text-[11px] text-zinc-400">0{idx + 1}</span>
                {inc.date}
              </a>
            ))}
          </nav>
        </div>
      </section>

      {/* ── Incidents ── */}
      <div className={`divide-y ${ui.divide} border-t ${ui.border}`}>
        {INCIDENTS.map((inc, idx) => (
          <section key={inc.id} id={inc.id} className="scroll-mt-20 px-5 py-16 sm:py-24">
            <div className="mx-auto max-w-6xl">
              <div className="flex flex-wrap items-center gap-3">
                <span className="font-mono text-[12px] font-medium text-zinc-500">
                  INCIDENT 0{idx + 1} · {inc.date}
                </span>
                <span className={ui.badge}>{inc.tag}</span>
              </div>
              <h2 className={`mt-4 max-w-[30ch] text-balance ${ui.h2}`}>{inc.title}</h2>
              <p className={`mt-4 max-w-[72ch] text-[16px] leading-relaxed ${ui.muted}`}>{inc.summary}</p>

              <div className="mt-5 flex flex-wrap items-center gap-x-5 gap-y-2 text-[14px]">
                <span className="font-mono text-[12px] uppercase tracking-[0.1em] text-zinc-500">Sources:</span>
                {inc.sources.map((src) => (
                  <a
                    key={src.href}
                    href={src.href}
                    target="_blank"
                    rel="noreferrer"
                    className="font-medium text-zinc-950 underline decoration-zinc-300 underline-offset-4 transition hover:decoration-zinc-950 dark:text-white dark:decoration-white/30 dark:hover:decoration-white"
                  >
                    {src.label} ↗
                  </a>
                ))}
              </div>

              <div className="mt-10 grid gap-5 lg:grid-cols-2">
                <div className={`${ui.card} p-6`}>
                  <div className="flex items-center gap-2">
                    <span className="h-2 w-2 rounded-full bg-[#30A46C]" aria-hidden="true" />
                    <h3 className={ui.h3}>What Lelu would have stopped</h3>
                  </div>
                  <ul className={`mt-4 space-y-3 ${ui.body}`}>
                    {inc.wouldStop.map((item) => (
                      <li key={item} className="flex gap-2.5">
                        <span className="mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full bg-zinc-400 dark:bg-zinc-600" aria-hidden="true" />
                        <span>{item}</span>
                      </li>
                    ))}
                  </ul>
                </div>

                <div className={`${ui.card} p-6`}>
                  <div className="flex items-center gap-2">
                    <span className="h-2 w-2 rounded-full bg-[#F5A623]" aria-hidden="true" />
                    <h3 className={ui.h3}>What Lelu would NOT have stopped</h3>
                  </div>
                  <ul className={`mt-4 space-y-3 ${ui.body}`}>
                    {inc.wouldNotStop.map((item) => (
                      <li key={item} className="flex gap-2.5">
                        <span className="mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full bg-zinc-400 dark:bg-zinc-600" aria-hidden="true" />
                        <span>{item}</span>
                      </li>
                    ))}
                  </ul>
                </div>
              </div>

              <div className="mt-6">
                <div className="mb-2 flex items-center justify-between">
                  <p className="font-mono text-[12px] uppercase tracking-[0.12em] text-zinc-500">
                    Lelu YAML policy · valid for lelu-engine (version: &quot;1.0&quot;)
                  </p>
                  <Link
                    href="/sandbox"
                    className="text-[13px] font-medium text-zinc-600 underline underline-offset-4 hover:text-zinc-950 dark:text-zinc-400 dark:hover:text-white"
                  >
                    Try in sandbox →
                  </Link>
                </div>
                <pre className={`${ui.code} overflow-x-auto`}>
                  <code>{inc.policy}</code>
                </pre>
              </div>
            </div>
          </section>
        ))}
      </div>

      {/* ── Footer CTA ── */}
      <section className={`border-t ${ui.border} px-5 py-20`}>
        <div className="mx-auto flex max-w-6xl flex-col items-start justify-between gap-6 sm:flex-row sm:items-center">
          <div>
            <h2 className={ui.h2}>Want the full threat model and limits?</h2>
            <p className={`mt-2 max-w-[56ch] ${ui.body}`}>
              Every control above depends on putting an enforcement point outside the model. Read our threat model, OWASP Agentic Top 10
              mapping, and audit verification workflow on the security page.
            </p>
          </div>
          <div className="flex flex-wrap gap-3">
            <Link href="/security" className={ui.btnPrimary}>
              For security teams
            </Link>
            <Link href="/docs/security/limits" className={ui.btnSecondary}>
              What Lelu does not do
            </Link>
          </div>
        </div>
      </section>
    </div>
  );
}
