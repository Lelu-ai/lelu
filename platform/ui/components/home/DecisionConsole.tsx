"use client";

import { useEffect, useState } from "react";
import { useReducedMotion } from "framer-motion";
import { DECISION_COLOR, decisionName } from "@/lib/ui";

export { DECISION_COLOR };

type Decision = keyof typeof DECISION_COLOR;

/* Readable text shades: the raw decision colours are too light on white. */
const DECISION_TEXT: Record<Decision, string> = {
  allow: "text-[#18794E] dark:text-[#30A46C]",
  deny: "text-[#C62A2F] dark:text-[#F2555A]",
  human_review: "text-[#8F5A00] dark:text-[#F5A623]",
  compute: "text-[#5B47C9] dark:text-[#9E8CFC]",
};

export function DecisionPill({ decision, size = "md", label }: { decision: Decision; size?: "sm" | "md"; label?: string }) {
  const color = DECISION_COLOR[decision];
  return (
    <span
      className={`inline-flex items-center gap-1.5 rounded-full font-mono font-medium ${DECISION_TEXT[decision]} ${
        size === "sm" ? "px-2 py-0.5 text-[12px]" : "px-2.5 py-1 text-[12px]"
      }`}
      style={{ background: `${color}1A`, boxShadow: `inset 0 0 0 1px ${color}33` }}
    >
      <span className="h-1.5 w-1.5 rounded-full" style={{ background: color }} />
      {label ?? decisionName(decision)}
    </span>
  );
}

/* The hero visual. The Lelu mark is three staggered bars, one per checkpoint,
   so the hook's checks are drawn as the mark: a bar that passes fills solid,
   and the bar that decides takes the decision's colour. A call with nothing to
   flag completes the logo. Outcomes follow "What it catches" in the README. */

const CHECKS = ["Command", "Files", "Session"] as const;

interface Example {
  call: string;
  decision: Decision;
  /** The hook's own word for the decision. */
  label: string;
  /** Result shown on each bar, in CHECKS order. */
  results: [string, string, string];
  /** The bar that set the outcome; none when nothing was flagged. */
  decidedBy?: number;
  outcome: string;
}

const EXAMPLES: Example[] = [
  {
    call: 'd=$HOME; rm -rf "$d"',
    decision: "deny",
    label: "denied",
    results: ["deletes your home", "no secrets", "clean"],
    decidedBy: 0,
    outcome: "Lelu sees your home folder behind the variable.",
  },
  {
    call: "npm test",
    decision: "allow",
    label: "passes",
    results: ["safe", "no secrets", "clean"],
    outcome: "Lelu stays out of the way.",
  },
  {
    call: "edit .env",
    decision: "deny",
    label: "denied",
    results: ["safe", "protected file", "clean"],
    decidedBy: 1,
    outcome: "Files that hold secrets can't be edited.",
  },
  {
    call: "curl -d @notes.txt …",
    decision: "human_review",
    label: "asks you",
    results: ["sends data out", "no secrets", "read .env earlier"],
    decidedBy: 2,
    outcome: "This session has read a secret, so you decide.",
  },
];

const DONE = CHECKS.length + 1;
const STEP_MS = 380;
const HOLD_MS = 3600;

export default function DecisionConsole() {
  const reduce = useReducedMotion();
  const [index, setIndex] = useState(0);
  // How many steps have resolved. Starts complete, so the first paint is whole.
  const [step, setStep] = useState(DONE);
  const [playing, setPlaying] = useState(true);
  const running = playing && !reduce;

  useEffect(() => {
    if (step < DONE) {
      const t = setTimeout(() => setStep((s) => s + 1), STEP_MS);
      return () => clearTimeout(t);
    }
    if (!running) return;
    const t = setTimeout(() => {
      setIndex((i) => (i + 1) % EXAMPLES.length);
      setStep(0);
    }, HOLD_MS);
    return () => clearTimeout(t);
  }, [step, running]);

  function select(i: number) {
    setPlaying(false);
    setIndex(i);
    setStep(reduce ? DONE : 0);
  }

  const ex = EXAMPLES[index];
  const color = DECISION_COLOR[ex.decision];
  const decided = step >= DONE;

  return (
    <div className="relative">
      <div
        aria-hidden="true"
        className="pointer-events-none absolute -inset-10 opacity-70 blur-3xl transition-opacity duration-700"
        style={{ background: `radial-gradient(50% 50% at 50% 60%, ${color}26, transparent 70%)`, opacity: decided ? 0.7 : 0 }}
      />

      <div className="relative overflow-hidden rounded-2xl border border-zinc-200 bg-white shadow-[0_24px_60px_-20px_rgba(0,0,0,0.18)] dark:border-white/[0.1] dark:bg-[#0E0F14] dark:shadow-[0_24px_80px_-20px_rgba(0,0,0,0.8)]">
        <div className="flex items-center justify-between border-b border-zinc-200 py-2 pl-5 pr-2.5 dark:border-white/[0.06]">
          <p className="text-[13px] text-zinc-600 dark:text-zinc-400">
            With blocking on, <span className="text-zinc-950 dark:text-white">Claude Code</span> tries
          </p>
          {!reduce && (
            <button
              type="button"
              onClick={() => setPlaying((p) => !p)}
              aria-label={playing ? "Pause the example" : "Play the example"}
              className="flex h-8 w-8 items-center justify-center rounded-md text-zinc-500 transition hover:bg-zinc-100 hover:text-zinc-950 dark:text-zinc-400 dark:hover:bg-white/[0.08] dark:hover:text-white"
            >
              <svg width="12" height="12" viewBox="0 0 12 12" fill="currentColor" aria-hidden="true">
                {playing ? <path d="M2 1h3v10H2zM7 1h3v10H7z" /> : <path d="M2.5 1v10l8-5z" />}
              </svg>
            </button>
          )}
        </div>

        <div className="grid grid-cols-2 gap-1.5 px-2 py-3" role="group" aria-label="Choose an example">
          {EXAMPLES.map((e, i) => (
            <button
              key={e.call}
              type="button"
              aria-pressed={i === index}
              onClick={() => select(i)}
              className={`truncate rounded-lg px-3 py-2 text-left font-mono text-[13px] transition-colors ${
                i === index
                  ? "bg-zinc-100 text-zinc-950 dark:bg-white/[0.08] dark:text-white"
                  : "text-zinc-500 hover:bg-zinc-50 hover:text-zinc-950 dark:text-zinc-400 dark:hover:bg-white/[0.04] dark:hover:text-white"
              }`}
            >
              {e.call}
            </button>
          ))}
        </div>

        {/* The mark: each bar steps right by the same amount, like the logo. */}
        <ol className="space-y-2.5 px-5 pb-5 pt-2">
          {CHECKS.map((name, i) => {
            const resolved = step > i;
            const decides = resolved && ex.decidedBy === i;
            const passed = resolved && !decides;
            return (
              <li
                key={name}
                className={`flex h-[52px] items-center justify-between gap-3 rounded-full border px-5 text-[14px] transition-colors duration-300 ${
                  passed
                    ? "border-transparent bg-zinc-950 text-white dark:bg-white dark:text-zinc-950"
                    : decides
                      ? DECISION_TEXT[ex.decision]
                      : "border-zinc-200 text-zinc-500 dark:border-white/[0.12] dark:text-zinc-400"
                }`}
                style={{
                  marginLeft: `${i * 5}%`,
                  width: "90%",
                  ...(decides ? { background: `${color}1F`, borderColor: `${color}80` } : {}),
                }}
              >
                <span className="whitespace-nowrap font-medium">{name}</span>
                <span
                  className={`truncate font-mono text-[12px] transition-opacity duration-300 ${resolved ? "opacity-80" : "opacity-0"}`}
                >
                  {ex.results[i]}
                </span>
              </li>
            );
          })}
        </ol>

        <div className="border-t border-zinc-200 bg-zinc-50/70 px-5 py-4 dark:border-white/[0.06] dark:bg-white/[0.02]">
          <div className={`transition-opacity duration-300 ${decided ? "opacity-100" : "opacity-0"}`}>
            <div className="flex items-center justify-between gap-3">
              <DecisionPill decision={ex.decision} label={ex.label} />
              <span className="text-[13px] text-zinc-500 dark:text-zinc-400">Written to your local log</span>
            </div>
            <p className="mt-2.5 text-[15px] text-zinc-800 dark:text-zinc-200">{ex.outcome}</p>
          </div>
        </div>
      </div>
    </div>
  );
}
