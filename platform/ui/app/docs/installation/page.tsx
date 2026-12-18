"use client";

import { useState } from "react";

export default function DocsInstallation() {
  const [pkgTab, setPkgTab] = useState<"npm" | "pnpm" | "yarn" | "bun">("npm");
  const [copied, setCopied] = useState<string | null>(null);

  const pkgCmd: Record<typeof pkgTab, string> = {
    npm: "npm install lelu-agent-auth",
    pnpm: "pnpm add lelu-agent-auth",
    yarn: "yarn add lelu-agent-auth",
    bun: "bun add lelu-agent-auth",
  };

  function copy(text: string, key: string) {
    navigator.clipboard.writeText(text).then(() => {
      setCopied(key);
      setTimeout(() => setCopied(null), 1500);
    });
  }

  const CopyBtn = ({ text, id }: { text: string; id: string }) => (
    <button
      onClick={() => copy(text, id)}
      className="absolute top-3 right-3 p-1.5 rounded bg-zinc-100 dark:bg-[#20222B] border border-zinc-200 dark:border-white/[0.08] hover:bg-zinc-200 dark:hover:bg-[#20222B] transition-colors"
      title="Copy"
    >
      {copied === id ? (
        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" className="text-emerald-500">
          <polyline points="20 6 9 17 4 12" />
        </svg>
      ) : (
        <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" className="text-zinc-600 dark:text-zinc-400">
          <rect x="9" y="9" width="13" height="13" rx="2" ry="2" />
          <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
        </svg>
      )}
    </button>
  );

  return (
    <div className="w-full">
      {/* Title block */}
      <div className="mb-8">
        <h1
          id="installation"
          className="text-[34px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white leading-tight mb-3"
        >
          Installation
        </h1>
        <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-relaxed">
          Install the SDK, point it at a Lelu engine with its API key, and start authorizing agent actions.
        </p>
      </div>

      <hr className="border-zinc-200 dark:border-white/[0.08] mb-10" />

      <div className="space-y-14">
        {/* Step 1 — Install */}
        <section>
          <div className="flex gap-5 mb-5">
            <div className="flex-none w-8 h-8 rounded-full border border-zinc-200 dark:border-white/[0.08] flex items-center justify-center text-[13px] font-semibold text-zinc-950 dark:text-white shrink-0 mt-0.5">
              1
            </div>
            <h2
              id="install-sdk"
              className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white pt-0.5"
            >
              Install the SDK
            </h2>
          </div>
          <div className="ml-[52px]">
            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-4">
              Add <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">lelu-agent-auth</code> to your project:
            </p>

            {/* Tabbed package manager */}
            <div className="rounded-lg overflow-hidden border border-zinc-200 dark:border-white/[0.08] text-sm mb-4 relative">
              <div className="flex items-center gap-1 px-3 py-1.5 bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08]">
                {(["npm", "pnpm", "yarn", "bun"] as const).map((t) => (
                  <button
                    key={t}
                    onClick={() => setPkgTab(t)}
                    className={`px-2.5 py-1 text-[12px] rounded transition-colors ${
                      pkgTab === t
                        ? "bg-white dark:bg-[#0A0B10] text-zinc-950 dark:text-white font-medium border border-zinc-200 dark:border-white/[0.08]"
                        : "text-zinc-500 hover:text-zinc-950 dark:hover:text-white"
                    }`}
                  >
                    {t}
                  </button>
                ))}
              </div>
              <pre className="p-4 bg-white dark:bg-[#0A0B10] font-mono text-[13px] text-zinc-950 dark:text-zinc-200 overflow-x-auto">
                {pkgCmd[pkgTab]}
              </pre>
              <CopyBtn text={pkgCmd[pkgTab]} id="pkg" />
            </div>

            <p className="text-[14px] text-zinc-600 dark:text-zinc-400">
              Supports Node.js 18+. TypeScript types are included — no separate <code className="font-mono text-[12px] px-1 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">@types</code> package needed.
            </p>
          </div>
        </section>

        {/* Step 2 — API key */}
        <section>
          <div className="flex gap-5 mb-5">
            <div className="flex-none w-8 h-8 rounded-full border border-zinc-200 dark:border-white/[0.08] flex items-center justify-center text-[13px] font-semibold text-zinc-950 dark:text-white shrink-0 mt-0.5">
              2
            </div>
            <h2
              id="get-api-key"
              className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white pt-0.5"
            >
              Get an API key
            </h2>
          </div>
          <div className="ml-[52px]">
            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-5">
              The SDK talks to a Lelu engine and authenticates with that engine&apos;s API key. A
              self-hosted engine accepts the <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">API_KEY</code> it
              was started with (Docker Compose defaults it to{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">lelu-dev-key</code>).
              Keys created at{" "}
              <a
                href="/api-key"
                className="text-zinc-950 dark:text-white underline underline-offset-2 hover:opacity-70 transition-opacity"
              >
                lelu-ai.com/api-key
              </a>{" "}
              are for the hosted REST API shown in the Quickstart.
            </p>

            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-4">
              Add the engine URL and key to your <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">.env</code> file:
            </p>

            <div className="rounded-lg overflow-hidden border border-zinc-200 dark:border-white/[0.08] text-sm mb-5 relative">
              <div className="px-4 py-2 bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08]">
                <span className="text-[12px] text-zinc-600 dark:text-zinc-400 font-mono">.env</span>
              </div>
              <pre className="p-4 bg-white dark:bg-[#0A0B10] font-mono text-[13px] text-zinc-950 dark:text-zinc-200 overflow-x-auto">
{`# The engine you are running — 8083 is the Docker Compose host port
LELU_BASE_URL=http://localhost:8083
LELU_API_KEY=your_key_here`}
              </pre>
              <CopyBtn text={`# The engine you are running — 8083 is the Docker Compose host port\nLELU_BASE_URL=http://localhost:8083\nLELU_API_KEY=your_key_here`} id="env" />
            </div>

            <div className="flex gap-3 p-4 rounded-md bg-amber-50 dark:bg-amber-900/10 border-l-[3px] border-amber-500">
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" className="text-amber-500 shrink-0 mt-0.5">
                <path d="M10.29 3.86L1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0z" />
                <line x1="12" y1="9" x2="12" y2="13" />
                <line x1="12" y1="17" x2="12.01" y2="17" />
              </svg>
              <p className="text-[14px] text-zinc-950 dark:text-white leading-relaxed">
                Never commit your API key to version control. Add <code className="font-mono text-[12px] px-1 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">.env</code> to <code className="font-mono text-[12px] px-1 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">.gitignore</code>.
              </p>
            </div>
          </div>
        </section>

        {/* Step 3 — Configure client */}
        <section>
          <div className="flex gap-5 mb-5">
            <div className="flex-none w-8 h-8 rounded-full border border-zinc-200 dark:border-white/[0.08] flex items-center justify-center text-[13px] font-semibold text-zinc-950 dark:text-white shrink-0 mt-0.5">
              3
            </div>
            <h2
              id="configure-client"
              className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white pt-0.5"
            >
              Configure the client
            </h2>
          </div>
          <div className="ml-[52px]">
            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-4">
              Create a shared client instance and import it wherever you need to authorize actions:
            </p>

            <div className="rounded-lg overflow-hidden border border-zinc-200 dark:border-white/[0.08] text-sm mb-5 relative">
              <div className="px-4 py-2 bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08]">
                <span className="text-[12px] text-zinc-600 dark:text-zinc-400 font-mono">lib/lelu.ts</span>
              </div>
              <pre className="p-4 bg-white dark:bg-[#0A0B10] font-mono text-[13px] text-zinc-950 dark:text-zinc-200 leading-relaxed overflow-x-auto">
{`import { createClient } from "lelu-agent-auth";

export const lelu = createClient({
  baseUrl: process.env.LELU_BASE_URL, // e.g. http://localhost:8083
  apiKey: process.env.LELU_API_KEY,
});`}
              </pre>
              <CopyBtn text={`import { createClient } from "lelu-agent-auth";\n\nexport const lelu = createClient({\n  baseUrl: process.env.LELU_BASE_URL, // e.g. http://localhost:8083\n  apiKey: process.env.LELU_API_KEY,\n});`} id="client" />
            </div>

            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-4">
              Set the base URL explicitly: an API key does not select a cloud URL. If you leave{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">apiKey</code>{" "}
              out, the client reads{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">LELU_API_KEY</code>{" "}
              from the environment. Without a base URL it
              connects to the engine <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">npx lelu-mcp start</code> is
              running, or <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">http://localhost:8080</code>.
            </p>

            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-4">
              Then use it anywhere in your app:
            </p>

            <div className="rounded-lg overflow-hidden border border-zinc-200 dark:border-white/[0.08] text-sm relative">
              <div className="px-4 py-2 bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08]">
                <span className="text-[12px] text-zinc-600 dark:text-zinc-400 font-mono">TypeScript</span>
              </div>
              <pre className="p-4 bg-white dark:bg-[#0A0B10] font-mono text-[13px] text-zinc-950 dark:text-zinc-200 leading-relaxed overflow-x-auto">
{`import { lelu } from "@/lib/lelu";

const decision = await lelu.agentAuthorize({
  actor: "billing-agent",
  action: "refund:process",
  resource: { orderId: "ord_123" },
  // The \`npx lelu-mcp start\` engine accepts a bare number. The hosted cloud
  // and a default self-hosted engine need context: { signal } instead.
  context: { confidence: 0.85 },
});

if (decision.decision === "allow") {
  // proceed
} else if (decision.decision === "compute") {
  // run decision.safeTool with decision.safeArgs, never the original action
} else if (decision.decision === "human_review") {
  // queued for human approval (decision.reviewId)
} else {
  throw new Error(\`Denied: \${decision.reason}\`);
}`}
              </pre>
              <CopyBtn text={`import { lelu } from "@/lib/lelu";\n\nconst decision = await lelu.agentAuthorize({\n  actor: "billing-agent",\n  action: "refund:process",\n  resource: { orderId: "ord_123" },\n  // The \`npx lelu-mcp start\` engine accepts a bare number. The hosted cloud\n  // and a default self-hosted engine need context: { signal } instead.\n  context: { confidence: 0.85 },\n});\n\nif (decision.decision === "allow") {\n  // proceed\n} else if (decision.decision === "compute") {\n  // run decision.safeTool with decision.safeArgs, never the original action\n} else if (decision.decision === "human_review") {\n  // queued for human approval (decision.reviewId)\n} else {\n  throw new Error(\`Denied: \${decision.reason}\`);\n}`} id="usage" />
            </div>
          </div>
        </section>

        {/* Step 4 — Done */}
        <section>
          <div className="flex gap-5 mb-5">
            <div className="flex-none w-8 h-8 rounded-full border border-zinc-200 dark:border-white/[0.08] flex items-center justify-center text-[13px] font-semibold text-zinc-950 dark:text-white shrink-0 mt-0.5">
              4
            </div>
            <h2
              id="done"
              className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white pt-0.5"
            >
              Done
            </h2>
          </div>
          <div className="ml-[52px]">
            <div className="flex gap-3 p-4 rounded-md bg-emerald-50 dark:bg-emerald-900/10 border-l-[3px] border-emerald-500 mb-6">
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" className="text-emerald-500 shrink-0 mt-0.5">
                <path d="M22 11.08V12a10 10 0 1 1-5.93-9.14" />
                <polyline points="22 4 12 14.01 9 11.01" />
              </svg>
              <p className="text-[14px] text-zinc-950 dark:text-white leading-relaxed">
                Your agent is connected to your Lelu engine. Every tool call it authorizes is checked against that engine&apos;s policy.
              </p>
            </div>

            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-4">Where to go next:</p>
            <ul className="space-y-2 text-[14px]">
              {[
                { href: "/docs/quickstart", label: "Quickstart — authorize your first action →" },
                { href: "/docs/integrations/vercel-ai", label: "Vercel AI SDK integration →" },
                { href: "/docs/integrations/langchain", label: "LangChain integration →" },
                { href: "/docs/concepts/policies", label: "Write authorization policies →" },
              ].map((l) => (
                <li key={l.href}>
                  <a
                    href={l.href}
                    className="text-zinc-950 dark:text-white font-medium hover:underline underline-offset-2"
                  >
                    {l.label}
                  </a>
                </li>
              ))}
            </ul>
          </div>
        </section>

        {/* Self-hosting (advanced) */}
        <section>
          <div className="flex gap-5 mb-5">
            <div className="flex-none w-8 h-8 rounded-full border border-zinc-200 dark:border-white/[0.08] flex items-center justify-center shrink-0 mt-0.5">
              <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" className="text-zinc-600 dark:text-zinc-400">
                <path d="M20 7h-9" />
                <path d="M14 17H5a2 2 0 0 1-2-2V9a2 2 0 0 1 2-2h9" />
                <path d="M15 7v10" />
                <path d="M20 7v10a2 2 0 0 1-2 2h-2" />
              </svg>
            </div>
            <h2
              id="self-hosting"
              className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white pt-0.5"
            >
              Self-hosting (advanced)
            </h2>
          </div>
          <div className="ml-[52px]">
            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-4">
              If you need to run the engine on your own infrastructure, pass a <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">baseUrl</code> to the client or set the <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">LELU_BASE_URL</code> environment variable:
            </p>

            <div className="rounded-lg overflow-hidden border border-zinc-200 dark:border-white/[0.08] text-sm mb-5 relative">
              <div className="px-4 py-2 bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08]">
                <span className="text-[12px] text-zinc-600 dark:text-zinc-400 font-mono">TypeScript</span>
              </div>
              <pre className="p-4 bg-white dark:bg-[#0A0B10] font-mono text-[13px] text-zinc-950 dark:text-zinc-200 leading-relaxed overflow-x-auto">
{`const lelu = createClient({
  baseUrl: "https://your-engine.example.com",
  apiKey: process.env.LELU_API_KEY,
});`}
              </pre>
              <CopyBtn text={`const lelu = createClient({\n  baseUrl: "https://your-engine.example.com",\n  apiKey: process.env.LELU_API_KEY,\n});`} id="selfhost" />
            </div>

            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-4">
              Or set them in the environment. The TypeScript client reads both{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">LELU_BASE_URL</code>{" "}
              and{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">LELU_API_KEY</code>{" "}
              itself, so{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">createClient()</code>{" "}
              with no arguments uses them; an{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">apiKey</code>{" "}
              you pass takes precedence:
            </p>

            <div className="rounded-lg overflow-hidden border border-zinc-200 dark:border-white/[0.08] text-sm mb-5 relative">
              <div className="px-4 py-2 bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08]">
                <span className="text-[12px] text-zinc-600 dark:text-zinc-400 font-mono">.env</span>
              </div>
              <pre className="p-4 bg-white dark:bg-[#0A0B10] font-mono text-[13px] text-zinc-950 dark:text-zinc-200 overflow-x-auto">
{`LELU_BASE_URL=https://your-engine.example.com
LELU_API_KEY=your_key_here`}
              </pre>
              <CopyBtn text={`LELU_BASE_URL=https://your-engine.example.com\nLELU_API_KEY=your_key_here`} id="selfhost-env" />
            </div>

            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-4">
              To run the engine on your machine with no account and no Docker, install the
              static binary — it downloads from GitHub Releases into{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">~/.lelu/bin</code>:
            </p>

            <div className="rounded-lg overflow-hidden border border-zinc-200 dark:border-white/[0.08] text-sm mb-5 relative">
              <div className="px-4 py-2 bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08]">
                <span className="text-[12px] text-zinc-600 dark:text-zinc-400 font-mono">terminal</span>
              </div>
              <pre className="p-4 bg-white dark:bg-[#0A0B10] font-mono text-[13px] text-zinc-950 dark:text-zinc-200 overflow-x-auto">
{`curl -sSL https://raw.githubusercontent.com/Lelu-ai/lelu/main/scripts/install.sh | sh`}
              </pre>
              <CopyBtn text={`curl -sSL https://raw.githubusercontent.com/Lelu-ai/lelu/main/scripts/install.sh | sh`} id="install-sh" />
            </div>

            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-4">
              Using an MCP host (Claude Code, Claude Desktop, Cursor)? Skip the install
              entirely — <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">npx -y lelu-mcp start</code>{" "}
              downloads and runs the engine for you. See the{" "}
              <a
                href="/docs/integrations/mcp"
                className="text-zinc-950 dark:text-white underline underline-offset-2 hover:opacity-70 transition-opacity"
              >
                MCP integration
              </a>
              .
            </p>

            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-4">
              To run the engine locally with Docker:
            </p>

            <div className="rounded-lg overflow-hidden border border-zinc-200 dark:border-white/[0.08] text-sm relative">
              <div className="px-4 py-2 bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08]">
                <span className="text-[12px] text-zinc-600 dark:text-zinc-400 font-mono">terminal</span>
              </div>
              <pre className="p-4 bg-white dark:bg-[#0A0B10] font-mono text-[13px] text-zinc-950 dark:text-zinc-200 overflow-x-auto">
{`git clone https://github.com/lelu-ai/lelu.git
cd lelu
docker-compose up -d engine`}
              </pre>
              <CopyBtn text={`git clone https://github.com/lelu-ai/lelu.git\ncd lelu\ndocker-compose up -d engine`} id="docker" />
            </div>

            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mt-4">
              Compose maps the engine to host port <strong className="text-zinc-950 dark:text-white font-semibold">8083</strong>, so
              use <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">LELU_BASE_URL=http://localhost:8083</code>{" "}
              with the <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">API_KEY</code> you
              started it with (<code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">lelu-dev-key</code> unless you set one).
              To put an MCP server over HTTP in front of it, see the{" "}
              <a
                href="/docs/integrations/mcp#http-transport"
                className="text-zinc-950 dark:text-white underline underline-offset-2 hover:opacity-70 transition-opacity"
              >
                MCP guide
              </a>{" "}
              — that transport requires <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">MCP_AUTH_TOKEN</code>.
            </p>

            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mt-4">
              See the{" "}
              <a
                href="/docs/guides/production"
                className="text-zinc-950 dark:text-white underline underline-offset-2 hover:opacity-70 transition-opacity"
              >
                production self-hosting guide
              </a>{" "}
              for Docker Compose and Kubernetes manifests.
            </p>
          </div>
        </section>

        {/* URL resolution table */}
        <section>
          <div className="flex gap-5 mb-5">
            <div className="flex-none w-8 h-8 rounded-full border border-zinc-200 dark:border-white/[0.08] flex items-center justify-center shrink-0 mt-0.5">
              <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" className="text-zinc-600 dark:text-zinc-400">
                <circle cx="12" cy="12" r="10" />
                <line x1="12" y1="16" x2="12" y2="12" />
                <line x1="12" y1="8" x2="12.01" y2="8" />
              </svg>
            </div>
            <h2
              id="url-resolution"
              className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white pt-0.5"
            >
              How URL resolution works
            </h2>
          </div>
          <div className="ml-[52px]">
            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-4">
              The TypeScript SDK resolves the engine URL in this order. An API key never selects
              the URL:
            </p>
            <div className="rounded-lg overflow-hidden border border-zinc-200 dark:border-white/[0.08] text-[13px]">
              <table className="w-full">
                <thead>
                  <tr className="bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08]">
                    <th className="text-left px-4 py-2.5 text-zinc-950 dark:text-white font-semibold">Situation</th>
                    <th className="text-left px-4 py-2.5 text-zinc-950 dark:text-white font-semibold">Engine used</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-zinc-200 dark:divide-white/[0.06]">
                  {[
                    { sit: "baseUrl passed to createClient", eng: "That URL" },
                    { sit: "LELU_BASE_URL env var set", eng: "That URL" },
                    { sit: "Neither, `npx lelu-mcp start` running", eng: "The engine recorded in ~/.lelu (and its key, if no apiKey is passed)" },
                    { sit: "None of the above", eng: "http://localhost:8080" },
                  ].map((row) => (
                    <tr key={row.sit} className="bg-white dark:bg-[#0A0B10]">
                      <td className="px-4 py-2.5 font-mono text-[12px] text-zinc-950 dark:text-zinc-200">{row.sit}</td>
                      <td className="px-4 py-2.5 text-zinc-600 dark:text-zinc-400">{row.eng}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            <p className="text-[14px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mt-4">
              The Python SDK resolves the same way: it reads{" "}
              <code className="font-mono text-[12px] px-1 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">LELU_BASE_URL</code> and{" "}
              <code className="font-mono text-[12px] px-1 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">LELU_API_KEY</code>, and with no base URL it connects to
              the engine <code className="font-mono text-[12px] px-1 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">npx lelu-mcp start</code> recorded on this machine, or else{" "}
              <code className="font-mono text-[12px] px-1 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">http://localhost:8080</code>. A key alone never sends requests to{" "}
              <code className="font-mono text-[12px] px-1 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">https://lelu-ai.com</code>.
              In either SDK, set the base URL and key of the engine you run explicitly.
            </p>
          </div>
        </section>
      </div>

      {/* Prev / Next */}
      <div className="flex justify-between items-center pt-10 mt-14 border-t border-zinc-200 dark:border-white/[0.08]">
        <a
          href="/docs/quickstart"
          className="flex items-center gap-2 text-[14px] font-medium text-zinc-950 dark:text-white hover:opacity-70 transition-opacity"
        >
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
            <path d="M19 12H5M12 19l-7-7 7-7" />
          </svg>
          Quickstart
        </a>
        <a
          href="/docs/concepts/architecture"
          className="flex items-center gap-2 text-[14px] font-medium text-zinc-950 dark:text-white hover:opacity-70 transition-opacity"
        >
          Architecture
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
            <path d="M5 12h14M12 5l7 7-7 7" />
          </svg>
        </a>
      </div>
    </div>
  );
}
