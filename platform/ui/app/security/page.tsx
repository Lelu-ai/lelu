import type { Metadata } from "next";
import Link from "next/link";
import { ui } from "@/lib/ui";

const GITHUB = "https://github.com/Lelu-ai/lelu";
const DOCS = `${GITHUB}/blob/main/docs`;

export const metadata: Metadata = {
  title: "For security teams",
  description:
    "What a security team needs to review Lelu: threat model, OWASP Agentic Top 10 mapping, EU AI Act notes, signed audit receipts, evidence bundles, SIEM export and policy replay.",
};

const link = "font-medium text-zinc-950 underline underline-offset-4 dark:text-white";

const LIMITS = [
  "The engine gives an answer. Code that calls it directly can ignore that answer, so the check has to sit where the agent can't skip it: a hook, the MCP proxy, a gateway or your own tool code.",
  "The coding-agent hooks start by recording only. They block once you turn enforcement on.",
  "Lelu is not a sandbox. It doesn't see what a script does once it is running.",
];

const GROUPS: { title: string; items: { name: string; href: string; text: string }[] }[] = [
  {
    title: "Assess the risk",
    items: [
      {
        name: "Threat model",
        href: `${DOCS}/THREAT_MODEL.md`,
        text: "Trust boundaries, and the known threats at each one. A threat with no control is listed as open. It names the parts it doesn't cover yet.",
      },
      {
        name: "OWASP Top 10 for Agentic Applications",
        href: `${DOCS}/OWASP_AGENTIC.md`,
        text: "What Lelu does about each of the ten risks, and where it stops. Two of them, memory poisoning and messages between agents, it doesn't cover.",
      },
      {
        name: "EU AI Act notes",
        href: `${DOCS}/EU_AI_ACT.md`,
        text: "Which features can help with record-keeping (Article 12) and human oversight (Article 14). It is not legal advice, and Lelu is not a compliance certification.",
      },
      {
        name: "Real incidents",
        href: "/incidents",
        text: "Public cases of agents doing damage, whether Lelu would have stopped each one, and a tested policy.",
      },
    ],
  },
  {
    title: "Prove what happened",
    items: [
      {
        name: "Signed audit receipts",
        href: `${DOCS}/AUDIT_RECEIPTS.md`,
        text: "With a signing key set, the engine signs each audit line and chains it to the one before, so you can detect an edited, reordered or missing line.",
      },
      {
        name: "Evidence bundles",
        href: `${DOCS}/EVIDENCE.md`,
        text: "One command turns the log into files an auditor can read without Lelu. The same log always gives the same bytes.",
      },
      {
        name: "SIEM export",
        href: `${DOCS}/SIEM_EXPORT.md`,
        text: "Sends a copy of each event as OCSF, to Splunk or Elasticsearch for example, or as OpenTelemetry logs. If the receiver is down for long, copies are dropped and counted; the main log keeps them.",
      },
    ],
  },
  {
    title: "Change policy safely",
    items: [
      {
        name: "Policy replay",
        href: `${DOCS}/POLICY_REPLAY.md`,
        text: "Runs past decisions from the audit log through a proposed policy and shows what would change, before you ship it.",
      },
      {
        name: "Policy tests",
        href: `${DOCS}/POLICY_TEST.md`,
        text: "Test cases for a policy, with an exit code your CI can use.",
      },
    ],
  },
  {
    title: "Run it",
    items: [
      {
        name: "Deployment security",
        href: `${DOCS}/DEPLOYMENT_SECURITY.md`,
        text: "The settings each control depends on. Several of them are off until you set them.",
      },
      {
        name: "Agent identity",
        href: `${DOCS}/AGENT_IDENTITY.md`,
        text: "Have agents prove who they are with tokens from an issuer you trust, instead of a name they send.",
      },
      {
        name: "Single sign-on",
        href: "/docs/sso",
        text: "Sign in to the dashboard through your identity provider.",
      },
    ],
  },
];

const COMMANDS = `# Was a line edited, moved or removed? (Add --state to check the end too)
lelu-cli audit verify audit.jsonl --jwks jwks.json

# Files for an auditor
lelu-cli audit evidence --audit audit.jsonl --jwks jwks.json --out evidence.zip

# What would a new policy have changed in the last 30 days?
lelu-cli policy replay --audit audit.jsonl --policy proposed.yaml --since 720h`;

export default function SecurityPage() {
  return (
    <div className={ui.page}>
      <section className={`${ui.container} grid gap-x-16 gap-y-12 pb-20 pt-20 sm:pt-28 lg:grid-cols-[minmax(0,1.1fr)_minmax(0,1fr)]`}>
        <div className="min-w-0">
          <p className={`text-[15px] font-medium ${ui.muted}`}>For security teams</p>
          <h1 className={`mt-5 text-balance ${ui.h1}`}>Know what your agents did, and decide what they can do</h1>
          <p className={`mt-6 max-w-[56ch] text-pretty ${ui.lead}`}>
            Lelu checks an agent&apos;s action against your policy before it runs, asks a person when the policy says so, and keeps a record of
            each decision. It is open source and you can host all of it yourself. This page collects what you need to review it.
          </p>
        </div>
        <div className={`min-w-0 self-end p-6 ${ui.card}`}>
          <h2 className={ui.h3}>Read this first</h2>
          <ul className={`mt-4 space-y-3 ${ui.body}`}>
            {LIMITS.map((l) => (
              <li key={l}>{l}</li>
            ))}
          </ul>
          <p className="mt-5 text-[15px]">
            <Link href="/docs/security/limits" className={link}>
              Everything Lelu does not do
            </Link>
          </p>
        </div>
      </section>

      {GROUPS.map((g) => (
        <section key={g.title} className={`border-t ${ui.border}`}>
          <div className={`${ui.container} grid gap-x-16 gap-y-8 py-14 lg:grid-cols-[minmax(0,1fr)_minmax(0,2fr)]`}>
            <h2 className="text-[26px] font-semibold leading-[1.15] tracking-[-0.025em]">{g.title}</h2>
            <dl className="grid min-w-0 gap-x-10 gap-y-8 sm:grid-cols-2">
              {g.items.map((d) => (
                <div key={d.name}>
                  <dt>
                    <Link
                      href={d.href}
                      {...(d.href.startsWith("http") ? { target: "_blank", rel: "noreferrer" } : {})}
                      className={`text-[16px] ${link}`}
                    >
                      {d.name}
                    </Link>
                  </dt>
                  <dd className={`mt-2 text-pretty ${ui.body}`}>{d.text}</dd>
                </div>
              ))}
            </dl>
          </div>
        </section>
      ))}

      <section className={`border-t ${ui.border}`}>
        <div className={`${ui.container} grid gap-x-16 gap-y-8 py-14 lg:grid-cols-[minmax(0,1fr)_minmax(0,2fr)]`}>
          <div>
            <h2 className="text-[26px] font-semibold leading-[1.15] tracking-[-0.025em]">Check it yourself</h2>
            <p className={`mt-4 text-pretty ${ui.body}`}>
              These work on a saved copy of the engine&apos;s log, without a running engine.{" "}
              <Link href="/docs/audit-trail" className={link}>
                How to save the log
              </Link>
            </p>
          </div>
          {/* biome-ignore lint/a11y/noNoninteractiveTabindex: a scrollable block must be reachable by keyboard */}
          <pre tabIndex={0} aria-label="Commands to check an audit log and a policy" className={`min-w-0 overflow-x-auto ${ui.code}`}>
            <code>{COMMANDS}</code>
          </pre>
        </div>
      </section>

      <section className={`border-t ${ui.border}`}>
        <div className={`${ui.container} grid gap-x-16 gap-y-8 py-14 lg:grid-cols-[minmax(0,1fr)_minmax(0,2fr)]`}>
          <h2 className="text-[26px] font-semibold leading-[1.15] tracking-[-0.025em]">Report a vulnerability</h2>
          <p className={`max-w-[62ch] text-pretty ${ui.body}`}>
            Please don&apos;t open a public issue.{" "}
            <a href={`${GITHUB}/security/advisories/new`} target="_blank" rel="noreferrer" className={link}>
              Report it privately on GitHub
            </a>
            , or write to{" "}
            <a href="mailto:support@lelu-ai.com" className={link}>
              support@lelu-ai.com
            </a>
            . We aim to answer within three business days. The{" "}
            <a href={`${GITHUB}/blob/main/SECURITY.md`} target="_blank" rel="noreferrer" className={link}>
              security policy
            </a>{" "}
            has the details.
          </p>
        </div>
      </section>
    </div>
  );
}
