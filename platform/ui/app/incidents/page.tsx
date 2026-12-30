import type { Metadata } from "next";
import Link from "next/link";
import { INCIDENTS, INCIDENTS_HONEST, INCIDENTS_INTRO, INCIDENTS_TESTED, INCIDENTS_USE } from "@/data/incidents";
import { ui } from "@/lib/ui";

const GITHUB = "https://github.com/Lelu-ai/lelu";

export const metadata: Metadata = {
  title: "Real incidents with AI agents",
  description:
    "AI agents that deleted databases, home directories and email: what happened, with sources, whether Lelu would have stopped it, and a tested policy for each.",
};

const link = "font-medium text-zinc-950 underline underline-offset-4 dark:text-white";

/* Shows the text between backticks as code. */
function Text({ children }: { children: string }) {
  return children.split("`").map((part, i) =>
    i % 2 === 1 ? (
      <code key={part} className="break-words font-mono text-[0.88em] text-zinc-950 dark:text-white">
        {part}
      </code>
    ) : (
      part
    ),
  );
}

export default function IncidentsPage() {
  return (
    <div className={ui.page}>
      <section className={`${ui.container} pb-16 pt-20 sm:pt-28`}>
        <h1 className={`max-w-[18ch] text-balance ${ui.h1}`}>Real incidents with AI agents</h1>
        <p className={`mt-6 max-w-[62ch] text-pretty ${ui.lead}`}>{INCIDENTS_INTRO}</p>
        <p className={`mt-4 max-w-[62ch] text-pretty text-[17px] font-medium leading-relaxed ${ui.strong}`}>{INCIDENTS_HONEST}</p>

        <div aria-hidden="true" className={`mt-12 hidden grid-cols-[130px_minmax(0,1fr)_220px] gap-x-6 pb-3 text-[14px] sm:grid ${ui.faint}`}>
          <span>When</span>
          <span>What happened</span>
          <span>Would Lelu have stopped it?</span>
        </div>
        <ul className={`mt-12 divide-y border-y sm:mt-0 ${ui.border} ${ui.divide}`}>
          {INCIDENTS.map((i) => (
            <li key={i.id}>
              <a
                href={`#${i.id}`}
                className="group grid gap-x-6 gap-y-1 py-4 text-[15px] sm:grid-cols-[130px_minmax(0,1fr)_220px] sm:items-baseline"
              >
                <span className={ui.faint}>{i.when}</span>
                <span className={`font-medium underline-offset-4 group-hover:underline ${ui.strong}`}>{i.title}</span>
                <span className={ui.muted}>
                  <span className="sm:sr-only">Would Lelu have stopped it? </span>
                  {i.verdict}
                </span>
              </a>
            </li>
          ))}
        </ul>
      </section>

      {INCIDENTS.map((i) => (
        <section key={i.id} id={i.id} aria-labelledby={`${i.id}-title`} className={`scroll-mt-16 border-t ${ui.border}`}>
          <div className={`${ui.container} grid gap-x-16 gap-y-8 py-16 lg:grid-cols-2`}>
            <div className="min-w-0">
              <p className={`text-[14px] ${ui.faint}`}>
                {i.when} · {i.agent}
              </p>
              <h2 id={`${i.id}-title`} className="mt-3 text-balance text-[26px] font-semibold leading-[1.15] tracking-[-0.025em]">
                {i.title}
              </h2>
              <div className={`mt-5 space-y-4 ${ui.body}`}>
                {i.what.map((p) => (
                  <p key={p}>
                    <Text>{p}</Text>
                  </p>
                ))}
              </div>
              <p className={`mt-6 text-[14px] leading-relaxed ${ui.faint}`}>
                Sources:{" "}
                {i.sources.map((s, n) => (
                  <span key={s.href}>
                    {n > 0 && " · "}
                    <a href={s.href} target="_blank" rel="noreferrer" className="underline underline-offset-4 hover:text-zinc-950 dark:hover:text-white">
                      {s.label}
                    </a>
                  </span>
                ))}
              </p>
            </div>
            <div className="min-w-0">
              <h3 className={ui.h3}>Would Lelu have stopped it? {i.verdict}.</h3>
              <div className={`mt-4 space-y-4 ${ui.body}`}>
                {i.why.map((p) => (
                  <p key={p}>
                    <Text>{p}</Text>
                  </p>
                ))}
              </div>
              {/* biome-ignore lint/a11y/noNoninteractiveTabindex: a scrollable block must be reachable by keyboard */}
              <pre tabIndex={0} aria-label={`Policy: ${i.title}`} className={`mt-6 overflow-x-auto ${ui.code}`}>
                <code>{i.policy.trimEnd()}</code>
              </pre>
            </div>
          </div>
        </section>
      ))}

      <section className={`border-t ${ui.border}`}>
        <div className={`${ui.container} py-16`}>
          <h2 className={ui.h3}>Using these policies</h2>
          <div className={`mt-4 max-w-[68ch] space-y-4 ${ui.body}`}>
            <p>
              <Text>{INCIDENTS_USE}</Text>
            </p>
            <p>{INCIDENTS_TESTED}</p>
            <p>
              Read{" "}
              <Link href="/docs/security/limits" className={link}>
                what Lelu does not do
              </Link>{" "}
              and{" "}
              <Link href="/docs/concepts/policies" className={link}>
                how policies work
              </Link>
              . If something here is wrong or missing,{" "}
              <a href={`${GITHUB}/issues/new`} target="_blank" rel="noreferrer" className={link}>
                open an issue
              </a>{" "}
              with a link to the source.
            </p>
          </div>
        </div>
      </section>
    </div>
  );
}
