import Link from "next/link";
import type { ReactNode } from "react";
import type { IconType } from "react-icons";
import { FaAws, FaGithub } from "react-icons/fa6";
import {
  SiAnthropic,
  SiClaude,
  SiCrewai,
  SiLangchain,
  SiLanggraph,
  SiModelcontextprotocol,
  SiVercel,
} from "react-icons/si";
import { TbBrandOpenai } from "react-icons/tb";
import CodeTabs from "@/components/home/CodeTabs";
import { CopyCommand } from "@/components/home/Copy";
import DecisionConsole from "@/components/home/DecisionConsole";
import DemoVideo from "@/components/home/DemoVideo";
import { features } from "@/components/home/features";
import {
  Arrow,
  GridBackdrop,
  SectionHead,
  card,
  container,
  muted,
  primaryBtn,
  secondaryBtn,
  section,
  textLink,
} from "@/components/home/parts";
import { Reveal } from "@/components/home/Reveal";
import TryIt from "@/components/home/TryIt";
import { LeluMark } from "@/components/ui/LeluMark";
import { PLANS } from "@/lib/billing/plans";
import { reviewClaims } from "@/lib/review-claims";

const GITHUB = "https://github.com/lelu-ai/lelu";
const SETUP = "npx -y lelu-mcp setup";
const START = "npx -y lelu-mcp start";

/* Only integrations with a guide or a runnable example behind the link. */
const INTEGRATIONS: { name: string; href: string; Icon: IconType }[] = [
  { name: "OpenAI", href: "/docs/integrations/openai", Icon: TbBrandOpenai },
  { name: "Anthropic", href: "/docs/integrations/anthropic", Icon: SiAnthropic },
  { name: "Claude Code", href: "/docs/integrations/claude-code-plugin", Icon: SiClaude },
  { name: "MCP", href: "/docs/integrations/mcp", Icon: SiModelcontextprotocol },
  { name: "LangChain", href: "/docs/integrations/langchain", Icon: SiLangchain },
  { name: "LangGraph", href: "/docs/integrations/langgraph", Icon: SiLanggraph },
  { name: "CrewAI", href: `${GITHUB}/tree/main/examples/crewai`, Icon: SiCrewai },
  { name: "Vercel AI SDK", href: "/docs/integrations/vercel-ai", Icon: SiVercel },
  { name: "Strands", href: "/docs/integrations/strands", Icon: FaAws },
];

const WHY: { question: string; prompt: string; lelu: string }[] = [
  {
    question: "Where the rule lives",
    prompt: "In text the model reads, and can be talked out of.",
    lelu: "In a check that runs outside the model, before the call does.",
  },
  {
    question: "When a call is risky",
    prompt: "The agent decides for itself whether to go ahead.",
    lelu: "The call waits until a person approves it.",
  },
  {
    question: "When someone asks what happened",
    prompt: "You piece it together from chat transcripts.",
    lelu: "You read a log of every decision and its reason.",
  },
];

const FAQ: { q: string; a: ReactNode }[] = [
  {
    q: "Does Lelu stop the agent by itself?",
    a: (
      <>
        In Claude Code and Codex, yes, once you turn blocking on: the hook runs outside the model. The MCP proxy does the same for MCP servers. In
        your own code, check the decision before you run the tool. The hook can&apos;t see inside scripts the agent runs, so treat it as a
        safety net, not a sandbox.{" "}
        <Link href="/docs/security/limits" className="font-medium text-zinc-950 underline underline-offset-4 dark:text-white">
          Read what Lelu does not do
        </Link>
        .
      </>
    ),
  },
  {
    q: "I already use OPA or Cedar. Why add this?",
    a: "Bring your policies with you: the engine evaluates Rego and Cedar. It adds human approval of the exact call, a signed record, and signals such as the injection screen that can only make a decision stricter.",
  },
  {
    q: "Can't the agent lie about its confidence?",
    a: "It can. That's why confidence only ever tightens a decision. A high score never unlocks something your policy forbids.",
  },
  {
    q: "Is it really free?",
    a: "Yes. The engine, SDKs, MCP server, plugins and dashboard are MIT licensed, and you can host all of it yourself. Paid cloud plans cover hosting, call volume and support, never security features.",
  },
];

export default function HomeView({ hostedReviews }: { hostedReviews: boolean }) {
  // The human-review copy depends on whether the hosted queue is live (#427).
  const claims = reviewClaims(hostedReviews);

  return (
    <div className="min-h-screen bg-[#FAFAFA] text-zinc-950 antialiased dark:bg-[#0A0B10] dark:text-white">
      {/* ── Hero ── */}
      <section className="relative overflow-hidden" aria-label="Introduction">
        <GridBackdrop size={56} mask="radial-gradient(ellipse 80% 60% at 50% 0%, black 30%, transparent 75%)" />
        <div
          className={`${container} relative grid items-center gap-14 pb-20 pt-14 sm:pt-20 lg:grid-cols-[minmax(0,1.1fr)_minmax(0,1fr)] lg:gap-16 lg:pb-24 short:!pb-12 short:!pt-10`}
        >
          <div className="min-w-0">
            <p className={`max-w-[500px] text-pretty text-[18px] font-medium leading-relaxed short:!text-[16px] ${muted}`}>
              Your agents can push code, send email and delete data. Do you know what they did today?
            </p>
            <h1 className="mt-5 text-[44px] font-semibold leading-[1.03] tracking-[-0.04em] sm:text-[64px] short:!mt-4 short:!text-[56px]">
              <span className="block text-balance">Stop Claude Code before it runs</span>{" "}
              <span className="block whitespace-nowrap font-mono tracking-[-0.06em] text-[#C62A2F] dark:text-[#F2555A]">rm -rf ~</span>
            </h1>
            <p className={`mt-6 max-w-[500px] text-pretty text-[18px] leading-relaxed short:!mt-4 short:!text-[16px] ${muted}`}>
              One command makes Claude Code and Codex check every tool call with Lelu first. It starts by only recording; you turn blocking on
              when you are ready. The same open-source engine authorizes any AI agent you build.
            </p>
            <div className="mt-9 flex flex-wrap gap-3 short:!mt-6">
              <Link href="/docs/quickstart" className={`${primaryBtn} w-full sm:w-auto`}>
                Get started <Arrow />
              </Link>
              <a href="#try" className={`${secondaryBtn} flex-1 sm:flex-none`}>
                Try Lelu
              </a>
              <a href={GITHUB} target="_blank" rel="noreferrer" className={`${secondaryBtn} flex-1 whitespace-nowrap sm:flex-none`}>
                <FaGithub className="h-4 w-4" aria-hidden="true" /> View on GitHub
              </a>
            </div>
            <CopyCommand command={SETUP} className="mt-6 max-w-[360px] short:!mt-4" />
            <p className="mt-3 text-pretty text-[14px] text-zinc-500 dark:text-zinc-400">Shows its changes and asks first. Linux and macOS, no account.</p>
            <p className="mt-1.5 max-w-[500px] text-pretty text-[14px] text-zinc-500 dark:text-zinc-400">
              Treat it as a safety net, not a sandbox: it can&apos;t see inside scripts the agent runs.{" "}
              <Link href="/docs/security/limits" className="font-medium text-zinc-950 underline underline-offset-4 dark:text-white">
                What it doesn&apos;t do
              </Link>
            </p>
          </div>
          <div className="min-w-0 motion-safe:animate-in motion-safe:fade-in motion-safe:slide-in-from-bottom-4 motion-safe:duration-700">
            <DecisionConsole />
          </div>
        </div>
      </section>

      {/* ── Integrations ── */}
      <section className="border-y border-zinc-200 py-9 dark:border-white/[0.06]" aria-label="Integrations">
        <div className={container}>
          <ul className="flex flex-wrap justify-center gap-x-8 gap-y-4">
            {INTEGRATIONS.map(({ name, href, Icon }) => (
              <li key={name}>
                <Link
                  href={href}
                  {...(href.startsWith("http") ? { target: "_blank", rel: "noreferrer" } : {})}
                  className="inline-flex items-center gap-2 py-1 text-[15px] font-medium text-zinc-600 transition-colors hover:text-zinc-950 dark:text-zinc-400 dark:hover:text-white"
                >
                  <Icon className="h-[18px] w-[18px]" aria-hidden="true" />
                  {name}
                </Link>
              </li>
            ))}
          </ul>
        </div>
      </section>

      {/* ── Why ── */}
      <section className={section} aria-label="Why Lelu">
        <div className={container}>
          <SectionHead
            title="A prompt is not a permission."
            sub="Agents delete files, issue refunds and deploy code. Telling the model to be careful is a request. Lelu makes it a rule."
          />
          <Reveal className="mt-12">
            <div className={`${card} overflow-hidden`}>
              <div className="hidden grid-cols-[1fr_1.2fr_1.2fr] border-b border-zinc-200 text-[14px] font-medium md:grid dark:border-white/[0.08]">
                <span />
                <span className="px-6 py-4 text-zinc-500 dark:text-zinc-400">Rules in the prompt</span>
                <span className="flex items-center gap-2.5 bg-zinc-50 px-6 py-4 dark:bg-white/[0.03]">
                  <LeluMark size={14} /> Rules in Lelu
                </span>
              </div>
              {WHY.map((row) => (
                <div
                  key={row.question}
                  className="grid border-b border-zinc-200 last:border-b-0 md:grid-cols-[1fr_1.2fr_1.2fr] dark:border-white/[0.08]"
                >
                  <h3 className="px-6 pt-6 text-[15px] font-semibold tracking-tight md:py-7">{row.question}</h3>
                  <p className="px-6 py-4 text-pretty text-[15px] leading-relaxed text-zinc-500 md:py-7 dark:text-zinc-400">
                    <span className="mb-1 block text-[13px] font-medium md:hidden">Rules in the prompt</span>
                    {row.prompt}
                  </p>
                  <p className="bg-zinc-50 px-6 py-4 text-pretty text-[15px] leading-relaxed md:py-7 dark:bg-white/[0.03]">
                    <span className="mb-1 block text-[13px] font-medium md:hidden">Rules in Lelu</span>
                    {row.lelu}
                  </p>
                </div>
              ))}
            </div>
          </Reveal>
        </div>
      </section>

      {/* ── How it works, live ── */}
      <section id="try" className={`scroll-mt-16 border-t border-zinc-200 ${section} dark:border-white/[0.06]`} aria-label="How it works">
        <div className={container}>
          <SectionHead
            title="One call in. One of four answers out."
            sub="Building your own agent? It asks the Lelu engine before each action. Pick one and see what comes back."
          />
          <Reveal className="mt-12">
            <TryIt reviewCopy={claims.homeOutcome} />
          </Reveal>
        </div>
      </section>

      {/* ── Demo video ── */}
      <section id="watch" className={`scroll-mt-16 border-t border-zinc-200 ${section} dark:border-white/[0.06]`} aria-label="Product demo">
        <div className={container}>
          <SectionHead
            center
            title="Watch Claude Code run through it."
            sub="Three minutes, with a real recorded session: a refund a person approves, a blocked delete, and a migration sent to a sandbox."
          />
          <Reveal className="mx-auto mt-12 max-w-[1040px]">
            <DemoVideo />
          </Reveal>
        </div>
      </section>

      {/* ── Features ── */}
      <section className={`border-t border-zinc-200 ${section} dark:border-white/[0.06]`} aria-label="Features">
        <div className={container}>
          <SectionHead
            title="The checks run outside the model."
            sub="Several layers look at each call, and the strictest answer wins."
          />
          <div className="mt-12 grid grid-cols-1 gap-4 md:grid-cols-2 lg:grid-cols-3">
            {features(claims.homeFeature).map((f, i) => (
              <Reveal
                key={f.title}
                delay={(i % 3) * 0.06}
                className={`min-w-0 ${f.layout === "full" ? "md:col-span-2 lg:col-span-3" : f.layout === "wide" ? "md:col-span-2" : ""}`}
              >
                <article
                  className={`${card} group relative flex h-full flex-col gap-6 p-6 transition-colors hover:border-zinc-400 dark:hover:border-white/25 ${
                    f.layout === "full" ? "lg:grid lg:grid-cols-2 lg:items-center lg:gap-12" : ""
                  }`}
                >
                  <div>
                    <h3 className="text-[18px] font-semibold tracking-tight">
                      <Link href={f.href} className="after:absolute after:inset-0 after:rounded-2xl [&_svg]:ml-1 [&_svg]:inline-block">
                        {f.title.slice(0, f.title.lastIndexOf(" ") + 1)}
                        {/* The last word and the arrow wrap together. */}
                        <span className="whitespace-nowrap">
                          {f.title.slice(f.title.lastIndexOf(" ") + 1)} <Arrow />
                        </span>
                      </Link>
                    </h3>
                    <p className={`mt-2 text-pretty text-[15px] leading-relaxed ${muted}`}>{f.body}</p>
                  </div>
                  <div className={`min-w-0 ${f.layout === "full" ? "" : "mt-auto"}`}>{f.visual}</div>
                </article>
              </Reveal>
            ))}
          </div>
        </div>
      </section>

      {/* ── Quickstart ── */}
      <section className={`border-t border-zinc-200 ${section} dark:border-white/[0.06]`} aria-label="Quickstart">
        <div className={`${container} grid gap-12 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.15fr)] lg:gap-16`}>
          <div className="min-w-0">
            <SectionHead title="Add it to your own agent." sub="Three steps. The engine, a starter policy and the audit log all live on your machine." />
            <ol className="mt-10 space-y-7">
              {[
                { title: "Start the engine", command: START },
                { title: "Install the SDK", command: "npm install lelu-agent-auth" },
                { title: "Ask before each tool call" },
              ].map((s, i) => (
                <li key={s.title} className="flex gap-4">
                  <span className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-zinc-950 text-[13px] font-semibold text-white dark:bg-white dark:text-zinc-950">
                    {i + 1}
                  </span>
                  <div className="min-w-0 flex-1">
                    <h3 className="pt-0.5 text-[15px] font-medium">{s.title}</h3>
                    {s.command ? (
                      <CopyCommand command={s.command} className="mt-3" />
                    ) : (
                      <p className={`mt-1.5 text-[15px] leading-relaxed ${muted}`}>
                        Use the TypeScript or Python SDK, or plain HTTP from anything else.
                      </p>
                    )}
                  </div>
                </li>
              ))}
            </ol>
            <Link href="/docs/quickstart" className={`${textLink} mt-10`}>
              Read the quickstart <Arrow />
            </Link>
          </div>
          <Reveal className="min-w-0 self-center">
            <CodeTabs />
          </Reveal>
        </div>
      </section>

      {/* ── Self-host or cloud ── */}
      <section className={`border-t border-zinc-200 ${section} dark:border-white/[0.06]`} aria-label="Ways to run Lelu">
        <div className={container}>
          <SectionHead title="Run it yourself, or let us." sub="Both use the same open-source engine." />
          <div className="mt-12 grid gap-4 md:grid-cols-2">
            <Reveal>
              <div className={`${card} flex h-full flex-col p-6 sm:p-8`}>
                <h3 className="text-[22px] font-semibold tracking-tight">Self-host</h3>
                <p className={`mt-2 text-pretty text-[15px] leading-relaxed ${muted}`}>
                  For local agents, air-gapped setups and full control. Everything stays on your infrastructure.
                </p>
                <p className="mt-6 text-pretty text-[15px] font-medium">Free forever, MIT licensed</p>
                <div className="mt-auto pt-8">
                  <Link href="/docs/installation" className={`${secondaryBtn} w-full sm:w-auto`}>
                    Install Lelu <Arrow />
                  </Link>
                </div>
              </div>
            </Reveal>
            <Reveal delay={0.06}>
              <div className={`${card} flex h-full flex-col p-6 sm:p-8`}>
                <h3 className="text-[22px] font-semibold tracking-tight">Lelu Cloud</h3>
                <p className={`mt-2 text-pretty text-[15px] leading-relaxed ${muted}`}>
                  For teams that want a hosted engine and a shared dashboard. Slack approvals and custom policies need a self-hosted engine for now.
                </p>
                <p className="mt-6 text-pretty text-[15px] font-medium">
                  {PLANS.free.includedCalls.toLocaleString("en-US")} calls a month free, no card needed
                </p>
                <div className="mt-auto flex flex-wrap items-center gap-x-6 gap-y-4 pt-8">
                  <Link href="/register" className={`${secondaryBtn} w-full sm:w-auto`}>
                    Create a free account <Arrow />
                  </Link>
                  <Link href="/pricing" className={textLink}>
                    See pricing
                  </Link>
                </div>
              </div>
            </Reveal>
          </div>
        </div>
      </section>

      {/* ── FAQ ── */}
      <section className={`border-t border-zinc-200 ${section} dark:border-white/[0.06]`} aria-label="Questions">
        <div className={`${container} grid gap-10 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.6fr)] lg:gap-16`}>
          <SectionHead title="Fair questions." />
          <div className="divide-y divide-zinc-200 border-y border-zinc-200 dark:divide-white/[0.08] dark:border-white/[0.08]">
            {FAQ.map((f, i) => (
              <details key={f.q} open={i === 0} className="group/faq">
                <summary className="flex cursor-pointer list-none items-center justify-between gap-6 py-5 text-[17px] font-medium [&::-webkit-details-marker]:hidden">
                  {f.q}
                  <svg
                    width="16"
                    height="16"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="2"
                    aria-hidden="true"
                    className="shrink-0 text-zinc-500 transition-transform group-open/faq:rotate-45"
                  >
                    <path d="M12 5v14M5 12h14" />
                  </svg>
                </summary>
                <p className={`max-w-[62ch] pb-6 text-pretty text-[15px] leading-relaxed ${muted}`}>{f.a}</p>
              </details>
            ))}
          </div>
        </div>
      </section>

      {/* ── Closing call to action ── */}
      <section className="pb-16 sm:pb-24" aria-label="Get started">
        <div className={container}>
          <Reveal>
            <div className="relative overflow-hidden rounded-3xl bg-zinc-950 px-6 py-16 text-center text-white sm:px-16 sm:py-20 dark:bg-white dark:text-zinc-950">
              <LeluMark size={40} className="mx-auto text-white dark:text-zinc-950" />
              <h2 className="mx-auto mt-8 max-w-xl text-balance text-[32px] font-semibold leading-[1.1] tracking-[-0.03em] sm:text-[44px]">
                Put a check in front of your agent.
              </h2>
              <p className="mx-auto mt-4 max-w-md text-pretty text-[17px] leading-relaxed text-zinc-300 dark:text-zinc-600">
                Start with one command, or help build it. Lelu is open source and contributions of every size are welcome.
              </p>
              <div className="mt-9 flex flex-wrap items-center justify-center gap-3">
                <Link
                  href="/docs/quickstart"
                  className="group inline-flex h-12 w-full items-center justify-center gap-2 rounded-lg bg-white px-5 text-[15px] font-medium text-zinc-950 transition hover:bg-zinc-200 sm:w-auto dark:bg-zinc-950 dark:text-white dark:hover:bg-zinc-800"
                >
                  Get started <Arrow />
                </Link>
                <a
                  href={GITHUB}
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex h-12 w-full items-center justify-center gap-2 rounded-lg border border-white/25 px-5 text-[15px] font-medium transition hover:bg-white/10 sm:w-auto dark:border-zinc-300 dark:hover:bg-zinc-100"
                >
                  <FaGithub className="h-4 w-4" aria-hidden="true" /> Star on GitHub
                </a>
              </div>
              <a
                href={`${GITHUB}/labels/good%20first%20issue`}
                target="_blank"
                rel="noreferrer"
                className="mt-7 inline-block text-[14px] text-zinc-300 underline underline-offset-4 hover:text-white dark:text-zinc-600 dark:hover:text-zinc-950"
              >
                Pick up a good first issue
              </a>
            </div>
          </Reveal>
        </div>
      </section>
    </div>
  );
}
