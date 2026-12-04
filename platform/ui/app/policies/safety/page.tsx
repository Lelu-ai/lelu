"use client";

import { useState } from "react";
import Link from "next/link";
import { DECISION_COLOR, ui } from "@/lib/ui";

type Step = "draft" | "simulate" | "review" | "apply";

interface SimulatorItem {
  id: string;
  kind: string;
  changed: boolean;
  before: { outcome: string; reason: string };
  after: { outcome: string; reason: string };
}

interface SimulatorResult {
  summary: {
    total: number;
    changed: number;
    unchanged: number;
    allow_to_deny: number;
    allow_to_review: number;
    deny_to_allow: number;
    review_to_allow: number;
    review_to_deny: number;
    deny_to_review: number;
  };
  items: SimulatorItem[];
}

const SAMPLE_TRACES = `[
  { "id": "h-1", "kind": "human", "user_id": "user_123", "action": "approve_refunds" },
  { "id": "h-2", "kind": "human", "user_id": "user_123", "action": "delete_invoices" },
  {
    "id": "a-1", "kind": "agent", "actor": "invoice_bot", "action": "approve_refunds",
    "confidence_signal": { "provider": "openai", "token_logprobs": [-0.04, -0.05, -0.03] }
  }
]`;

const steps: { key: Step; label: string; num: number }[] = [
  { key: "draft", label: "Draft Policy", num: 1 },
  { key: "simulate", label: "Simulate", num: 2 },
  { key: "review", label: "Blast Radius", num: 3 },
  { key: "apply", label: "Apply", num: 4 },
];

export default function PolicySafetyPage() {
  const [currentStep, setCurrentStep] = useState<Step>("draft");
  const [policyYaml, setPolicyYaml] = useState<string>(`version: "1.0"
roles:
  finance_manager:
    allow: [view_invoices, approve_refunds]
    deny:  [delete_invoices]
agent_scopes:
  invoice_bot:
    inherits: finance_manager
    constraints:
      - require_human_approval_if_confidence_below: 0.90
      - downgrade_to_read_only_if_confidence_below: 0.70
      - hard_deny_if_confidence_below: 0.50
    deny: [delete_invoices]
`);
  const [tracesJson, setTracesJson] = useState<string>(SAMPLE_TRACES);
  const [result, setResult] = useState<SimulatorResult | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [applied, setApplied] = useState(false);

  async function runSimulation() {
    setLoading(true);
    setError(null);
    try {
      let traces;
      try {
        traces = JSON.parse(tracesJson);
      } catch {
        throw new Error("Invalid JSON in traces field");
      }
      const res = await fetch("/api/simulator", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          proposed_policy_yaml: policyYaml,
          traces,
        }),
      });
      if (!res.ok) {
        const body = await res.json().catch(() => ({}));
        throw new Error(body.error || `Simulation failed (${res.status})`);
      }
      const data: SimulatorResult = await res.json();
      setResult(data);
      setCurrentStep("review");
    } catch (err: any) {
      setError(err.message);
    } finally {
      setLoading(false);
    }
  }

  function handleApply() {
    setApplied(true);
    setCurrentStep("apply");
  }

  const stepIndex = steps.findIndex((s) => s.key === currentStep);

  const tint = (c: string) => ({ borderColor: `${c}4D`, backgroundColor: `${c}0F` });
  const panelHead = `flex items-center justify-between border-b px-5 py-3 ${ui.border} bg-zinc-50 dark:bg-black/30`;
  const textarea =
    "w-full resize-y bg-transparent p-5 font-mono text-[13px] leading-[1.7] text-zinc-800 focus:outline-none dark:text-zinc-200";
  const blastColor =
    !result || result.summary.changed === 0
      ? DECISION_COLOR.allow
      : result.summary.allow_to_deny > 0
        ? DECISION_COLOR.deny
        : DECISION_COLOR.human_review;

  return (
    <div className={ui.page}>
      <div className="mx-auto w-full max-w-5xl px-5 pb-24 pt-20 sm:pb-32 sm:pt-28">
        <div className="mb-12">
          <p className={ui.eyebrow}>Policies</p>
          <h1 className={`mt-5 ${ui.h1}`}>Policy Safety Flow</h1>
          <p className={`mt-5 max-w-[60ch] ${ui.lead}`}>
            Draft a policy change, simulate it against historical traces, review the blast radius,
            then apply with confidence.
          </p>
        </div>

        {/* Stepper */}
        <ol className="no-scrollbar mb-10 flex items-center gap-2 overflow-x-auto pb-2">
          {steps.map((s, i) => (
            <li key={s.key} className="flex shrink-0 items-center gap-2">
              <button
                type="button"
                onClick={() => {
                  if (i <= stepIndex) setCurrentStep(s.key);
                }}
                className={`flex items-center gap-2.5 rounded-full border px-4 py-2 text-[14px] font-medium transition-colors ${
                  s.key === currentStep
                    ? "border-zinc-950 bg-zinc-950 text-white dark:border-white dark:bg-white dark:text-zinc-950"
                    : i < stepIndex
                      ? "border-zinc-300 text-zinc-950 hover:bg-zinc-100 dark:border-white/[0.14] dark:text-white dark:hover:bg-white/[0.06]"
                      : "cursor-default border-zinc-200 text-zinc-500 dark:border-white/[0.08]"
                }`}
              >
                <span
                  className={`flex h-6 w-6 items-center justify-center rounded-full font-mono text-[12px] ${
                    s.key === currentStep
                      ? "bg-white text-zinc-950 dark:bg-zinc-950 dark:text-white"
                      : i < stepIndex
                        ? "bg-zinc-950 text-white dark:bg-white dark:text-zinc-950"
                        : "bg-zinc-100 text-zinc-500 dark:bg-white/[0.06]"
                  }`}
                >
                  {i < stepIndex ? "✓" : s.num}
                </span>
                {s.label}
              </button>
              {i < steps.length - 1 && <div className="h-px w-8 bg-zinc-300 dark:bg-white/[0.12]" />}
            </li>
          ))}
        </ol>

        {/* Step 1: Draft */}
        {currentStep === "draft" && (
          <div className="space-y-6">
            <div className={`${ui.card} overflow-hidden`}>
              <div className={panelHead}>
                <span className={`text-[14px] font-medium ${ui.strong}`}>Proposed Policy YAML</span>
              </div>
              <textarea
                value={policyYaml}
                onChange={(e) => setPolicyYaml(e.target.value)}
                className={`${textarea} h-72`}
                spellCheck={false}
              />
            </div>

            <div className={`${ui.card} overflow-hidden`}>
              <div className={panelHead}>
                <span className={`text-[14px] font-medium ${ui.strong}`}>Historical Traces (JSON)</span>
              </div>
              <textarea
                value={tracesJson}
                onChange={(e) => setTracesJson(e.target.value)}
                className={`${textarea} h-52`}
                spellCheck={false}
              />
            </div>

            <button type="button" onClick={() => setCurrentStep("simulate")} className={ui.btnPrimary}>
              Next: Run Simulation →
            </button>
          </div>
        )}

        {/* Step 2: Simulate */}
        {currentStep === "simulate" && (
          <div className="space-y-6">
            <div className={`${ui.card} p-6 sm:p-7`}>
              <h3 className={ui.h3}>Ready to Simulate</h3>
              <p className={`mt-2 ${ui.body}`}>
                The proposed policy will be replayed against{" "}
                <strong className={ui.strong}>
                  {(() => {
                    try {
                      return JSON.parse(tracesJson).length;
                    } catch {
                      return "?";
                    }
                  })()}
                </strong>{" "}
                historical traces to compute decision deltas.
              </p>
              <p className="mt-1 text-[14px] text-zinc-500">No changes will be applied — this is a dry run.</p>
            </div>

            {error && (
              <div
                className="rounded-xl border p-4 text-[14px]"
                style={{ ...tint(DECISION_COLOR.deny), color: DECISION_COLOR.deny }}
              >
                {error}
              </div>
            )}

            <div className="flex flex-wrap gap-3">
              <button type="button" onClick={() => setCurrentStep("draft")} className={ui.btnSecondary}>
                ← Back
              </button>
              <button
                type="button"
                onClick={runSimulation}
                disabled={loading}
                className={`${ui.btnPrimary} disabled:cursor-not-allowed`}
              >
                {loading ? (
                  <>
                    <svg
                      className="h-4 w-4 animate-spin motion-reduce:animate-none"
                      viewBox="0 0 24 24"
                      fill="none"
                      stroke="currentColor"
                      strokeWidth="2"
                      aria-hidden
                    >
                      <circle cx="12" cy="12" r="10" opacity="0.25" />
                      <path d="M4 12a8 8 0 018-8" opacity="0.75" />
                    </svg>
                    Running…
                  </>
                ) : (
                  "Run Simulation"
                )}
              </button>
            </div>
          </div>
        )}

        {/* Step 3: Blast Radius Review */}
        {currentStep === "review" && result && (
          <div className="space-y-6">
            {/* Summary Cards */}
            <div className="grid grid-cols-2 gap-4 md:grid-cols-4">
              <SummaryCard label="Total Traces" value={result.summary.total} />
              <SummaryCard
                label="Changed"
                value={result.summary.changed}
                color={result.summary.changed > 0 ? "amber" : "green"}
              />
              <SummaryCard
                label="Allow → Deny"
                value={result.summary.allow_to_deny}
                color={result.summary.allow_to_deny > 0 ? "red" : "green"}
              />
              <SummaryCard
                label="Allow → Review"
                value={result.summary.allow_to_review}
                color={result.summary.allow_to_review > 0 ? "amber" : "green"}
              />
            </div>

            {/* Blast Radius Indicator */}
            <div className="rounded-2xl border p-6" style={tint(blastColor)}>
              <h3 className="text-[18px] font-semibold tracking-tight" style={{ color: blastColor }}>
                {result.summary.changed === 0
                  ? "No Impact — Safe to Apply"
                  : result.summary.allow_to_deny > 0
                    ? `Breaking Change — ${result.summary.allow_to_deny} action(s) would be newly denied`
                    : `Moderate Impact — ${result.summary.changed} decision(s) changed`}
              </h3>
              <p className={`mt-1 ${ui.body}`}>
                {result.summary.unchanged} of {result.summary.total} traces unchanged.
              </p>
            </div>

            {/* Per-trace Delta Table */}
            {result.items.filter((i) => i.changed).length > 0 && (
              <div className={`${ui.card} overflow-hidden`}>
                <div className={panelHead}>
                  <span className={`text-[14px] font-medium ${ui.strong}`}>Changed Decisions</span>
                </div>
                <div className="overflow-x-auto">
                  <table className="w-full text-[14px]">
                    <thead>
                      <tr className={`border-b text-left text-[12px] text-zinc-500 ${ui.border}`}>
                        <th className="px-5 py-2.5 font-medium">Trace</th>
                        <th className="px-5 py-2.5 font-medium">Kind</th>
                        <th className="px-5 py-2.5 font-medium">Before</th>
                        <th className="px-5 py-2.5 font-medium">After</th>
                      </tr>
                    </thead>
                    <tbody>
                      {result.items
                        .filter((i) => i.changed)
                        .map((item) => (
                          <tr key={item.id} className={`border-b last:border-b-0 ${ui.border}`}>
                            <td className={`px-5 py-3 font-mono text-[13px] ${ui.strong}`}>{item.id}</td>
                            <td className={`px-5 py-3 ${ui.muted}`}>{item.kind}</td>
                            <td className="px-5 py-3">
                              <OutcomeBadge outcome={item.before.outcome} />
                            </td>
                            <td className="px-5 py-3">
                              <OutcomeBadge outcome={item.after.outcome} />
                            </td>
                          </tr>
                        ))}
                    </tbody>
                  </table>
                </div>
              </div>
            )}

            <div className="flex flex-wrap gap-3">
              <button type="button" onClick={() => setCurrentStep("draft")} className={ui.btnSecondary}>
                ← Edit Policy
              </button>
              <button type="button" onClick={handleApply} className={ui.btnPrimary}>
                Apply Policy →
              </button>
            </div>
          </div>
        )}

        {/* Step 4: Apply */}
        {currentStep === "apply" && (
          <div className="space-y-6">
            <div className={`${ui.card} p-8 text-center sm:p-10`}>
              <div
                className="mx-auto mb-5 flex h-14 w-14 items-center justify-center rounded-full border text-[24px]"
                style={{ ...tint(DECISION_COLOR.allow), color: DECISION_COLOR.allow }}
              >
                ✓
              </div>
              <h3 className={`text-[22px] font-semibold tracking-[-0.02em] ${ui.strong}`}>
                {applied ? "Policy Applied Successfully" : "Ready to Apply"}
              </h3>
              <p className={`mx-auto mt-2 max-w-md ${ui.body}`}>
                {applied
                  ? "The policy has been deployed. Connected engine instances will pick it up on their next sync cycle."
                  : "Push the proposed policy to the control plane. Engine sidecars will sync automatically."}
              </p>
            </div>
            <div className="flex flex-wrap justify-center gap-3">
              <Link href="/policies" className={ui.btnPrimary}>
                View Policies
              </Link>
              <button
                type="button"
                onClick={() => {
                  setCurrentStep("draft");
                  setResult(null);
                  setApplied(false);
                  setError(null);
                }}
                className={ui.btnSecondary}
              >
                Start New Change
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}

function SummaryCard({
  label,
  value,
  color = "zinc",
}: {
  label: string;
  value: number;
  color?: "green" | "red" | "amber" | "zinc";
}) {
  const colors: Record<string, string | undefined> = {
    green: DECISION_COLOR.allow,
    red: DECISION_COLOR.deny,
    amber: DECISION_COLOR.human_review,
    zinc: undefined,
  };
  return (
    <div className={`${ui.card} p-5`}>
      <div className="text-[13px] text-zinc-500">{label}</div>
      <div
        className="mt-1 text-[28px] font-semibold tracking-tight text-zinc-950 dark:text-white"
        style={colors[color] ? { color: colors[color] } : undefined}
      >
        {value}
      </div>
    </div>
  );
}

function OutcomeBadge({ outcome }: { outcome: string }) {
  const styles: Record<string, string> = {
    allow: DECISION_COLOR.allow,
    deny: DECISION_COLOR.deny,
    review: DECISION_COLOR.human_review,
  };
  const c = styles[outcome];
  return (
    <span
      className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 font-mono text-[12px] ${
        c ? "" : "border-zinc-200 text-zinc-600 dark:border-white/[0.1] dark:text-zinc-400"
      }`}
      style={c ? { color: c, borderColor: `${c}4D`, backgroundColor: `${c}14` } : undefined}
    >
      {outcome}
    </span>
  );
}
