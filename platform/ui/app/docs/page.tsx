"use client";

import { useState } from "react";

function CopyIcon() {
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      <rect x="9" y="9" width="13" height="13" rx="2" />
      <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
    </svg>
  );
}

function CodeBlock({
  tabs,
  code,
}: {
  tabs: string[];
  code: Record<string, string>;
}) {
  const [active, setActive] = useState(tabs[0]);
  const [copied, setCopied] = useState(false);

  const copy = async () => {
    await navigator.clipboard.writeText(code[active]);
    setCopied(true);
    setTimeout(() => setCopied(false), 1400);
  };

  return (
    <div className="rounded-lg overflow-hidden border border-zinc-200 dark:border-white/[0.08] mb-8 text-sm">
      {/* Tab strip */}
      <div className="flex items-center gap-1 px-3 py-2 bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08]">
        {tabs.map((tab) => (
          <button
            key={tab}
            onClick={() => setActive(tab)}
            className={[
              "px-2.5 py-1 text-[12px] font-medium rounded transition-colors",
              active === tab
                ? "bg-white dark:bg-[#0A0B10] text-zinc-950 dark:text-white border border-zinc-200 dark:border-white/[0.08]"
                : "text-zinc-500 hover:text-zinc-950 dark:hover:text-white",
            ].join(" ")}
          >
            {tab}
          </button>
        ))}
      </div>
      {/* Code area */}
      <div className="relative bg-zinc-100 dark:bg-[#0A0B10] p-4">
        <pre className="font-mono text-[13px] text-zinc-950 dark:text-zinc-200 leading-relaxed overflow-x-auto">
          {code[active]}
        </pre>
        <button
          onClick={copy}
          className="absolute top-3 right-3 p-1.5 text-zinc-600 dark:text-zinc-400 hover:text-zinc-950 dark:hover:text-white transition-colors"
          aria-label="Copy code"
        >
          {copied ? (
            <svg
              width="14"
              height="14"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              strokeWidth="2.5"
              strokeLinecap="round"
              strokeLinejoin="round"
              className="text-emerald-500"
            >
              <polyline points="20 6 9 17 4 12" />
            </svg>
          ) : (
            <CopyIcon />
          )}
        </button>
      </div>
    </div>
  );
}

function Callout({
  type = "info",
  children,
}: {
  type?: "info" | "warning" | "tip";
  children: React.ReactNode;
}) {
  const styles = {
    info: {
      bg: "bg-[#EFF6FF] dark:bg-blue-900/10",
      border: "border-l-[3px] border-[#3B82F6]",
      icon: (
        <svg
          width="16"
          height="16"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
          className="text-[#3B82F6] shrink-0 mt-0.5"
        >
          <circle cx="12" cy="12" r="10" />
          <line x1="12" y1="16" x2="12" y2="12" />
          <line x1="12" y1="8" x2="12.01" y2="8" />
        </svg>
      ),
    },
    warning: {
      bg: "bg-amber-50 dark:bg-amber-900/10",
      border: "border-l-[3px] border-amber-400",
      icon: (
        <svg
          width="16"
          height="16"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
          className="text-amber-500 shrink-0 mt-0.5"
        >
          <path d="M10.29 3.86L1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0z" />
          <line x1="12" y1="9" x2="12" y2="13" />
          <line x1="12" y1="17" x2="12.01" y2="17" />
        </svg>
      ),
    },
    tip: {
      bg: "bg-emerald-50 dark:bg-emerald-900/10",
      border: "border-l-[3px] border-emerald-500",
      icon: (
        <svg
          width="16"
          height="16"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
          className="text-emerald-500 shrink-0 mt-0.5"
        >
          <path d="M22 11.08V12a10 10 0 1 1-5.93-9.14" />
          <polyline points="22 4 12 14.01 9 11.01" />
        </svg>
      ),
    },
  };

  const s = styles[type];
  return (
    <div className={`flex gap-3 p-4 rounded-md ${s.bg} ${s.border} mb-6`}>
      {s.icon}
      <div className="text-[14px] text-zinc-950 dark:text-white leading-relaxed">{children}</div>
    </div>
  );
}

function Step({
  n,
  title,
  children,
}: {
  n: number;
  title: string;
  children: React.ReactNode;
}) {
  return (
    <div className="flex gap-5 mb-10">
      <div className="flex-none w-8 h-8 rounded-full border border-zinc-200 dark:border-white/[0.08] flex items-center justify-center text-[13px] font-semibold text-zinc-950 dark:text-white shrink-0 mt-0.5">
        {n}
      </div>
      <div className="flex-1 min-w-0">
        <h3 className="text-[18px] font-semibold text-zinc-950 dark:text-white mb-2 tracking-tight">
          {title}
        </h3>
        <div className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65]">{children}</div>
      </div>
    </div>
  );
}

const CLI_TABS = ["Cursor", "VS Code", "Claude Code", "Open Code", "Manual"] as const;
type CliTab = (typeof CLI_TABS)[number];

const CLI_COMMANDS: Record<CliTab, string> = {
  // `add` prints a stdio config running the same command as the Claude Code
  // tab; --write adds it to the project's config file, keeping other servers.
  Cursor: `# Adds lelu to .cursor/mcp.json in this project (drop --write to only print it)
npx lelu-mcp add --cursor --write`,
  "VS Code": `# Adds lelu to .vscode/mcp.json in this project (drop --write to only print it)
npx lelu-mcp add --vscode --write`,
  "Claude Code": "claude mcp add lelu -- npx -y lelu-mcp start --transport stdio --preset coding-agent",
  "Open Code": `# Adds lelu to ./opencode.json (drop --write to only print it)
npx lelu-mcp add --open-code --write`,
  Manual: "npx lelu-mcp start --transport stdio",
};

const MANUAL_TABS = ["Claude Code", "JSON (stdio)", "JSON (HTTP)"] as const;
type ManualTab = (typeof MANUAL_TABS)[number];

const MANUAL_COMMANDS: Record<ManualTab, string> = {
  "Claude Code": "claude mcp add lelu -- npx -y lelu-mcp start --transport stdio --preset coding-agent",
  "JSON (stdio)": `{
  "mcpServers": {
    "lelu": {
      "command": "npx",
      "args": ["-y", "lelu-mcp", "start", "--transport", "stdio", "--preset", "coding-agent"]
    }
  }
}`,
  // The HTTP transport serves SSE and refuses requests without the token the
  // server was started with (MCP_AUTH_TOKEN). Docker Compose publishes it on 3003.
  "JSON (HTTP)": `{
  "mcpServers": {
    "lelu": {
      "url": "http://localhost:3003/sse",
      "headers": { "Authorization": "Bearer <MCP_AUTH_TOKEN>" }
    }
  }
}`,
};

export default function DocsPage() {
  const [copyMdDone, setCopyMdDone] = useState(false);

  const copyMarkdown = () => {
    navigator.clipboard.writeText(window.location.href);
    setCopyMdDone(true);
    setTimeout(() => setCopyMdDone(false), 1400);
  };

  return (
    <div className="w-full">
      {/* ── Title block ── */}
      <div className="mb-8">
        <span className="inline-block mb-2 text-[12px] font-medium uppercase tracking-[0.08em] text-zinc-600 dark:text-zinc-400 font-mono">
          Documentation
        </span>
        <div className="flex flex-col items-start gap-2 mb-3 sm:flex-row sm:justify-between sm:gap-4">
          <h1
            id="introduction"
            className="text-[28px] sm:text-[34px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white leading-tight"
          >
            Introduction
          </h1>
          <div className="flex items-center gap-4 shrink-0 sm:pt-2">
            <button
              onClick={copyMarkdown}
              className="flex items-center gap-1.5 text-[11px] font-semibold tracking-[0.06em] uppercase text-zinc-600 dark:text-zinc-400 hover:text-zinc-950 dark:hover:text-white transition-colors"
            >
              {copyMdDone ? "✓" : "📋"} COPY MD
            </button>
            <button className="flex items-center gap-1 text-[11px] font-semibold tracking-[0.06em] uppercase text-zinc-600 dark:text-zinc-400 hover:text-zinc-950 dark:hover:text-white transition-colors">
              OPEN IN
              <svg
                width="9"
                height="9"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                strokeWidth="3"
                strokeLinecap="round"
                strokeLinejoin="round"
              >
                <path d="M6 9l6 6 6-6" />
              </svg>
            </button>
          </div>
        </div>
        <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-relaxed">
          Learn how to configure Lelu in your project.
        </p>
      </div>

      <hr className="border-zinc-200 dark:border-white/[0.08] mb-10" />

      {/* ── What is Lelu ── */}
      <p className="text-[15px] text-zinc-950 dark:text-zinc-200 leading-[1.7] mb-6">
        Lelu is an authorization engine for AI agents. It combines policy (YAML rules or Rego),
        confidence-aware decisions, human approval bound to the exact call, and a signed audit log so
        teams can ship AI agents without giving up control.
      </p>

      <Callout type="tip">
        Free to start — no account needed. Run{" "}
        <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">
          npx -y lelu-mcp start
        </code>{" "}
        to get a policy-gated engine on your machine in one command — no account, no
        signup. Self-hosting is free and MIT licensed; the{" "}
        <a href="/pricing" className="underline hover:text-[#3B82F6] transition-colors">
          hosted cloud
        </a>{" "}
        has a free plan and paid plans.
      </Callout>

      {/* ── Features ── */}
      <h2
        id="features"
        className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white mb-4 mt-14"
      >
        Features
      </h2>
      <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-relaxed mb-6">
        Lelu includes the core building blocks needed to govern AI actions in production, with simple
        defaults for development and stronger controls for enterprise workloads.
      </p>

      <dl className="space-y-5 mb-14">
        {[
          {
            title: "Framework Agnostic",
            desc: "Works with any AI framework or model provider. Integrate with OpenAI, Anthropic, LangChain, or custom agents without changing your architecture.",
          },
          {
            title: "Confidence-Aware Policies",
            desc: "Policies can branch on a confidence signal, not just allow/deny. Low-confidence actions go to human review or are denied. Confidence only tightens a decision, never loosens it.",
          },
          {
            title: "Human-in-the-Loop",
            desc: "Queue risky or uncertain operations for human review. The agent pauses until a reviewer approves or denies, and the approval is bound to the exact call that was reviewed.",
          },
          {
            title: "Prompt-Injection Screen",
            desc: "An advisory screen for injected instructions in inputs and tool definitions. It matches a short list of English phrases, so treat it as a speed bump, not a defence.",
          },
          {
            title: "Observability & Tracing",
            desc: "OpenTelemetry integration with AI agent semantic conventions. Every authorization decision is a traced span with full context.",
          },
          {
            title: "Multi-Agent Policies",
            desc: "Give each agent its own policy, and say which agents may delegate to which. Delegated scope is not enforced on a sub-agent's calls yet.",
          },
        ].map((f) => (
          <div key={f.title} className="flex gap-3">
            <div className="w-1.5 h-1.5 rounded-full bg-zinc-950 dark:bg-white mt-[9px] shrink-0" />
            <div>
              <dt className="font-semibold text-[15px] text-zinc-950 dark:text-white mb-1">
                {f.title}
              </dt>
              <dd className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-relaxed">{f.desc}</dd>
            </div>
          </div>
        ))}
      </dl>

      {/* ── Why Lelu ── */}
      <h2
        id="why-lelu"
        className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white mb-4 mt-14"
      >
        Why Lelu?
      </h2>
      <p className="text-[15px] text-zinc-950 dark:text-zinc-200 leading-[1.7] mb-4">
        Traditional authorization systems — RBAC, ABAC — are binary: a user either has permission or
        they don't. But AI agents operate on probabilities. When an agent tries to execute a
        financial trade, delete a database record, or send an email on someone's behalf, you don't
        just want to know <em>if</em> it has permission — you want to know{" "}
        <em>how confident</em> it is.
      </p>
      <p className="text-[15px] text-zinc-950 dark:text-zinc-200 leading-[1.7] mb-10">
        Lelu is the authorization layer purpose-built for this. It sits between your AI agent and
        the world, evaluating every proposed action against your policies and the agent's own
        certainty before letting it proceed.
      </p>

      {/* ── How Lelu Works ── */}
      <h2
        id="how-it-works"
        className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white mb-8 mt-14"
      >
        How Lelu Works
      </h2>

      <Step n={1} title="Confidence-Aware Policies">
        <p>
          Write rules that branch on how sure the model was, in YAML or in Rego. A high-confidence action is
          allowed; a borderline one routes to a human. Confidence can only make a decision stricter, because
          the engine can&apos;t verify where the score came from.
        </p>
        <div className="mt-4 rounded-md bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] p-4 font-mono text-[13px] text-zinc-950 dark:text-zinc-200">
          <div className="mb-3 text-zinc-600 dark:text-zinc-400">package lelu.authz</div>
          <div className="mb-1">
            <span className="text-rose-600 dark:text-rose-400">allowed</span>{" "}
            <span className="text-zinc-600 dark:text-zinc-400">{"if {"}</span>
          </div>
          <div className="pl-4 mb-1">
            input.action == <span className="text-emerald-600 dark:text-emerald-400">"trade"</span>
          </div>
          <div className="pl-4 mb-1">
            input.confidence{" "}
            <span className="text-zinc-600 dark:text-zinc-400">{">="}</span>{" "}
            <span className="text-amber-600 dark:text-amber-400">0.90</span>
          </div>
          <div className="text-zinc-600 dark:text-zinc-400">{"}"}</div>
          <div className="mt-3 mb-1">
            <span className="text-rose-600 dark:text-rose-400">requires_human_review</span>{" "}
            <span className="text-zinc-600 dark:text-zinc-400">{"if {"}</span>
          </div>
          <div className="pl-4 mb-1">
            input.action == <span className="text-emerald-600 dark:text-emerald-400">"trade"</span>
          </div>
          <div className="pl-4 mb-1">
            input.confidence{" "}
            <span className="text-zinc-600 dark:text-zinc-400">{"<"}</span>{" "}
            <span className="text-amber-600 dark:text-amber-400">0.90</span>
          </div>
          <div className="text-zinc-600 dark:text-zinc-400">{"}"}</div>
        </div>
      </Step>

      <Step n={2} title="Human-in-the-Loop">
        <p>
          When a policy or the confidence threshold calls for it, Lelu enqueues the action for human
          review. The agent waits until a reviewer approves or denies, then redeems the approval
          against the same call. Set <code>LELU_REVIEWER_KEYS</code> so only a reviewer, not the agent,
          can approve.
        </p>
      </Step>

      <Step n={3} title="Signed Audit Trail">
        <p>
          Every authorization decision — the action requested, the policy matched, the confidence
          score, the human reviewer if any — is written as a signed, hash-chained event that you can
          verify with <code>lelu-cli audit verify</code> and stream to your SIEM.
        </p>
      </Step>

      {/* ── Architecture ── */}
      <h2
        id="architecture"
        className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white mb-4 mt-14"
      >
        Architecture
      </h2>
      <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-relaxed mb-6">
        Lelu runs as a sidecar or standalone service. Your agents make a single{" "}
        <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">
          POST /v1/agent/authorize
        </code>{" "}
        call before every tool invocation. The engine evaluates your policy (YAML rules or Rego) and
        returns{" "}
        <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">
          allow
        </code>
        ,{" "}
        <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">
          deny
        </code>
        ,{" "}
        <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">
          human_review
        </code>
        , or{" "}
        <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">
          compute
        </code>{" "}
        (run a safer alternative instead). It runs as a single process; see{" "}
        <a href="/docs/security/limits" className="underline hover:text-[#3B82F6] transition-colors">
          What Lelu does not do
        </a>
        .
      </p>

      <div className="rounded-lg border border-zinc-200 dark:border-white/[0.08] overflow-hidden mb-14">
        <div className="bg-zinc-100 dark:bg-[#0D0E13] p-5 space-y-2 text-[13px] font-mono text-zinc-950 dark:text-zinc-200">
          <div className="flex items-center gap-2">
            <span className="text-zinc-600 dark:text-zinc-400">AI Agent</span>
            <span className="flex-1 border-t border-dashed border-zinc-200 dark:border-white/[0.08]" />
            <span className="text-zinc-600 dark:text-zinc-400">→</span>
            <span>POST /v1/agent/authorize</span>
            <span className="text-zinc-600 dark:text-zinc-400">→</span>
            <span>Lelu Engine</span>
          </div>
          <div className="grid grid-cols-3 gap-3 pt-2">
            <div className="flex items-center gap-2 px-3 py-2 rounded border border-emerald-200 dark:border-emerald-800/40 bg-emerald-50 dark:bg-emerald-900/10">
              <div className="w-1.5 h-1.5 rounded-full bg-emerald-500 shrink-0" />
              <span className="text-emerald-700 dark:text-emerald-400 text-[12px]">
                allow
              </span>
            </div>
            <div className="flex items-center gap-2 px-3 py-2 rounded border border-amber-200 dark:border-amber-800/40 bg-amber-50 dark:bg-amber-900/10">
              <div className="w-1.5 h-1.5 rounded-full bg-amber-500 shrink-0" />
              <span className="text-amber-700 dark:text-amber-400 text-[12px]">
                human_review
              </span>
            </div>
            <div className="flex items-center gap-2 px-3 py-2 rounded border border-red-200 dark:border-red-800/40 bg-red-50 dark:bg-red-900/10">
              <div className="w-1.5 h-1.5 rounded-full bg-red-500 shrink-0" />
              <span className="text-red-700 dark:text-red-400 text-[12px]">deny</span>
            </div>
          </div>
        </div>
      </div>

      {/* ── MCP ── */}
      <h2
        id="mcp"
        className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white mb-4 mt-14"
      >
        Model Context Protocol
      </h2>
      <p className="text-[15px] text-zinc-950 dark:text-zinc-200 leading-[1.7] mb-4">
        Lelu ships a first-party MCP server so you can use it with any AI client that supports the
        Model Context Protocol. Use the CLI to add it in one command, or configure manually.
      </p>

      <Callout type="info">
        The MCP package is <code className="font-mono text-[12px] bg-zinc-100 dark:bg-[#12141A] px-1.5 py-0.5 rounded">lelu-mcp</code> on npm,
        built on the official MCP TypeScript SDK. Its tools only help when the model chooses to call
        them. To enforce on another MCP server, put{" "}
        <a href="/docs/integrations/mcp#proxy" className="underline hover:text-[#3B82F6] transition-colors">
          lelu-mcp proxy
        </a>{" "}
        in front of it: every tool call is then authorized before it reaches the server.
      </Callout>

      <h3
        id="cli-options"
        className="text-[17px] font-semibold tracking-[-0.01em] text-zinc-950 dark:text-white mb-3 mt-8"
      >
        CLI options
      </h3>
      <p className="text-[15px] text-zinc-600 dark:text-zinc-400 mb-4">
        Use the Lelu CLI to add the MCP server to your preferred client:
      </p>

      <CodeBlock
        tabs={[...CLI_TABS]}
        code={CLI_COMMANDS}
      />

      <h3
        id="manual-configuration"
        className="text-[17px] font-semibold tracking-[-0.01em] text-zinc-950 dark:text-white mb-3 mt-8"
      >
        Manual configuration
      </h3>
      <p className="text-[15px] text-zinc-600 dark:text-zinc-400 mb-4">
        Alternatively, point any MCP-compatible client at the Lelu SSE endpoint directly:
      </p>

      <CodeBlock
        tabs={[...MANUAL_TABS]}
        code={MANUAL_COMMANDS}
      />

      {/* ── Next steps ── */}
      <h2
        id="next-steps"
        className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white mb-4 mt-14"
      >
        Next steps
      </h2>
      <ul className="space-y-2.5 text-[15px] mb-14">
        {[
          { href: "/docs/quickstart#zero-setup", label: "Try Lelu locally", desc: "npx -y lelu-mcp start — no account, all on your machine" },
          { href: "/api-key", label: "Get your API key", desc: "Free account for the hosted API and dashboard" },
          { href: "/docs/installation", label: "Installation", desc: "Add Lelu to an existing project" },
          { href: "/docs/quickstart", label: "Quickstart", desc: "Authorize your first agent action" },
          { href: "/docs/concepts/architecture", label: "Architecture", desc: "How Lelu works under the hood" },
          { href: "/docs/concepts/api", label: "API reference", desc: "Full REST API documentation" },
        ].map((link) => (
          <li key={link.href}>
            <a
              href={link.href}
              className="flex items-baseline gap-2 group"
            >
              <span className="text-zinc-950 dark:text-white font-medium group-hover:underline underline-offset-2">
                {link.label}
              </span>
              <span className="text-zinc-600 dark:text-zinc-400">—</span>
              <span className="text-zinc-600 dark:text-zinc-400">{link.desc}</span>
            </a>
          </li>
        ))}
      </ul>

      {/* ── Prev / Next navigation ── */}
      <div className="flex justify-end items-center pt-8 border-t border-zinc-200 dark:border-white/[0.08]">
        <a
          href="/docs/installation"
          className="flex items-center gap-2 text-[14px] font-medium text-zinc-950 dark:text-white hover:opacity-70 transition-opacity"
        >
          Installation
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
            <path d="M5 12h14M12 5l7 7-7 7" />
          </svg>
        </a>
      </div>
    </div>
  );
}
