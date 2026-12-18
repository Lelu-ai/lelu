"use client";

import Link from "next/link";
import { motion } from "framer-motion";
import PlanCta from "@/components/billing/PlanCta";
import { OVERAGE_BLOCK, OVERAGE_USD_PER_BLOCK, PLANS, type PlanId } from "@/lib/billing/plans";
import { CONTACT_EMAIL, contactMailto } from "@/lib/contact";
import { HOSTED_REVIEW_COMPARE_LABEL, HOSTED_REVIEW_PRICING_LINE, pricingFeatures, pricingRows } from "@/lib/review-claims";
import { DECISION_COLOR, ui } from "@/lib/ui";

/* ── Pricing: per authorize call, never per seat ───────────────────── */

const fmt = (n: number) => n.toLocaleString("en-US");
const OVERAGE = `$${OVERAGE_USD_PER_BLOCK.toFixed(2)} per ${fmt(OVERAGE_BLOCK)} calls`;

interface Tier {
  id: PlanId;
  price: string;
  period: string;
  tagline: string;
  features: string[];
  cta:
    | { kind: "link"; label: string; href: string }
    | { kind: "plan"; label: string; plan: "starter" | "growth" }
    | { kind: "external"; label: string; href: string };
  badge?: string;
  highlight?: boolean;
}

const TIERS: Tier[] = [
  {
    id: "free",
    price: "$0",
    period: "month",
    tagline: "Try Lelu on a real project.",
    features: [
      `${fmt(PLANS.free.includedCalls)} authorize calls a month`,
      "Stops at the limit, so never a surprise bill",
      "Unlimited agents and team members",
      "Hosted engine, dashboard and sandbox",
      HOSTED_REVIEW_PRICING_LINE,
      "Slack approvals and custom policies with a self-hosted engine (hosted: coming soon)",
      `${PLANS.free.auditRetentionDays}-day audit history`,
      "Community support",
    ],
    cta: { kind: "link", label: "Start free", href: "/register" },
  },
  {
    id: "starter",
    price: `$${PLANS.starter.priceUsd}`,
    period: "month",
    tagline: "For small teams running agents in production.",
    features: [
      `${fmt(PLANS.starter.includedCalls)} authorize calls a month`,
      `Then ${OVERAGE}, never blocked`,
      "Unlimited agents and team members",
      "Unlimited audit history",
      "Email support",
      "Billed monthly, cancel any time",
    ],
    cta: { kind: "plan", label: "Choose Starter", plan: "starter" },
    badge: "Recommended",
    highlight: true,
  },
  {
    id: "growth",
    price: `$${PLANS.growth.priceUsd}`,
    period: "month",
    tagline: "For scaling production workloads.",
    features: [
      `${fmt(PLANS.growth.includedCalls)} authorize calls a month`,
      `Then ${OVERAGE}, never blocked`,
      "Everything in Starter",
      "Priority support in a shared Slack channel",
      "Billed monthly, cancel any time",
    ],
    cta: { kind: "plan", label: "Choose Growth", plan: "growth" },
  },
  {
    id: "enterprise",
    price: "Custom",
    period: "annual",
    tagline: "For custom volume, deployment and compliance.",
    features: [
      "Custom authorize-call volume",
      "Annual billing",
      "Help running the engine in your own infrastructure",
      "OIDC single sign-on with group-to-role mapping",
      "SAML, SCIM and SIEM audit export (coming soon)",
      "Custom integrations",
    ],
    cta: { kind: "external", label: "Talk to us", href: contactMailto("Lelu Enterprise plan") },
  },
];

// Comparison table: one row per feature, one cell per plan in TIERS order.
const COMPARE: { label: string; cells: [string, string, string, string] }[] = [
  { label: "Monthly price", cells: ["$0", `$${PLANS.starter.priceUsd}`, `$${PLANS.growth.priceUsd}`, "Custom"] },
  {
    label: "Authorize calls included",
    cells: [fmt(PLANS.free.includedCalls), fmt(PLANS.starter.includedCalls), fmt(PLANS.growth.includedCalls), "Custom"],
  },
  { label: "Past the included calls", cells: ["Paused until the 1st", OVERAGE, OVERAGE, "Custom"] },
  { label: "Agents and team members", cells: ["Unlimited", "Unlimited", "Unlimited", "Unlimited"] },
  { label: "Audit history", cells: [`${PLANS.free.auditRetentionDays} days`, "Unlimited", "Unlimited", "Unlimited"] },
  { label: "Dashboard and sandbox", cells: ["✓", "✓", "✓", "✓"] },
  { label: HOSTED_REVIEW_COMPARE_LABEL, cells: ["✓", "✓", "✓", "✓"] },
  {
    label: "Slack approvals and custom policies, self-hosted engine",
    cells: ["✓", "✓", "✓", "✓"],
  },
  {
    label: "Slack approvals and custom policies, hosted engine",
    cells: ["Coming soon", "Coming soon", "Coming soon", "Coming soon"],
  },
  { label: "Support", cells: ["Community", "Email", "Priority, shared Slack", "Dedicated"] },
  { label: "Self-hosting help, custom integrations", cells: ["—", "—", "—", "✓"] },
];

const FAQ = [
  {
    q: "What counts as an authorize call?",
    a: "Each live call to /v1/authorize made with a cloud API key counts as one. Sandbox calls, using the dashboard and managing agents or keys do not count.",
  },
  {
    q: "What happens when I reach my plan's calls?",
    a: `On Free, calls past ${fmt(PLANS.free.includedCalls)} are declined with a clear quota error until the 1st of the month, and you are never charged. On Starter and Growth your agents keep running: extra calls cost ${OVERAGE}, rounded up to the next ${fmt(OVERAGE_BLOCK)}, and are added to your next invoice.`,
  },
  {
    q: "How do upgrades and downgrades work?",
    a: "Switch any time from this page. An upgrade starts immediately and charges the prorated difference. A downgrade also switches immediately, and the unused part of the higher price is credited on your next bill.",
  },
  {
    q: "Why per call and not per agent?",
    a: "Agents are cheap to create and you should not have to ration them. Every plan has unlimited agents and team members; you pay for the authorization work Lelu does.",
  },
  {
    q: "Is the self-hosted engine really free?",
    a: "Yes. The engine, SDKs, MCP server and dashboard are MIT-licensed. Run npx -y lelu-mcp start, or deploy it yourself, with no account and no limits. The plans above are for the hosted cloud.",
  },
  {
    q: "Can I pay annually or get a custom volume?",
    a: `Yes, on Enterprise. Email ${CONTACT_EMAIL} and we will set up annual billing or a custom call volume for your account.`,
  },
  {
    q: "How do I pay, and can I cancel?",
    a: "Plans are billed monthly in US dollars through Paddle, our merchant of record, and sales tax or VAT is added at checkout. Manage or cancel any time from the Manage billing button on your dashboard.",
  },
  {
    q: "Can I get a refund?",
    a: `Yes. Ask within 14 days of your first payment for a plan and we refund it in full, no reason needed. A renewal you meant to cancel is refunded if you ask within 14 days. Email ${CONTACT_EMAIL}, and see the Refund Policy linked at the bottom of this page.`,
  },
];

const fade = {
  initial: { opacity: 0, y: 16 },
  whileInView: { opacity: 1, y: 0 },
  viewport: { once: true, margin: "-80px" },
  transition: { duration: 0.5 },
};

const CARD_LINK = `${ui.btnSecondary} mt-6 w-full`;

function Check() {
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2.5"
      className="mt-[5px] shrink-0"
      style={{ color: DECISION_COLOR.allow }}
      aria-hidden
    >
      <path d="M20 6L9 17l-5-5" />
    </svg>
  );
}

function Arrow() {
  return (
    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden>
      <path d="M5 12h14M12 5l7 7-7 7" />
    </svg>
  );
}

function SectionHead({ eyebrow, title, sub }: { eyebrow: string; title: string; sub?: string }) {
  return (
    <motion.div {...fade} className="mx-auto max-w-2xl text-center">
      <p className={ui.eyebrow}>{eyebrow}</p>
      <h2 className={`mt-4 ${ui.h2}`}>{title}</h2>
      {sub && <p className={`mt-4 ${ui.lead}`}>{sub}</p>}
    </motion.div>
  );
}

export default function PricingView({ hostedReviews }: { hostedReviews: boolean }) {
  // The hosted review queue is listed only once it is live (#427).
  const tiers = TIERS.map((t) => ({ ...t, features: pricingFeatures(t.features, hostedReviews) }));
  const compare = pricingRows(COMPARE, hostedReviews);
  return (
    <div className={ui.page}>
      {/* Head */}
      <section className="px-5 pb-12 pt-20 text-center sm:pt-28">
        <motion.div initial={{ opacity: 0, y: 12 }} animate={{ opacity: 1, y: 0 }} transition={{ duration: 0.5 }}>
          <p className={ui.eyebrow}>Pricing</p>
          <h1 className={`mx-auto mt-5 max-w-3xl text-balance ${ui.h1}`}>Start free. Pay for calls, not seats.</h1>
          <p className={`mx-auto mt-5 max-w-[60ch] ${ui.lead}`}>
            Every plan has unlimited agents and team members. Paid plans never stop your agents at a limit; extra
            calls are simply billed at {OVERAGE}.
          </p>
        </motion.div>
      </section>

      {/* Self-host strip */}
      <section className="px-5 pb-6">
        <div
          className={`${ui.inset} mx-auto flex max-w-6xl flex-col gap-4 p-5 sm:flex-row sm:items-center sm:justify-between sm:px-6`}
        >
          <div>
            <p className={`text-[15px] font-semibold ${ui.strong}`}>Open source: $0, forever, on your own machines</p>
            <p className={`mt-1 ${ui.body}`}>
              The full engine, MIT-licensed, with unlimited calls. No account needed:{" "}
              <code className="whitespace-nowrap font-mono text-[13px] text-zinc-950 dark:text-white">npx -y lelu-mcp start</code>
            </p>
          </div>
          <Link href="/docs/quickstart" className={`${ui.btnSecondary} shrink-0`}>
            Self-host guide <Arrow />
          </Link>
        </div>
      </section>

      {/* Tiers */}
      <section className="px-5 pb-20 sm:pb-24">
        <div className="mx-auto grid max-w-6xl gap-4 md:grid-cols-2 lg:grid-cols-4">
          {tiers.map((t, i) => (
            <motion.div
              key={t.id}
              initial={{ opacity: 0, y: 18 }}
              animate={{ opacity: 1, y: 0 }}
              transition={{ duration: 0.45, delay: i * 0.08 }}
              className={`${ui.card} relative flex flex-col p-6 ${
                t.highlight ? "!border-zinc-950 dark:!border-white/40 dark:!bg-white/[0.04]" : ""
              }`}
            >
              <div className="flex items-center justify-between gap-3">
                <h2 className={ui.h3}>{PLANS[t.id].name}</h2>
                {t.badge && (
                  <span className="rounded-full bg-zinc-950 px-2.5 py-0.5 font-mono text-[11px] uppercase tracking-[0.08em] text-white dark:bg-white dark:text-zinc-950">
                    {t.badge}
                  </span>
                )}
              </div>
              <div className="mt-5 flex items-baseline gap-1.5">
                <span className={`text-[40px] font-semibold leading-none tracking-[-0.04em] ${ui.strong}`}>{t.price}</span>
                <span className={`text-[14px] ${ui.faint}`}>/ {t.period}</span>
              </div>
              <p className={`mt-3 lg:min-h-[3.25em] ${ui.body}`}>{t.tagline}</p>
              <ul className={`mt-6 flex-1 space-y-3 border-t pt-6 ${ui.border}`}>
                {t.features.map((f) => (
                  <li key={f} className="flex items-start gap-2.5 text-[14px] leading-snug text-zinc-700 dark:text-zinc-300">
                    <Check />
                    {f}
                  </li>
                ))}
              </ul>
              {t.cta.kind === "plan" ? (
                <PlanCta plan={t.cta.plan} label={t.cta.label} primary={!!t.highlight} />
              ) : t.cta.kind === "external" ? (
                <a href={t.cta.href} className={CARD_LINK}>
                  {t.cta.label}
                </a>
              ) : (
                <Link href={t.cta.href} className={CARD_LINK}>
                  {t.cta.label}
                </Link>
              )}
            </motion.div>
          ))}
        </div>
      </section>

      {/* Compare */}
      <section className={`border-t px-5 py-24 sm:py-32 ${ui.border}`}>
        <div className="mx-auto max-w-6xl">
          <SectionHead eyebrow="Compare" title="Every plan, side by side." />
          <motion.div {...fade} className={`${ui.card} mt-12 overflow-x-auto`}>
            <table className="w-full min-w-[680px] text-left text-[14px]">
              <thead>
                <tr className={`border-b ${ui.border}`}>
                  <th className={`px-5 py-4 font-medium ${ui.faint}`}>Compare plans</th>
                  {tiers.map((t) => (
                    <th key={t.id} className={`px-5 py-4 font-semibold ${ui.strong}`}>
                      {PLANS[t.id].name}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {compare.map((row) => (
                  <tr key={row.label} className={`border-b last:border-b-0 ${ui.border}`}>
                    <td className={`px-5 py-4 ${ui.muted}`}>{row.label}</td>
                    {row.cells.map((c, i) => (
                      <td key={tiers[i].id} className={`px-5 py-4 ${ui.strong}`}>
                        {c}
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </motion.div>
        </div>
      </section>

      {/* FAQ */}
      <section className={`border-t px-5 py-24 sm:py-32 ${ui.border}`}>
        <div className="mx-auto max-w-3xl">
          <SectionHead eyebrow="FAQ" title="Questions" />
          <dl className={`mt-12 divide-y border-y ${ui.divide} ${ui.border}`}>
            {FAQ.map((f) => (
              <motion.div key={f.q} {...fade} className="py-7">
                <dt className={`text-[17px] font-semibold tracking-tight ${ui.strong}`}>{f.q}</dt>
                <dd className={`mt-2.5 max-w-[65ch] ${ui.body}`}>{f.a}</dd>
              </motion.div>
            ))}
          </dl>
        </div>
      </section>
    </div>
  );
}
