"use client";

import { type KeyboardEvent, type ReactNode, useRef, useState } from "react";
import { CopyIcon, useCopy } from "@/components/home/Copy";
import { DECISION_COLOR } from "@/lib/ui";

const TABS: { name: string; code: string }[] = [
  {
    name: "TypeScript",
    code: `import { lelu } from "lelu-agent-auth";

// Finds the engine \`npx lelu-mcp start\` is running.
const auth = lelu();

const decision = await auth.authorize({
  tool: "refund:process",
  actor: "billing-agent",
  context: { confidence: 0.85 },
});

if (decision.allowed) {
  // proceed
} else if (decision.decision === "human_review") {
  // queued for human approval
}`,
  },
  {
    name: "Python",
    code: `from lelu import lelu

# Finds the engine \`npx lelu-mcp start\` is running.
auth = lelu(actor="billing-agent")

result = await auth.authorize(
    tool="refund:process",
    context={"confidence": 0.85},
)

if result.decision == "allow":
    ...  # proceed
elif result.decision == "human_review":
    ...  # queued for human approval`,
  },
  {
    name: "curl",
    code: `curl -X POST localhost:8082/v1/agent/authorize \\
  -H "Authorization: Bearer $LELU_API_KEY" \\
  -H "Content-Type: application/json" \\
  -d '{
    "actor": "billing-agent",
    "action": "refund:process",
    "confidence": 0.85
  }'`,
  },
];

/* Comments fade, strings stand out, and a decision keeps its colour. */
const TOKEN = /((?:^|(?<=\s))(?:\/\/|#).*$)|("[^"\n]*")|\b(import|from|const|await|if|else|elif)\b/gm;

function highlight(code: string) {
  const out: ReactNode[] = [];
  let last = 0;
  for (const m of code.matchAll(TOKEN)) {
    out.push(code.slice(last, m.index));
    const [text, comment, string] = m;
    const decision = string ? DECISION_COLOR[string.slice(1, -1) as keyof typeof DECISION_COLOR] : undefined;
    out.push(
      <span
        key={m.index}
        className={
          comment
            ? "text-zinc-500"
            : string
              ? decision
                ? "font-semibold"
                : "text-zinc-950 dark:text-white"
              : "text-zinc-500 dark:text-zinc-400"
        }
        style={decision ? { textDecoration: "underline", textDecorationColor: decision, textUnderlineOffset: 4 } : undefined}
      >
        {text}
      </span>,
    );
    last = m.index + text.length;
  }
  out.push(code.slice(last));
  return out;
}

export default function CodeTabs() {
  const [active, setActive] = useState(0);
  const { copied, copy } = useCopy();
  const tabs = useRef<(HTMLButtonElement | null)[]>([]);

  function onKeyDown(e: KeyboardEvent) {
    const step = e.key === "ArrowRight" ? 1 : e.key === "ArrowLeft" ? -1 : 0;
    if (!step) return;
    e.preventDefault();
    const next = (active + step + TABS.length) % TABS.length;
    setActive(next);
    tabs.current[next]?.focus();
  }

  return (
    <div className="min-w-0 overflow-hidden rounded-2xl border border-zinc-200 bg-white dark:border-white/[0.08] dark:bg-[#0E0F14]">
      <div className="flex items-center justify-between gap-2 border-b border-zinc-200 px-3 dark:border-white/[0.06]">
        <div className="no-scrollbar flex min-w-0 overflow-x-auto" role="tablist" aria-label="Code examples" onKeyDown={onKeyDown}>
          {TABS.map((t, i) => (
            <button
              key={t.name}
              ref={(el) => {
                tabs.current[i] = el;
              }}
              type="button"
              role="tab"
              id={`code-tab-${i}`}
              aria-controls="code-panel"
              aria-selected={active === i}
              tabIndex={active === i ? 0 : -1}
              onClick={() => setActive(i)}
              className={`relative whitespace-nowrap px-3 py-3.5 text-[13.5px] transition-colors ${
                active === i
                  ? "font-medium text-zinc-950 dark:text-white"
                  : "text-zinc-500 hover:text-zinc-950 dark:text-zinc-400 dark:hover:text-white"
              }`}
            >
              {t.name}
              {active === i && <span className="absolute inset-x-3 bottom-0 h-0.5 bg-zinc-950 dark:bg-white" />}
            </button>
          ))}
        </div>
        <button
          type="button"
          onClick={() => copy(TABS[active].code)}
          aria-label={copied ? "Copied" : "Copy code"}
          className="flex h-9 w-9 shrink-0 items-center justify-center rounded-md text-zinc-500 transition hover:bg-zinc-100 hover:text-zinc-950 dark:text-zinc-400 dark:hover:bg-white/[0.08] dark:hover:text-white"
        >
          <CopyIcon done={copied} />
        </button>
      </div>
      <pre
        id="code-panel"
        role="tabpanel"
        aria-labelledby={`code-tab-${active}`}
        tabIndex={0}
        className="min-h-[400px] overflow-x-auto p-6 font-mono text-[13px] leading-[1.75] text-zinc-700 dark:text-zinc-300"
      >
        {highlight(TABS[active].code)}
      </pre>
    </div>
  );
}
