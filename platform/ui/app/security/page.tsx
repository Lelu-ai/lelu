import type { Metadata } from "next";
import Link from "next/link";
import { ui } from "@/lib/ui";

export const metadata: Metadata = {
  title: "For Security Teams — Lelu",
  description:
    "Threat model, OWASP Top 10 for Agentic Applications mapping, EU AI Act logging and human oversight, signed audit receipts, Merkle checkpoints, evidence bundles, SIEM export, and policy replay.",
};

const GITHUB_DOCS = "https://github.com/lelu-ai/lelu/blob/main/docs";

const OWASP_ROWS: {
  id: string;
  name: string;
  status: "Covered" | "Partly covered" | "Not covered";
  control: string;
  limit: string;
}[] = [
  {
    id: "ASI01",
    name: "Agent Goal Hijack",
    status: "Partly covered",
    control: "Policy, human review, session taint, and a phrase/heuristic injection screen limit what a hijacked agent can do.",
    limit: "Cannot prevent a hijack; the injection screen is a speed bump, not a security boundary.",
  },
  {
    id: "ASI02",
    name: "Tool Misuse & Exploitation",
    status: "Covered",
    control: "Every tool call is authorized before it runs via hooks, lelu-mcp proxy, or gateway; CEL when: / Rego / Cedar rules; exact-call approval binding; session taint.",
    limit: "The engine advises — an enforcement point outside the model must obey the decision.",
  },
  {
    id: "ASI03",
    name: "Identity & Privilege Abuse",
    status: "Partly covered",
    control: "Verified agent workload tokens (X-Lelu-Agent-Token, OIDC/SPIFFE), agent registry suspension/revocation, short-lived scoped tokens, separate reviewer secrets.",
    limit: "Requires LELU_REQUIRE_VERIFIED_ACTOR and separated agent/reviewer/admin keys in production.",
  },
  {
    id: "ASI04",
    name: "Agentic Supply Chain Vulnerabilities",
    status: "Partly covered",
    control: "MCP tool definition pinning and drift detection, description injection scanning, server typosquat checks; signed Lelu releases with checksums.",
    limit: "Pinning applies when calls carry definitions (the MCP proxy does). Does not vet models or third-party packages.",
  },
  {
    id: "ASI05",
    name: "Unexpected Code Execution (RCE)",
    status: "Partly covered",
    control: "Starter policies deny shell/code/SQL execution by default; plugin hook performs expansion-aware shell analysis (e.g. rm -rf $HOME).",
    limit: "Lelu is not a sandbox; the hook cannot inspect inside bash -c strings or script files.",
  },
  {
    id: "ASI06",
    name: "Memory & Context Poisoning",
    status: "Not covered",
    control: "—",
    limit: "Lelu does not manage or inspect agent memory or RAG retrieval context.",
  },
  {
    id: "ASI07",
    name: "Insecure Inter-Agent Communication",
    status: "Not covered",
    control: "Workload tokens distinguish agents at the engine.",
    limit: "Does not authenticate or protect direct agent-to-agent messages.",
  },
  {
    id: "ASI08",
    name: "Cascading Failures",
    status: "Partly covered",
    control: "Per-tenant rate limits, plugin retry-storm detection and session budgets, denial-spike anomaly flags, fail-closed hooks and proxy.",
    limit: "No cross-agent circuit breaker; review queue flooding protection is tracked in #112.",
  },
  {
    id: "ASI09",
    name: "Human-Agent Trust Exploitation",
    status: "Partly covered",
    control: "Approvals bind to the exact call via effect fingerprint and redeem once; reviewer identity comes from LELU_REVIEWER_KEYS; multi-reviewer quorum and bounded grants.",
    limit: "Review items show the payload fingerprint rather than raw arguments; requires LELU_REVIEWER_KEYS.",
  },
  {
    id: "ASI10",
    name: "Rogue Agents",
    status: "Partly covered",
    control: "Shadow-agent detection, NHI inventory, behavioral baselines, agent suspension/revocation, signed hash-chained audit log.",
    limit: "Detection is heuristic; unregistered agents sharing one API key are not separated without verified actors.",
  },
];

const AUDIT_CAPABILITIES = [
  {
    eyebrow: "Tamper-evident log",
    title: "Signed audit receipts & RFC 6962 Merkle checkpoints",
    body: "Every decision is RS256-signed, sequence-numbered, and hash-chained to the previous event. Optional checkpoints publish signed RFC 6962 Merkle roots to append-only storage (LELU_AUDIT_CHECKPOINT_PATH) or a webhook (LELU_AUDIT_CHECKPOINT_URL) so even a compromised host cannot truncate or rewrite past history.",
    cmd: `lelu-cli audit verify audit.jsonl \\
  --jwks https://engine.internal/.well-known/jwks.json \\
  --checkpoints /mnt/worm/checkpoints.jsonl`,
    links: [
      { label: "AUDIT_RECEIPTS.md", href: `${GITHUB_DOCS}/AUDIT_RECEIPTS.md`, external: true },
      { label: "Audit trail docs", href: "/docs/audit-trail", external: false },
    ],
  },
  {
    eyebrow: "Auditor-ready output",
    title: "Deterministic evidence bundles",
    body: "Turn a raw audit log into a self-contained directory or ZIP bundle (summary.md, verification.json, counts.json, events.csv, reviews.csv, grants.csv, policies.json, and SHA-256 manifest.json) that an auditor can inspect and verify offline without running Lelu.",
    cmd: `lelu-cli audit evidence \\
  --audit audit.jsonl \\
  --jwks jwks.json \\
  --state audit-chain.json \\
  --out evidence.zip`,
    links: [
      { label: "EVIDENCE.md", href: `${GITHUB_DOCS}/EVIDENCE.md`, external: true },
    ],
  },
  {
    eyebrow: "SOC & detection",
    title: "SIEM & OpenTelemetry log export",
    body: "Stream a non-blocking copy of every signed audit event to your SIEM in OCSF 1.1.0 (API Activity, class 6003), Splunk HEC, Elasticsearch _bulk, or OTLP/HTTP JSON logs. Respects LELU_AUDIT_PAYLOAD_MODE (full, redact, or hash) so sensitive arguments never leave the boundary.",
    cmd: `LELU_SIEM_URL=https://splunk.corp.example:8088/services/collector/event \\
LELU_SIEM_FORMAT=splunk_hec \\
LELU_AUDIT_PAYLOAD_MODE=redact \\
lelu-engine`,
    links: [
      { label: "SIEM_EXPORT.md", href: `${GITHUB_DOCS}/SIEM_EXPORT.md`, external: true },
      { label: "Audit & SIEM docs", href: "/docs/audit-siem", external: false },
    ],
  },
  {
    eyebrow: "Safe policy rollouts",
    title: "Policy replay in CI",
    body: "Replay historical shadow-mode or production audit logs against a proposed YAML, Rego, or Cedar policy before shipping. See exactly which actions would flip between allow, human_review, and deny, and fail CI on unintended denials.",
    cmd: `lelu-cli policy replay \\
  --audit audit.jsonl \\
  --current config/auth.yaml \\
  --policy config/auth.proposed.yaml \\
  --fail-on-new-deny`,
    links: [
      { label: "POLICY_REPLAY.md", href: `${GITHUB_DOCS}/POLICY_REPLAY.md`, external: true },
    ],
  },
];

function statusStyle(status: "Covered" | "Partly covered" | "Not covered") {
  if (status === "Covered") {
    return "border-[#30A46C]/30 bg-[#30A46C]/10 text-[#1F7A4D] dark:text-[#56C68E]";
  }
  if (status === "Partly covered") {
    return "border-[#F5A623]/30 bg-[#F5A623]/10 text-[#9A6300] dark:text-[#F5B94C]";
  }
  return "border-zinc-300 bg-zinc-100 text-zinc-600 dark:border-white/10 dark:bg-white/[0.04] dark:text-zinc-400";
}

export default function SecurityPage() {
  return (
    <div className={ui.page}>
      {/* ── Hero ── */}
      <section className="px-5 pb-16 pt-20 sm:pb-20 sm:pt-28">
        <div className="mx-auto max-w-6xl">
          <p className={ui.eyebrow}>For security teams</p>
          <h1 className={`mt-5 max-w-[20ch] text-balance ${ui.h1}`}>
            Everything your security review asks for, in one place.
          </h1>
          <p className={`mt-6 max-w-[66ch] text-[18px] leading-relaxed ${ui.muted}`}>
            Lelu is an open-source authorization and human-approval layer for AI agents. Below is our STRIDE threat model, OWASP Agentic
            Top 10 mapping, EU AI Act logging and oversight notes, and the audit verification tooling — written plainly, including what Lelu
            does not cover.
          </p>
          <div className="mt-8 flex flex-wrap gap-3">
            <a href={`${GITHUB_DOCS}/THREAT_MODEL.md`} target="_blank" rel="noreferrer" className={ui.btnPrimary}>
              Read full threat model ↗
            </a>
            <Link href="/incidents" className={ui.btnSecondary}>
              Real agent incidents
            </Link>
            <Link href="/docs/security/limits" className={ui.btnSecondary}>
              What Lelu does not do
            </Link>
          </div>
          <nav aria-label="On this page" className="mt-10 flex flex-wrap gap-2">
            {[
              ["Threat model", "#threat-model"],
              ["OWASP Agentic Top 10", "#owasp"],
              ["EU AI Act", "#eu-ai-act"],
              ["Audit, checkpoints & SIEM", "#audit"],
              ["Production checklist", "#checklist"],
            ].map(([label, href]) => (
              <a
                key={href}
                href={href}
                className="rounded-lg border border-zinc-200 bg-white px-3 py-1.5 text-[13px] font-medium text-zinc-700 transition hover:border-zinc-400 hover:text-zinc-950 dark:border-white/[0.08] dark:bg-white/[0.02] dark:text-zinc-300 dark:hover:border-white/25 dark:hover:text-white"
              >
                {label}
              </a>
            ))}
          </nav>
        </div>
      </section>

      {/* ── Threat Model ── */}
      <section id="threat-model" className={`scroll-mt-20 border-t ${ui.border} px-5 py-16 sm:py-24`}>
        <div className="mx-auto max-w-6xl">
          <p className={ui.eyebrow}>Threat model</p>
          <h2 className={`mt-4 ${ui.h2}`}>Four assets protected across six trust boundaries.</h2>
          <p className={`mt-4 max-w-[68ch] ${ui.lead}`}>
            We assume all agent input (prompts, tool outputs, web pages, files) and upstream MCP servers are untrusted, and that a
            compromised agent process may hold an API key. Every known gap is listed as open rather than left out.
          </p>

          <div className="mt-10 grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
            {[
              {
                n: "01",
                title: "The decision",
                body: "Whether an agent's action runs must follow policy outside the model, not what the prompt or injected text asks for.",
              },
              {
                n: "02",
                title: "The human approval",
                body: "Approvals must come from an authenticated reviewer (LELU_REVIEWER_KEYS), bind to the exact call fingerprint, and redeem once.",
              },
              {
                n: "03",
                title: "The record",
                body: "Every decision is RS256-signed and hash-chained so anyone with the JWKS can detect edits, gaps, reordering, or truncation.",
              },
              {
                n: "04",
                title: "The secrets",
                body: "API keys, reviewer secrets, signing keys, and vault contents are separated by role and never leaked into upstream MCP environments.",
              },
            ].map((item) => (
              <div key={item.n} className={`${ui.card} p-6`}>
                <span className="font-mono text-[12px] text-zinc-500">{item.n}</span>
                <h3 className={`mt-2 ${ui.h3}`}>{item.title}</h3>
                <p className={`mt-2 ${ui.body}`}>{item.body}</p>
              </div>
            ))}
          </div>

          <div className={`mt-6 ${ui.inset} p-5 text-[14px] ${ui.muted}`}>
            <strong className={ui.strong}>Explicitly out of scope:</strong> an attacker with root on the engine host or access to the
            signing key; the semantic wisdom of a model&apos;s judgement (Lelu decides whether an action is permitted, not whether it is a
            good idea); multi-replica engine clustering (state is single-process SQLite + memory).{" "}
            <a
              href={`${GITHUB_DOCS}/THREAT_MODEL.md`}
              target="_blank"
              rel="noreferrer"
              className="font-medium text-zinc-950 underline underline-offset-4 dark:text-white"
            >
              Read the full STRIDE table in THREAT_MODEL.md ↗
            </a>
          </div>
        </div>
      </section>

      {/* ── OWASP Agentic Top 10 ── */}
      <section id="owasp" className={`scroll-mt-20 border-t ${ui.border} px-5 py-16 sm:py-24`}>
        <div className="mx-auto max-w-6xl">
          <div className="flex flex-col justify-between gap-4 sm:flex-row sm:items-end">
            <div>
              <p className={ui.eyebrow}>OWASP Top 10 for Agentic Applications (2026)</p>
              <h2 className={`mt-4 ${ui.h2}`}>Honest mapping across ASI01–ASI10.</h2>
            </div>
            <a
              href={`${GITHUB_DOCS}/OWASP_AGENTIC.md`}
              target="_blank"
              rel="noreferrer"
              className="text-[14px] font-medium text-zinc-950 underline underline-offset-4 dark:text-white"
            >
              Full OWASP_AGENTIC.md ↗
            </a>
          </div>

          <div className={`mt-10 overflow-x-auto ${ui.card}`}>
            <table className="w-full min-w-[720px] border-collapse text-left text-[14px]">
              <thead>
                <tr className={`border-b ${ui.border} bg-zinc-50 text-[12px] font-mono uppercase tracking-[0.08em] text-zinc-500 dark:bg-white/[0.02]`}>
                  <th className="px-5 py-3.5">Risk</th>
                  <th className="px-5 py-3.5">Status</th>
                  <th className="px-5 py-3.5">What Lelu does</th>
                  <th className="px-5 py-3.5">Limits</th>
                </tr>
              </thead>
              <tbody className={`divide-y ${ui.divide}`}>
                {OWASP_ROWS.map((row) => (
                  <tr key={row.id} className="align-top">
                    <td className="px-5 py-4 font-medium text-zinc-950 dark:text-white">
                      <span className="font-mono text-[12px] text-zinc-500">{row.id}</span>
                      <div className="mt-0.5">{row.name}</div>
                    </td>
                    <td className="px-5 py-4 whitespace-nowrap">
                      <span className={`inline-flex rounded-full border px-2.5 py-0.5 text-[12px] font-medium ${statusStyle(row.status)}`}>
                        {row.status}
                      </span>
                    </td>
                    <td className={`px-5 py-4 ${ui.muted}`}>{row.control}</td>
                    <td className={`px-5 py-4 ${ui.muted}`}>{row.limit}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      {/* ── EU AI Act ── */}
      <section id="eu-ai-act" className={`scroll-mt-20 border-t ${ui.border} px-5 py-16 sm:py-24`}>
        <div className="mx-auto max-w-6xl">
          <div className="flex flex-col justify-between gap-4 sm:flex-row sm:items-end">
            <div>
              <p className={ui.eyebrow}>EU AI Act · Regulation (EU) 2024/1689</p>
              <h2 className={`mt-4 ${ui.h2}`}>Record-keeping (Art. 12) and human oversight (Art. 14).</h2>
            </div>
            <a
              href={`${GITHUB_DOCS}/EU_AI_ACT.md`}
              target="_blank"
              rel="noreferrer"
              className="text-[14px] font-medium text-zinc-950 underline underline-offset-4 dark:text-white"
            >
              Full EU_AI_ACT.md ↗
            </a>
          </div>
          <p className={`mt-4 max-w-[70ch] ${ui.body}`}>
            Not legal advice and not a compliance certification. Under the Digital Omnibus on AI approved by the Council in June 2026,
            high-risk obligations apply from 2 December 2027 (Annex III stand-alone systems) and 2 August 2028 (Annex I embedded systems).
            Here is where Lelu helps and where your own controls are still required:
          </p>

          <div className="mt-10 grid gap-5 lg:grid-cols-2">
            <div className={`${ui.card} p-6 sm:p-7`}>
              <p className={ui.eyebrow}>Article 12</p>
              <h3 className={`mt-2 text-[20px] font-semibold tracking-tight ${ui.strong}`}>Automatic record-keeping</h3>
              <ul className={`mt-4 space-y-3 ${ui.body}`}>
                <li>
                  <strong className={ui.strong}>What Lelu gives you:</strong> automatic RS256-signed, hash-chained logging of every
                  authorization decision, human review vote/verdict, standing grant, redemption, execution receipt, and policy update — plus{" "}
                  <code className="font-mono text-[13px]">lelu-cli audit verify</code> and{" "}
                  <code className="font-mono text-[13px]">lelu-cli audit evidence</code>.
                </li>
                <li>
                  <strong className={ui.strong}>Where Lelu stops:</strong> logs store a hash of call arguments rather than raw payloads,
                  do not manage retention (Articles 19 &amp; 26 require at least six months), and only cover actions routed through Lelu.
                </li>
              </ul>
            </div>

            <div className={`${ui.card} p-6 sm:p-7`}>
              <p className={ui.eyebrow}>Article 14</p>
              <h3 className={`mt-2 text-[20px] font-semibold tracking-tight ${ui.strong}`}>Human oversight &amp; intervention</h3>
              <ul className={`mt-4 space-y-3 ${ui.body}`}>
                <li>
                  <strong className={ui.strong}>What Lelu gives you:</strong> <code className="font-mono text-[13px]">human_review</code>{" "}
                  holds actions until an authenticated reviewer approves or denies; two-person quorum (<code className="font-mono text-[13px]">approvals_required: 2</code>);
                  Slack/Teams/PagerDuty notifications and escalation; immediate policy denies and agent suspension/revocation.
                </li>
                <li>
                  <strong className={ui.strong}>Where Lelu stops:</strong> Lelu cannot halt an action that is already executing, does not
                  address automation bias, and requires an enforcement point outside the model plus <code className="font-mono text-[13px]">LELU_REVIEWER_KEYS</code>.
                </li>
              </ul>
            </div>
          </div>
        </div>
      </section>

      {/* ── Audit, Checkpoints, Evidence, SIEM & Replay ── */}
      <section id="audit" className={`scroll-mt-20 border-t ${ui.border} px-5 py-16 sm:py-24`}>
        <div className="mx-auto max-w-6xl">
          <p className={ui.eyebrow}>Verification &amp; operations</p>
          <h2 className={`mt-4 ${ui.h2}`}>Signed receipts, Merkle checkpoints, evidence export, SIEM, and policy replay.</h2>
          <p className={`mt-4 max-w-[68ch] ${ui.lead}`}>
            Every operational tool ships in the open-source <code className="font-mono text-[15px]">lelu-engine</code> and{" "}
            <code className="font-mono text-[15px]">lelu-cli</code> binaries — no security feature is gated behind a paid tier.
          </p>

          <div className="mt-10 grid gap-5 lg:grid-cols-2">
            {AUDIT_CAPABILITIES.map((cap) => (
              <div key={cap.title} className={`${ui.card} flex flex-col p-6 sm:p-7`}>
                <p className={ui.eyebrow}>{cap.eyebrow}</p>
                <h3 className={`mt-2 text-[20px] font-semibold tracking-tight ${ui.strong}`}>{cap.title}</h3>
                <p className={`mt-3 ${ui.body}`}>{cap.body}</p>
                <pre className={`${ui.code} mt-5 overflow-x-auto`}>
                  <code>{cap.cmd}</code>
                </pre>
                <div className="mt-auto flex flex-wrap gap-4 pt-5 text-[14px]">
                  {cap.links.map((l) =>
                    l.external ? (
                      <a
                        key={l.href}
                        href={l.href}
                        target="_blank"
                        rel="noreferrer"
                        className="font-medium text-zinc-950 underline underline-offset-4 dark:text-white"
                      >
                        {l.label} ↗
                      </a>
                    ) : (
                      <Link
                        key={l.href}
                        href={l.href}
                        className="font-medium text-zinc-950 underline underline-offset-4 dark:text-white"
                      >
                        {l.label} →
                      </Link>
                    ),
                  )}
                </div>
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* ── Production Hardening Checklist ── */}
      <section id="checklist" className={`scroll-mt-20 border-t ${ui.border} px-5 py-16 sm:py-24`}>
        <div className="mx-auto max-w-6xl">
          <div className="grid gap-10 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.6fr)] lg:gap-16">
            <div>
              <p className={ui.eyebrow}>Before you go to production</p>
              <h2 className={`mt-4 ${ui.h2}`}>Six non-negotiable settings.</h2>
              <p className={`mt-4 ${ui.body}`}>
                Local defaults are tuned for zero-friction evaluation. For production deployments, lock down credentials, enforcement
                boundaries, and audit durability.
              </p>
              <div className="mt-6 flex flex-wrap gap-3">
                <a href={`${GITHUB_DOCS}/DEPLOYMENT_SECURITY.md`} target="_blank" rel="noreferrer" className={ui.btnPrimary}>
                  DEPLOYMENT_SECURITY.md ↗
                </a>
                <Link href="/docs/guides/production" className={ui.btnSecondary}>
                  Production guide
                </Link>
              </div>
            </div>

            <ol className={`divide-y ${ui.divide} border-y ${ui.border}`}>
              {[
                {
                  title: "Enforce outside the model",
                  desc: "Route tool calls through lelu-mcp proxy, coding-agent hooks, or a gateway — never rely solely on an advisory MCP tool the model can skip.",
                },
                {
                  title: "Separate agent, reviewer, and admin keys",
                  desc: "Set LELU_AGENT_KEYS, LELU_REVIEWER_KEYS (16+ char secrets or scrypt hashes), LELU_ADMIN_KEY, and LELU_STRICT_AUTH=true. Never give a reviewer key to an agent.",
                },
                {
                  title: "Require verified actor identities",
                  desc: "Set LELU_REQUIRE_VERIFIED_ACTOR=deny and authenticate agents with OIDC/SPIFFE workload tokens (X-Lelu-Agent-Token) or named agent keys.",
                },
                {
                  title: "Keep audit backpressure on and checkpoints off-host",
                  desc: "Leave LELU_AUDIT_BLOCK_ON_FULL=true, send audit output to durable storage, and publish Merkle checkpoints (LELU_AUDIT_CHECKPOINT_PATH or URL) plus the JWKS key id outside the engine host.",
                },
                {
                  title: "Choose a payload privacy mode",
                  desc: "Set LELU_AUDIT_PAYLOAD_MODE=redact or hash when tool arguments or resources may contain PII, credentials, or regulated data.",
                },
                {
                  title: "Replace default signing and vault keys",
                  desc: "Generate unique random values for JWT_SIGNING_KEY and VAULT_KEY, and run lelu-cli policy replay in CI on every policy pull request.",
                },
              ].map((step, i) => (
                <li key={step.title} className="flex gap-4 py-5">
                  <span className="font-mono text-[13px] font-medium text-zinc-400">0{i + 1}</span>
                  <div>
                    <h3 className={ui.h3}>{step.title}</h3>
                    <p className={`mt-1 ${ui.body}`}>{step.desc}</p>
                  </div>
                </li>
              ))}
            </ol>
          </div>
        </div>
      </section>
    </div>
  );
}
