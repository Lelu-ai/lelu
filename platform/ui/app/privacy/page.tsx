"use client";

import { useState } from "react";
import Link from "next/link";
import { PLANS } from "@/lib/billing/plans";
import {
  FiShield,
  FiLock,
  FiDatabase,
  FiEye,
  FiMail,
  FiCheckCircle,
  FiServer,
  FiUserCheck,
} from "react-icons/fi";
import { ui } from "@/lib/ui";

const SECTIONS = [
  { id: "overview", title: "1. Overview & Privacy Commitment" },
  { id: "collection", title: "2. Information We Collect" },
  { id: "usage", title: "3. How We Process & Use Information" },
  { id: "agent-telemetry", title: "4. Agent Telemetry & Audit Trail Hashing" },
  { id: "sharing", title: "5. Data Sharing & Subprocessors" },
  { id: "security", title: "6. Data Security & Encryption Standards" },
  { id: "retention", title: "7. Data Retention & Account Deletion" },
  { id: "compliance", title: "8. Global Compliance (GDPR & CCPA/CPRA)" },
  { id: "user-rights", title: "9. Your Rights & Data Portability" },
  { id: "cookies", title: "10. Cookies, Sessions & Local Storage" },
  { id: "children", title: "11. Children's Privacy" },
  { id: "dpo-contact", title: "12. Policy Changes & Data Protection Officer" },
];

const PRIVACY_PILLARS = [
  {
    icon: <FiLock className="text-zinc-950 dark:text-white" size={18} />,
    title: "Zero Model Training",
    desc: "Your agent prompts, tool parameters, and payload data are strictly confidential and never used to train public or private LLM models.",
  },
  {
    icon: <FiDatabase className="text-zinc-950 dark:text-white" size={18} />,
    title: "Encrypted Audit Hashes",
    desc: "Every evaluation event produces cryptographically verifiable SHA-256 input/output hashes stored in encrypted audit logs.",
  },
  {
    icon: <FiServer className="text-zinc-950 dark:text-white" size={18} />,
    title: "Tenant Isolation",
    desc: "Data schemas and evaluation states are strictly isolated per workspace using AES-256-GCM encryption at rest.",
  },
  {
    icon: <FiUserCheck className="text-zinc-950 dark:text-white" size={18} />,
    title: "Full Data Ownership",
    desc: "Export your complete audit history, security policies, and team activity logs at any time in machine-readable format.",
  },
];

const SECTION =
  "scroll-mt-24 space-y-4 border-t border-zinc-200 pt-10 first:border-t-0 first:pt-0 dark:border-white/[0.08]";
const H2 = "text-[22px] font-semibold leading-snug tracking-[-0.02em] text-zinc-950 sm:text-[24px] dark:text-white";
const STRONG = "font-medium text-zinc-950 dark:text-white";
const LINK = "font-medium text-zinc-950 underline underline-offset-2 hover:decoration-2 dark:text-white";
const LIST = "list-disc space-y-2.5 pl-5 marker:text-zinc-400 dark:marker:text-zinc-600";

export default function PrivacyPage() {
  const [activeSection, setActiveSection] = useState("overview");

  const scrollToSection = (id: string) => {
    setActiveSection(id);
    const element = document.getElementById(id);
    if (element) {
      const yOffset = -80;
      const y = element.getBoundingClientRect().top + window.pageYOffset + yOffset;
      window.scrollTo({ top: y, behavior: "smooth" });
    }
  };

  return (
    <div className={ui.page}>
      {/* ── Header ─────────────────────────────────────────────────── */}
      <header className="px-5 pb-14 pt-20 sm:pt-28">
        <div className="mx-auto max-w-6xl">
          <p className={ui.eyebrow}>
            Privacy &amp; Data Protection <span className="text-zinc-400 dark:text-zinc-600">·</span> Effective November 23, 2026
          </p>
          <h1 className={`mt-5 ${ui.h1}`}>Privacy Policy</h1>
          <p className={`mt-6 max-w-[65ch] ${ui.lead}`}>
            Lelu (&quot;we&quot; or &quot;us&quot;) is operated by Lelu-ai, a business owned by Abenezer Getachew Birhane, based in Addis Ababa, Ethiopia. At Lelu, security and data privacy are foundational to everything we build. This Privacy Policy details how we collect, safeguard, process, and handle information when you interact with our AI agent authorization engine, dashboard, APIs, and SDKs.
          </p>
        </div>
      </header>

      {/* ── Highlights ────────────────────────────────────────────── */}
      <section className="px-5 pb-16 sm:pb-20">
        <div className="mx-auto grid max-w-6xl grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
          {PRIVACY_PILLARS.map((h) => (
            <div key={h.title} className={`${ui.card} p-6`}>
              <div className={`flex h-9 w-9 items-center justify-center rounded-lg border ${ui.border}`}>{h.icon}</div>
              <h3 className={`mt-4 text-[16px] font-semibold tracking-tight ${ui.strong}`}>{h.title}</h3>
              <p className={`mt-1.5 text-[14px] leading-relaxed ${ui.muted}`}>{h.desc}</p>
            </div>
          ))}
        </div>
      </section>

      {/* ── Table of contents + body ──────────────────────────────── */}
      <div className={`border-t px-5 py-16 sm:py-20 ${ui.border}`}>
        <div className="mx-auto grid max-w-6xl grid-cols-1 gap-16 lg:grid-cols-[240px_minmax(0,1fr)]">
          <aside className="hidden lg:block">
            <div className="sticky top-24">
              <p className={ui.eyebrow}>On this page</p>
              <nav className={`mt-4 max-h-[calc(100vh/var(--site-scale,1)-220px)] space-y-0.5 overflow-y-auto border-l ${ui.border}`}>
                {SECTIONS.map((sec) => (
                  <button
                    type="button"
                    key={sec.id}
                    onClick={() => scrollToSection(sec.id)}
                    className={`-ml-px block w-full border-l py-1.5 pl-4 pr-2 text-left text-[13.5px] leading-snug transition-colors ${
                      activeSection === sec.id
                        ? "border-zinc-950 font-medium text-zinc-950 dark:border-white dark:text-white"
                        : "border-transparent text-zinc-500 hover:text-zinc-950 dark:hover:text-white"
                    }`}
                  >
                    {sec.title}
                  </button>
                ))}
              </nav>
              <div className={`mt-8 border-t pt-6 ${ui.border}`}>
                <p className="text-[13px] text-zinc-500">Privacy or DPO inquiries?</p>
                <a
                  href="mailto:privacy@lelu-ai.com"
                  className="mt-2 inline-flex items-center gap-2 text-[14px] font-medium text-zinc-950 hover:underline dark:text-white"
                >
                  <FiMail size={14} /> privacy@lelu-ai.com
                </a>
              </div>
            </div>
          </aside>

          <main className="max-w-3xl space-y-10 text-[16px] leading-[1.75] text-zinc-600 dark:text-zinc-400">
            {/* Section 1 */}
            <section id="overview" className={SECTION}>
              <h2 className={H2}>
                1. Overview & Privacy Commitment
              </h2>
              <p>
                Lelu provides infrastructure that sits between autonomous AI agents and downstream execution APIs or enterprise tools. Because security and confidentiality are core to authorization, we adhere to strict data minimization principles. We collect only what is strictly necessary to evaluate agent policies, log verifiable execution audit trails, and operate our platform securely.
              </p>
            </section>

            {/* Section 2 */}
            <section id="collection" className={SECTION}>
              <h2 className={H2}>
                2. Information We Collect
              </h2>
              <p>We collect information in three main categories:</p>

              <div className="space-y-3">
                <div className={`${ui.inset} p-5`}>
                  <h4 className="mb-1.5 text-[15px] font-semibold text-zinc-950 dark:text-white">A. Account & Contact Information</h4>
                  <p className="text-[15px] leading-relaxed">
                    Full name, business email address, password hash (scrypt with a per-user random salt), organization name, and billing details processed by our PCI-DSS compliant payment provider.
                  </p>
                </div>

                <div className={`${ui.inset} p-5`}>
                  <h4 className="mb-1.5 text-[15px] font-semibold text-zinc-950 dark:text-white">B. Agent Evaluation & Policy Telemetry</h4>
                  <p className="text-[15px] leading-relaxed">
                    Agent identifiers, action names (e.g. <code className="rounded bg-zinc-200/70 px-1.5 py-0.5 font-mono text-[13px] text-zinc-950 dark:bg-white/[0.08] dark:text-white">database.write</code>), policy evaluation status (allow/deny/review), confidence scores, evaluation latency, and SHA-256 payload hashes.
                  </p>
                </div>

                <div className={`${ui.inset} p-5`}>
                  <h4 className="mb-1.5 text-[15px] font-semibold text-zinc-950 dark:text-white">C. Technical & Diagnostic Information</h4>
                  <p className="text-[15px] leading-relaxed">
                    IP address, user agent, API key ID, SDK version (TypeScript/Python), timestamp, HTTP response status, and diagnostic error tracebacks.
                  </p>
                </div>
              </div>
            </section>

            {/* Section 3 */}
            <section id="usage" className={SECTION}>
              <h2 className={H2}>
                3. How We Process & Use Information
              </h2>
              <p>We process Customer data strictly for the following purposes:</p>
              <ul className={LIST}>
                <li>Evaluating real-time agent authorization requests against Customer&apos;s security policies.</li>
                <li>Routing low-confidence actions to human approval queues and sending webhook notifications.</li>
                <li>Constructing immutable, cryptographically verifiable audit logs for compliance and post-mortem analysis.</li>
                <li>Preventing malicious traffic, prompt injection attacks, API key abuse, and rate-limit violations.</li>
                <li>Sending essential transactional messages (email verification, security alerts, invoice receipts).</li>
              </ul>
            </section>

            {/* Section 4 */}
            <section id="agent-telemetry" className={SECTION}>
              <h2 className={H2}>
                4. Agent Telemetry & Audit Trail Hashing
              </h2>
              <p>
                To reconcile strict auditability with privacy, Lelu employs <strong className={STRONG}>Cryptographic Payload Hashing</strong>:
              </p>
              <ul className={LIST}>
                <li>Input parameters and output payloads can be hashed locally or on-the-fly into SHA-256 signatures before storage in our centralized audit engine.</li>
                <li>Customers retaining raw payload logging can configure payload encryption keys, ensuring raw tool arguments are accessible only to authorized team members within Customer&apos;s organization.</li>
                <li>Raw agent prompt text is never exposed to third parties or logged unencrypted.</li>
              </ul>
            </section>

            {/* Section 5 */}
            <section id="sharing" className={SECTION}>
              <h2 className={H2}>
                5. Data Sharing & Subprocessors
              </h2>
              <p>
                We do not sell, rent, or trade personal data or customer agent telemetry to advertisers or data brokers. Data is shared only with trusted subprocessors strictly necessary to operate our infrastructure:
              </p>
              <ul className={LIST}>
                <li><strong className={STRONG}>Cloud Hosting & Infrastructure:</strong> AWS / Vercel (Encrypted data centers).</li>
                <li><strong className={STRONG}>Database & Search Engine:</strong> Managed PostgreSQL and Redis clusters with TLS 1.3 encryption.</li>
                <li><strong className={STRONG}>Transactional Email:</strong> Amazon SES / Postmark for security alerts and verification links.</li>
                <li><strong className={STRONG}>OAuth Providers:</strong> GitHub / Google (if Customer selects social sign-in).</li>
                <li><strong className={STRONG}>Payments:</strong> Paddle.com, our Merchant of Record, for paid plans. Paddle collects and processes your payment and billing details (card, billing address, tax information) under its own privacy policy; Lelu receives only your subscription status, plan and Paddle customer reference, never your card number.</li>
              </ul>
            </section>

            {/* Section 6 */}
            <section id="security" className={SECTION}>
              <h2 className={H2}>
                6. Data Security & Encryption Standards
              </h2>
              <p>
                Lelu implements enterprise-grade technical and organizational safeguards:
              </p>
              <ul className={LIST}>
                <li><strong className={STRONG}>Encryption in Transit:</strong> All web traffic, API calls, and webhook communications enforce TLS 1.3 with strict HSTS policies.</li>
                <li><strong className={STRONG}>Encryption at Rest:</strong> All database storage, audit logs, and backups are encrypted using AES-256-GCM.</li>
                <li><strong className={STRONG}>Non-Human Identity (NHI) Protection:</strong> API keys and service tokens are salted and hashed; raw tokens are shown only once upon creation.</li>
                <li><strong className={STRONG}>Access Control:</strong> Strict Role-Based Access Control (RBAC) and least-privilege principles govern internal administrative access.</li>
              </ul>
            </section>

            {/* Section 7 */}
            <section id="retention" className={SECTION}>
              <h2 className={H2}>
                7. Data Retention & Account Deletion
              </h2>
              <p>
                <strong className={STRONG}>Audit Log Retention:</strong> On the Free plan, the dashboard and audit API show evaluation audit records from the last {PLANS.free.auditRetentionDays} days; paid plans show the full history. Older records are no longer shown on the Free plan, but they are not deleted on that schedule.
              </p>
              <p>
                <strong className={STRONG}>Account Deletion:</strong> There is no self-serve way to delete an account yet. To have your account and the policies, API keys and telemetry attached to it deleted, email{" "}
                <a href="mailto:privacy@lelu-ai.com" className={LINK}>privacy@lelu-ai.com</a>. Requests are handled by hand, and we will confirm when the deletion is done. Some records may be kept where the law requires it, for example for tax purposes.
              </p>
            </section>

            {/* Section 8 */}
            <section id="compliance" className={SECTION}>
              <h2 className={H2}>
                8. Global Compliance (GDPR & CCPA/CPRA)
              </h2>
              <p>
                What is implemented today is the set of controls above: access, rectification, JSON / CSV export of
                audit logs and policies, restriction and objection, all exercised through{" "}
                <a href="mailto:privacy@lelu-ai.com" className={LINK}>privacy@lelu-ai.com</a>.
              </p>
              <p>
                Erasure is the one right without a self-serve route. Deleting an account and the data attached to
                it is done by request to that address and handled by hand: there is no delete button and no API
                endpoint for it yet. This section will link to one when it exists.
              </p>
              <p>
                For European users, Lelu serves as a Data Processor for agent evaluation telemetry and a Data Controller for Customer account credentials. Standard Contractual Clauses (SCCs) and Data Processing Addendums (DPAs) are available for Enterprise customers upon request.
              </p>
            </section>

            {/* Section 9 */}
            <section id="user-rights" className={SECTION}>
              <h2 className={H2}>
                9. Your Rights & Data Portability
              </h2>
              <p>Depending on your jurisdiction, you possess the right to:</p>
              <ul className={LIST}>
                <li>Access a copy of your personal data and account records.</li>
                <li>Rectify inaccurate or incomplete account information.</li>
                <li>Export audit logs and custom policies in JSON / CSV format.</li>
                <li>Request the deletion (&quot;Right to be Forgotten&quot;) of your account data, by email (see Section 8).</li>
                <li>Object to or restrict certain data processing activities.</li>
              </ul>
              <p>
                To exercise any of these rights, contact us at <a href="mailto:privacy@lelu-ai.com" className={LINK}>privacy@lelu-ai.com</a>.
              </p>
            </section>

            {/* Section 10 */}
            <section id="cookies" className={SECTION}>
              <h2 className={H2}>
                10. Cookies, Sessions & Local Storage
              </h2>
              <p>
                We use essential session cookies and local storage tokens strictly for user authentication, security validation (CSRF protection), and maintaining user theme preferences (dark/light mode). We do not use intrusive third-party tracking cookies or advertising pixels.
              </p>
            </section>

            {/* Section 11 */}
            <section id="children" className={SECTION}>
              <h2 className={H2}>
                11. Children&apos;s Privacy
              </h2>
              <p>
                Our Service is designed for developers, security professionals, and enterprises. We do not knowingly solicit or collect personal information from individuals under the age of 18.
              </p>
            </section>

            {/* Section 12 */}
            <section id="dpo-contact" className={SECTION}>
              <h2 className={H2}>
                12. Policy Changes & Data Protection Officer
              </h2>
              <p>
                We may update this Privacy Policy from time to time to reflect technological changes, security enhancements, or legal requirements. Material updates will be communicated via email or dashboard notification prior to taking effect.
              </p>
              <div className="flex flex-col gap-3 pt-4 sm:flex-row">
                <a
                  href="mailto:privacy@lelu-ai.com"
                  className={ui.btnPrimary}
                >
                  <FiMail size={15} /> Contact Privacy Team
                </a>
                <Link
                  href="/terms"
                  className={ui.btnSecondary}
                >
                  <FiShield size={15} /> View Terms of Service
                </Link>
              </div>
            </section>
          </main>
        </div>
      </div>
    </div>
  );
}
