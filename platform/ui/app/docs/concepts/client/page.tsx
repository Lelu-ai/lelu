import type { Metadata } from "next";

export const metadata: Metadata = {
  title: "Client SDKs for TypeScript, Python and Go",
  description: "The official Lelu SDKs for calling the engine from agents and backend services.",
};

export default function DocsConceptClient() {
  return (
    <div className="max-w-3xl">
      <div className="mb-10">
        <div className="inline-flex items-center gap-2 px-3 py-1 rounded-full bg-blue-100 dark:bg-blue-500/10 text-blue-700 dark:text-blue-400 text-sm font-medium mb-6">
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
            <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" />
            <polyline points="14 2 14 8 20 8" />
            <line x1="16" y1="13" x2="8" y2="13" />
            <line x1="16" y1="17" x2="8" y2="17" />
            <polyline points="10 9 9 9 8 9" />
          </svg>
          Concepts
        </div>
        <h1 className="text-4xl font-bold text-zinc-900 dark:text-white mb-4 tracking-tight">
          Client SDKs
        </h1>
        <p className="text-lg text-zinc-600 dark:text-zinc-400 leading-relaxed">
          Lelu offers official client SDKs for TypeScript, Python, and Go. These SDKs provide a
          type-safe, ergonomic way to interact with the Lelu Engine from agents and backend
          services.
        </p>
      </div>

      <div className="space-y-12">
        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">
            Why use the SDK?
          </h2>
          <p className="text-zinc-600 dark:text-zinc-400 mb-6">
            While you can call the REST API directly, the SDKs handle several complex tasks
            automatically:
          </p>
          <ul className="list-disc list-inside space-y-2 text-zinc-600 dark:text-zinc-400 mb-6 ml-2">
            <li>
              <strong>Long-polling:</strong> Automatically waits for human approval when a request
              is queued.
            </li>
            <li>
              <strong>Type Safety:</strong> Full TypeScript definitions and Python type hints.
            </li>
            <li>
              <strong>Retries:</strong> Built-in exponential backoff for network failures.
            </li>
            <li>
              <strong>Framework Integrations:</strong> Drop-in middleware for LangChain, AutoGPT,
              and Express.
            </li>
          </ul>
        </section>

        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">
            TypeScript SDK
          </h2>

          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden mb-6">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">Installation</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300">
              {`npm install lelu-agent-auth`}
            </pre>
          </div>

          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">Usage</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">
              {`import { createClient } from "lelu-agent-auth";

const lelu = createClient({
  baseUrl: "https://lelu-ai.com",
  apiKey: process.env.LELU_API_KEY,
});

const request = {
  tool: "delete_user",
  actor: "support-agent", // an agent listed in your policy's agent_scopes
  // A verified signal from the model response, e.g.
  // LeluClient.signalFrom.openai(completion); the hosted cloud ignores a
  // bare confidence number.
  context: { signal },
};
const decision = await lelu.authorize(request);

if (decision.decision === "allow") {
  console.log("Action allowed");
} else if (decision.decision === "human_review") {
  // authorize() does not block: wait for the reviewer, then re-check this
  // exact request against the approval (needs an engine that serves the
  // review queue; the hosted cloud does not yet).
  const outcome = await lelu.waitAndRedeem(decision, request, { timeoutMs: 5 * 60_000 });
  if (outcome.allowed) console.log("Action approved!");
}`}
            </pre>
          </div>
        </section>

        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">Python SDK</h2>

          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden mb-6">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">Installation</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300">
              {`pip install lelu-agent-auth-sdk`}
            </pre>
          </div>

          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">Usage</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">
              {`import os
from lelu import AgentContext, AuthorizeRequest, LeluClient

# base_url is explicit: the hosted cloud is never picked from a key alone.
async with LeluClient(
    base_url="https://lelu-ai.com",
    api_key=os.environ["LELU_API_KEY"],
) as lelu:
    # A verified signal from the model response (None without logprobs);
    # the hosted cloud denies a call without one.
    signal = LeluClient.signal_from.openai(completion)

    decision = await lelu.authorize(AuthorizeRequest(
        tool="delete_user",
        actor="support-agent",
        context=AgentContext(confidence_signal=signal),
    ))

    if decision.decision == "allow":
        print("Action allowed")
    elif decision.decision == "human_review":
        # Needs an engine that serves the review queue (local or self-hosted);
        # the hosted cloud does not yet, so don't run the action.
        pass`}
            </pre>
          </div>
        </section>
      </div>

      <div className="flex justify-between items-center pt-12 mt-12 border-t border-zinc-200 dark:border-white/10">
        <a
          href="/docs/concepts/api"
          className="inline-flex items-center gap-2 text-sm font-medium text-zinc-600 dark:text-zinc-400 hover:text-zinc-900 dark:hover:text-white transition-colors"
        >
          <svg
            width="16"
            height="16"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="2"
          >
            <path d="M19 12H5M12 19l-7-7 7-7" />
          </svg>
          Previous: API
        </a>
        <a
          href="/docs/concepts/cli"
          className="inline-flex items-center gap-2 text-sm font-medium text-zinc-900 dark:text-white hover:text-blue-600 dark:hover:text-blue-400 transition-colors"
        >
          Next: CLI &amp; MCP
          <svg
            width="16"
            height="16"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="2"
          >
            <path d="M5 12h14M12 5l7 7-7 7" />
          </svg>
        </a>
      </div>
    </div>
  );
}
