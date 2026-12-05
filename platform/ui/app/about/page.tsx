"use client";

import Link from "next/link";
import { motion } from "framer-motion";
import { FaGithub, FaNpm, FaPython } from "react-icons/fa6";
import { FiBook, FiExternalLink, FiFileText, FiMail, FiShield } from "react-icons/fi";
import { ui } from "@/lib/ui";

const TEAM = [
  {
    initials: "AG",
    name: "Abenezer Getachew",
    role: "Founder",
    title: "Software Developer · AI Researcher",
    bio: [
      "Software developer and AI researcher with deep expertise in security infrastructure, distributed systems, and autonomous agent design.",
      "Built Lelu from the ground up — engine, SDKs, and platform — driven by the conviction that AI agents need purpose-built authorization infrastructure before they can be trusted in production.",
    ],
    links: [
      { label: "GitHub", href: "https://github.com/Abenezer0923", icon: <FaGithub /> },
      { label: "Contact", href: "mailto:abenezerg@lelu-ai.com", icon: <FiMail /> },
    ],
    avatarBg: "bg-zinc-950 dark:bg-[#20222B]",
    badge: "bg-zinc-950 dark:bg-white text-white dark:text-zinc-950",
  },
  {
    initials: "B",
    name: "Bereket",
    role: "Team",
    title: "Software Developer · UI/UX Designer",
    bio: [
      "Full-stack developer and UI/UX designer responsible for Lelu's platform interface, design system, and developer experience.",
      "Shapes how developers interact with Lelu — from the sandbox playground to the audit dashboard — ensuring security primitives feel approachable and intuitive.",
    ],
    links: [],
    avatarBg: "bg-zinc-600 dark:bg-zinc-700",
    badge: "bg-zinc-100 dark:bg-white/10 text-zinc-500 dark:text-zinc-300",
  },
];

const OVERVIEW = [
  { label: "Company", value: "Lelu-ai, owned by Abenezer Getachew Birhane, Addis Ababa, Ethiopia" },
  { label: "Founded", value: "2026" },
  { label: "Founder", value: "Abenezer Getachew" },
  { label: "Team", value: "3 members" },
  { label: "Product", value: "Authorization Engine for AI Agents" },
  { label: "Status", value: "Live — 2,000+ SDK downloads" },
  { label: "SDKs", value: "TypeScript, Python" },
  { label: "License", value: "Open Source (MIT)" },
];

const LINKS = [
  { name: "GitHub", icon: <FaGithub />, href: "https://github.com/lelu-ai/lelu" },
  { name: "npm Package", icon: <FaNpm />, href: "https://www.npmjs.com/package/lelu-agent-auth" },
  { name: "PyPI Package", icon: <FaPython />, href: "https://pypi.org/project/lelu-agent-auth-sdk" },
  { name: "Documentation", icon: <FiBook />, href: "/docs" },
  { name: "Research Paper", icon: <FiFileText />, href: "/paper.pdf" },
];

const PAPER = {
  title: "A Confidence You Can Measure",
  subtitle: "Validating Confidence-Gated Authorization for AI Agents",
  abstract:
    "Authorization systems for AI agents increasingly propose gating actions on model confidence — allow a tool call when the model is confident, escalate or deny when it isn't. We test that premise directly: a reproducible AUROC benchmark over 321,105 real answers from 15 chat models shows confidence separates correct from incorrect actions with an overall AUROC of 0.709, reaching 0.83 on the strongest models (GPT-4o).",
  author: "Abenezer Getachew",
};

const WHAT_WE_BUILT = [
  { title: "Confidence-Aware Gating", desc: "Every agent action carries a confidence score. Low-confidence actions route to human review automatically — no code change needed." },
  { title: "Human-in-the-Loop Review", desc: "Agents pause, queue their action, and resume once a human approves or denies. Full audit trail included." },
  { title: "Policy Enforcement", desc: "Write YAML or Rego policies to express complex rules. Allow, deny, or require review — per actor, action, or resource." },
  { title: "Complete Audit Trail", desc: "Every decision is logged with full context, input hash, output hash, latency, and confidence score for compliance and debugging." },
];

const fade = {
  initial: { opacity: 0, y: 16 },
  whileInView: { opacity: 1, y: 0 },
  viewport: { once: true, margin: "-80px" },
  transition: { duration: 0.5 },
};

const SECTION = `border-t px-5 py-20 sm:py-28 ${ui.border}`;
const GRID = "mx-auto grid max-w-6xl gap-10 lg:grid-cols-[minmax(0,1fr)_minmax(0,2fr)] lg:gap-16";
const CHIP =
  "inline-flex items-center gap-2 rounded-lg border border-zinc-300 px-3.5 py-2 text-[14px] font-medium text-zinc-950 transition-colors hover:bg-zinc-100 dark:border-white/[0.14] dark:text-white dark:hover:bg-white/[0.06]";

function SectionHead({ eyebrow, title }: { eyebrow: string; title: string }) {
  return (
    <motion.div {...fade} className="lg:sticky lg:top-28 lg:self-start">
      <p className={ui.eyebrow}>{eyebrow}</p>
      <h2 className={`mt-4 text-balance ${ui.h2}`}>{title}</h2>
    </motion.div>
  );
}

export default function AboutPage() {
  return (
    <div className={ui.page}>
      {/* ── Header ─────────────────────────────────────────────────── */}
      <section className="px-5 pb-20 pt-20 sm:pb-24 sm:pt-28">
        <motion.div
          initial={{ opacity: 0, y: 12 }}
          animate={{ opacity: 1, y: 0 }}
          transition={{ duration: 0.5 }}
          className="mx-auto max-w-6xl"
        >
          <p className={ui.eyebrow}>About</p>
          <h1 className={`mt-5 ${ui.h1}`}>Lelu AI</h1>
          <p className={`mt-6 max-w-[60ch] text-[19px] leading-relaxed ${ui.muted}`}>
            We are building authorization infrastructure for autonomous AI agents — the security
            layer that decides what an agent is allowed to do before it acts.
          </p>
        </motion.div>
      </section>

      {/* ── Company Overview ──────────────────────────────────────── */}
      <section className={SECTION}>
        <div className={GRID}>
          <SectionHead eyebrow="Company overview" title="At a glance." />
          <motion.div {...fade} className="min-w-0">
            <dl className={`grid grid-cols-1 gap-px overflow-hidden rounded-2xl border bg-zinc-200 sm:grid-cols-2 dark:bg-white/[0.08] ${ui.border}`}>
              {OVERVIEW.map((item) => (
                <div key={item.label} className="bg-white p-5 dark:bg-[#0D0E13]">
                  <dt className="font-mono text-[11.5px] uppercase tracking-[0.12em] text-zinc-500">{item.label}</dt>
                  <dd className={`mt-2 text-[15px] font-medium leading-snug ${ui.strong}`}>{item.value}</dd>
                </div>
              ))}
            </dl>
            <div className="mt-6 flex flex-wrap gap-2.5">
              {LINKS.map((l) => (
                <a
                  key={l.name}
                  href={l.href}
                  target={l.href.startsWith("http") ? "_blank" : undefined}
                  rel="noopener noreferrer"
                  className={`group ${CHIP}`}
                >
                  <span className="text-[15px]">{l.icon}</span>
                  {l.name}
                  <FiExternalLink className="text-zinc-400 transition-colors group-hover:text-zinc-950 dark:group-hover:text-white" size={12} />
                </a>
              ))}
            </div>
          </motion.div>
        </div>
      </section>

      {/* ── Mission ────────────────────────────────────────────────── */}
      <section className={SECTION}>
        <div className={GRID}>
          <SectionHead eyebrow="Mission" title="Agents need a security layer of their own." />
          <motion.div {...fade} className={`max-w-[65ch] space-y-5 text-[17px] leading-relaxed ${ui.muted}`}>
            <p>
              AI agents are powerful enough to take real actions — processing refunds, modifying
              databases, sending emails, making business decisions. But traditional authorization
              systems were not built for AI. They assume deterministic, human-driven actions.
            </p>
            <p>
              AI agents operate with uncertainty, make probabilistic decisions, and can be
              manipulated through prompt injection attacks. Companies need a security layer
              designed specifically for autonomous AI.
            </p>
            <p className="border-l-2 border-zinc-950 pl-5 font-medium text-zinc-950 dark:border-white dark:text-white">
              Lelu provides the security infrastructure that makes AI agents safe for production —
              allowing companies to move fast without breaking things.
            </p>
          </motion.div>
        </div>
      </section>

      {/* ── What We Built ──────────────────────────────────────────── */}
      <section className={SECTION}>
        <div className={GRID}>
          <SectionHead eyebrow="What we built" title="Checks that run before an agent acts." />
          <div className="grid min-w-0 grid-cols-1 gap-4 sm:grid-cols-2">
            {WHAT_WE_BUILT.map((item, i) => (
              <motion.div
                key={item.title}
                {...fade}
                transition={{ duration: 0.45, delay: (i % 2) * 0.07 }}
                className={`${ui.card} p-6`}
              >
                <h3 className={ui.h3}>{item.title}</h3>
                <p className={`mt-2 ${ui.body}`}>{item.desc}</p>
              </motion.div>
            ))}
          </div>
        </div>
      </section>

      {/* ── Research ───────────────────────────────────────────────── */}
      <section className={SECTION}>
        <div className={GRID}>
          <SectionHead eyebrow="Research" title="Published, reproducible research." />
          <motion.div {...fade} className={`${ui.card} min-w-0 p-6 sm:p-8`}>
            <div className="flex items-center gap-2.5 text-zinc-500">
              <FiFileText size={15} />
              <span className="font-mono text-[12px] uppercase tracking-[0.12em]">Paper · {PAPER.author}</span>
            </div>
            <h3 className={`mt-4 text-[24px] font-semibold leading-tight tracking-[-0.02em] ${ui.strong}`}>{PAPER.title}</h3>
            <p className={`mt-1.5 text-[16px] ${ui.muted}`}>{PAPER.subtitle}</p>
            <p className={`mt-5 max-w-[65ch] ${ui.body}`}>{PAPER.abstract}</p>
            <a href="/paper.pdf" target="_blank" rel="noopener noreferrer" className={`mt-7 ${ui.btnPrimary}`}>
              <FiFileText size={14} /> Read the paper (PDF)
            </a>
          </motion.div>
        </div>
      </section>

      {/* ── Team ───────────────────────────────────────────────────── */}
      <section className={SECTION}>
        <div className={GRID}>
          <SectionHead eyebrow="Team" title="The people building Lelu." />
          <div className="min-w-0 space-y-4">
            {TEAM.map((person) => (
              <motion.div key={person.name} {...fade} className={`${ui.card} flex flex-col gap-5 p-6 sm:flex-row sm:p-7`}>
                <div
                  className={`flex h-14 w-14 shrink-0 items-center justify-center rounded-xl text-[18px] font-semibold text-white ${person.avatarBg}`}
                >
                  {person.initials}
                </div>
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-2.5">
                    <h3 className={ui.h3}>{person.name}</h3>
                    <span
                      className={`rounded-full px-2.5 py-0.5 font-mono text-[11px] uppercase tracking-[0.08em] ${person.badge}`}
                    >
                      {person.role}
                    </span>
                  </div>
                  <p className="mt-1 text-[14px] text-zinc-500">{person.title}</p>
                  <div className="mt-4 max-w-[65ch] space-y-3">
                    {person.bio.map((line, i) => (
                      <p key={i} className={ui.body}>
                        {line}
                      </p>
                    ))}
                  </div>
                  {person.links.length > 0 && (
                    <div className="mt-5 flex flex-wrap gap-2.5">
                      {person.links.map((l) => (
                        <a
                          key={l.label}
                          href={l.href}
                          target={l.href.startsWith("http") ? "_blank" : undefined}
                          rel="noopener noreferrer"
                          className={CHIP}
                        >
                          <span className="text-[15px]">{l.icon}</span>
                          {l.label}
                        </a>
                      ))}
                    </div>
                  )}
                </div>
              </motion.div>
            ))}
          </div>
        </div>
      </section>

      {/* ── Contact ────────────────────────────────────────────────── */}
      <section className={SECTION}>
        <div className={GRID}>
          <SectionHead eyebrow="Contact" title="Get in touch." />
          <div className="grid min-w-0 grid-cols-1 gap-4 sm:grid-cols-2">
            {[
              { kind: "General", email: "abenezerg@lelu-ai.com", icon: <FiMail size={16} /> },
              { kind: "Security", email: "security@lelu-ai.com", icon: <FiShield size={16} /> },
            ].map((c) => (
              <motion.a
                key={c.email}
                {...fade}
                href={`mailto:${c.email}`}
                className={`${ui.card} group flex items-center gap-4 p-5 transition-colors hover:!border-zinc-400 dark:hover:!border-white/25`}
              >
                <span
                  className={`flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border text-zinc-600 transition-colors group-hover:bg-zinc-950 group-hover:text-white dark:text-zinc-400 dark:group-hover:bg-white dark:group-hover:text-zinc-950 ${ui.border}`}
                >
                  {c.icon}
                </span>
                <span className="min-w-0">
                  <span className="block font-mono text-[11.5px] uppercase tracking-[0.12em] text-zinc-500">{c.kind}</span>
                  <span className={`mt-0.5 block truncate text-[15px] font-medium ${ui.strong}`}>{c.email}</span>
                </span>
              </motion.a>
            ))}
          </div>
        </div>
      </section>

      {/* ── Open Source ────────────────────────────────────────────── */}
      <section className="px-5 pb-24 sm:pb-32">
        <motion.div
          {...fade}
          className={`${ui.card} mx-auto flex max-w-6xl flex-col items-start justify-between gap-6 p-8 sm:flex-row sm:items-center sm:p-10`}
        >
          <div>
            <p className={ui.eyebrow}>Open Source — MIT License</p>
            <p className={`mt-3 max-w-[52ch] text-[17px] leading-relaxed ${ui.muted}`}>
              Security infrastructure should be transparent and auditable. Self-host or use our managed platform.
            </p>
          </div>
          <Link
            href="https://github.com/lelu-ai/lelu"
            target="_blank"
            rel="noopener noreferrer"
            className={`shrink-0 ${ui.btnPrimary}`}
          >
            <FaGithub size={15} /> View on GitHub
          </Link>
        </motion.div>
      </section>
    </div>
  );
}
