import type { Metadata } from "next";

export const metadata: Metadata = {
  title: "Multi-Agent Coordination",
  description:
    "Control several AI agents that work together: a policy for each agent, shared sessions, delegation rules, and an audit log of who acted for whom.",
};

export default function DocsMultiAgent() {
  return (
    <div className="max-w-3xl">
      <div className="mb-10">
        <div className="inline-flex items-center gap-2 px-3 py-1 rounded-full bg-cyan-100 dark:bg-cyan-500/10 text-cyan-700 dark:text-cyan-400 text-sm font-medium mb-6">
          <svg
            width="16"
            height="16"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="2"
          >
            <path d="M12 2L2 7l10 5 10-5-10-5zM2 17l10 5 10-5M2 12l10 5 10-5" />
          </svg>
          Advanced Features
        </div>
        <h1 className="text-4xl font-bold text-zinc-900 dark:text-white mb-4 tracking-tight">
          Multi-Agent Coordination
        </h1>
        <p className="text-lg text-zinc-600 dark:text-zinc-400 leading-relaxed">
          When several agents work together, Lelu decides on each agent&apos;s calls separately.
          It does not start, schedule or coordinate the agents: your framework does that.
        </p>
      </div>

      <div className="space-y-12">
        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">Give each agent its own policy</h2>
          <p className="text-zinc-600 dark:text-zinc-400 mb-4">
            Send a different <code>actor</code> for each agent, and give each one an entry in{" "}
            <code>agent_scopes</code> with only the actions it needs. This is what limits a
            sub-agent.
          </p>
          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">auth.yaml</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">{`roles:
  research:
    allow: [read_docs, search_web]
  publishing:
    allow: [read_docs, send_report]

agent_scopes:
  research_agent:
    inherits: research
  publisher_agent:
    inherits: publishing`}</pre>
          </div>
          <p className="text-zinc-600 dark:text-zinc-400 mt-4">
            An actor name is only a claim unless the agent proves it with an agent token or its own
            agent key. Set <code>LELU_REQUIRE_VERIFIED_ACTOR=deny</code> to refuse unproven names.
          </p>
        </section>

        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">Share a session</h2>
          <p className="text-zinc-600 dark:text-zinc-400 mb-4">
            Send the same <code>sessionId</code> from every agent working on one task. If the policy
            has <code>session_rules</code>, a sensitive read by one agent sends later outbound
            calls by the others in that session to human review.
          </p>
          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">agents.ts</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">{`import { createClient } from "lelu-agent-auth";

const lelu = createClient({
  baseUrl: process.env.LELU_BASE_URL, // your engine; an API key alone does not select one
  apiKey: process.env.LELU_API_KEY,
});

const sessionId = "report-run-42";

await lelu.authorize({
  actor: "research_agent",
  tool: "read_docs",
  context: { sessionId },
});

await lelu.authorize({
  actor: "publisher_agent",
  tool: "send_report",
  context: { sessionId },
});`}</pre>
          </div>
        </section>

        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">Delegation</h2>
          <p className="text-zinc-600 dark:text-zinc-400 mb-4">
            A <code>can_delegate</code> rule says which agent may delegate to which, and for which
            actions. The engine checks and records the request, but does not enforce the delegated
            scope on the sub-agent&apos;s calls yet. See{" "}
            <a href="/docs/concepts/delegation" className="text-blue-600 dark:text-blue-400 hover:underline">Delegation</a>.
          </p>
        </section>

        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">What gets recorded</h2>
          <ul className="space-y-2 text-zinc-600 dark:text-zinc-400">
            {[
              "Audit log: each decision has its actor and whether that actor was verified.",
              "Audit log: when a call is made for a user, delegation_chain lists the user, any agents named in the user token's act claim, and the calling agent.",
              "Traces: with OpenTelemetry on, each delegation request is an ai.agent.delegate span with ai.parent.agent, ai.child.agent and ai.delegation.chain.",
              "Metrics: lelu_agent_delegation_total counts delegation requests by outcome.",
            ].map((item) => (
              <li key={item} className="flex gap-2">
                <span className="mt-1 text-blue-500">•</span>
                <span>{item}</span>
              </li>
            ))}
          </ul>
        </section>

        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">What Lelu does not do</h2>
          <ul className="space-y-2 text-zinc-600 dark:text-zinc-400">
            {[
              "It has no API for swarms or groups of agents.",
              "It does not link one delegation request to the next, so a chain from A to B to C appears as two separate delegations.",
              "It does not authenticate or protect the messages agents send each other.",
            ].map((item) => (
              <li key={item} className="flex gap-2">
                <span className="mt-1 text-blue-500">•</span>
                <span>{item}</span>
              </li>
            ))}
          </ul>
        </section>
      </div>

      <div className="flex justify-between items-center pt-12 mt-12 border-t border-zinc-200 dark:border-white/10">
        <a
          href="/docs/risk-assessment"
          className="inline-flex items-center gap-2 text-sm font-medium text-zinc-600 dark:text-zinc-400 hover:text-zinc-900 dark:hover:text-white transition-colors"
        >
          <svg
            width="16"
            height="16"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="2"
            strokeLinecap="round"
            strokeLinejoin="round"
          >
            <path d="M19 12H5M12 19l-7-7 7-7" />
          </svg>
          Previous: Risk Assessment
        </a>
        <a
          href="/docs/prompt-injection"
          className="inline-flex items-center gap-2 text-sm font-medium text-zinc-900 dark:text-white hover:text-blue-600 dark:hover:text-blue-400 transition-colors"
        >
          Next: Prompt Injection Detection
          <svg
            width="16"
            height="16"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="2"
            strokeLinecap="round"
            strokeLinejoin="round"
          >
            <path d="M5 12h14M12 5l7 7-7 7" />
          </svg>
        </a>
      </div>
    </div>
  );
}
