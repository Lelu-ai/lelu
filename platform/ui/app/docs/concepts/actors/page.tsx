import type { Metadata } from "next";
import Link from "next/link";

export const metadata: Metadata = {
  title: "Actors",
  description: "What an actor is in Lelu — the identity that requests an authorization decision.",
};

export default function ActorsPage() {
  return (
    <div className="w-full">
      <div className="mb-8">
        <h1 className="text-[34px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white leading-tight mb-3">
          Actors
        </h1>
        <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-relaxed">
          An actor is the identity making an authorization request — the "who" in every decision.
        </p>
      </div>

      <hr className="border-zinc-200 dark:border-white/[0.08] mb-10" />

      <div className="space-y-12">

        <section>
          <h2 className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white mb-3">
            Overview
          </h2>
          <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.7]">
            In traditional authorization systems the actor is almost always a human user. In
            agentic systems it's usually an AI process — a billing agent, a customer-support
            bot, a code-review pipeline. Lelu treats any string identifier as a valid actor
            so you can model agents, users, services, and sub-agents within the same policy
            engine.
          </p>
        </section>

        <section>
          <h2 className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white mb-4">
            Actor identifiers
          </h2>
          <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.7] mb-5">
            Pass any stable string as the <code className="text-[13px] font-mono bg-zinc-100 dark:bg-[#0D0E13] px-1.5 py-0.5 rounded text-zinc-950 dark:text-zinc-200">actor</code> field.
            Conventional formats that work well:
          </p>
          <div className="rounded-lg border border-zinc-200 dark:border-white/[0.08] overflow-hidden mb-6">
            <table className="w-full text-left border-collapse">
              <thead>
                <tr className="border-b border-zinc-200 dark:border-white/[0.08] bg-zinc-100 dark:bg-[#0D0E13]">
                  <th className="px-4 py-3 text-[12px] font-semibold tracking-[0.04em] uppercase text-zinc-600 dark:text-zinc-400">Format</th>
                  <th className="px-4 py-3 text-[12px] font-semibold tracking-[0.04em] uppercase text-zinc-600 dark:text-zinc-400">Example</th>
                </tr>
              </thead>
              <tbody>
                {[
                  ["Agent name", "billing-agent"],
                  ["Namespaced agent", "org/billing-agent"],
                  ["User ID", "user:abc123"],
                  ["Service account", "svc:data-pipeline"],
                  ["Sub-agent", "parent-agent/child-agent"],
                ].map(([format, example], i) => (
                  <tr key={format} className={`border-b border-zinc-200 dark:border-white/[0.08] last:border-0 ${i % 2 === 0 ? "bg-white dark:bg-[#0A0B10]" : "bg-[#FAFAFA] dark:bg-[#0D0D0F]"}`}>
                    <td className="px-4 py-3 text-[13px] text-zinc-950 dark:text-zinc-200">{format}</td>
                    <td className="px-4 py-3 font-mono text-[12px] text-zinc-950 dark:text-zinc-200">{example}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>

        <section>
          <h2 className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white mb-4">
            Using actors in policies
          </h2>
          <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.7] mb-4">
            Inside a Rego policy the actor is available as <code className="text-[13px] font-mono bg-zinc-100 dark:bg-[#0D0E13] px-1.5 py-0.5 rounded text-zinc-950 dark:text-zinc-200">input.actor</code>.
          </p>
          <div className="rounded-lg overflow-hidden border border-zinc-200 dark:border-white/[0.08]">
            <div className="px-3 py-2 bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08] text-[11px] font-semibold text-zinc-600 dark:text-zinc-400 tracking-[0.06em] uppercase">policy.rego</div>
            <pre className="p-5 bg-white dark:bg-[#0A0B10] text-[13px] font-mono text-zinc-950 dark:text-zinc-200 leading-relaxed overflow-x-auto">{`package lelu.authz

import rego.v1

# Unknown actors are denied by default.
default allowed := false

allowed if {
  input.actor == "billing-agent"
  input.action == "refund:process"
  input.confidence >= 0.9
}`}</pre>
          </div>
          <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.7] mt-4">
            The actor name in a request is self-asserted: a caller can claim any name. A policy keyed on
            the name only protects you when the caller presents a workload token in the 
            <code className="text-[13px] font-mono bg-zinc-100 dark:bg-[#0D0E13] px-1.5 py-0.5 rounded text-zinc-950 dark:text-zinc-200">X-Lelu-Agent-Token</code> header, which the engine verifies against its agent
            registry (the response then has <code className="text-[13px] font-mono bg-zinc-100 dark:bg-[#0D0E13] px-1.5 py-0.5 rounded text-zinc-950 dark:text-zinc-200">actor_verified: true</code>). See 
            <a href="/docs/security/limits" className="underline hover:text-[#3B82F6] transition-colors">What Lelu does not do</a>.
          </p>
        </section>

        <section className="flex gap-3 flex-wrap pt-2">
          <Link href="/docs/concepts/actions" className="inline-flex items-center gap-1.5 px-4 py-2 text-[13px] font-semibold bg-zinc-950 dark:bg-white text-white dark:text-zinc-950 rounded-md hover:opacity-80 transition-opacity">
            Next: Actions →
          </Link>
          <Link href="/docs/concepts/decisions" className="inline-flex items-center gap-1.5 px-4 py-2 text-[13px] font-medium border border-zinc-200 dark:border-white/[0.08] text-zinc-950 dark:text-white rounded-md hover:bg-zinc-100 dark:hover:bg-[#0D0E13] transition-colors">
            Decisions
          </Link>
        </section>

      </div>
    </div>
  );
}
