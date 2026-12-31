import type { Metadata } from "next";

export const metadata: Metadata = {
  title: "Quickstart",
  description:
    "Authorize your first AI agent action in under 2 minutes, with no account, no Docker and no server setup.",
};

const CLOUD_URL = "https://lelu-ai.com";

export default function DocsQuickStart() {
  return (
    <div className="w-full">
      {/* Title block */}
      <div className="mb-8">
        <h1
          id="quickstart"
          className="text-[34px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white leading-tight mb-3"
        >
          Quickstart
        </h1>
        <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-relaxed">
          Authorize your first agent action in under 2 minutes — no account, no Docker, no server setup.
        </p>
      </div>

      <hr className="border-zinc-200 dark:border-white/[0.08] mb-10" />

      {/* Coding agents */}
      <section className="mb-14">
        <h2
          id="coding-agents"
          className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white mb-3"
        >
          Guard Claude Code and Codex
        </h2>
        <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-4">
          One command installs a hook that checks every tool call before it runs. It shows what it
          will change and asks first, and it keeps your own hooks. Linux and macOS.
        </p>
        <div className="rounded-lg overflow-hidden border border-zinc-200 dark:border-white/[0.08] text-sm mb-4">
          <div className="px-4 py-2 bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08]">
            <span className="text-[12px] text-zinc-600 dark:text-zinc-400 font-mono">terminal</span>
          </div>
          <pre className="p-4 bg-white dark:bg-[#0A0B10] font-mono text-[13px] text-zinc-950 dark:text-zinc-200 leading-relaxed overflow-x-auto">
{"npx -y lelu-mcp setup"}
          </pre>
        </div>
        <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-4">
          It starts in shadow mode, which records what it would have done and blocks nothing. To turn
          blocking on, run <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">/lelu:enforce</code>{" "}
          in Claude Code, or this in a terminal:
        </p>
        <div className="rounded-lg overflow-hidden border border-zinc-200 dark:border-white/[0.08] text-sm mb-4">
          <div className="px-4 py-2 bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08]">
            <span className="text-[12px] text-zinc-600 dark:text-zinc-400 font-mono">terminal</span>
          </div>
          <pre className="p-4 bg-white dark:bg-[#0A0B10] font-mono text-[13px] text-zinc-950 dark:text-zinc-200 leading-relaxed overflow-x-auto">
{"echo enforce > ~/.lelu/claude-plugin/mode"}
          </pre>
        </div>
        <p className="text-[14px] text-zinc-600 dark:text-zinc-400 leading-[1.65]">
          Recursive deletes of protected paths such as your home folder are then blocked. So is{" "}
          <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">git push --force</code>,
          in plugin versions after 0.5.1. Reads of <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">.env</code>{" "}
          files and SSH keys ask you first in Claude Code, and are blocked in Codex, whose hooks cannot
          ask. It does not stop every file delete. Remove it with{" "}
          <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">npx -y lelu-mcp setup --uninstall</code>. Full details:{" "}
          <a href="/docs/integrations/claude-code-plugin" className="text-zinc-950 dark:text-white underline underline-offset-2 hover:opacity-70 transition-opacity">Claude Code and Codex hooks</a>.
        </p>
      </section>

      <hr className="border-zinc-200 dark:border-white/[0.08] mb-10" />

      {/* Zero-setup path */}
      <section className="mb-14">
        <h2
          id="zero-setup"
          className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white mb-3"
        >
          Run the engine locally: no account
        </h2>
        <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-4">
          One command downloads the Lelu engine, starts it on your machine with a starter
          policy, and serves it over MCP. Everything runs locally — nothing is sent to our cloud.
        </p>
        <div className="rounded-lg overflow-hidden border border-zinc-200 dark:border-white/[0.08] text-sm mb-4">
          <div className="px-4 py-2 bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08]">
            <span className="text-[12px] text-zinc-600 dark:text-zinc-400 font-mono">terminal</span>
          </div>
          <pre className="p-4 bg-white dark:bg-[#0A0B10] font-mono text-[13px] text-zinc-950 dark:text-zinc-200 leading-relaxed overflow-x-auto">
{`npx -y lelu-mcp start`}
          </pre>
        </div>
        <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-4">
          Or wire it straight into your agent host — Claude Code, Claude Desktop, or Cursor — so
          your agent can check each action with Lelu before taking it:
        </p>
        <div className="rounded-lg overflow-hidden border border-zinc-200 dark:border-white/[0.08] text-sm mb-4">
          <div className="px-4 py-2 bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08]">
            <span className="text-[12px] text-zinc-600 dark:text-zinc-400 font-mono">Claude Code</span>
          </div>
          <pre className="p-4 bg-white dark:bg-[#0A0B10] font-mono text-[13px] text-zinc-950 dark:text-zinc-200 leading-relaxed overflow-x-auto">
{`claude mcp add lelu -- npx -y lelu-mcp start --transport stdio --preset coding-agent`}
          </pre>
        </div>
        <p className="text-[14px] text-zinc-600 dark:text-zinc-400 leading-[1.65]">
          The general starter policy lands in{" "}
          <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">~/.lelu/policy.yaml</code>
          {" "}— it denies destructive actions, routes payments to human review, allows reads,
          and default-denies the rest. The Claude Code command above uses the{" "}
          <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">coding-agent</code>{" "}
          preset instead, written to{" "}
          <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">~/.lelu/policy.coding-agent.yaml</code>:
          editing files, running tests and local git are allowed; package installs, pushes and
          deploys go to human review. Edit the policy file and restart to change the rules. When you want
          the hosted engine and audit history, continue below.
        </p>
        <p className="text-[14px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mt-4">
          An MCP tool only helps when the model chooses to call it. To enforce on every call, put{" "}
          <a href="/docs/integrations/mcp#proxy" className="text-zinc-950 dark:text-white underline underline-offset-2 hover:opacity-70 transition-opacity">lelu-mcp proxy</a>{" "}
          in front of an MCP server, or use the{" "}
          <a href="/docs/integrations/claude-code-plugin" className="text-zinc-950 dark:text-white underline underline-offset-2 hover:opacity-70 transition-opacity">Claude Code and Codex hooks</a>.
        </p>
        <div className="mt-4 flex gap-3 p-4 rounded-md bg-amber-50 dark:bg-amber-900/10 border-l-[3px] border-amber-500">
          <p className="text-[14px] text-zinc-950 dark:text-white leading-relaxed">
            <strong>Before you trust human review:</strong> only a reviewer key should be able to approve.{" "}
            <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">lelu-mcp start</code> generates one and keeps it in{" "}
            <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">~/.lelu/engine.reviewer.key</code>; send it in the{" "}
            <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">X-Lelu-Reviewer-Key</code> header to approve or deny. For your own engine, set{" "}
            <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">LELU_REVIEWER_KEYS=name:secret</code>. Never give a reviewer key to the agent. An agent that runs shell commands as you can read that file; run{" "}
            <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">npx -y lelu-mcp reviewer-key</code> in your own terminal to keep only a hash of the secret on the machine.
          </p>
        </div>
      </section>

      <hr className="border-zinc-200 dark:border-white/[0.08] mb-10" />

      <div className="space-y-14">
        {/* Step 1 — API key */}
        <section>
          <div className="flex gap-5 mb-5">
            <div className="flex-none w-8 h-8 rounded-full border border-zinc-200 dark:border-white/[0.08] flex items-center justify-center text-[13px] font-semibold text-zinc-950 dark:text-white shrink-0 mt-0.5">
              1
            </div>
            <h2
              id="get-api-key"
              className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white pt-0.5"
            >
              Get an API key
            </h2>
          </div>
          <div className="pl-13 ml-13">
            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-5 ml-[52px]">
              No account needed for a local engine: self-hosting is free and MIT licensed. The local engine accepts{" "}
              <strong className="text-zinc-950 dark:text-white font-semibold">any API key you choose</strong>{" "}
              (whatever <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">API_KEY</code> you
              start it with). Want the hosted engine instead? It has a free plan and paid plans; see{" "}
              <a
                href="/pricing"
                className="text-zinc-950 dark:text-white underline underline-offset-2 hover:opacity-70 transition-opacity"
              >
                pricing
              </a>
              .
            </p>
            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-5 ml-[52px]">
              Prefer to run everything locally? <strong className="text-zinc-950 dark:text-white font-semibold">No account or key needed</strong> —{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">npx -y lelu-mcp start</code>{" "}
              runs the engine on your machine with a self-generated key, and the TypeScript SDK discovers that engine automatically. A self-hosted engine accepts any key you set at startup. See the{" "}
              <a href="/docs/integrations/mcp" className="text-zinc-950 dark:text-white underline underline-offset-2 hover:opacity-70 transition-opacity">
                MCP guide
              </a>{" "}
              or{" "}
              <a href="/docs/installation" className="text-zinc-950 dark:text-white underline underline-offset-2 hover:opacity-70 transition-opacity">
                self-hosting
              </a>
              .
            </p>
            <div className="ml-[52px]">
              <div className="flex gap-3 p-4 rounded-md bg-emerald-50 dark:bg-emerald-900/10 border-l-[3px] border-emerald-500">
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
                <p className="text-[14px] text-zinc-950 dark:text-white leading-relaxed">
                  Copy the key and store it as{" "}
                  <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">
                    LELU_API_KEY
                  </code>{" "}
                  in your <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">.env</code> file. Never commit it to version control.
                </p>
              </div>
            </div>
          </div>
        </section>

        {/* Step 2 — Install */}
        <section>
          <div className="flex gap-5 mb-5">
            <div className="flex-none w-8 h-8 rounded-full border border-zinc-200 dark:border-white/[0.08] flex items-center justify-center text-[13px] font-semibold text-zinc-950 dark:text-white shrink-0 mt-0.5">
              2
            </div>
            <h2
              id="install"
              className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white pt-0.5"
            >
              Install the SDK
            </h2>
          </div>
          <div className="ml-[52px]">
            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-4">
              Add <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">lelu-agent-auth</code> to your project:
            </p>
            <div className="rounded-lg overflow-hidden border border-zinc-200 dark:border-white/[0.08] text-sm">
              <div className="px-4 py-2 bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08]">
                <span className="text-[12px] text-zinc-600 dark:text-zinc-400 font-mono">terminal</span>
              </div>
              <pre className="p-4 bg-white dark:bg-[#0A0B10] font-mono text-[13px] text-zinc-950 dark:text-zinc-200 overflow-x-auto">
{`npm install lelu-agent-auth
# or: pnpm add lelu-agent-auth  |  yarn add lelu-agent-auth`}
              </pre>
            </div>
          </div>
        </section>

        {/* Step 3 — Connect */}
        <section>
          <div className="flex gap-5 mb-5">
            <div className="flex-none w-8 h-8 rounded-full border border-zinc-200 dark:border-white/[0.08] flex items-center justify-center text-[13px] font-semibold text-zinc-950 dark:text-white shrink-0 mt-0.5">
              3
            </div>
            <h2
              id="connect"
              className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white pt-0.5"
            >
              Connect and authorize
            </h2>
          </div>
          <div className="ml-[52px]">
            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-4">
              The SDK talks to a Lelu engine. If <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">npx lelu-mcp start</code> is
              running on your machine, <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">lelu()</code> finds
              it automatically — its address and key live in{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">~/.lelu</code>, so
              there is nothing to configure:
            </p>
            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-4">
              This example targets that local engine.{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">npx lelu-mcp start</code>{" "}
              runs it with{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">CONFIDENCE_ALLOW_UNVERIFIED=true</code>, so it accepts a
              bare <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">confidence</code> number,
              and its starter policy sends anything matching{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">*payment*</code> to
              human review. The hosted cloud and a default self-hosted engine ignore a bare number: pass a
              confidence signal from your model&apos;s response instead, e.g.{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">context: {"{ signal: LeluClient.signalFrom.openai(completion) }"}</code>{" "}
              with an OpenAI completion requested with{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">logprobs: true</code>.
            </p>
            <div className="rounded-lg overflow-hidden border border-zinc-200 dark:border-white/[0.08] text-sm mb-5">
              <div className="px-4 py-2 bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08]">
                <span className="text-[12px] text-zinc-600 dark:text-zinc-400 font-mono">TypeScript</span>
              </div>
              <pre className="p-4 bg-white dark:bg-[#0A0B10] font-mono text-[13px] text-zinc-950 dark:text-zinc-200 leading-relaxed overflow-x-auto">
{`import { lelu } from "lelu-agent-auth";

// Zero-config: discovers the engine \`npx lelu-mcp start\` is running.
// For a Docker or self-hosted engine, pass its URL (an API key alone does not
// select one); the key falls back to LELU_API_KEY if you omit it, e.g.:
//   lelu({ baseUrl: "http://localhost:8083", apiKey: process.env.LELU_API_KEY })
// For the hosted cloud, pass its URL and your dashboard key:
//   lelu({ baseUrl: "${CLOUD_URL}", apiKey: process.env.LELU_API_KEY })
const auth = lelu();

const request = {
  tool: "refund_payment",
  // Accepted by the local engine (see above). For the hosted cloud or a
  // default engine, send context: { signal } instead.
  context: { confidence: 0.85 },
};
const result = await auth.authorize(request);

if (result.decision === "allow") {
  // proceed with the action
} else if (result.decision === "compute") {
  // redirected — run the safe tool with its safe args, never the original
  if (!result.safeTool) throw new Error("Redirected without a safe tool");
  // runTool(result.safeTool, result.safeArgs);
} else if (result.decision === "human_review") {
  // queued — wait for a reviewer, then re-check this exact request
  // against the approval (keyed by result.reviewId, not result.requestId).
  // On the hosted cloud, approve it on the Reviews page.
  const outcome = await auth.api.waitAndRedeem(result, request);
  if (!outcome.allowed) throw new Error(\`Not approved: \${outcome.reason}\`);
} else {
  throw new Error(\`Denied: \${result.reason}\`);
}`}
              </pre>
            </div>
            <div id="hosted-cloud" className="mb-5 flex gap-3 p-4 rounded-md bg-amber-50 dark:bg-amber-900/10 border-l-[3px] border-amber-500">
              <div className="text-[14px] text-zinc-950 dark:text-white leading-relaxed space-y-2">
                <p><strong>Using the hosted cloud ({CLOUD_URL})?</strong></p>
                <ul className="list-disc pl-5 space-y-1.5">
                  <li>
                    Set the base URL explicitly:{" "}
                    <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">baseUrl: &quot;{CLOUD_URL}&quot;</code> in TypeScript,{" "}
                    <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">base_url=&quot;{CLOUD_URL}&quot;</code> in Python. The SDKs do not pick the cloud from an API key alone.
                  </li>
                  <li>
                    <strong>The hosted engine requires a confidence signal.</strong> A call without one is denied
                    (&quot;no confidence signal detected&quot;), and a bare <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">confidence</code> number does not count.
                    Pass <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">context: {"{ signal }"}</code> built with{" "}
                    <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">LeluClient.signalFrom.openai(completion)</code>; see{" "}
                    <a href="/docs/confidence#providing-confidence" className="text-zinc-950 dark:text-white underline underline-offset-2 hover:opacity-70 transition-opacity">Confidence</a>.
                  </li>
                  <li>
                    Custom policies from the <a href="/policies" className="text-zinc-950 dark:text-white underline underline-offset-2 hover:opacity-70 transition-opacity">Policies</a> page are{" "}
                    <strong>not yet enforced on hosted calls</strong>. Hosted calls are evaluated against Lelu&apos;s default
                    cloud policy, which sends action names it does not know to human review; to enforce your own rules
                    today, self-host the engine.
                  </li>
                  <li>
                    A hosted <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">human_review</code> decision waits on the{" "}
                    <a href="/reviews" className="text-zinc-950 dark:text-white underline underline-offset-2 hover:opacity-70 transition-opacity">Reviews</a> page; approve it there or with a
                    reviewer key, and the agent&apos;s <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">waitAndRedeem</code> goes on. Standing grants and Slack buttons
                    need a self-hosted engine (see <a href="/docs/approvals#hosted-cloud" className="text-zinc-950 dark:text-white underline underline-offset-2 hover:opacity-70 transition-opacity">Approvals</a>).
                  </li>
                </ul>
              </div>
            </div>
            <p className="text-[14px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-5">
              The instance also exposes the full engine API under{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">auth.api</code>{" "}
              (tokens, review queue, audit, policies) and a mountable{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">auth.handler</code>{" "}
              for Next.js / Express routes. <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">createClient()</code>{" "}
              from earlier versions keeps working unchanged.
            </p>

            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-3">
              Or try the hosted API directly with your key. The hosted engine ignores a bare{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">confidence</code>{" "}
              number and only uses a{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">confidence_signal</code>,
              built from the token log-probs of the model response that proposed the call (the values
              below are placeholders). This is the hosted endpoint,{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">/api/v1/authorize</code>. The SDKs call the engine-shaped{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">POST /v1/agent/authorize</code> instead, which the hosted cloud and every engine serve:
            </p>
            <div className="rounded-lg overflow-hidden border border-zinc-200 dark:border-white/[0.08] text-sm">
              <div className="px-4 py-2 bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08]">
                <span className="text-[12px] text-zinc-600 dark:text-zinc-400 font-mono">bash</span>
              </div>
              <pre className="p-4 bg-white dark:bg-[#0A0B10] font-mono text-[13px] text-zinc-950 dark:text-zinc-200 leading-relaxed overflow-x-auto">
{`curl -X POST ${CLOUD_URL}/api/v1/authorize \\
  -H "Content-Type: application/json" \\
  -H "Authorization: Bearer $LELU_API_KEY" \\
  -d '{
    "tool": "refund_payment",
    "confidence_signal": { "provider": "openai", "token_logprobs": [-0.02, -0.11, -0.05] }
  }'`}
              </pre>
            </div>
          </div>
        </section>

        {/* Step 4 — Response */}
        <section>
          <div className="flex gap-5 mb-5">
            <div className="flex-none w-8 h-8 rounded-full border border-zinc-200 dark:border-white/[0.08] flex items-center justify-center text-[13px] font-semibold text-zinc-950 dark:text-white shrink-0 mt-0.5">
              4
            </div>
            <h2
              id="response"
              className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white pt-0.5"
            >
              Read the response
            </h2>
          </div>
          <div className="ml-[52px]">
            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-4">
              The hosted API evaluates the request against Lelu&apos;s default cloud policy (custom policies from the
              Policies page are not enforced on hosted calls yet) and returns one of four decisions. With a real API key,
              the curl call above returns:
            </p>
            <div className="rounded-lg overflow-hidden border border-zinc-200 dark:border-white/[0.08] text-sm mb-6">
              <div className="px-4 py-2 bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08]">
                <span className="text-[12px] text-zinc-600 dark:text-zinc-400 font-mono">json</span>
              </div>
              <pre className="p-4 bg-white dark:bg-[#0A0B10] font-mono text-[13px] text-zinc-950 dark:text-zinc-200 leading-relaxed overflow-x-auto">
{`{
  "requestId": "req_3f9a1c7e5b2d8046",
  "tool": "refund_payment",
  "decision": "allow",
  "reason": "action authorized",
  "rule": "engine",
  "providerSignalPresent": true,
  "quota": { "plan": "free", "used": 42, "limit": 1000 },
  "latencyMs": 41,
  "mode": "live",
  "keyId": "8c1d2e4f0a9b7c6d5e3f2a1b0c9d8e7f",
  "timestamp": "2026-12-05T10:34:21.512Z",
  "inputHash": "5b1f0c…",
  "outputHash": "e94a27…"
}`}
              </pre>
            </div>
            <p className="text-[14px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-6">
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">rule</code> is <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">&quot;engine&quot;</code> for every hosted call: the engine decides and
              does not name the rule. <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">requestId</code> is the event&apos;s <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">trace_id</code> in the
              audit log (<code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">GET /api/v1/audit?trace_id=…</code>). <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">riskScore</code> appears when the
              engine computes one, and a <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">compute</code> decision adds <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">safeTool</code> and{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">safeArgs</code>. A sandbox key (<code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">lelu_sk_sandbox_…</code>) never reaches the engine: it
              gets a demo evaluation with rule names such as <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">review:financial-ops</code> and{" "}
              <code className="font-mono text-[13px] px-1.5 py-0.5 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded">&quot;mode&quot;: &quot;sandbox&quot;</code>.
            </p>
            <dl className="space-y-3 text-[14px]">
              {[
                { field: 'decision: "allow"', desc: "Action is permitted — proceed immediately." },
                {
                  field: 'decision: "human_review"',
                  desc: "Action needs a human. The SDK decision carries a reviewId (reviewId in this REST response too) — wait on it with waitAndRedeem(decision, request). requestId is only the trace ID and is not a queue key. On the hosted cloud, approve or deny it on the Reviews page or with a reviewer key.",
                },
                {
                  field: 'decision: "deny"',
                  desc: "Blocked by policy — do not proceed. Inspect reason for details.",
                },
                {
                  field: 'decision: "compute"',
                  desc: "Redirected to a safe alternative — use safeTool and safeArgs instead of the original call.",
                },
              ].map((r) => (
                <div key={r.field} className="flex gap-3">
                  <code className="font-mono text-[12px] px-2 py-1 bg-zinc-100 dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded shrink-0 h-fit">
                    {r.field}
                  </code>
                  <span className="text-zinc-600 dark:text-zinc-400 leading-relaxed">{r.desc}</span>
                </div>
              ))}
            </dl>
          </div>
        </section>

        {/* Step 5 — Framework integrations */}
        <section>
          <div className="flex gap-5 mb-5">
            <div className="flex-none w-8 h-8 rounded-full border border-zinc-200 dark:border-white/[0.08] flex items-center justify-center text-[13px] font-semibold text-zinc-950 dark:text-white shrink-0 mt-0.5">
              5
            </div>
            <h2
              id="framework"
              className="text-[22px] font-bold tracking-[-0.02em] text-zinc-950 dark:text-white pt-0.5"
            >
              Add to your AI framework
            </h2>
          </div>
          <div className="ml-[52px]">
            <p className="text-[15px] text-zinc-600 dark:text-zinc-400 leading-[1.65] mb-4">
              Lelu ships framework wrappers so you can gate tool calls with one line:
            </p>
            <div className="rounded-lg overflow-hidden border border-zinc-200 dark:border-white/[0.08] text-sm mb-5">
              <div className="flex items-center gap-1 px-3 py-2 bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08]">
                <span className="text-[12px] text-zinc-600 dark:text-zinc-400">Vercel AI SDK</span>
              </div>
              <pre className="p-4 bg-white dark:bg-[#0A0B10] font-mono text-[13px] text-zinc-950 dark:text-zinc-200 leading-relaxed overflow-x-auto">
{`import { secureTool } from "lelu-agent-auth";
import { tool } from "ai";
import { z } from "zod";

// \`auth\` is the lelu() instance from step 3; auth.api is its LeluClient.
const processRefund = secureTool({
  client: auth.api,
  actor: "billing-agent",
  action: "refund:process",
  confidence: 0.9,
  tool: tool({
    description: "Process a customer refund",
    parameters: z.object({ orderId: z.string(), amount: z.number() }),
    execute: async ({ orderId, amount }) => ({ success: true }),
  }),
});`}
              </pre>
            </div>
            <ul className="space-y-2 text-[14px]">
              {[
                { href: "/docs/integrations/langchain", label: "LangChain integration →" },
                { href: "/docs/integrations/vercel-ai", label: "Vercel AI SDK integration →" },
                { href: "/docs/integrations/mcp", label: "MCP server →" },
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
      </div>

      {/* Prev / Next */}
      <div className="flex justify-between items-center pt-10 mt-14 border-t border-zinc-200 dark:border-white/[0.08]">
        <a
          href="/docs"
          className="flex items-center gap-2 text-[14px] font-medium text-zinc-950 dark:text-white hover:opacity-70 transition-opacity"
        >
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
            <path d="M19 12H5M12 19l-7-7 7-7" />
          </svg>
          Introduction
        </a>
        <a
          href="/docs/installation"
          className="flex items-center gap-2 text-[14px] font-medium text-zinc-950 dark:text-white hover:opacity-70 transition-opacity"
        >
          Installation
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
            <path d="M5 12h14M12 5l7 7-7 7" />
          </svg>
        </a>
      </div>
    </div>
  );
}
