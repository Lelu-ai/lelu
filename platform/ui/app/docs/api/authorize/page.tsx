import type { Metadata } from "next";

export const metadata: Metadata = {
  title: "Authorize API: POST /api/v1/authorize",
  description:
    "Reference for the hosted cloud's REST endpoint that decides whether an AI agent's action may run.",
};

export default function DocsApiAuthorize() {
  return (
    <div className="max-w-3xl">
      <div className="mb-10">
        <div className="inline-flex items-center gap-2 px-3 py-1 rounded-full bg-rose-100 dark:bg-rose-500/10 text-rose-700 dark:text-rose-400 text-sm font-medium mb-6">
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
            <path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71" />
            <path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71" />
          </svg>
          API Reference
        </div>
        <h1 className="text-4xl font-bold text-zinc-900 dark:text-white mb-4 tracking-tight">
          POST /api/v1/authorize
        </h1>
        <p className="text-lg text-zinc-600 dark:text-zinc-400 leading-relaxed">
          The hosted cloud&apos;s REST endpoint for requesting authorization, at https://lelu-ai.com. The SDKs call
          the engine-shaped <code className="font-mono text-base">POST /v1/agent/authorize</code> instead, which the
          hosted cloud and every engine serve; see <a href="/docs/concepts/api" className="underline">API</a>. Hosted
          calls are evaluated against Lelu&apos;s default cloud policy: custom policies from the dashboard are not
          enforced on them yet. That policy allows common read and create actions, denies destructive ones, and
          answers <code className="font-mono text-base">human_review</code> for any action name it does not know.
        </p>
      </div>

      <div className="space-y-12">
        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">Request</h2>

          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden mb-6">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5 flex items-center gap-2">
              <span className="text-xs font-bold text-green-400">POST</span>
              <span className="text-xs text-zinc-400 font-mono">/api/v1/authorize</span>
            </div>
            <div className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">
              <pre>
                <code>{`{
  "tool": "send_email",            // Required: the tool/action to authorize (≤128 chars)
  "confidence_signal": {           // Required in practice: the hosted engine denies a call
    "provider": "openai",          // without one. Token log-probs of the model response
    "token_logprobs": [-0.02, -0.11, -0.05]   // that proposed the call.
  },                               // Claude has no log-probs: send instead
                                   // "consistency": {"samples": 5, "agreeing": 4}
                                   // (lower assurance, see /docs/confidence#consistency)
  "context": "optional context",   // Optional: free-form context string
  "args": {                        // Optional: structured tool arguments (an object; anything else is a 400)
    "to": "user@example.com"
  }
}`}</code>
              </pre>
            </div>
          </div>
        </section>

        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">Response</h2>
          <p className="text-zinc-600 dark:text-zinc-400 mb-6">
            A successful call returns <span className="font-mono">200 OK</span> with the outcome in the{" "}
            <span className="font-mono">decision</span> field — one of <span className="font-mono">allow</span>,{" "}
            <span className="font-mono">deny</span>, <span className="font-mono">human_review</span>, or{" "}
            <span className="font-mono">compute</span> (redirected to a safe alternative, with{" "}
            <span className="font-mono">safeTool</span> / <span className="font-mono">safeArgs</span>). Each
            decision carries tamper-evident <span className="font-mono">inputHash</span> /{" "}
            <span className="font-mono">outputHash</span>. Errors return a JSON{" "}
            <span className="font-mono">error</span> and no <span className="font-mono">decision</span>: 400 for a bad
            request (including one the engine rejects), 401 for a missing or revoked key, 413 for a request over
            256 KB, 429 when the plan&apos;s quota is
            used up or the engine is rate-limiting your account, and 502 or 503 when the engine can&apos;t answer. Treat any response without <span className="font-mono">decision: &quot;allow&quot;</span>{" "}
            as not allowed. A 429 also carries <span className="font-mono">allowed: false</span> and{" "}
            <span className="font-mono">decision: &quot;deny&quot;</span>, so a client that reads only{" "}
            <span className="font-mono">allowed</span> fails closed; the engine&apos;s 429 adds{" "}
            <span className="font-mono">rate_limited: true</span> and a <span className="font-mono">Retry-After</span> header.
          </p>

          <div className="space-y-6">
            <div>
              <h3 className="text-lg font-medium text-zinc-900 dark:text-white mb-3 flex items-center gap-2">
                <span className="w-2 h-2 rounded-full bg-green-500"></span>
                Allowed (200 OK)
              </h3>
              <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
                <div className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">
                  <pre>
                    <code>{`{
  "requestId": "req_a1b2c3d4e5f60718",
  "tool": "list_invoices",
  "decision": "allow",
  "reason": "action authorized",
  "rule": "engine",
  "providerSignalPresent": true,
  "confidenceSource": "logprobs",
  "quota": { "plan": "free", "used": 42, "limit": 1000 },
  "latencyMs": 38,
  "mode": "live",
  "keyId": "8c1d2e4f0a9b7c6d5e3f2a1b0c9d8e7f",
  "timestamp": "2026-12-05T12:00:00.000Z",
  "inputHash": "9f2c…",
  "outputHash": "4a7b…"
}`}</code>
                  </pre>
                </div>
              </div>
            </div>

            <div>
              <h3 className="text-lg font-medium text-zinc-900 dark:text-white mb-3 flex items-center gap-2">
                <span className="w-2 h-2 rounded-full bg-amber-500"></span>
                Human review (200 OK)
              </h3>
              <p className="text-sm text-zinc-600 dark:text-zinc-400 mb-3">
                The call waits on your Reviews page. <code>reviewId</code> is its queue key: wait on it with{" "}
                <code>GET /v1/queue/{"{reviewId}"}/wait</code>, and once it is approved redeem it with{" "}
                <code>POST /v1/queue/{"{reviewId}"}/redeem</code>, sending the same call in the engine&apos;s shape (
                <code>action</code> for the tool, the same <code>args</code>, and <code>resource: {"{ context }"}</code> if you sent a
                context). See <a href="/docs/approvals#hosted-cloud" className="underline">Approvals</a>.
              </p>
              <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
                <div className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">
                  <pre>
                    <code>{`{
  "requestId": "req_5e6f7a8b9c0d1e2f",
  "tool": "issue_refund",
  "decision": "human_review",
  "reason": "confidence 82% requires human approval (threshold 90%)",
  "rule": "engine",
  "providerSignalPresent": true,
  "confidenceSource": "logprobs",
  "reviewId": "4f1c2a9e-…",
  "quota": { "plan": "free", "used": 43, "limit": 1000 },
  "latencyMs": 40,
  "mode": "live",
  "keyId": "8c1d2e4f0a9b7c6d5e3f2a1b0c9d8e7f",
  "timestamp": "2026-12-05T12:00:00.000Z",
  "inputHash": "1b3d…",
  "outputHash": "8c2e…"
}`}</code>
                  </pre>
                </div>
              </div>
            </div>

            <div>
              <h3 className="text-lg font-medium text-zinc-900 dark:text-white mb-3 flex items-center gap-2">
                <span className="w-2 h-2 rounded-full bg-red-500"></span>
                Denied (200 OK), here for a call without a confidence signal
              </h3>
              <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
                <div className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">
                  <pre>
                    <code>{`{
  "requestId": "req_9c0d1e2f3a4b5c6d",
  "tool": "send_email",
  "decision": "deny",
  "reason": "no confidence signal detected; request denied. The hosted engine requires a confidence signal derived from your LLM provider's response: … See https://lelu-ai.com/docs/confidence#providing-confidence",
  "rule": "engine",
  "providerSignalPresent": false,
  "confidenceSource": "none",
  "quota": { "plan": "free", "used": 44, "limit": 1000 },
  "latencyMs": 35,
  "mode": "live",
  "keyId": "8c1d2e4f0a9b7c6d5e3f2a1b0c9d8e7f",
  "timestamp": "2026-12-05T12:00:00.000Z",
  "inputHash": "2a4f…",
  "outputHash": "6d9b…"
}`}</code>
                  </pre>
                </div>
              </div>
            </div>
          </div>
        </section>
      </div>

      <div className="flex justify-between items-center pt-12 mt-12 border-t border-zinc-200 dark:border-white/10">
        <a
          href="/docs/audit-trail"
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
          Previous: Audit Trail
        </a>
        <a
          href="/docs/api/queue"
          className="inline-flex items-center gap-2 text-sm font-medium text-zinc-900 dark:text-white hover:text-blue-600 dark:hover:text-blue-400 transition-colors"
        >
          Next: Queue API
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
