import type { Metadata } from "next";

export const metadata: Metadata = {
  title: "Audit Query API",
  description:
    "Query the audit log by actor, action, decision or trace ID, and page through the results with a cursor.",
};

export default function DocsAuditQuery() {
  return (
    <div className="max-w-3xl">
      <div className="mb-10">
        <h1 className="text-4xl font-bold text-zinc-900 dark:text-white mb-4 tracking-tight">Audit Query API</h1>
        <p className="text-lg text-zinc-600 dark:text-zinc-400 leading-relaxed">
          Query your audit log programmatically. Filter by actor, action, decision
          or trace ID, and page through the results with a cursor. Useful for compliance reports, incident investigations, and
          building custom dashboards.
        </p>
      </div>

      <div className="space-y-12">
        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">List events</h2>
          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">GET /api/v1/audit</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">{`curl "https://lelu-ai.com/api/v1/audit?decision=denied&limit=50" \\
  -H "Authorization: Bearer lelu_sk_..."`}</pre>
          </div>

          <div className="mt-4 space-y-2">
            {[
              ["actor", "Filter by actor name (partial match)"],
              ["action", "Filter by tool/action name (partial match)"],
              ["decision", "One of: allowed, denied, human_review, compute"],
              ["trace_id", "Exact trace ID: the requestId (or trace_id) an authorize call returned"],
              ["limit", "Events per page, default 20, max 500"],
              ["cursor", "The previous page's next_cursor; omit for the newest events. next_cursor is 0 on the last page"],
            ].map(([param, desc]) => (
              <div key={param} className="flex gap-3 text-sm">
                <code className="shrink-0 px-2 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono text-zinc-700 dark:text-zinc-300">{param}</code>
                <span className="text-zinc-600 dark:text-zinc-400">{desc}</span>
              </div>
            ))}
          </div>
        </section>

        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">Response format</h2>
          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">200 OK</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">{`{
  "events": [
    {
      "id": "1042",
      "trace_id": "req_3f9a1c7e5b2d8046",
      "actor": "billing-agent",
      "action": "refund_payment",
      "decision": "allowed",
      "reason": "action authorized",
      "rule": "engine",
      "confidence": 0.94,
      "latency_ms": 41,
      "mode": "live",
      "created_at": "2026-12-05T10:34:21.512Z",
      "chain_id": "usr_8c1e...",
      "seq": 311,
      "prev_hash": "q0Xb5Jw0...",
      "hash": "Zt7mY1aR...",
      "signature": "c2lnbmF0dXJl...",
      "kid": "Wm2v0b7sQnE"
    }
  ],
  "count": 1,
  "limit": 20,
  "cursor": 0,
  "next_cursor": 0,
  "integrity": { "signing": "enabled", "kid": "Wm2v0b7sQnE" }
}`}</pre>
          </div>
          <p className="mt-4 text-sm text-zinc-600 dark:text-zinc-400">
            <code>seq</code> is your account&apos;s own sequence number, with no gaps; <code>prev_hash</code> links each
            event to the one before it, and <code>signature</code>/<code>kid</code> sign it. They are null on events
            recorded before the chain existed, and <code>signature</code>/<code>kid</code> are null when the deployment has
            no signing key (<code>integrity.signing</code> is then <code>disabled</code>). To check the chain, use the
            export, <code>GET /api/v1/audit/export</code>: see{" "}
            <a href="/docs/audit-trail#hosted" className="underline underline-offset-2">Verify a hosted log</a>.
          </p>
        </section>

        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">TypeScript example</h2>
          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">report.ts</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">{`// Every denied event, page by page.
let cursor = 0;
let total = 0;
do {
  const res = await fetch(
    \`https://lelu-ai.com/api/v1/audit?decision=denied&limit=500&cursor=\${cursor}\`,
    { headers: { Authorization: \`Bearer \${process.env.LELU_API_KEY}\` } }
  );
  const page = await res.json();
  total += page.count;
  cursor = page.next_cursor;
} while (cursor);
console.log(\`\${total} denied events\`);`}</pre>
          </div>
        </section>
      </div>

      <div className="flex justify-between items-center pt-12 mt-12 border-t border-zinc-200 dark:border-white/10">
        <a href="/docs/audit-trail" className="inline-flex items-center gap-2 text-sm font-medium text-zinc-600 dark:text-zinc-400 hover:text-zinc-900 dark:hover:text-white transition-colors">
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2"><path d="M19 12H5M12 19l-7-7 7-7" /></svg>
          Previous: Audit Trail
        </a>
        <a href="/docs/audit-siem" className="inline-flex items-center gap-2 text-sm font-medium text-zinc-900 dark:text-white hover:text-blue-600 dark:hover:text-blue-400 transition-colors">
          Next: SIEM Export
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2"><path d="M5 12h14M12 5l7 7-7 7" /></svg>
        </a>
      </div>
    </div>
  );
}
