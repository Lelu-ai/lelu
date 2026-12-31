import type { Metadata } from "next";
import { connection } from "next/server";
import { hostedReviewQueueEnabled } from "@/lib/hosted-review-queue";

export const metadata: Metadata = {
  title: "Human Approvals for AI Agent Actions",
  description:
    "When a policy returns human_review, Lelu holds the action until a person approves or denies it. How the approval flow works and how to set it up.",
};

export default async function DocsApprovals() {
  // The hosted-cloud section describes the hosted queue only once it is live
  // (#427); until then it says what the cloud answers today.
  await connection();
  const hostedReviews = hostedReviewQueueEnabled();
  return (
    <div className="max-w-3xl">
      <div className="mb-10">
        <h1 className="text-4xl font-bold text-zinc-900 dark:text-white mb-4 tracking-tight">Approvals</h1>
        <p className="text-lg text-zinc-600 dark:text-zinc-400 leading-relaxed">
          When a policy decision is <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">human_review</code>, Lelu
          suspends the action and waits for a human operator to approve or deny it before the agent can proceed.
        </p>
      </div>

      <div className="space-y-12">
        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">How approvals work</h2>
          <ol className="space-y-3 text-zinc-600 dark:text-zinc-400">
            {[
              "Agent calls authorize() (or POST /v1/agent/authorize on the engine) with a tool name and arguments.",
              "Lelu evaluates the request against the policy, the confidence gate and the risk gate.",
              "If the result is human review, the response has requires_human_review: true and a review_id (decision.reviewId in the SDKs). The requestId is only a trace ID: queue lookups use the review ID.",
              "Your agent waits on the review. waitAndRedeem() long-polls GET /v1/queue/{review_id}/wait until a reviewer decides.",
              "A reviewer approves or denies in the dashboard or with POST /v1/queue/{review_id}/approve or /deny. Approvals always require an authenticated reviewer credential from LELU_REVIEWER_KEYS (16+ character secrets, sent as Bearer token or X-Lelu-Reviewer-Key); API_KEY-only deployments refuse approvals with 403, and admin keys do not inherit reviewer permissions.",
              "On approval, the agent redeems it against the exact request it is about to run. An approval is bound to that request, single use, and expires after 15 minutes.",
            ].map((step, i) => (
              <li key={i} className="flex gap-3">
                <span className="mt-0.5 flex-shrink-0 w-6 h-6 rounded-full bg-zinc-100 dark:bg-zinc-800 text-zinc-700 dark:text-zinc-300 text-xs font-bold flex items-center justify-center">
                  {i + 1}
                </span>
                <span>{step}</span>
              </li>
            ))}
          </ol>
        </section>

        <section id="hosted-cloud">
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">On the hosted cloud</h2>
          {hostedReviews ? (
          <div className="text-zinc-700 dark:text-zinc-300 leading-relaxed space-y-3">
            <p>
              The hosted cloud (lelu-ai.com) serves the review queue for your account. A hosted call that comes back 
              <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">human_review</code> carries a <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">review_id</code>, and the same 
              <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">/v1/queue/...</code> routes as the engine work with your API key, so 
              <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">waitAndRedeem()</code>, <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">wait_and_redeem()</code> and the Go SDK&apos;s 
              <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">WaitAndRedeem</code> work unchanged. An approval binds the exact call: the agent redeems it once,
              within 15 minutes, with the same action, args and resource.
            </p>
            <ul className="list-disc pl-5 space-y-2">
              <li>
                <strong>Your account only.</strong> Every route answers only for reviews of the account the key belongs to. Another
                account&apos;s review ID answers 404, the same as one that doesn&apos;t exist.
              </li>
              <li>
                <strong>Who can decide.</strong> Approve or deny on the <a href="/reviews" className="underline underline-offset-2">Reviews</a> page
                while signed in, or from code with a <em>reviewer key</em> you create on that page: 
                <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">approveQueueItem(id, &quot;&quot;, note, {"{ reviewerKey }"})</code> sends it as 
                <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">X-Lelu-Reviewer-Key</code>. Your API keys can list, read, wait on and redeem reviews, but can&apos;t
                approve or deny them, so an agent can&apos;t approve its own call.
              </li>
              <li>
                <strong>What is recorded.</strong> Each decision names the person: the signed-in email or the reviewer key&apos;s name. It is in
                the response&apos;s <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">resolved_by</code>, in the review&apos;s <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">resolution_note</code>, on the
                Reviews page, and in your signed audit log as <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">review:approve</code> or 
                <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">review:deny</code>, with each redemption as <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">review:redeem</code>. These events
                don&apos;t count as authorize calls.
              </li>
              <li>
                <strong>Not on the hosted cloud yet:</strong> standing grants (<code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">scope</code> other than 
                <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">once</code>, and <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">/v1/grants</code>), rules needing several reviewers, and
                Slack or Teams approve buttons. Those need a self-hosted engine; everything else on this page applies to both.
              </li>
            </ul>
          </div>
          ) : (
          <div className="p-4 rounded-lg border border-amber-300 bg-amber-50 dark:border-amber-500/30 dark:bg-amber-500/[0.08] text-zinc-700 dark:text-zinc-300 leading-relaxed space-y-3">
            <p>
              <strong>The hosted cloud (lelu-ai.com) supports no review flow yet.</strong> It serves the authorize call, so a
              hosted call can return <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">human_review</code>, but that decision cannot be looked up, approved or
              redeemed there: the cloud does not serve the review queue.
            </p>
            <p>
              Every <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">/v1/queue/...</code> request to lelu-ai.com (and <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">waitAndRedeem()</code>,{" "}
              <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">wait_and_redeem()</code>, or the approve and deny calls) gets HTTP 501 with a JSON body:{" "}
              <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">{"{\"error\": \"human review queue is not available on the hosted cloud yet ...\"}"}</code>.
              Treat a hosted <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">human_review</code> as not allowed. For review flows today, use the engine that{" "}
              <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">npx lelu-mcp start</code> runs or a self-hosted engine; everything on this page applies to those.
            </p>
          </div>
          )}
        </section>

        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">Waiting for approval</h2>
          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">agent.ts</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">{`import { createClient } from "lelu-agent-auth";

const lelu = createClient({
  baseUrl: process.env.LELU_BASE_URL,
  apiKey: process.env.LELU_API_KEY,
});

const req = { tool: "refund:process", args: { amount: 120 } };
const decision = await lelu.authorize(req);

if (decision.decision === "human_review") {
  // Waits for a reviewer (decision.reviewId, not decision.requestId), then
  // checks the approval against this exact request. allowed is false if it
  // timed out, was denied, or the request no longer matches what was approved.
  const result = await lelu.waitAndRedeem(decision, req, { timeoutMs: 300_000 });
  if (!result.allowed) throw new Error(result.reason);
}`}</pre>
          </div>
        </section>

        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">Approving via API</h2>
          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">curl</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">{`# REVIEW_ID is decision.reviewId (review_id in the raw response)

# Approve
curl -X POST $LELU_ENGINE_URL/v1/queue/$REVIEW_ID/approve \\
  -H "Authorization: Bearer $LELU_API_KEY" \\
  -H "X-Lelu-Reviewer-Key: $LELU_REVIEWER_SECRET" \\
  -H "Content-Type: application/json" \\
  -d '{"resolved_by": "alice", "note": "Reviewed and approved"}'

# Deny
curl -X POST $LELU_ENGINE_URL/v1/queue/$REVIEW_ID/deny \\
  -H "Authorization: Bearer $LELU_API_KEY" \\
  -H "X-Lelu-Reviewer-Key: $LELU_REVIEWER_SECRET" \\
  -H "Content-Type: application/json" \\
  -d '{"resolved_by": "alice", "note": "Not safe to proceed at this time"}'`}</pre>
          </div>
        </section>

        <section>
          <h2 id="grants" className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">Approve for a while: standing grants</h2>
          <p className="text-zinc-600 dark:text-zinc-400 mb-4">
            Approving every repeat of the same call wears reviewers out. An approve request can carry a 
            <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">scope</code>: <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">once</code> (the default), <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">same_call</code> (the exact same
            call may run again) or <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">action</code> (the same agent may run that action with any arguments),
            with <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">ttl_seconds</code> up to <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">LELU_MAX_GRANT_TTL</code> (default 24 hours).
          </p>
          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden mb-4">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">curl</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">{`curl -X POST $LELU_ENGINE_URL/v1/queue/$REVIEW_ID/approve \\
  -H "Authorization: Bearer $LELU_API_KEY" \\
  -H "X-Lelu-Reviewer-Key: $LELU_REVIEWER_SECRET" \\
  -H "Content-Type: application/json" \\
  -d '{"note": "Fine for this hour", "scope": "action", "ttl_seconds": 3600}'`}</pre>
          </div>
          <ul className="mb-4 space-y-1 text-zinc-600 dark:text-zinc-400">
            <li>• A grant only turns a later review into an allow. It never overrides a deny, a read-only downgrade or a redirect.</li>
            <li>• It can&apos;t cover reviews raised by an MCP tool check, an actor in a denial spike, or a rule that needs several reviewers.</li>
            <li>• Grants need <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">LELU_REVIEWER_KEYS</code>. List them with <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">GET /v1/grants</code> and revoke with <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">DELETE /v1/grants/{"{id}"}</code>.</li>
          </ul>
        </section>

        <section>
          <h2 id="quorum" className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">More than one reviewer</h2>
          <p className="text-zinc-600 dark:text-zinc-400 mb-4">
            A <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">human_review</code> rule can set <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">approvals_required: 2</code> (up to 10). The review
            is approved only once that many different reviewers approve, and any deny denies it. Without named reviewer
            keys the engine can&apos;t tell reviewers apart, so such a review can&apos;t be approved.
          </p>
        </section>

        <section>
          <h2 id="escalation" className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">Notifications, escalation and receipts</h2>
          <ul className="mb-4 space-y-1 text-zinc-600 dark:text-zinc-400">
            <li>• Set <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">INCIDENT_WEBHOOK_URL</code> to have the engine post each review event to a webhook. Events are JSON, or Slack, Teams or PagerDuty messages with <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">INCIDENT_WEBHOOK_SLACK_MODE</code>, <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">INCIDENT_WEBHOOK_TEAMS_MODE</code> or <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">INCIDENT_WEBHOOK_PAGERDUTY_MODE</code> set to <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">true</code>. PagerDuty also needs <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">PAGERDUTY_ROUTING_KEY</code>, and <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">https://events.pagerduty.com/v2/enqueue</code> as the URL.</li>
            <li>• <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">INCIDENT_WEBHOOK_EVENTS</code> limits which event types are sent (comma-separated; all by default). <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">LELU_DASHBOARD_URL</code> adds an &ldquo;Open review&rdquo; link to your dashboard&apos;s review queue.</li>
            <li>• <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">LELU_REVIEW_ESCALATE_AFTER</code> (for example <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">30m</code>) sends one <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">review.escalated</code> event for a review still pending after that long.</li>
            <li>• While a review is pending, an identical request gets the same <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">review_id</code>; the callers share its one redemption. An actor may have <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">LELU_QUEUE_MAX_PENDING_PER_ACTOR</code> reviews pending (default 100, 0 for no limit); past that, a request needing a new review is denied.</li>
            <li>• After running an approved call, record what happened with <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">POST /v1/queue/{"{id}"}/executed</code> (<code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">reportExecution</code> in the SDK), so the audit log reads proposed, approved, redeemed and executed.</li>
          </ul>
          <p className="text-zinc-600 dark:text-zinc-400">
            The dashboard shows human_review decisions on the 
            <a href="/audit?decision=human_review" className="text-blue-600 dark:text-blue-400 hover:underline">Audit Log</a> 
            page; approving or denying is done through the API above. Details: 
            <a href="https://github.com/Lelu-ai/lelu/blob/main/docs/APPROVALS.md" className="text-blue-600 dark:text-blue-400 hover:underline" target="_blank" rel="noopener noreferrer">docs/APPROVALS.md</a>.
          </p>
        </section>
      </div>

      <div className="flex justify-between items-center pt-12 mt-12 border-t border-zinc-200 dark:border-white/10">
        <a href="/docs/human-in-loop" className="inline-flex items-center gap-2 text-sm font-medium text-zinc-600 dark:text-zinc-400 hover:text-zinc-900 dark:hover:text-white transition-colors">
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2"><path d="M19 12H5M12 19l-7-7 7-7" /></svg>
          Previous: Human-in-the-loop
        </a>
        <a href="/docs/audit-trail" className="inline-flex items-center gap-2 text-sm font-medium text-zinc-900 dark:text-white hover:text-blue-600 dark:hover:text-blue-400 transition-colors">
          Next: Audit Trail
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2"><path d="M5 12h14M12 5l7 7-7 7" /></svg>
        </a>
      </div>
    </div>
  );
}
