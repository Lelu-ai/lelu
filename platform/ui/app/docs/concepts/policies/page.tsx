import type { Metadata } from "next";
import Link from "next/link";

export const metadata: Metadata = {
  title: "Policies",
  description:
    "How Lelu policies work: YAML rules or Rego that decide allow, deny, human_review or compute for every agent action.",
};

const CODE =
  "text-[13px] font-mono bg-zinc-100 dark:bg-[#0D0E13] px-1.5 py-0.5 rounded text-zinc-950 dark:text-zinc-200";
const PARA = "text-[15px] text-zinc-500 leading-[1.7]";
const H2 = "text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white mb-4";
const GH = "https://github.com/Lelu-ai/lelu/blob/main";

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

function Ext({ href, children }: { href: string; children: React.ReactNode }) {
  return (
    <a href={href} target="_blank" rel="noreferrer" className="text-zinc-950 dark:text-white underline underline-offset-2 hover:opacity-70 transition-opacity">
      {children}
    </a>
  );
}

export default function PoliciesConceptPage() {
  return (
    <div className="w-full">
      <div className="mb-8">
        <h1 className="text-[34px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white leading-tight mb-3">
          Policies
        </h1>
        <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-relaxed">
          A policy decides every authorization: allow, deny, send to a human, or redirect to a safer
          alternative. Write it in YAML, or in Rego when you need more.
        </p>
      </div>

      <hr className="border-zinc-200 dark:border-white/[0.08] mb-10" />

      <div className="space-y-12">
        <section>
          <h2 className={H2}>Overview</h2>
          <p className={PARA}>
            By default the engine reads a YAML policy from <code className={CODE}>POLICY_PATH</code>.{" "}
            <code className={CODE}>npx lelu-mcp start</code> writes a starter one to{" "}
            <code className={CODE}>~/.lelu/policy.yaml</code>. You can also replace it at runtime with{" "}
            <code className={CODE}>PUT /v1/policy</code>, or let the engine pull it from the hosted control plane.
            For logic YAML can&apos;t express, point <code className={CODE}>REGO_POLICY_PATH</code> at a Rego file
            instead; see <Link href="/docs/policies/rego" className="underline underline-offset-2">Rego Policies</Link>.
            Your application code doesn&apos;t change when the rules do.
          </p>
          <p className={`${PARA} mt-3`}>
            Whatever the policy says, the engine&apos;s confidence gate and risk model run after it, and they can
            only make a decision stricter.
          </p>
        </section>

        <section>
          <h2 className={H2}>The four outcomes</h2>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4 mb-6">
            {[
              { label: "allow", color: "text-emerald-500", desc: "The action runs. The response has allowed: true." },
              { label: "deny", color: "text-red-500", desc: "The action is blocked, with a reason. The decision is logged." },
              { label: "human_review", color: "text-amber-500", desc: "The action is queued. The agent waits until a reviewer approves or denies it." },
              { label: "justify", color: "text-purple-500", desc: "The agent must retry with a justification bound to a challenge token; the explanation is screened and audited." },
              { label: "compute", color: "text-sky-500", desc: "The original action must not run. The response's redirect names a safer tool to run instead." },
            ].map((o) => (
              <div key={o.label} className="rounded-lg border border-zinc-200 dark:border-white/[0.08] p-4">
                <code className={`text-[12px] font-mono font-bold ${o.color}`}>{o.label}</code>
                <p className="text-[13px] text-zinc-600 dark:text-zinc-400 mt-2 leading-relaxed">{o.desc}</p>
              </div>
            ))}
          </div>
        </section>

        <section>
          <h2 className={H2}>Policy structure (YAML)</h2>
          <p className={`${PARA} mb-4`}>
            Top-level <code className={CODE}>rules</code> are checked first, in order; the first rule whose{" "}
            <code className={CODE}>match</code> (and <code className={CODE}>when</code>, if it has one) holds decides.
            Then <code className={CODE}>roles</code> and <code className={CODE}>agent_scopes</code> decide what each
            agent may do, and at what confidence.
          </p>
          <Snippet file="policy.yaml">{`version: "1.0"

rules:
  - id: no-file-deletes
    match: "file:delete*"
    decision: deny
    reason: "File deletions are never allowed"

  - id: large-refunds
    match: "refund:process"
    when: has(args.amount_usd) && args.amount_usd > 100
    decision: human_review
    reason: "Refunds over $100 need a person"

roles:
  billing:
    allow: ["refund:process", "view_invoices"]

agent_scopes:
  billing-agent:
    inherits: billing
    constraints:
      - require_human_approval_if_confidence_below: 0.90
      - downgrade_to_read_only_if_confidence_below: 0.70
      - hard_deny_if_confidence_below: 0.50`}</Snippet>
          <p className={`${PARA} mt-4`}>
            A rule&apos;s <code className={CODE}>decision</code> is <code className={CODE}>allow</code>,{" "}
            <code className={CODE}>deny</code>, <code className={CODE}>human_review</code>,{" "}
            <code className={CODE}>justify</code> or{" "}
            <code className={CODE}>compute</code> (with <code className={CODE}>safe_tool</code> and{" "}
            <code className={CODE}>safe_args</code>). <code className={CODE}>match</code> takes{" "}
            <code className={CODE}>*</code> wildcards. See{" "}
            <Ext href={`${GH}/config/auth.yaml`}>config/auth.yaml</Ext> for a complete example.
          </p>
        </section>

        <section id="except">
          <h2 className={H2}>Matching and exceptions: except:</h2>
          <p className={PARA}>
            Action names are matched case-insensitively, with lookalike characters folded and camelCase split into
            snake_case, so <code className={CODE}>*delete*</code> matches <code className={CODE}>DeleteUser</code> and{" "}
            <code className={CODE}>delete-user</code>. A <code className={CODE}>*</code> pattern matches substrings, not
            whole words: <code className={CODE}>*drop*</code> denies <code className={CODE}>droptable</code>, which
            word matching would let through, but it also denies <code className={CODE}>dropdown_select</code>. A
            rule&apos;s <code className={CODE}>except</code> list names the actions it skips even though{" "}
            <code className={CODE}>match</code> fits; they go on to the rules below.
          </p>
          <Snippet file="policy.yaml">{`rules:
  - id: no-deletes
    match: "*delete*"
    except: ["undelete", "undelete_*"]   # undelete_backup is not denied here
    decision: deny
  - id: no-drops
    match: "*drop*"
    except: ["dropdown", "dropdown_*"]   # drop_table, droptable still denied
    decision: deny`}</Snippet>
          <ul className="mt-3 space-y-1.5 text-[14px] text-zinc-600 dark:text-zinc-400 list-disc pl-5">
            <li>Exceptions are matched the same way as <code className={CODE}>match</code>, and an exception covers the whole name: <code className={CODE}>undelete_*</code> also skips <code className={CODE}>undelete_then_delete_all</code>. Keep them narrow.</li>
            <li>An empty exception, or one that matches every action such as <code className={CODE}>*</code>, is rejected when the policy loads.</li>
            <li>The policy lint (engine startup and <code className={CODE}>POST /v1/policy/validate</code>) warns about an exact-name exception the rule&apos;s <code className={CODE}>match</code> never matches, since it can never apply, and about exceptions with capitals or non-ASCII letters, showing the form they match as.</li>
            <li><code className={CODE}>except</code> is a field of top-level rules. Role and agent-scope <code className={CODE}>deny</code> lists don&apos;t have it, so put a pattern that needs exceptions in a rule with an <code className={CODE}>actor</code>.</li>
          </ul>
        </section>

        <section id="conditions">
          <h2 className={H2}>Conditions on arguments: when:</h2>
          <p className={PARA}>
            Matching on the action name alone can be sidestepped by renaming the action. A rule&apos;s{" "}
            <code className={CODE}>when:</code> condition, written in{" "}
            <Ext href="https://cel.dev">CEL</Ext>, checks the call itself. The rule applies only when both{" "}
            <code className={CODE}>match</code> and <code className={CODE}>when</code> hold, and{" "}
            <code className={CODE}>match: &quot;*&quot;</code> with a <code className={CODE}>when:</code> applies
            whatever the action is called.
          </p>
          <ul className="mt-3 space-y-1.5 text-[14px] text-zinc-600 dark:text-zinc-400 list-disc pl-5">
            <li>The condition sees <code className={CODE}>action</code>, <code className={CODE}>actor</code>, <code className={CODE}>args</code> and <code className={CODE}>context</code> (tenant_id, acting_for, scope, confidence, resource, provider_signal_present, confidence_source), plus{" "}
              <code className={CODE}>code_tool</code>, <code className={CODE}>code_args</code> and{" "}
              <code className={CODE}>code_args_size</code>: every string argument that may hold SQL or shell, at any depth,
              with SQL comments removed and whitespace collapsed.</li>
            <li><code className={CODE}>context.provider_signal_present</code> is true when the confidence came from a{" "}
              <code className={CODE}>confidence_signal</code> (provider log-probs) rather than a self-reported number. Use{" "}
              <code className={CODE}>when: &quot;!context.provider_signal_present&quot;</code> with{" "}
              <code className={CODE}>decision: human_review</code> to hold high-risk actions whose confidence the agent
              reported itself. It checks the signal&apos;s shape, not that a provider produced it. A consistency signal
              does not set it.</li>
            <li><code className={CODE}>context.confidence_source</code> is <code className={CODE}>&quot;logprobs&quot;</code>,{" "}
              <code className={CODE}>&quot;consistency&quot;</code> (a lower-assurance signal for providers without log-probs, gated
              against stricter thresholds), <code className={CODE}>&quot;self_reported&quot;</code> or <code className={CODE}>&quot;none&quot;</code>.
              Use <code className={CODE}>when: &apos;context.confidence_source == &quot;consistency&quot;&apos;</code> to treat it differently
              from log-probs. See <a href="/docs/confidence#consistency" className="underline">Confidence</a>.</li>
            <li>A condition that doesn&apos;t compile, isn&apos;t a boolean, or is over 2048 characters is rejected when the policy loads.</li>
            <li>If a condition can&apos;t be evaluated, the stricter outcome wins: deny and human_review rules apply, allow rules don&apos;t, compute rules deny. Write <code className={CODE}>has(args.x)</code> where a missing argument should count as false.</li>
          </ul>
          <p className={`${PARA} mt-3`}>
            Example: <Ext href={`${GH}/config/argument-conditions.yaml`}>config/argument-conditions.yaml</Ext>.
          </p>
        </section>

        <section id="approvals">
          <h2 className={H2}>More than one reviewer</h2>
          <p className={PARA}>
            A <code className={CODE}>human_review</code> rule can set <code className={CODE}>approvals_required: 2</code>{" "}
            (up to 10). The review is approved only after that many different reviewers approve, and any deny
            denies it. This needs named reviewer keys (<code className={CODE}>LELU_REVIEWER_KEYS</code>). See{" "}
            <Link href="/docs/approvals" className="underline underline-offset-2">Approvals</Link>.
          </p>
          <p className={`${PARA} mt-3`}>
            It can also set a deadline, <code className={CODE}>review_sla: 30m</code> (from 1m to under 168h). The
            review item then carries <code className={CODE}>due_at</code>, reads{" "}
            <code className={CODE}>sla_breached: true</code> once it is late, and is escalated to your incident webhook.
            Rules without one use <code className={CODE}>LELU_REVIEW_ESCALATE_AFTER</code>.
          </p>
          <p className={`${PARA} mt-3`}>
            A rule can opt into <code className={CODE}>auto_approve: task_aligned</code>: the engine then approves a
            held call without a reviewer when it is low risk, nothing else flagged it, and its action and arguments
            appear in the user&apos;s original request (sent as <code className={CODE}>original_request</code>). It is
            off by default and the original request is a claim by the caller; read the{" "}
            <Ext href={`${GH}/docs/TASK_ALIGNED_AUTO_APPROVE.md`}>threat model</Ext> first.
          </p>
        </section>

        <section id="session-taint">
          <h2 className={H2}>Session taint: session_rules</h2>
          <p className={PARA}>
            Each check looks at one action, so an agent could read a secret and then send data out, with each step
            allowed on its own. A top-level <code className={CODE}>session_rules</code> block closes that gap: after
            a sensitive read in a session, every egress action in the same session goes to human review.
          </p>
          <Snippet file="policy.yaml">{`session_rules:
  sensitive_read: ["read_secret*", "get_credentials", "*/.env", "*/.ssh/*"]
  egress: ["http_*", "send_*", "*upload*", "git_push"]
  ttl_seconds: 86400   # optional; default 24 hours`}</Snippet>
          <p className={`${PARA} mt-3`}>
            Send a <code className={CODE}>session_id</code> with each request (<code className={CODE}>context.sessionId</code>{" "}
            in the TypeScript SDK). The engine trusts that id, so this protects an honest agent from prompt injection,
            not a caller that changes the id on every call. Details:{" "}
            <Ext href={`${GH}/docs/SESSION_TAINT.md`}>docs/SESSION_TAINT.md</Ext>.
          </p>
        </section>

        <section id="criticality">
          <h2 className={H2}>Action criticality: criticality</h2>
          <p className={PARA}>
            The risk model rates each action low, medium or high. By default it guesses from words in the name, so{" "}
            <code className={CODE}>get_transfer_status</code> is rated high (because of &quot;transfer&quot;) and a
            destructive tool with a bland name like <code className={CODE}>sync_accounts</code> gets the medium
            default. A top-level <code className={CODE}>criticality</code> block sets the level yourself. The first
            matching entry wins; <code className={CODE}>match</code> uses the same patterns as a rule, and{" "}
            <code className={CODE}>server</code> limits an entry to tools from one MCP server.
          </p>
          <Snippet file="policy.yaml">{`criticality:
  - match: "get_transfer_status"   # exact name
    level: low
  - match: "billing_*"             # pattern
    level: high
  - match: "*"                     # every tool from one MCP server
    server: "stripe"
    level: high`}</Snippet>
          <p className={`${PARA} mt-3`}>
            Without a matching entry, an MCP tool marked <code className={CODE}>destructiveHint: true</code> is rated
            high. <code className={CODE}>readOnlyHint</code> never lowers a rating, because the MCP server sets it.
            After that the keyword guess applies. Each decision reports{" "}
            <code className={CODE}>risk_criticality_source</code>: <code className={CODE}>policy</code>,{" "}
            <code className={CODE}>annotation</code>, <code className={CODE}>keyword</code> or{" "}
            <code className={CODE}>default</code>.
          </p>
        </section>

        <section>
          <h2 className={H2}>The input a Rego policy sees</h2>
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
                {[
                  ["input.kind", "string", '"agent" (or "human" for /v1/authorize)'],
                  ["input.actor", "string", "The agent's name. Self-asserted unless a workload token is presented"],
                  ["input.action", "string", "The tool or operation being requested"],
                  ["input.args", "object", "The call's arguments"],
                  ["input.resource", "map of strings", "What the action targets (optional)"],
                  ["input.confidence", "number", "0.0–1.0, from the confidence signal"],
                  ["input.provider_signal_present", "boolean", "True when confidence came from a token-level confidence_signal (log-probs) rather than a consistency signal or a self-reported number"],
                  ["input.confidence_source", "string", '"logprobs", "consistency" (lower assurance), "self_reported" or "none"'],
                  ["input.acting_for", "string", "The user the agent acts for (optional)"],
                  ["input.scope", "string", "The requested scope (optional)"],
                ].map(([field, type, desc], i) => (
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
          <p className={`${PARA} mt-4`}>
            A Rego policy must produce <code className={CODE}>allowed</code> and, where needed,{" "}
            <code className={CODE}>requires_human_review</code>, <code className={CODE}>downgraded_scope</code> and{" "}
            <code className={CODE}>reason</code> under <code className={CODE}>data.lelu.authz</code>. Rules named{" "}
            <code className={CODE}>allow</code> or <code className={CODE}>require_human_review</code> are ignored, so
            everything would be denied.
          </p>
          <Snippet file="policy.rego">{`package lelu.authz

import rego.v1

# The engine reads allowed, requires_human_review, downgraded_scope and reason
# from data.lelu.authz. Anything not allowed is denied.
default allowed := false

file_delete if startswith(input.action, "file:delete")

large_refund if {
  input.action == "refund:process"
  input.args.amount_usd > 100
}

# The billing agent may process small refunds at high confidence.
allowed if {
  input.actor == "billing-agent"
  input.action == "refund:process"
  input.confidence >= 0.9
  input.args.amount_usd <= 100
}

# Large refunds go to a person, whatever the confidence.
requires_human_review if large_refund

reason := "file deletions are never allowed" if file_delete`}</Snippet>
        </section>

        <section className="flex gap-3 flex-wrap pt-2">
          <Link href="/docs/concepts/decisions" className="inline-flex items-center gap-1.5 px-4 py-2 text-[13px] font-semibold bg-zinc-950 dark:bg-white text-white dark:text-zinc-950 rounded-md hover:opacity-80 transition-opacity">
            Next: Decisions →
          </Link>
          <Link href="/docs/concepts/resources" className="inline-flex items-center gap-1.5 px-4 py-2 text-[13px] font-medium border border-zinc-200 dark:border-white/[0.08] text-zinc-950 dark:text-white rounded-md hover:bg-zinc-100 dark:hover:bg-[#0D0E13] transition-colors">
            ← Resources
          </Link>
        </section>
      </div>
    </div>
  );
}
