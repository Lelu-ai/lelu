"use client";

import { useState } from "react";
import Link from "next/link";
import { FaScaleBalanced } from "react-icons/fa6";
import {
  FiShield,
  FiFileText,
  FiLock,
  FiCheckCircle,
  FiAlertTriangle,
  FiMail,
  FiExternalLink,
  FiCpu,
} from "react-icons/fi";
import { ui } from "@/lib/ui";

const SECTIONS = [
  { id: "acceptance", title: "1. Agreement & Acceptance of Terms" },
  { id: "services", title: "2. Description of Services & Infrastructure" },
  { id: "accounts", title: "3. Account Credentials & API Key Security" },
  { id: "agent-governance", title: "4. Autonomous Agent Governance & Policy" },
  { id: "confidence-gating", title: "5. Confidence-Gated Authorization & Human-in-the-Loop" },
  { id: "data-rights", title: "6. Data Rights, Telemetry & Audit Logs" },
  { id: "open-source", title: "7. Open Source Licensing vs. Cloud Platform" },
  { id: "acceptable-use", title: "8. Acceptable Use Policy & Restrictions" },
  { id: "sla", title: "9. Service Levels, Availability & Maintenance" },
  { id: "billing", title: "10. Fees, Billing & Subscription Terms" },
  { id: "intellectual-property", title: "11. Intellectual Property Rights" },
  { id: "liability", title: "12. Limitation of Liability & Warranty Disclaimer" },
  { id: "indemnification", title: "13. Indemnification" },
  { id: "termination", title: "14. Termination & Suspension" },
  { id: "governing-law", title: "15. Governing Law & Contact Information" },
];

const HIGHLIGHTS = [
  {
    icon: <FiCpu className="text-zinc-950 dark:text-white" size={18} />,
    title: "AI Action Governance",
    desc: "Lelu provides policy enforcement & confidence evaluation for autonomous agents before actions execute.",
  },
  {
    icon: <FiLock className="text-zinc-950 dark:text-white" size={18} />,
    title: "Zero Model Training",
    desc: "Your prompt payloads, tool inputs, and decision hashes are never used to train global AI models.",
  },
  {
    icon: <FaScaleBalanced className="text-zinc-950 dark:text-white" size={18} />,
    title: "Dual Licensing Model",
    desc: "Core engine & SDKs are open-source under the MIT license; hosted platform APIs operate under these cloud terms.",
  },
  {
    icon: <FiCheckCircle className="text-zinc-950 dark:text-white" size={18} />,
    title: "Human Oversight SLAs",
    desc: "Confidence-gated actions routed to human review queues remain pending until explicit approval or timeout.",
  },
];

const SECTION =
  "scroll-mt-24 space-y-4 border-t border-zinc-200 pt-10 first:border-t-0 first:pt-0 dark:border-white/[0.08]";
const H2 = "text-[22px] font-semibold leading-snug tracking-[-0.02em] text-zinc-950 sm:text-[24px] dark:text-white";
const STRONG = "font-medium text-zinc-950 dark:text-white";
const LINK = "font-medium text-zinc-950 underline underline-offset-2 hover:decoration-2 dark:text-white";
const LIST = "list-disc space-y-2.5 pl-5 marker:text-zinc-400 dark:marker:text-zinc-600";

export default function TermsPage() {
  const [activeSection, setActiveSection] = useState("acceptance");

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
            Legal &amp; Compliance <span className="text-zinc-400 dark:text-zinc-600">·</span> Effective November 23, 2026
          </p>
          <h1 className={`mt-5 ${ui.h1}`}>Terms of Service</h1>
          <p className={`mt-6 max-w-[65ch] ${ui.lead}`}>
            These Terms of Service (&quot;Terms&quot;) govern your access to and use of Lelu&apos;s website, APIs, authorization engine, human-in-the-loop review system, software development kits (SDKs), and managed platform services. Lelu (&quot;Lelu,&quot; &quot;we,&quot; or &quot;us&quot;) is operated by Lelu-ai, a business owned by Abenezer Getachew Birhane, based in Addis Ababa, Ethiopia.
          </p>
        </div>
      </header>

      {/* ── Highlights ────────────────────────────────────────────── */}
      <section className="px-5 pb-16 sm:pb-20">
        <div className="mx-auto grid max-w-6xl grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
          {HIGHLIGHTS.map((h) => (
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
                <p className="text-[13px] text-zinc-500">Questions regarding our terms?</p>
                <a
                  href="mailto:legal@lelu-ai.com"
                  className="mt-2 inline-flex items-center gap-2 text-[14px] font-medium text-zinc-950 hover:underline dark:text-white"
                >
                  <FiMail size={14} /> legal@lelu-ai.com
                </a>
              </div>
            </div>
          </aside>

          <main className="max-w-3xl space-y-10 text-[16px] leading-[1.75] text-zinc-600 dark:text-zinc-400">
            {/* Section 1 */}
            <section id="acceptance" className={SECTION}>
              <h2 className={H2}>
                1. Agreement & Acceptance of Terms
              </h2>
              <p>
                By creating an account, integrating the Lelu SDKs, invoking Lelu APIs, or utilizing the Lelu Agent Authorization Platform (collectively, the &quot;Service&quot;), you (&quot;Customer,&quot; &quot;You,&quot; or &quot;User&quot;) agree to be legally bound by these Terms of Service. If you are accepting these Terms on behalf of an entity, company, or organization, you represent and warrant that you possess the legal authority to bind that organization.
              </p>
              <p>
                If you do not agree to all of the terms and conditions set forth herein, you must not access or use the Service.
              </p>
            </section>

            {/* Section 2 */}
            <section id="services" className={SECTION}>
              <h2 className={H2}>
                2. Description of Services & Infrastructure
              </h2>
              <p>
                Lelu provides security and authorization infrastructure specifically engineered for autonomous AI agents, non-human identities (NHIs), and language-model-driven application tools. The Service encompasses:
              </p>
              <ul className={LIST}>
                <li><strong className={STRONG}>Confidence-Aware Authorization Engine:</strong> Real-time evaluation of agent action requests, tool call parameters, confidence scores, and context against declarative security policies (YAML, Rego).</li>
                <li><strong className={STRONG}>Human-in-the-Loop Review System:</strong> Async queueing and routing mechanisms for low-confidence or high-risk agent actions requiring explicit human approval prior to execution.</li>
                <li><strong className={STRONG}>Audit Trail & Evidence Logging:</strong> Cryptographically linked logging of input/output hashes, policy evaluation decisions, actor metadata, and execution latency.</li>
                <li><strong className={STRONG}>Managed Platform & APIs:</strong> Hosted control plane, web dashboard, registry, and cloud endpoint routing.</li>
              </ul>
            </section>

            {/* Section 3 */}
            <section id="accounts" className={SECTION}>
              <h2 className={H2}>
                3. Account Credentials & API Key Security
              </h2>
              <p>
                To utilize the Service, you must register for an account and generate API access keys. You are solely responsible for:
              </p>
              <ul className={LIST}>
                <li>Maintaining the strict confidentiality of your account credentials, passkeys, and API keys.</li>
                <li>Restricting access to API keys that carry administrative or policy modification privileges.</li>
                <li>All activities, requests, and policy decisions executed under your account credentials or API tokens.</li>
              </ul>
              <p>
                You must notify Lelu immediately at <a href="mailto:security@lelu-ai.com" className={LINK}>security@lelu-ai.com</a> if you discover or suspect any unauthorized use of your API keys or security compromise.
              </p>
            </section>

            {/* Section 4 */}
            <section id="agent-governance" className={SECTION}>
              <h2 className={H2}>
                4. Autonomous Agent Governance & Policy Responsibility
              </h2>
              <div className={`${ui.inset} flex items-start gap-3 p-5 text-[15px] leading-relaxed`}>
                <FiAlertTriangle size={18} className="mt-1 shrink-0 text-zinc-950 dark:text-white" />
                <div>
                  <strong className="mb-1 block font-semibold text-zinc-950 dark:text-white">Critical Notice on Autonomous Agent Actions</strong>
                  Lelu provides authorization guardrails and confidence scoring models, but Customer retains full operational responsibility for the actions, database mutations, external API calls, financial transfers, or downstream side-effects executed by Customer&apos;s AI agents.
                </div>
              </div>
              <p>
                Customer is solely responsible for authoring, configuring, and testing the security policies (allow/deny rules, confidence threshold boundaries, and approval workflows) deployed within the Lelu platform. Lelu does not guarantee that a given policy configuration will prevent all unauthorized or unintended AI model behaviors.
              </p>
            </section>

            {/* Section 5 */}
            <section id="confidence-gating" className={SECTION}>
              <h2 className={H2}>
                5. Confidence-Gated Authorization & Human-in-the-Loop
              </h2>
              <p>
                When an agent action is evaluated by Lelu&apos;s confidence engine:
              </p>
              <ul className={LIST}>
                <li><strong className={STRONG}>Allowed Actions:</strong> Actions exceeding specified confidence thresholds and matching allow policies are permitted to execute immediately.</li>
                <li><strong className={STRONG}>Escalated Actions:</strong> Actions falling below confidence thresholds or explicitly tagged for review are paused and placed into Customer&apos;s human review queue.</li>
                <li><strong className={STRONG}>Timeout & Expiration:</strong> Customer must configure review expiration behavior (e.g. auto-deny after 24 hours). Lelu is not liable for delayed business workflows caused by unreviewed items in Customer&apos;s queue.</li>
              </ul>
            </section>

            {/* Section 6 */}
            <section id="data-rights" className={SECTION}>
              <h2 className={H2}>
                6. Data Rights, Telemetry & Audit Logs
              </h2>
              <p>
                <strong className={STRONG}>Customer Ownership:</strong> Customer retains all rights, title, and interest in Customer Data, including agent prompts, response payloads, custom policies, and audit logs.
              </p>
              <p>
                <strong className={STRONG}>Zero Training Pledge:</strong> Lelu will never use Customer Data or audit log payloads to train foundational AI models or share customer data across tenant boundaries.
              </p>
              <p>
                <strong className={STRONG}>Usage Metrics:</strong> Lelu collects aggregated, anonymized operational metrics (e.g., policy evaluation count, latency percentiles, error rates) to maintain platform stability and improve performance.
              </p>
            </section>

            {/* Section 7 */}
            <section id="open-source" className={SECTION}>
              <h2 className={H2}>
                7. Open Source Licensing vs. Cloud Platform
              </h2>
              <p>
                Lelu&apos;s core authorization engine and SDKs are distributed under the open-source <strong className={STRONG}>MIT License</strong>. You are free to inspect, modify, and self-host the open-source repository in accordance with the MIT license terms.
              </p>
              <p>
                These Terms of Service specifically apply to the hosted cloud infrastructure, managed dashboard, global control plane, multi-tenant database services, and enterprise API endpoints provided by Lelu.
              </p>
            </section>

            {/* Section 8 */}
            <section id="acceptable-use" className={SECTION}>
              <h2 className={H2}>
                8. Acceptable Use Policy & Restrictions
              </h2>
              <p>You agree not to misuse the Service or assist any third party in doing so. Prohibited activities include:</p>
              <ul className={LIST}>
                <li>Attempting to bypass, disable, or tamper with Lelu&apos;s security controls or rate limit quotas.</li>
                <li>Using the Service to authorize malware execution, automated cyberattacks, unauthorized surveillance, or spam.</li>
                <li>Reverse engineering, decompiling, or probing the proprietary hosted components of the Service.</li>
                <li>Conducting denial-of-service (DoS) attacks against Lelu infrastructure.</li>
              </ul>
            </section>

            {/* Section 9 */}
            <section id="sla" className={SECTION}>
              <h2 className={H2}>
                9. Service Levels, Availability & Maintenance
              </h2>
              <p>
                Lelu strives to maintain 99.9% uptime for production API endpoints. Scheduled maintenance windows will be communicated via our status page and email notifications. Enterprise SLA commitments are set forth in separate Enterprise Service Agreements.
              </p>
            </section>

            {/* Section 10 */}
            <section id="billing" className={SECTION}>
              <h2 className={H2}>
                10. Fees, Billing & Subscription Terms
              </h2>
              <p>
                <strong className={STRONG}>Merchant of Record:</strong> Our order process is conducted by our online reseller Paddle.com. Paddle.com is the Merchant of Record for all our orders. Paddle provides all customer service inquiries and handles returns, and your purchase is also subject to{" "}
                <a href="https://www.paddle.com/legal/checkout-buyer-terms" target="_blank" rel="noreferrer" className={LINK}>
                  Paddle&apos;s Buyer Terms
                </a>
                .
              </p>
              <p>
                <strong className={STRONG}>Plans and usage:</strong> The hosted cloud is priced per authorize call, with no charge per seat or agent. Paid plans are billed monthly in advance and include a monthly number of authorize calls; calls beyond that amount are billed in arrears on the next invoice at the rate shown on our{" "}
                <Link href="/pricing" className={LINK}>pricing page</Link>
                . The free tier stops accepting live calls at its monthly limit and is never charged. Prices are in US dollars; applicable sales tax or VAT is calculated and added by Paddle at checkout.
              </p>
              <p>
                <strong className={STRONG}>Renewal, changes and cancellation:</strong> Subscriptions renew automatically each month until cancelled. You can cancel at any time from the billing portal on your dashboard; the plan stays active until the end of the paid period. Upgrades take effect immediately and are prorated; downgrades take effect immediately and the unused amount is credited to your next bill.
              </p>
              <p>
                <strong className={STRONG}>Refunds:</strong> Refunds are handled under our{" "}
                <Link href="/refund-policy" className={LINK}>Refund Policy</Link>
                , including a 14-day money-back guarantee on your first payment for a plan. Nothing in these Terms limits any refund right you have under applicable law or Paddle&apos;s Buyer Terms.
              </p>
            </section>

            {/* Section 11 */}
            <section id="intellectual-property" className={SECTION}>
              <h2 className={H2}>
                11. Intellectual Property Rights
              </h2>
              <p>
                Lelu retains all right, title, and interest in and to the Service, including all software, branding, trademarks, logos, domain names, design patterns, and proprietary evaluation algorithms.
              </p>
            </section>

            {/* Section 12 */}
            <section id="liability" className={SECTION}>
              <h2 className={H2}>
                12. Limitation of Liability & Warranty Disclaimer
              </h2>
              <p className={ui.eyebrow}>
                Provided &quot;As Is&quot;
              </p>
              <p>
                THE SERVICE IS PROVIDED ON AN &quot;AS IS&quot; AND &quot;AS AVAILABLE&quot; BASIS WITHOUT WARRANTIES OF ANY KIND, EXPRESS OR IMPLIED. TO THE MAXIMUM EXTENT PERMITTED BY APPLICABLE LAW, LELU AI DISCLAIMS ALL WARRANTIES, INCLUDING IMPLIED WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE, AND NON-INFRINGEMENT.
              </p>
              <p>
                IN NO EVENT SHALL LELU AI OR ITS OFFICERS, DIRECTORS, OR EMPLOYEES BE LIABLE FOR ANY INDIRECT, INCIDENTAL, SPECIAL, CONSEQUENTIAL, OR PUNITIVE DAMAGES ARISING FROM OR RELATED TO YOUR USE OF THE SERVICE OR AGENT ACTIONS AUTHORIZED THROUGH THE PLATFORM.
              </p>
            </section>

            {/* Section 13 */}
            <section id="indemnification" className={SECTION}>
              <h2 className={H2}>
                13. Indemnification
              </h2>
              <p>
                You agree to defend, indemnify, and hold harmless Lelu, its operator and its affiliates from and against any claims, liabilities, damages, judgments, losses, and expenses (including reasonable attorney fees) arising out of or in connection with your breach of these Terms or your deployment of AI agents.
              </p>
            </section>

            {/* Section 14 */}
            <section id="termination" className={SECTION}>
              <h2 className={H2}>
                14. Termination & Suspension
              </h2>
              <p>
                Lelu reserves the right to suspend or terminate your access to the Service at any time, with or without prior notice, in the event of a material violation of these Terms, non-payment, or security threat to our platform.
              </p>
            </section>

            {/* Section 15 */}
            <section id="governing-law" className={SECTION}>
              <h2 className={H2}>
                15. Governing Law & Contact Information
              </h2>
              <p>
                These Terms shall be governed by and construed in accordance with the laws of the Federal Democratic Republic of Ethiopia, without regard to its conflict of law principles. The courts of Addis Ababa, Ethiopia, have jurisdiction over any dispute arising from these Terms. Nothing in this section removes any mandatory consumer protection that the law of your country of residence gives you.
              </p>
              <p>
                Lelu is operated by Lelu-ai, a business owned by Abenezer Getachew Birhane, based in Addis Ababa, Ethiopia. Questions about these Terms: <a href="mailto:legal@lelu-ai.com" className={LINK}>legal@lelu-ai.com</a>.
              </p>
              <div className="flex flex-col gap-3 pt-4 sm:flex-row">
                <a
                  href="mailto:legal@lelu-ai.com"
                  className={ui.btnPrimary}
                >
                  <FiMail size={15} /> Contact Legal Team
                </a>
                <Link
                  href="/privacy"
                  className={ui.btnSecondary}
                >
                  <FiShield size={15} /> View Privacy Policy
                </Link>
              </div>
            </section>
          </main>
        </div>
      </div>
    </div>
  );
}
