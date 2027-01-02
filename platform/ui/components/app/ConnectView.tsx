"use client";

import Link from "next/link";
import { useEffect, useRef, useState } from "react";
import { ArrowRight, Check } from "lucide-react";
import { Badge } from "@/components/Badge";
import { CodeBlock, linkCls, Page, PageHeader, Panel, Segmented, useApi } from "@/components/app/kit";
import { useReviewQueue } from "@/components/app/review-queue";
import type { DashboardEvent } from "@/lib/activity";
import { classifyDecision, KIND_INFO } from "@/lib/decision-explain";
import { DECISION_COLOR, ui } from "@/lib/ui";
import { cn } from "@/lib/utils";

type Way = "typescript" | "python" | "http" | "mcp" | "coding";
const WAYS = [
  { value: "typescript", label: "TypeScript" },
  { value: "python", label: "Python" },
  { value: "http", label: "HTTP" },
  { value: "mcp", label: "MCP" },
  { value: "coding", label: "Claude Code and Codex" },
] as const;

const TS = `import OpenAI from "openai";
import { LeluClient } from "lelu-agent-auth";

const lelu = new LeluClient({
  baseUrl: "https://lelu-ai.com",
  apiKey: process.env.LELU_API_KEY,
});

// Ask your model with logprobs on: Lelu reads its confidence from them.
const completion = await new OpenAI().chat.completions.create({
  model: "gpt-4o-mini",
  messages: [{ role: "user", content: "Look up invoice INV-1042" }],
  logprobs: true,
});
const signal = LeluClient.signalFrom.openai(completion);

const decision = await lelu.authorize({
  tool: "read_invoice",
  actor: "billing-agent",
  args: { invoice: "INV-1042" },
  context: signal ? { signal } : {},
});

if (decision.decision === "allow") {
  // run the tool
} else {
  console.log(decision.decision, decision.reason);
}`;

const PY = `import os
from openai import OpenAI
from lelu import AgentContext, LeluClient, lelu

auth = lelu(
    base_url="https://lelu-ai.com",
    api_key=os.environ["LELU_API_KEY"],
    actor="billing-agent",
)

# Ask your model with logprobs on: Lelu reads its confidence from them.
resp = OpenAI().chat.completions.create(
    model="gpt-4o-mini",
    messages=[{"role": "user", "content": "Look up invoice INV-1042"}],
    logprobs=True,
)
signal = LeluClient.signal_from.openai(resp)

result = await auth.authorize(
    tool="read_invoice",
    context=AgentContext(confidence_signal=signal) if signal else None,
)

if result.decision == "allow":
    ...  # run the tool`;

const CURL = `curl -X POST https://lelu-ai.com/v1/agent/authorize \\
  -H "Authorization: Bearer $LELU_API_KEY" \\
  -H "Content-Type: application/json" \\
  -d '{
    "actor": "billing-agent",
    "action": "read_invoice",
    "args": { "invoice": "INV-1042" },
    "confidence_signal": {
      "provider": "openai",
      "token_logprobs": [-0.01, -0.02, -0.01]
    }
  }'`;

const MCP_PROXY = `claude mcp add filesystem -- npx -y lelu-mcp proxy --server-name filesystem \\
  --preset coding-agent -- npx -y @modelcontextprotocol/server-filesystem "$PWD"`;

const MCP_JSON = `{
  "mcpServers": {
    "filesystem": {
      "command": "npx",
      "args": ["-y", "lelu-mcp", "proxy", "--server-name", "filesystem", "--",
               "npx", "-y", "@modelcontextprotocol/server-filesystem", "/path/to/project"]
    }
  }
}`;

function Step({ n, title, done, children }: { n: number; title: string; done?: boolean; children: React.ReactNode }) {
  return (
    <li className="grid grid-cols-[24px_minmax(0,1fr)] gap-x-3.5 gap-y-3">
      <span className={cn("flex h-6 w-6 items-center justify-center rounded-full border text-[12px]", done ? "border-transparent bg-[#30A46C] text-white" : "border-zinc-300 text-zinc-500 dark:border-white/[0.16]")}>
        {done ? <Check className="h-3.5 w-3.5" aria-label="Done" /> : n}
      </span>
      <h2 className="pt-0.5 text-[15px] font-semibold text-zinc-950 dark:text-white">{title}</h2>
      <div className="col-start-2 min-w-0 space-y-3 text-[14px] leading-relaxed text-zinc-600 dark:text-zinc-400">{children}</div>
    </li>
  );
}

/** Watches for calls made after this page was opened and shows the first one. */
function CallListener() {
  const { data, error } = useApi<{ events: DashboardEvent[] }>("/api/dashboard/events?calls=1&limit=1", 3_000);
  const newest = data?.events[0] ?? null;
  const start = useRef<string | null | undefined>(undefined);
  const [arrived, setArrived] = useState<DashboardEvent | null>(null);
  useEffect(() => {
    if (!data) return;
    if (start.current === undefined) start.current = newest?.id ?? null;
    else if (newest && newest.id !== start.current) setArrived(newest);
  }, [data, newest]);

  if (!arrived) {
    return (
      <div role="status" className={cn(ui.inset, "flex items-center gap-3 px-4 py-3.5 text-[13.5px]")}>
        <span className="relative flex h-2 w-2">
          <span className="absolute h-full w-full animate-ping rounded-full opacity-60 motion-reduce:hidden" style={{ background: error ? DECISION_COLOR.human_review : DECISION_COLOR.allow }} />
          <span className="h-2 w-2 rounded-full" style={{ background: error ? DECISION_COLOR.human_review : DECISION_COLOR.allow }} />
        </span>
        {error ? "Can't check for calls right now. Trying again." : "Waiting for your next call. Run your code and it will show up here."}
      </div>
    );
  }
  const info = KIND_INFO[classifyDecision(arrived.decision, arrived.reason)];
  return (
    <div role="status" className={cn(ui.inset, "px-4 py-3.5 animate-in fade-in-0 motion-reduce:animate-none")}>
      <p className="flex flex-wrap items-center gap-2.5 text-[14px] text-zinc-950 dark:text-white"><Badge decision={arrived.decision} /> <span className="font-mono text-[13px]">{arrived.action}</span> from {arrived.actor}</p>
      <p className="mt-2 text-[13.5px]">You&apos;re connected. {info.what}{arrived.decision !== "allowed" && ` ${info.next}`}</p>
      <Link href={`/traces/${encodeURIComponent(arrived.traceId)}`} className={cn(linkCls, "mt-2 inline-flex items-center gap-1")}>Open trace <ArrowRight className="h-3 w-3" /></Link>
    </div>
  );
}

export function ConnectView() {
  const [way, setWay] = useState<Way>("typescript");
  const queue = useReviewQueue();
  const keys = useApi<{ keys: { revoked: boolean; expiresAt: string | null }[] }>("/api/dashboard/keys");
  const hasKey = !!keys.data?.keys.some((k) => !k.revoked && (!k.expiresAt || new Date(k.expiresAt).getTime() > Date.now()));
  const code = way === "typescript" ? { title: "agent.ts", code: TS } : way === "python" ? { title: "agent.py", code: PY } : { title: "Terminal", code: CURL };

  return (
    <Page>
      <PageHeader title="Connect" sub="Put Lelu in front of your agent's tools. Ask before each call, and run the tool only on an allow.">
        <div className="no-scrollbar -mx-4 max-w-[100vw] overflow-x-auto px-4 sm:mx-0 sm:px-0"><Segmented label="How to connect" value={way} options={WAYS} onChange={setWay} /></div>
      </PageHeader>

      <div className="grid items-start gap-6 lg:grid-cols-3">
        <ol className="min-w-0 space-y-9 lg:col-span-2">
          {way === "coding" ? (
            <>
              <Step n={1} title="Install the hook">
                <p>It runs before every tool call, outside the model, on Linux and macOS. Setup shows its changes and asks first.</p>
                <CodeBlock title="Terminal" code="npx -y lelu-mcp setup" />
              </Step>
              <Step n={2} title="Turn blocking on when you're ready">
                <p>It starts in shadow mode, which records what it would have stopped and blocks nothing. Setup tells you how to turn blocking on.</p>
                <Link href="/docs/integrations/claude-code-plugin" className={cn(linkCls, "inline-flex items-center gap-1")}>What the hook checks <ArrowRight className="h-3 w-3" /></Link>
              </Step>
            </>
          ) : way === "mcp" ? (
            <>
              <Step n={1} title="Put the proxy in front of an MCP server">
                <p>Your MCP client starts Lelu, and Lelu starts the server. Every tool call is checked before the server sees it. This example wraps the filesystem server.</p>
                <CodeBlock title="Claude Code" code={MCP_PROXY} />
                <CodeBlock title=".cursor/mcp.json or claude_desktop_config.json" code={MCP_JSON} />
              </Step>
              <Step n={2} title="Edit what it allows">
                <p>The proxy runs an engine on your machine and reads its policy from <code className="font-mono text-[13px]">~/.lelu</code>. It handles human review too: a held call waits until someone approves it.</p>
                <Link href="/docs/integrations/mcp#proxy" className={cn(linkCls, "inline-flex items-center gap-1")}>All proxy options <ArrowRight className="h-3 w-3" /></Link>
              </Step>
            </>
          ) : (
            <>
              <Step n={1} title="Get an API key" done={hasKey}>
                {hasKey ? (
                  <p>You have an active key. Set it as <code className="font-mono text-[13px]">LELU_API_KEY</code> where your agent runs. Lost it? <Link href="/api-key?new=1" className="underline underline-offset-4">Create another</Link>.</p>
                ) : (
                  <><p>Your agent signs in with it. The key is shown once, so have your secret store ready.</p><Link href="/api-key?new=1" className={cn(ui.btnPrimary, "h-9 text-[13px]")}>Create an API key</Link></>
                )}
              </Step>
              {way !== "http" && <Step n={2} title="Install the SDK"><CodeBlock title="Terminal" code={way === "typescript" ? "npm install lelu-agent-auth openai" : "pip install lelu-agent-auth-sdk openai"} /></Step>}
              <Step n={way === "http" ? 2 : 3} title="Ask before the tool runs">
                <p>Send the model&apos;s confidence signal with the call. The hosted engine denies calls without one. Claude has no logprobs, so send a <Link href="/docs/confidence#consistency" className="underline underline-offset-4">consistency signal</Link> instead.</p>
                <CodeBlock title={code.title} code={code.code} />
              </Step>
              <Step n={way === "http" ? 3 : 4} title="Check that it works"><CallListener /></Step>
            </>
          )}
        </ol>

        <Panel title={way === "mcp" || way === "coding" ? "Runs on your machine" : "What comes back"}>
          {way === "coding" ? (
            <p className="text-[13.5px] leading-relaxed text-zinc-600 dark:text-zinc-400">The hook decides on your machine with its own rules, so its calls don&apos;t appear in this dashboard. No account or API key is needed.</p>
          ) : way === "mcp" ? (
            <p className="text-[13.5px] leading-relaxed text-zinc-600 dark:text-zinc-400">MCP calls are decided and logged by the local engine, so they don&apos;t appear in this dashboard and don&apos;t use your monthly calls. No account or API key is needed.</p>
          ) : (
            <dl className="space-y-4 text-[13.5px] leading-relaxed text-zinc-600 dark:text-zinc-400">
              {([["allow", "Run the tool."], ["deny", "Don't run it. The reason says why."], ["human_review", queue?.enabled ? "Wait. It runs only after you approve it on the Reviews page." : "Don't run it. There is no review queue here, so treat it as a no."], ["compute", "Run the safe tool in the response instead. In code, this decision is \"compute\"."]] as const).map(([d, text]) => (
                <div key={d}><dt><Badge decision={d} /></dt><dd className="mt-1.5">{text}</dd></div>
              ))}
            </dl>
          )}
        </Panel>
      </div>
    </Page>
  );
}
