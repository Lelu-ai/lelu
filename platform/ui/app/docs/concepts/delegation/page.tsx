import type { Metadata } from "next";

export const metadata: Metadata = {
  title: "Delegation Between AI Agents",
  description:
    "Say in policy which AI agents may delegate to which and for which actions, what the engine checks, and what it does not enforce yet.",
};

export default function DocsDelegation() {
  return (
    <div className="max-w-3xl">
      <div className="mb-10">
        <div className="inline-flex items-center gap-2 px-3 py-1 rounded-full bg-blue-100 dark:bg-blue-500/10 text-blue-700 dark:text-blue-400 text-sm font-medium mb-6">
          Concepts
        </div>
        <h1 className="text-4xl font-bold text-zinc-900 dark:text-white mb-4 tracking-tight">Delegation</h1>
        <p className="text-lg text-zinc-600 dark:text-zinc-400 leading-relaxed">
          A policy can say which agents may delegate to which, and for which actions. The
          engine checks a delegation request against that rule, records the decision and
          issues a short-lived token.
        </p>
      </div>

      <div className="space-y-12">
        <section>
          <div className="bg-amber-50 dark:bg-amber-900/20 border border-amber-200 dark:border-amber-800/50 rounded-xl p-5 text-sm text-amber-900 dark:text-amber-200 space-y-2">
            <p className="font-medium">The engine does not enforce delegated scope on a sub-agent&apos;s calls yet.</p>
            <p>
              The authorize endpoint does not accept a delegation token, as an API key or as an
              agent token. What a sub-agent may do is decided by the sub-agent&apos;s own policy,
              so limit it there.
            </p>
          </div>
        </section>

        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">Allow a delegation</h2>
          <p className="text-zinc-600 dark:text-zinc-400 mb-4">
            Add a <code>can_delegate</code> rule to the delegating agent&apos;s scope. With no
            matching rule, the request is denied.
          </p>
          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">auth.yaml</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">{`agent_scopes:
  supervisor:
    can_delegate:
      - to: research_agent
        scoped_to: ["read_docs", "search_web"]
        max_ttl_seconds: 300
        require_confidence_above: 0.90`}</pre>
          </div>
        </section>

        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">Request a delegation</h2>
          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">supervisor.ts</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">{`import { createClient } from "lelu-agent-auth";

const lelu = createClient({
  baseUrl: process.env.LELU_BASE_URL, // your engine; an API key alone does not select one
  apiKey: process.env.LELU_API_KEY,
});

const grant = await lelu.delegateScope({
  delegator: "supervisor",
  delegatee: "research_agent",
  scopedTo: ["read_docs"],
  ttlSeconds: 300,
  confidence: 0.95,
});

console.log(grant.grantedScopes, grant.expiresAt);`}</pre>
          </div>
        </section>

        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">What the engine checks</h2>
          <ul className="space-y-2 text-zinc-600 dark:text-zinc-400">
            {[
              "The delegator's policy must have a can_delegate rule for the other agent.",
              "Every requested action must be listed in the rule's scoped_to. If you request none, the whole list is granted.",
              "Confidence must reach require_confidence_above, when the rule sets it. This is the number the caller sends.",
              "The token's lifetime is capped at max_ttl_seconds, when the rule sets it.",
              "With LELU_REQUIRE_VERIFIED_ACTOR set to deny or review, the delegator must be proven by an agent token or an agent key with its name. Without it, a name nothing proves is accepted and marked as unverified.",
              "Allowed and denied requests are both written to the audit log.",
            ].map((item) => (
              <li key={item} className="flex gap-2">
                <span className="mt-1 text-blue-500">•</span>
                <span>{item}</span>
              </li>
            ))}
          </ul>
        </section>

        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">Current limits</h2>
          <ul className="space-y-2 text-zinc-600 dark:text-zinc-400">
            {[
              "The engine does not check that the delegator is itself allowed the actions it delegates. Keep scoped_to within the delegator's own permissions.",
              "Nested delegation is not tracked or limited: each request is checked on its own.",
              "A sub-agent's later decisions are not linked to the delegation in the audit log.",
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
        <a href="/docs/concepts/policies" className="inline-flex items-center gap-2 text-sm font-medium text-zinc-600 dark:text-zinc-400 hover:text-zinc-900 dark:hover:text-white transition-colors">
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2"><path d="M19 12H5M12 19l-7-7 7-7" /></svg>
          Previous: Policies
        </a>
        <a href="/docs/human-in-loop" className="inline-flex items-center gap-2 text-sm font-medium text-zinc-900 dark:text-white hover:text-blue-600 dark:hover:text-blue-400 transition-colors">
          Next: Human-in-the-loop
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2"><path d="M5 12h14M12 5l7 7-7 7" /></svg>
        </a>
      </div>
    </div>
  );
}
