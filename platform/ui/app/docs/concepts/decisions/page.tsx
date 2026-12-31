import type { Metadata } from "next";
import Link from "next/link";

export const metadata: Metadata = {
  title: "Decisions",
  description: "The decision Lelu returns: allow, deny, human_review or compute, and how an agent should act on each.",
};

const CODE = "text-[13px] font-mono bg-zinc-100 dark:bg-[#0D0E13] px-1.5 py-0.5 rounded";
const PARA = "text-[15px] text-zinc-500 leading-[1.7]";
const H2 = "text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white mb-4";

function Snippet({ file, children }: { file: string; children: string }) {
  return (
    <div className="rounded-lg overflow-hidden border border-zinc-200 dark:border-white/[0.08]">
      <div className="px-3 py-2 bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08] text-[11px] font-semibold text-zinc-600 dark:text-zinc-400 tracking-[0.06em] uppercase">
        {file}
      </div>
      <pre className="p-5 bg-white dark:bg-[#0A0B10] text-[13px] font-mono text-zinc-950 dark:text-zinc-200 leading-relaxed overflow-x-auto">
        {children}
      </pre>
    </div>
  );
}

function FieldTable({ rows }: { rows: string[][] }) {
  return (
    <div className="rounded-lg border border-zinc-200 dark:border-white/[0.08] overflow-hidden">
      <table className="w-full text-left border-collapse">
        <thead>
          <tr className="border-b border-zinc-200 dark:border-white/[0.08] bg-zinc-100 dark:bg-[#0D0E13]">
            <th className="px-4 py-3 text-[12px] font-semibold tracking-[0.04em] uppercase text-zinc-600 dark:text-zinc-400">Field</th>
            <th className="px-4 py-3 text-[12px] font-semibold tracking-[0.04em] uppercase text-zinc-600 dark:text-zinc-400">Type</th>
            <th className="px-4 py-3 text-[12px] font-semibold tracking-[0.04em] uppercase text-zinc-600 dark:text-zinc-400">Description</th>
          </tr>
        </thead>
        <tbody>
          {rows.map(([field, type, desc], i) => (
            <tr
              key={field}
              className={`border-b border-zinc-200 dark:border-white/[0.08] last:border-0 ${i % 2 === 0 ? "bg-white dark:bg-[#0A0B10]" : "bg-[#FAFAFA] dark:bg-[#0D0D0F]"}`}
            >
              <td className="px-4 py-3 font-mono text-[12px] text-zinc-950 dark:text-zinc-200">{field}</td>
              <td className="px-4 py-3 font-mono text-[12px] text-zinc-600 dark:text-zinc-400">{type}</td>
              <td className="px-4 py-3 text-[13px] text-zinc-600 dark:text-zinc-400">{desc}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

export default function DecisionsPage() {
  return (
    <div className="w-full">
      <div className="mb-8">
        <h1 className="text-[34px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white leading-tight mb-3">
          Decisions
        </h1>
        <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-relaxed">
          Every call to <code className={CODE}>authorize</code> returns one of four decisions, and your agent branches
          on it.
        </p>
      </div>

      <hr className="border-zinc-200 dark:border-white/[0.08] mb-10" />

      <div className="space-y-12">
        <section>
          <h2 className={H2}>The four decisions</h2>
          <FieldTable
            rows={[
              ["allow", "run", "Run the action as asked."],
              ["deny", "stop", "Don't run it. reason says why."],
              ["human_review", "wait", "Don't run it yet. Wait for a reviewer, then redeem the approval against the same call."],
              ["compute", "redirect", "Don't run the original action. Run safeTool with safeArgs instead."],
            ]}
          />
          <p className={`${PARA} mt-4`}>
            <code className={CODE}>allowed</code> is <code className={CODE}>true</code> only for{" "}
            <code className={CODE}>allow</code>. A compute redirect and a read-only downgrade of a write both come
            back with <code className={CODE}>allowed: false</code>, so a client that checks only{" "}
            <code className={CODE}>allowed</code> never runs something the engine didn&apos;t permit.
          </p>
        </section>

        <section>
          <h2 className={H2}>Decision shape (TypeScript SDK)</h2>
          <Snippet file="AuthDecision">{`interface AuthDecision {
  decision: "allow" | "deny" | "human_review" | "compute";
  allowed: boolean;          // true only for "allow"
  reason: string;
  requestId: string;         // trace id; use it to find the audit record
  reviewId?: string;         // present for human_review: the queue id to wait on
  computed: boolean;         // true for "compute"
  safeTool?: string;         // compute only: the tool to run instead
  safeArgs?: Record<string, unknown>;
  downgradedScope?: string;  // "read_only" when confidence downgraded the call
  timestamp: string;
  // also: tool, rule, latencyMs, mode, inputHash, outputHash, policyDigest
}`}</Snippet>
          <p className={`${PARA} mt-4`}>
            The engine&apos;s raw response to <code className={CODE}>POST /v1/agent/authorize</code> uses snake_case:{" "}
            <code className={CODE}>allowed</code>, <code className={CODE}>requires_human_review</code>,{" "}
            <code className={CODE}>review_id</code>, <code className={CODE}>trace_id</code>,{" "}
            <code className={CODE}>downgraded_scope</code>, for a deny rule that has it{" "}
            <code className={CODE}>guidance</code> (what the agent should do instead), and for compute a{" "}
            <code className={CODE}>redirect: {"{tool, args}"}</code> object. The older{" "}
            <code className={CODE}>compute</code>, <code className={CODE}>safe_tool</code> and{" "}
            <code className={CODE}>safe_args</code> fields are still sent for now; an engine started with{" "}
            <code className={CODE}>LELU_LEGACY_COMPUTE=true</code> also sends <code className={CODE}>allowed: true</code>{" "}
            on a redirect, for old clients.
          </p>
        </section>

        <section>
          <h2 className={H2}>Branching on a decision</h2>
          <Snippet file="agent.ts">{`const request = {
  actor: "billing-agent",
  tool: "refund:process",
  args: { order_id: "ord_abc123", amount_usd: 250 },
};
const decision = await lelu.authorize(request);

if (decision.decision === "allow") {
  await processRefund(request.args);

} else if (decision.decision === "compute") {
  // redirected: run the safe tool with its args, never the original
  await runTool(decision.safeTool!, decision.safeArgs ?? {});

} else if (decision.decision === "human_review") {
  // wait for a reviewer, then redeem the approval against this same request
  const redeemed = await lelu.waitAndRedeem(decision, request);
  if (redeemed.allowed) await processRefund(request.args);

} else {
  console.log("Denied:", decision.reason);
}`}</Snippet>
          <p className={`${PARA} mt-4`}>
            <code className={CODE}>waitAndRedeem</code> long-polls{" "}
            <code className={CODE}>GET /v1/queue/{"{id}"}/wait</code> and then calls{" "}
            <code className={CODE}>POST /v1/queue/{"{id}"}/redeem</code> with the same request. Redeeming checks that the
            call you are about to make is the one the reviewer approved, and an approval can be redeemed once. Don&apos;t
            act on a status of <code className={CODE}>approved</code> without redeeming.
          </p>
        </section>

        <section>
          <h2 className={H2}>How the outcome is decided</h2>
          <p className={`${PARA} mb-4`}>
            The engine runs several checks and keeps the strictest result:
          </p>
          <ol className="space-y-2 list-decimal pl-5 text-[14px] text-zinc-600 dark:text-zinc-400">
            <li>The policy: in YAML, the first matching top-level rule, then roles and agent scopes. In Rego, <code className={CODE}>requires_human_review</code> beats <code className={CODE}>allowed</code>. Nothing matched means deny.</li>
            <li>The confidence gate: a low score can turn an allow into review, read-only or deny.</li>
            <li>The risk model: a high-criticality action, such as a delete or a refund, can go to review at any confidence.</li>
            <li>Session taint and MCP tool checks, which can only tighten.</li>
          </ol>
          <p className={`${PARA} mt-4`}>
            The order of strictness is deny, then human review, then read-only, then allow. A standing grant from an
            earlier approval can turn a review back into an allow; it never overrides a deny.
          </p>
        </section>

        <section className="flex gap-3 flex-wrap pt-2">
          <Link href="/docs/concepts/api" className="inline-flex items-center gap-1.5 px-4 py-2 text-[13px] font-semibold bg-zinc-950 dark:bg-white text-white dark:text-zinc-950 rounded-md hover:opacity-80 transition-opacity">
            Next: Agent Authorize API →
          </Link>
          <Link href="/docs/concepts/policies" className="inline-flex items-center gap-1.5 px-4 py-2 text-[13px] font-medium border border-zinc-200 dark:border-white/[0.08] text-zinc-950 dark:text-white rounded-md hover:bg-zinc-100 dark:hover:bg-[#0D0E13] transition-colors">
            ← Policies
          </Link>
        </section>
      </div>
    </div>
  );
}
