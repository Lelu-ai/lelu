import type { Metadata } from "next";

export const metadata: Metadata = {
  title: "API Overview",
  description:
    "Lelu's two HTTP APIs: the Engine API for runtime authorization and tokens, and the Platform API for policies and audit.",
};

export default function DocsConceptApi() {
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
          API
        </h1>
        <p className="text-lg text-zinc-600 dark:text-zinc-400 leading-relaxed">
          Lelu exposes two HTTP APIs: the Engine API for runtime authorization and tokens, and the
          Platform API for policies and audit operations.
        </p>
      </div>

      <div className="space-y-12">
        <section>
          <h2 id="base-urls" className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">
            Base URLs
          </h2>
          <p className="text-zinc-600 dark:text-zinc-400 mb-6">
            Use the Engine API for agent and human authorization decisions, and the Platform API for
            policy and audit management.
          </p>

          <div className="space-y-4">
            <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
              <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5 flex items-center gap-2">
                <span className="text-xs font-bold text-purple-400">Engine API</span>
                <span className="text-xs text-zinc-500 font-mono">
                  Your engine, e.g. http://localhost:8083 (docker compose)
                </span>
              </div>
              <div className="p-4 text-sm text-zinc-300 space-y-2">
                <p>
                  Runtime endpoints for authorization, the review queue, tokens and health. Agents call{" "}
                  <code className="text-xs">POST /v1/agent/authorize</code>.
                </p>
                <p>
                  The hosted cloud at https://lelu-ai.com serves only the authorize call in this shape
                  (<code className="text-xs">/v1/agent/authorize</code>), plus its own REST endpoint{" "}
                  <code className="text-xs">POST /api/v1/authorize</code>. It doesn&apos;t serve the review-queue
                  endpoints (<code className="text-xs">/v1/queue/...</code>) yet.
                </p>
              </div>
            </div>

            <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
              <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5 flex items-center gap-2">
                <span className="text-xs font-bold text-blue-400">Platform API</span>
                <span className="text-xs text-zinc-500 font-mono">
                  Self-hosted control plane, default http://localhost:9090
                </span>
              </div>
              <div className="p-4 text-sm text-zinc-300">
                Control-plane endpoints for policy CRUD, audit queries, and ingest.
              </div>
            </div>
          </div>
        </section>

        <section>
          <h2
            id="authentication"
            className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4"
          >
            Authentication
          </h2>
          <p className="text-zinc-600 dark:text-zinc-400 mb-6">
            Most endpoints require{" "}
            <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">
              Authorization: Bearer &lt;API_KEY&gt;
            </code>
            . Health endpoints are public.
          </p>

          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden mb-6">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">Engine authorize example</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">
              {`curl -X POST http://localhost:8080/v1/authorize \
  -H "Authorization: Bearer YOUR_API_KEY" \\
  -H "Content-Type: application/json" \\
  -d '{
    "tenant_id": "default",
    "user_id": "user_123",
    "action": "view_invoices",
    "resource": {"type": "invoice", "id": "42"}
  }'`}
            </pre>
          </div>
        </section>

        <section>
          <h2
            id="engine-routes"
            className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4"
          >
            Engine Routes
          </h2>
          <div className="overflow-x-auto rounded-xl border border-zinc-200 dark:border-white/10">
            <table className="w-full text-sm">
              <thead>
                <tr className="border-b border-zinc-200 dark:border-white/10 bg-zinc-50 dark:bg-white/5">
                  <th className="text-left px-4 py-3 font-semibold text-zinc-900 dark:text-white">
                    Method
                  </th>
                  <th className="text-left px-4 py-3 font-semibold text-zinc-900 dark:text-white">
                    Path
                  </th>
                  <th className="text-left px-4 py-3 font-semibold text-zinc-900 dark:text-white">
                    Purpose
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-zinc-100 dark:divide-white/5">
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">POST</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">
                    /v1/authorize
                  </td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                    Authorize human user action.
                  </td>
                </tr>
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">POST</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">
                    /v1/agent/authorize
                  </td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                    Authorize AI agent action with confidence gates.
                  </td>
                </tr>
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">POST</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">
                    /v1/tokens/mint
                  </td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                    Mint short-lived scoped token.
                  </td>
                </tr>
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">DELETE</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">
                    /v1/tokens/{"{tokenID}"}
                  </td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                    Revoke token by ID.
                  </td>
                </tr>
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">GET</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">
                    /v1/queue/pending
                  </td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                    List pending human-review items.
                  </td>
                </tr>
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">GET</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">
                    /v1/queue/{"{id}"}
                  </td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                    Get one queue item.
                  </td>
                </tr>
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">POST</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">
                    /v1/queue/{"{id}"}/approve
                  </td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                    Approve queued action. Needs X-Lelu-Reviewer-Key when LELU_REVIEWER_KEYS is set; optional scope and ttl_seconds create a standing grant.
                  </td>
                </tr>
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">POST</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">
                    /v1/queue/{"{id}"}/deny
                  </td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                    Deny queued action.
                  </td>
                </tr>
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">GET</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">
                    /v1/queue/{"{id}"}/wait
                  </td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                    Long-poll until a review is resolved (timeout_ms, up to 60000).
                  </td>
                </tr>
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">POST</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">
                    /v1/queue/{"{id}"}/redeem
                  </td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                    Check an approval against the exact call about to run. Redeemable once.
                  </td>
                </tr>
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">POST</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">
                    /v1/queue/{"{id}"}/executed
                  </td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                    Record what ran after a redeem (succeeded or failed).
                  </td>
                </tr>
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">GET</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">
                    /v1/grants
                  </td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                    List standing grants created by reviewers.
                  </td>
                </tr>
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">DELETE</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">
                    /v1/grants/{"{id}"}
                  </td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                    Revoke a standing grant.
                  </td>
                </tr>
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">GET</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">/healthz</td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                    Engine health check. Needs no credential: anonymous callers get only{" "}
                    <code>{`{"status":"ok"}`}</code> (or <code>&quot;degraded&quot;</code>). A valid credential
                    adds the service name, version and dependency details. The status code is the same for
                    both: 200, or 503 when degraded. See{" "}
                    <a href="#health-check" className="text-blue-600 dark:text-blue-400 hover:underline">
                      Health check
                    </a>
                    .
                  </td>
                </tr>
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">GET</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">/metrics</td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                    Prometheus metrics.
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </section>

        <section>
          <h2
            id="health-check"
            className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4"
          >
            Health check
          </h2>
          <p className="text-zinc-600 dark:text-zinc-400 mb-4">
            <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">
              GET /healthz
            </code>{" "}
            on the engine answers everyone, so container and load-balancer probes need no key. It
            returns 200 when Redis, the review queue and the audit pipeline are healthy, and 503 with{" "}
            <code>&quot;degraded&quot;</code> when any of them is not. The status code does not depend on
            the caller.
          </p>
          <p className="text-zinc-600 dark:text-zinc-400 mb-6">
            The body does. Without a credential you get the status only. With a valid credential (an API
            key, agent credential or <code>lelu_sk_</code> platform key as{" "}
            <code>Authorization: Bearer</code>, or a reviewer key as <code>X-Lelu-Reviewer-Key</code>)
            you also get the service name, the engine version and a <code>dependencies</code> map. An
            invalid credential is ignored rather than rejected: the call still succeeds and returns the
            anonymous body.
          </p>

          <div className="space-y-4">
            <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
              <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
                <span className="text-xs text-zinc-500 font-mono">Anonymous</span>
              </div>
              <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">
                {`curl -i http://localhost:8083/healthz

HTTP/1.1 200 OK
{"status":"ok"}`}
              </pre>
            </div>

            <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
              <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
                <span className="text-xs text-zinc-500 font-mono">With a credential (abridged)</span>
              </div>
              <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">
                {`curl -i http://localhost:8083/healthz \\
  -H "Authorization: Bearer YOUR_API_KEY"

HTTP/1.1 200 OK
{
  "status": "ok",
  "service": "lelu-engine",
  "version": "0.2.1",
  "mode": "enforce",
  "dependencies": {
    "redis": {"status": "ok"},
    "queue": {"status": "ok"},
    "audit": {"status": "ok", "events_dropped": 0, "write_errors": 0},
    "auth_mode": {"platform_keys": false, "static_admin": true, "role_keys": false, "strict": false, "dev_insecure": false},
    "rate_limiting": {"enabled": true},
    ...
  }
}`}
              </pre>
            </div>
          </div>
        </section>

        <section>
          <h2
            id="platform-routes"
            className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4"
          >
            Platform Routes
          </h2>
          <div className="overflow-x-auto rounded-xl border border-zinc-200 dark:border-white/10">
            <table className="w-full text-sm">
              <thead>
                <tr className="border-b border-zinc-200 dark:border-white/10 bg-zinc-50 dark:bg-white/5">
                  <th className="text-left px-4 py-3 font-semibold text-zinc-900 dark:text-white">
                    Method
                  </th>
                  <th className="text-left px-4 py-3 font-semibold text-zinc-900 dark:text-white">
                    Path
                  </th>
                  <th className="text-left px-4 py-3 font-semibold text-zinc-900 dark:text-white">
                    Purpose
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-zinc-100 dark:divide-white/5">
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">GET</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">
                    /api/v1/policies
                  </td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">List policies.</td>
                </tr>
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">GET</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">
                    /api/v1/policies/{"{name}"}
                  </td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">Get one policy. Self-hosted only: 501 on the hosted cloud.</td>
                </tr>
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">PUT</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">
                    /api/v1/policies/{"{name}"}
                  </td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                    Create or update policy. Self-hosted only: 501 on the hosted cloud.
                  </td>
                </tr>
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">DELETE</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">
                    /api/v1/policies/{"{name}"}
                  </td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">Delete policy.</td>
                </tr>
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">GET</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">
                    /api/v1/audit
                  </td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                    Query audit events.
                  </td>
                </tr>
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">GET</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">
                    /api/v1/audit/trace/{"{traceID}"}
                  </td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                    Get events by trace ID.
                  </td>
                </tr>
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">POST</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">
                    /api/v1/audit/ingest
                  </td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                    Append audit event (engine ingestion).
                  </td>
                </tr>
                <tr>
                  <td className="px-4 py-3 font-mono text-zinc-600 dark:text-zinc-300">GET</td>
                  <td className="px-4 py-3 font-mono text-blue-600 dark:text-blue-400">/healthz</td>
                  <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">
                    Platform health check. Needs no credential and always returns 200 with{" "}
                    <code>{`{"status":"ok","service":"lelu-platform"}`}</code>.
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </section>

        <section>
          <h2
            id="response-format"
            className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4"
          >
            Standard Response Format
          </h2>
          <p className="text-zinc-600 dark:text-zinc-400 mb-6">
            Lelu APIs return JSON responses. Successful requests return 2xx. Errors return 4xx/5xx
            with an error payload.
          </p>

          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">
                Error Response (400 Bad Request)
              </span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">
              {`{
  "error": "confidence: confidence out of range"
}`}
            </pre>
          </div>
        </section>
      </div>

      <div className="flex justify-between items-center pt-12 mt-12 border-t border-zinc-200 dark:border-white/10">
        <a
          href="/docs/concepts/architecture"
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
          Previous: Architecture
        </a>
        <a
          href="/docs/concepts/client"
          className="inline-flex items-center gap-2 text-sm font-medium text-zinc-900 dark:text-white hover:text-blue-600 dark:hover:text-blue-400 transition-colors"
        >
          Next: Client SDK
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
