import { DECISION_COLOR, decisionName } from "@/lib/ui";

/* Decision pill for the product pages. The app stores decisions as
   "allowed" / "denied" / "human_review" / "compute"; the design system
   names them allow / deny / human_review / redirect. Same look as the
   homepage DecisionPill, but safe to render from server components. */

type DecisionKey = keyof typeof DECISION_COLOR;

const ALIASES: Record<string, DecisionKey> = {
  allow: "allow",
  allowed: "allow",
  deny: "deny",
  denied: "deny",
  human_review: "human_review",
  review: "human_review",
  compute: "compute",
};

export function toDecision(decision: string): DecisionKey | null {
  return ALIASES[decision] ?? null;
}

export function Badge({ decision, size = "sm" }: { decision: string; size?: "sm" | "md" }) {
  const key = toDecision(decision);
  const pad = size === "sm" ? "px-2 py-0.5 text-[11px]" : "px-2.5 py-1 text-[12px]";
  if (!key) {
    return (
      <span
        className={`inline-flex items-center gap-1.5 rounded-full border border-zinc-200 font-mono font-medium text-zinc-600 dark:border-white/[0.1] dark:text-zinc-400 ${pad}`}
      >
        <span className="h-1.5 w-1.5 rounded-full bg-zinc-400 dark:bg-zinc-500" />
        {decision}
      </span>
    );
  }
  const color = DECISION_COLOR[key];
  return (
    <span
      className={`inline-flex items-center gap-1.5 whitespace-nowrap rounded-full font-mono font-medium ${pad}`}
      style={{ color, background: `${color}1A`, boxShadow: `inset 0 0 0 1px ${color}33` }}
    >
      <span className="h-1.5 w-1.5 rounded-full" style={{ background: color }} />
      {decisionName(key)}
    </span>
  );
}
