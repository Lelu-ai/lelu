import type { Metadata } from "next";
import { TryInSandbox } from "@/components/docs/TryInSandbox";

export const metadata: Metadata = {
  title: "MCP Tool Call Authorization and Proxy",
  description:
    "Check Model Context Protocol tool calls with Lelu: as a tool, as an enforcing proxy in front of any MCP server, or inside your own server.",
};

export default function DocsMCP() {
  return (
    <div className="max-w-3xl">
      <div className="mb-10">
        <div className="inline-flex items-center gap-2 px-3 py-1 rounded-full bg-violet-100 dark:bg-violet-500/10 text-violet-700 dark:text-violet-400 text-sm font-medium mb-6">
          Integrations
        </div>
        <h1 className="text-4xl font-bold text-zinc-900 dark:text-white mb-4 tracking-tight">MCP</h1>
        <p className="text-lg text-zinc-600 dark:text-zinc-400 leading-relaxed">
          Gate Model Context Protocol tool calls through Lelu: as a tool your agent can call, as an
          enforcing proxy in front of any MCP server, or inside your own MCP server with the SDK.
        </p>
      </div>

      <div className="space-y-12">
        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">Zero-config local server</h2>
          <p className="text-zinc-600 dark:text-zinc-400 mb-4">
            The fastest way to try Lelu — no account, no Docker. On first run,{" "}
            <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">lelu-mcp</code>{" "}
            downloads the engine binary (cached in <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">~/.lelu/bin</code>),
            writes a starter policy to <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">~/.lelu/policy.yaml</code>,
            starts the engine locally, and exposes the{" "}
            <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">lelu_agent_authorize</code>{" "}
            tool to your agent.
          </p>
          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden mb-4">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">Claude Code</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">{`claude mcp add lelu -- npx -y lelu-mcp start --transport stdio --preset coding-agent`}</pre>
          </div>
          <p className="text-zinc-600 dark:text-zinc-400 mb-4">
            <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">--preset coding-agent</code>{" "}
            writes <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">~/.lelu/policy.coding-agent.yaml</code>{" "}
            instead: editing files, running tests, builds and local git are allowed; package installs,
            pushes, merges, deploys and anything touching secrets or env files go to human review;
            destructive and execution actions stay denied. Omit it for the general starter policy.
          </p>
          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden mb-4">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">claude_desktop_config.json / .cursor/mcp.json</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">{`{
  "mcpServers": {
    "lelu": {
      "command": "npx",
      "args": ["-y", "lelu-mcp", "start", "--transport", "stdio", "--preset", "coding-agent"]
    }
  }
}`}</pre>
          </div>
          <p className="text-zinc-600 dark:text-zinc-400">
            Already running an engine? Point at it instead with{" "}
            <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">--engine-url http://localhost:8083 --api-key &lt;key&gt;</code>{" "}
            (8083 is the host port Docker Compose maps the engine to) — no local engine is spawned
            when a URL is set.
          </p>
          <p className="text-zinc-600 dark:text-zinc-400 mt-4">
            The hosted cloud (<code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">--engine-url https://lelu-ai.com</code>) works with{" "}
            <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">lelu-mcp start</code> only, and only for calls that carry the tool&apos;s{" "}
            <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">consistency</code> signal: the cloud denies calls without a confidence signal.{" "}
            <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">proxy</code> and <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">gateway</code> need a local or self-hosted engine.
          </p>
        </section>

        <section>
          <h2 id="http-transport" className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">HTTP transport</h2>
          <p className="text-zinc-600 dark:text-zinc-400 mb-4">
            To serve MCP over HTTP/SSE instead of stdio, set{" "}
            <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">MCP_AUTH_TOKEN</code>{" "}
            (at least 16 characters) — the server refuses to start without it, because it holds the
            engine&apos;s API key. Clients must send the same token as an{" "}
            <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">Authorization: Bearer</code>{" "}
            header, or the server answers 401. It listens on 127.0.0.1 unless you set{" "}
            <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">MCP_BIND_ADDR</code>.
          </p>
          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">terminal</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">{`# Start the server with a token (add --engine-url/--api-key to use an existing engine)
export MCP_AUTH_TOKEN="$(openssl rand -hex 32)"
npx -y lelu-mcp start --transport http --port 3001

# Connect Claude Code, presenting the same token
claude mcp add --transport sse lelu http://localhost:3001/sse \\
  --header "Authorization: Bearer $MCP_AUTH_TOKEN"`}</pre>
          </div>
        </section>

        <section>
          <h2 id="tool-vs-proxy" className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">A tool is not enforcement</h2>
          <p className="text-zinc-600 dark:text-zinc-400 mb-4">
            The <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">lelu_agent_authorize</code> tool only helps when the model chooses to call it. A
            prompt-injected or careless agent can skip it. To make every tool call go through Lelu, put the
            proxy in front of the MCP server, or use the 
            <a href="/docs/integrations/claude-code-plugin" className="text-blue-600 dark:text-blue-400 hover:underline">Claude Code and Codex hooks</a>.
          </p>
        </section>

        <section>
          <h2 id="proxy" className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">Enforce on another MCP server: lelu-mcp proxy</h2>
          <p className="text-zinc-600 dark:text-zinc-400 mb-4">
            Your MCP client starts the proxy instead of the server, and the proxy starts the server. Every 
            <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">tools/call</code> is authorized before it is forwarded:
          </p>
          <ul className="mb-4 space-y-1 text-zinc-600 dark:text-zinc-400">
            <li>• <strong>allow:</strong> the call is forwarded.</li>
            <li>• <strong>deny:</strong> the client gets an error result with the reason; the server never sees the call.</li>
            <li>• <strong>human_review:</strong> the call is held until a person resolves the review, then the approval is redeemed against the exact same call and forwarded.</li>
            <li>• <strong>compute:</strong> the redirect&apos;s tool runs with its arguments instead of the original.</li>
          </ul>
          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden mb-4">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">Claude Code</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">{`claude mcp add filesystem -- npx -y lelu-mcp proxy --server-name filesystem \\
  --preset coding-agent -- npx -y @modelcontextprotocol/server-filesystem "$PWD"`}</pre>
          </div>
          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden mb-4">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">claude_desktop_config.json / .cursor/mcp.json</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">{`{
  "mcpServers": {
    "filesystem": {
      "command": "npx",
      "args": ["-y", "lelu-mcp", "proxy", "--server-name", "filesystem", "--",
               "npx", "-y", "@modelcontextprotocol/server-filesystem", "/path/to/project"]
    }
  }
}`}</pre>
          </div>
          <ul className="mb-4 space-y-1 text-zinc-600 dark:text-zinc-400">
            <li>• <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">--server-name</code> names the server the engine pins tool definitions under; a tool whose description or schema changes later is flagged.</li>
            <li>• <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">--actor</code> (default <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">mcp_proxy</code>), <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">--confidence</code> (default 1, or <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">none</code>) and <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">--review-timeout</code> (default 300000 ms). The engine options of <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">start</code> also apply.</li>
            <li>• If the engine can&apos;t be reached, a review isn&apos;t resolved in time, or a redirect names a tool the server doesn&apos;t offer, the call is blocked.</li>
            <li>• Only <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">tools/call</code> is checked; resources and prompts pass through. The server runs without the proxy&apos;s <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">LELU_*</code> variables.</li>
          </ul>
          <p className="text-zinc-600 dark:text-zinc-400">
            Full options: the 
            <a href="https://github.com/Lelu-ai/lelu/blob/main/docs/MCP_SERVER.md#enforce-on-another-mcp-server-lelu-mcp-proxy" className="text-blue-600 dark:text-blue-400 hover:underline" target="_blank" rel="noopener noreferrer">lelu-mcp reference</a>.
            Step by step with a real server:{" "}
            <a href="/docs/guides/github-mcp-approval" className="text-blue-600 dark:text-blue-400 hover:underline">add human approval to the GitHub MCP server</a>.
          </p>
        </section>

        <section>
          <h2 id="gateway" className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">Several servers behind one endpoint: lelu-mcp gateway</h2>
          <p className="text-zinc-600 dark:text-zinc-400 mb-4">
            <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">lelu-mcp gateway</code> puts several MCP servers (commands it starts, or remote URLs) behind one endpoint,
            each gated the way <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">lelu-mcp proxy</code> gates one. Tools are renamed <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">server__tool</code>, and the
            engine gets the server&apos;s name and labels as <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">resource.mcp_server</code> and <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">resource.mcp_label_&lt;key&gt;</code>,
            so a policy rule can apply to one server only. It runs over stdio for one desktop client, or as a shared
            Streamable HTTP service with bearer-token client auth.
          </p>
          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden mb-4">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">gateway.json</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">{`{
  "servers": {
    "files": { "command": "npx", "args": ["-y", "@modelcontextprotocol/server-filesystem", "/srv/project"] },
    "github": {
      "url": "https://api.githubcopilot.com/mcp/",
      "headers": { "Authorization": "Bearer \${GITHUB_TOKEN}" },
      "labels": { "env": "prod" }
    }
  }
}`}</pre>
          </div>
          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden mb-4">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">Terminal</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">{`# Desktop: one client over stdio
claude mcp add lelu-gateway -- npx -y lelu-mcp gateway --config /path/to/gateway.json

# Shared service: Streamable HTTP at /mcp, clients send a bearer token
LELU_GATEWAY_TOKENS="$(openssl rand -hex 24)" npx -y lelu-mcp gateway \\
  --config gateway.json --transport http --host 0.0.0.0 --engine-url http://lelu-engine:8082`}</pre>
          </div>
          <ul className="mb-4 space-y-1 text-zinc-600 dark:text-zinc-400">
            <li>• A tool name offered by two servers (shadowing) is logged; with <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">&quot;shadowing&quot;: &quot;block&quot;</code> only the first server keeps it. Names that collide after namespacing are left out and refused.</li>
            <li>• A server the gateway starts gets a minimal environment (<code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">PATH</code>, <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">HOME</code>, locale, temp dir, proxy and CA settings) plus its own <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">env</code> and <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">inheritEnv</code>, never the gateway&apos;s other variables, so one server can&apos;t read another&apos;s token.</li>
            <li>• A server that fails is left out of <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">tools/list</code> and reconnected in the background; calls to it get an error result and the other servers keep working.</li>
            <li>• Over HTTP it refuses to listen on anything but loopback without client tokens. <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">sdk/mcp/Dockerfile.gateway</code> builds the image, and the Helm chart deploys it with <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">mcpGateway.enabled</code>.</li>
          </ul>
          <p className="text-zinc-600 dark:text-zinc-400">
            Config format and options: the{" "}
            <a href="https://github.com/Lelu-ai/lelu/blob/main/docs/MCP_SERVER.md#several-servers-behind-one-endpoint-lelu-mcp-gateway" className="text-blue-600 dark:text-blue-400 hover:underline" target="_blank" rel="noopener noreferrer">lelu-mcp reference</a>.
          </p>
        </section>

        <section>
          <h2 id="reviewer-key" className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">Approving reviews</h2>
          <p className="text-zinc-600 dark:text-zinc-400">
            <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">lelu-mcp start</code> generates a reviewer key and keeps it in 
            <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">~/.lelu/engine.reviewer.key</code>. Approving or denying a review needs it in the 
            <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">X-Lelu-Reviewer-Key</code> header, so the agent&apos;s API key alone can&apos;t approve its own
            request. Keep the key away from the agent: an agent with shell access as the same user, or an MCP server
            that can read your home directory, could read the file, and <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">lelu-mcp start</code> warns about this at each start.
          </p>
          <p className="text-zinc-600 dark:text-zinc-400 mt-4">
            To keep the secret off the machine, run <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">npx -y lelu-mcp reviewer-key</code> in your own terminal. It
            prints a new secret once, keeps only its SHA-256 in <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">~/.lelu/engine.reviewer.sha256</code>, deletes
             <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">engine.reviewer.key</code>, and the engine is then started with <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">LELU_REVIEWER_KEY_HASHES</code>,
            so nothing on the machine approves a review. Save the secret somewhere the agent can&apos;t read and restart
            your MCP client. An agent that can write as you can still edit <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">~/.lelu</code>; against that, run the
            engine as another user and use <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">--engine-url</code>. See the 
            <a href="https://github.com/Lelu-ai/lelu/blob/main/docs/MCP_SERVER.md#keep-the-reviewer-secret-out-of-the-agents-reach" className="text-blue-600 dark:text-blue-400 hover:underline" target="_blank" rel="noopener noreferrer">lelu-mcp reference</a>.
          </p>
        </section>

        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">Self-hosted middleware</h2>
          <div className="mb-4">
            <TryInSandbox tool="delete_file" context="path=/tmp/data.csv" />
          </div>
          <p className="text-zinc-600 dark:text-zinc-400 mb-4">
            Embed Lelu authorization directly in your MCP server using the SDK.
          </p>
          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">server.ts</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">{`import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import { createClient } from "lelu-agent-auth";
import { promises as fs } from "node:fs";
import { z } from "zod";

const lelu = createClient({
  baseUrl: process.env.LELU_BASE_URL, // your engine, e.g. http://localhost:8083
  apiKey: process.env.LELU_API_KEY,
});
const server = new McpServer({ name: "my-server", version: "1.0.0" });

server.tool("delete_file", { path: z.string() }, async ({ path }) => {
  const { decision, reason } = await lelu.authorize({ actor: "file-agent", tool: "delete_file", args: { path } });

  // Run only on a plain allow. human_review and compute must not fall through.
  if (decision !== "allow") {
    return { content: [{ type: "text", text: \`Not run (\${decision}): \${reason}\` }], isError: true };
  }

  await fs.unlink(path);
  return { content: [{ type: "text", text: \`Deleted \${path}\` }] };
});`}</pre>
          </div>
        </section>

        <section>
          <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">Policy example</h2>
          <p className="text-zinc-600 dark:text-zinc-400 mb-4">
            Write rules against your MCP tool names. The action the policy sees is the tool&apos;s name:
          </p>
          <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
            <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
              <span className="text-xs text-zinc-500 font-mono">policy.yaml</span>
            </div>
            <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">{`rules:
  - id: no-deletes
    match: "delete_file"
    decision: deny
    reason: "Never delete files via MCP"
  - id: review-email
    match: "send_email"
    decision: human_review
    reason: "A person approves outgoing email"
  - id: reads-ok
    match: "read_*"
    decision: allow`}</pre>
          </div>
        </section>
      </div>

      <div className="flex justify-between items-center pt-12 mt-12 border-t border-zinc-200 dark:border-white/10">
        <a href="/docs/integrations/strands" className="inline-flex items-center gap-2 text-sm font-medium text-zinc-600 dark:text-zinc-400 hover:text-zinc-900 dark:hover:text-white transition-colors">
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2"><path d="M19 12H5M12 19l-7-7 7-7" /></svg>
          Previous: Strands Agents
        </a>
        <a href="/docs/integrations/claude-code-plugin" className="inline-flex items-center gap-2 text-sm font-medium text-zinc-900 dark:text-white hover:text-blue-600 dark:hover:text-blue-400 transition-colors">
          Next: Claude Code Plugin
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2"><path d="M5 12h14M12 5l7 7-7 7" /></svg>
        </a>
      </div>
    </div>
  );
}
