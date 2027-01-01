#!/usr/bin/env node
/**
 * lelu-mcp CLI
 *
 * Usage:
 *   npx lelu-mcp start [options]
 *   npx lelu-mcp setup [--claude] [--codex] [--uninstall] [--yes] [--dry-run]
 *   npx lelu-mcp add [target] [options]
 *   npx lelu-mcp proxy [options] -- <mcp server command> [args...]
 *   npx lelu-mcp proxy [options] --url https://host/mcp [--header 'Name: value' ...]
 *   npx lelu-mcp gateway --config gateway.json [--transport stdio|http] [options]
 *   npx lelu-mcp approve|deny [review-id] [--note <text>]
 *   npx lelu-mcp reviewer-key [--stdin] [--allow-pipe] [--format sha256|scrypt]
 *
 * Zero-config: with no --engine-url / LELU_ENGINE_URL, lelu-mcp downloads the
 * engine binary on first run (cached in ~/.lelu/bin), starts it locally with a
 * starter policy (~/.lelu/policy.yaml), and connects to it. No account needed.
 *
 * Options:
 *   --engine-url  <url>   Lelu Engine base URL (default: run a local engine)
 *   --api-key     <key>   Lelu Engine API key  (or set LELU_API_KEY env var); not
 *                         used with the local engine, which has its own key
 *   --timeout     <ms>    Request timeout in ms  (default: 10000)
 *   --no-local            Never spawn a local engine; use http://localhost:8082
 *   --preset      <name>  Starter policy preset: general | coding-agent (default: general)
 *   --audit-file  <path>  Local engine only: write audit events to this file
 *                         instead of relaying them on stderr (engine 0.4.4+)
 *
 * If the local engine can't start, lelu-mcp exits; it only uses another
 * engine when asked to (--engine-url, LELU_ENGINE_URL or --no-local).
 *
 * Environment variables:
 *   LELU_ENGINE_URL      Lelu Engine base URL (disables local mode)
 *   LELU_API_KEY         Lelu Engine API key (ignored in local mode)
 *   LELU_HOME            Local data dir (default ~/.lelu)
 *   LELU_ENGINE_BINARY   Use a locally built engine binary (skips download)
 *   LELU_ENGINE_VERSION  Engine release to run, or "latest" (default: the one
 *                        this lelu-mcp was released with)
 *   LELU_ALLOW_INSECURE_ENGINE  "true": same as --allow-insecure-engine
 *   LELU_POLICY_PATH     Policy file for the local engine (default ~/.lelu/policy.yaml)
 *   LELU_POLICY_PRESET   Starter policy preset: general | coding-agent
 *   LELU_AUDIT_LOG_PATH  Same as --audit-file; the flag wins if both are set
 *   LELU_SCAN_OUTPUT     proxy: "off" disables output scanning (default on)
 *   LELU_REDACT_OUTPUT   proxy: off | secrets | all; same as --redact-output
 *   LELU_CANARIES        proxy: "off" is the same as --no-canaries
 *   LELU_VALUE_LABELS    proxy: "off" is the same as --no-value-labels
 *   LELU_IMAGE_ALLOWLIST proxy: hosts images in server output may load from
 *   HTTPS_PROXY / HTTP_PROXY / NO_PROXY  Proxy for the engine download
 */

import { runAdd } from "./add.js";
import { LELU_MCP_VERSION, NO_DECISION, runStdio, runHttp } from "./server.js";
import { COMMANDS, engineUrlError, hostedCloudError, insecureEngineError, isHostedCloud, optionError, parseArgs, type Command } from "./options.js";
import { chatReviewerKey } from "./chat-approval.js";
import { describeUpstream, httpEngine, parseInjectCredentialSpec, runProxy, type InjectCredentialSpec } from "./proxy.js";
import { httpReviewApi } from "./chat-approval.js";
import { checkTokens, loadGatewayConfig, parseEnvTokens, type GatewayConfig } from "./gateway-config.js";
import { Gateway, gatewayListenError, runGatewayHttp, runGatewayStdio } from "./gateway.js";
import { parseHostList } from "./sanitize.js";
import { REDACT_MODES, type RedactMode } from "./sensitive.js";
import { resolveRemoteUpstream, type UpstreamSpec } from "./upstream.js";
import {
  engineIsHealthy, leluHome, startLocalEngine, type LocalEngine, type StartLocalEngineOptions,
} from "./local-engine.js";
import { runReviewerKey } from "./reviewer-key.js";
import { runReview } from "./review.js";
import { runSetup } from "./setup.js";
import { runAudit } from "./audit.js";
import { reportOptionError, runReport } from "./report.js";
import { chooseEngineApiKey } from "./engine-key.js";

// ─── Repeatable options ───────────────────────────────────────────────────────

/** Every value of a repeatable option (--header a --header b). */
function flagValues(argv: string[], name: string): string[] {
  const out: string[] = [];
  for (let i = 0; i < argv.length; i++) {
    if (argv[i] !== `--${name}`) continue;
    const next = argv[i + 1];
    if (next === undefined || next.startsWith("--")) {
      console.error(`--${name} needs a value`);
      process.exit(1);
    }
    out.push(next);
    i++;
  }
  return out;
}

function printHelp() {
  console.error(`
lelu-mcp — Model Context Protocol server for Lelu

Usage:
  npx lelu-mcp start [options]
  npx lelu-mcp setup [--claude] [--codex] [--uninstall] [--yes] [--dry-run]
  npx lelu-mcp audit [--json | --html]
  npx lelu-mcp audit --report --engine-url <url> [--host <name>] [--dry-run]
  npx lelu-mcp add [target] [options]
  npx lelu-mcp proxy [options] -- <mcp server command> [args...]
  npx lelu-mcp proxy [options] --url https://host/mcp [--header 'Name: value' ...]
  npx lelu-mcp gateway --config gateway.json [--transport stdio|http] [options]
  npx lelu-mcp approve [review-id] [--note <text>]
  npx lelu-mcp deny [review-id] [--note <text>]
  npx lelu-mcp reviewer-key [--stdin] [--allow-pipe] [--format sha256|scrypt]
  npx lelu-mcp --version

Zero-config: with no --engine-url, lelu-mcp downloads the Lelu engine on first
run (cached in ~/.lelu/bin), starts it locally with a starter policy at
~/.lelu/policy.yaml, and connects to it. No account or registration needed.
"start" over stdio answers the MCP client while that download is running; tool
calls return an error until the engine is ready.

Options:
  --engine-url <url>    Lelu Engine base URL (default: run a local engine)
  --api-key    <key>    Lelu Engine API key  (or LELU_API_KEY env var). Ignored when
                        lelu-mcp runs the local engine, which uses its own key
  --timeout    <ms>     Request timeout in ms  (default: 10000)
  --transport  <mode>   Transport mode: stdio | http  (default: stdio)
  --port       <port>   HTTP port when --transport=http  (default: 3001)
  --no-local            Never spawn a local engine; use the one on localhost:8082
  --preset     <name>   Starter policy preset: general | coding-agent  (default: general)
                        coding-agent allows edit/test/build, sends installs, pushes
                        and deploys to human review; written to ~/.lelu/policy.coding-agent.yaml
  --audit-file <path>   Local engine only: the engine writes its audit events to this
                        file (created 0600, appended to) and they are no longer
                        relayed on stderr. A leading ~ is expanded, and a relative
                        path is resolved against the current directory (in an MCP
                        host config, give an absolute or ~/ path). Needs engine
                        0.4.4 or newer; lelu-mcp exits if the engine is older.
                        LELU_AUDIT_LOG_PATH does the same; the flag wins. Not valid with --engine-url,
                        LELU_ENGINE_URL or --no-local: set it on that engine instead
  --allow-insecure-engine
                        Allow a plain http:// engine URL to a host that isn't
                        this machine or a private name such as "engine" or
                        "lelu.internal" (or LELU_ALLOW_INSECURE_ENGINE=true)

If the local engine can't be started, lelu-mcp exits with the reason. It only
talks to an engine elsewhere when you ask for one (--engine-url, LELU_ENGINE_URL
or --no-local).

Setup command: installs the Lelu hook into Claude Code and Codex CLI, so every
tool call is checked before it runs, whatever the model decides. ("add" gives
the agent MCP tools it may choose to call.) Shows what it will change and asks
first. Starts in shadow mode, which records and blocks nothing. Linux and macOS.
  --claude, --codex    Only this agent (default: each one found)
  --uninstall          Remove only what setup added; your own hooks and Lelu's
                       ledger, mode and rules stay
  --yes                Don't ask before making the changes
  --dry-run            Only show the changes

Audit command: reports what the coding agents on this machine can reach and what
nothing checks, with a fix for each finding. Reads their config files only: it
changes nothing, starts nothing and, without --report, makes no network request.
It never prints or sends a secret's value.
  --json               Print the report as JSON
  --html               Print it as one self-contained page: audit --html > audit.html
  --report             Instead, send the MCP servers and Skills it finds to the engine
                       at --engine-url (or LELU_ENGINE_URL), which lists them in
                       GET /v1/nhi as enforced or unenforced. Needs the engine's
                       admin key (--api-key or LELU_API_KEY)
  --host <name>        Name to report this machine under (default: its hostname)
  --dry-run            With --report: print what would be sent, and send nothing

Add command options (prints the config; notes on where it goes go to stderr):
  --cursor             Cursor config (.cursor/mcp.json)
  --claude             Claude Code command
  --open-code          Open Code config (opencode.json)
  --vscode             VS Code config (.vscode/mcp.json)
  --manual             Generic mcpServers config (default)
  --mode <mode>        stdio | sse  (default: stdio — runs
                       "npx -y lelu-mcp start --transport stdio --preset coding-agent")
  --preset <name>      Preset for the stdio command (default: coding-agent)
  --url <url>          SSE endpoint for --mode sse (default: http://localhost:3003/sse,
                       the port Docker Compose publishes; the config includes an
                       "Authorization: Bearer <MCP_AUTH_TOKEN>" header to fill in)
  --write              Add the server to .cursor/mcp.json, .vscode/mcp.json or
                       ./opencode.json in the current directory, keeping the
                       servers already there

Approve and deny commands: answer a call that is held for review by a local
engine, whichever MCP server entry started it. Run them in your own terminal;
they refuse to run without one. With no review ID they list what is waiting.
  --note <text>        Recorded with the answer

Reviewer key command: by default the local engine's reviewer secret is kept in
~/.lelu/engine.reviewer.key, which an agent running as your OS user can read
and use to approve its own held calls. Run this in your own terminal to print a
new secret once and keep only its SHA-256 in ~/.lelu/engine.reviewer.sha256
(the plaintext file is deleted). Restart lelu-mcp to apply it.
  --stdin                 Hash a secret read from stdin (16+ chars) instead of
                          generating one; nothing is printed. Use a random secret:
                          a guessable one can be found from its SHA-256
  --allow-pipe            Print the generated secret even when stdout is not a terminal
  --format <f>            sha256 (default) or scrypt: a salted, slow digest that a
                          guessable secret needs. Needs an engine newer than 0.4.4,
                          which refuses to start with it otherwise

Proxy command (enforcing): wraps another MCP server and authorizes every
tools/call with the engine before forwarding it. Denied calls never reach the
server; human_review holds the call until a person resolves it; compute runs
the redirect's tool instead. The engine options above apply. Give either
"-- <command>" (the proxy starts the server) or --url (a remote server).
  --url <url>             Remote MCP server (Streamable HTTP, or HTTP+SSE if that is
                          all it speaks). Must be https:// except for localhost,
                          127.0.0.1 and ::1
  --header 'Name: value'  HTTP header sent to the remote server; repeatable. \${VAR}
                          in the value is replaced with that environment variable,
                          so secrets stay out of the config. Values are never logged
  --allow-insecure-http   Allow a plain http:// --url to a host that isn't loopback
  --server-name <name>    Name tool definitions are pinned under (default: the
                          command, or the URL's origin and path for --url)
  --actor <name>          Actor sent to the engine (default: mcp_proxy)
  --confidence <0-1|none> Confidence reported for every call (default: 1). The
                          proxy has no real confidence signal, so with 1 any
                          confidence threshold in your policy never fires; none
                          lets the engine's missing-signal mode decide
  --review-timeout <ms>   How long to hold a call for human review (default: 300000)
  --approve-in-chat       Also ask about a held call in the MCP client, if it can show
                          prompts. Local engine only, and only while the reviewer
                          key file exists (not after "lelu-mcp reviewer-key"). An
                          approval is only as trustworthy as the client: some can
                          be set to answer prompts without asking you
  --no-scan-output        Don't send tool output, resource and prompt text to the
                          engine's injection scan (or LELU_SCAN_OUTPUT=off). Output
                          is still wrapped in <untrusted_tool_output> and image-stripped
  --redact-output <mode>  What to replace with [lelu-redacted:TYPE] in server output
                          (or LELU_REDACT_OUTPUT): secrets (default; keys, tokens,
                          passwords), all (also emails, phone, card, IBAN and US
                          social security numbers) or off
  --no-canaries           Don't mark each piece of server output with a canary, whose
                          appearance in a later call's arguments sends that call to
                          review (or LELU_CANARIES=off)
  --no-value-labels       Don't label calls whose arguments repeat a secret or text from
                          earlier output; policies read the labels as value_labels
                          (or LELU_VALUE_LABELS=off)
  --allow-image-hosts <h> Comma-separated hosts that images in server output may
                          load from (or LELU_IMAGE_ALLOWLIST; default: none, so
                          every remote image is replaced with a placeholder)
  --inject-credential <s> Inject a vault credential at execution time (repeatable),
                          e.g. github:header=Authorization or github:env=GITHUB_TOKEN.
                          Requires LELU_PROXY_KEY (or --proxy-api-key). Note: if the
                          proxy runs as the same OS user as an agent with shell
                          access, the agent can read LELU_PROXY_KEYS from config/env
                          and fetch tokens for its own allowed calls; to keep tokens
                          fully away from the agent, run the proxy as a separate OS
                          user or on another host.
  --user-id <id>          User identity for vault credential injection (default: "default";
                          also sent as acting_for on authorize requests)

Gateway command: several MCP servers behind one endpoint, each gated like
"proxy" gates one. Servers, labels, client tokens and the listen address come
from a JSON config (see docs/MCP_SERVER.md). Tools are named server__tool; the server
name and labels reach policy as resource.mcp_server and resource.mcp_label_<key>.
A server that fails is left out and reconnected; the others keep working.
  --config <file>         Gateway config (or LELU_GATEWAY_CONFIG)
  --transport stdio|http  stdio (default) for one desktop client; http serves
                          Streamable HTTP at listen.path (default /mcp) for many
  --host <addr>           HTTP listen address (or MCP_BIND_ADDR; default 127.0.0.1).
                          Anything but loopback needs client tokens
  --port <port>           HTTP port (or MCP_PORT; default listen.port or 3002)
  --actor <name>          Actor for clients whose token names none (default mcp_gateway)
  --confidence, --review-timeout, --no-scan-output, --redact-output,
  --no-canaries, --no-value-labels, --allow-image-hosts, --user-id, --filter-tools: as for proxy. --approve-in-chat: stdio only
  LELU_GATEWAY_TOKENS     Client bearer tokens, comma-separated, each "token" or
                          "actor:token" (16+ chars), added to auth.tokens

Tools exposed to the AI agent:
  lelu_agent_authorize   Authorize an agent action (confidence-aware)
  lelu_authorize         Authorize a human user action
  lelu_mint_token        Mint a short-lived scoped JWT
  lelu_revoke_token      Revoke a JIT token immediately
  lelu_get_review        Read a human-review item's status by review_id
  lelu_health            Check Engine health

Examples:
  # Zero-config: download + run a local engine, no account needed
  npx lelu-mcp start

  # Start with a custom Engine URL and API key
  npx lelu-mcp start --engine-url http://lelu.internal:8082 --api-key sk_live_xxx

  # Cursor / Claude Desktop config (.cursor/mcp.json or claude_desktop_config.json):
  # {
  #   "mcpServers": {
  #     "lelu": {
  #       "command": "npx",
  #       "args": ["-y", "lelu-mcp", "start", "--transport", "stdio", "--preset", "coding-agent"]
  #     }
  #   }
  # }

  # Put Lelu in front of another MCP server (every tool call is authorized)
  npx lelu-mcp proxy --server-name filesystem --preset coding-agent -- \
    npx -y @modelcontextprotocol/server-filesystem /path/to/project

  # Put Lelu in front of a remote MCP server; the token comes from the environment
  npx lelu-mcp proxy --url https://mcp.example.com/mcp \\
    --header 'Authorization: Bearer \${EXAMPLE_TOKEN}'

  # Print client setup snippets
  npx lelu-mcp add --cursor
  npx lelu-mcp add --claude
  npx lelu-mcp add --open-code
  npx lelu-mcp add --vscode

  # Add lelu to the Cursor config of the project in the current directory
  npx lelu-mcp add --cursor --write

  # Point Cursor at the Docker Compose HTTP/SSE server instead
  npx lelu-mcp add --cursor --mode sse
`);
}

// ─── Serving ──────────────────────────────────────────────────────────────────

// On stderr, so it doesn't pollute the MCP stdio stream.
function printServerBanner(i: { engineUrl: string; apiKey?: string; timeoutMs: number; transport: string }) {
  console.error(`[lelu-mcp] Starting MCP server`);
  console.error(`[lelu-mcp]   Engine URL : ${i.engineUrl}`);
  console.error(`[lelu-mcp]   API key    : ${i.apiKey ? "***" + i.apiKey.slice(-4) : "(none)"}`);
  console.error(`[lelu-mcp]   Timeout    : ${i.timeoutMs}ms`);
  console.error(`[lelu-mcp]   Transport  : ${i.transport}`);
  if (isHostedCloud(i.engineUrl)) {
    console.error(
      `[lelu-mcp] The hosted cloud denies calls without a confidence signal and ignores a self-reported "confidence". ` +
      `The agent has to send "consistency". Token tools and lelu_authorize are not offered: the cloud does not serve them.`,
    );
  }
}

// No fallback to whatever happens to answer on localhost:8082: that would send
// authorization decisions to an engine the user never chose (with a policy and
// key they never set), noted only on stderr. Using another engine takes an
// explicit --engine-url / LELU_ENGINE_URL or --no-local. The caller exits, so
// the MCP host shows the failure.
function reportLocalEngineFailure(err: unknown) {
  console.error(`[lelu-mcp] Could not start a local engine: ${err instanceof Error ? err.message : err}`);
  console.error(
    `[lelu-mcp] Exiting. Fix the error above, or to use an engine you run yourself pass ` +
    `--engine-url <url> --api-key <key> (or set LELU_ENGINE_URL / LELU_API_KEY).`
  );
}

/**
 * Serves MCP over stdio at once, while the local engine is still being
 * downloaded and started.
 *
 * MCP clients give a server 30 to 60 seconds to answer `initialize`. The first
 * run downloads the engine, which on a slow connection takes minutes, so
 * waiting for it first made the client give up. Tool calls wait for the engine
 * up to the request timeout, then fail saying how far it is: an error, never
 * a decision.
 */
async function serveWhileEngineStarts(
  startEngine: (opts: StartLocalEngineOptions) => Promise<{ engine: LocalEngine; apiKey?: string }>,
  timeoutMs: number,
): Promise<never> {
  let status = "starting";
  let running: LocalEngine | undefined;
  const started = startEngine({ restart: true, onStatus: (s) => { status = s; } }).then((s) => {
    running = s.engine;
    status = "restarting the engine after it stopped";
    printServerBanner({ engineUrl: s.engine.url, apiKey: s.apiKey, timeoutMs, transport: "stdio" });
    console.error(`[lelu-mcp] Listening on stdio…`);
    return s;
  });
  started.catch((err) => {
    reportLocalEngineFailure(err);
    // Let calls that were waiting for the engine get their error first.
    setTimeout(() => process.exit(1), 100);
  });

  const resolveEngine = async () => {
    let timer: NodeJS.Timeout | undefined;
    const tooLong = new Promise<never>((_, reject) => {
      timer = setTimeout(
        () => reject(new Error(`The Lelu engine is not ready yet (${status}). ${NO_DECISION} Try again shortly.`)),
        timeoutMs,
      );
    });
    try {
      return await Promise.race([
        (async () => {
          const { engine, apiKey } = await started;
          await engine.whenReady();
          return { engineUrl: engine.url, apiKey };
        })(),
        tooLong,
      ]);
    } finally {
      clearTimeout(timer);
    }
  };

  const { requests } = await runStdio({ timeoutMs, resolveEngine });
  // Nobody asked for anything (`lelu-mcp start </dev/null`): finish starting,
  // which downloads the engine for next time and reports what is wrong with
  // the setup. If it fails, the handler above exits.
  if (requests === 0) await started.catch(() => new Promise<never>(() => {}));
  if (!running) {
    console.error(`[lelu-mcp] The client left before the engine was ready (${status}). A partial download is kept and continues next time.`);
    process.exit(0);
  }
  // The client closed stdin: nobody is left to serve. Stop the engine and exit
  // rather than lingering until SIGTERM, but let it write out its remaining
  // audit events first.
  console.error(`[lelu-mcp] stdin closed by the client; shutting down.`);
  await running.stopAndWait();
  process.exit(0);
}

// ─── Gate settings shared by proxy and gateway ────────────────────────────────

const OFF = ["off", "false", "0", "no"];

/** The gate settings proxy and gateway take from flags and env; exits on a bad value. */
function gateFlags(flags: Record<string, string>) {
  const confFlag = flags["confidence"] ?? "1";
  const confidence = confFlag === "none" ? undefined : Number(confFlag);
  if (confidence !== undefined && !(confidence >= 0 && confidence <= 1)) {
    console.error(`--confidence must be a number from 0 to 1, or none; got: ${confFlag}`);
    process.exit(1);
  }
  const reviewTimeoutMs = flags["review-timeout"] ? parseInt(flags["review-timeout"], 10) : 300_000;
  if (isNaN(reviewTimeoutMs) || reviewTimeoutMs < 1) {
    console.error("--review-timeout must be a positive integer (milliseconds)");
    process.exit(1);
  }
  const isOn = (flag: string, env: string) =>
    flags[flag] !== "true" && !OFF.includes((process.env[env] ?? "").trim().toLowerCase());
  const scanOutputs = isOn("no-scan-output", "LELU_SCAN_OUTPUT");
  const canaries = isOn("no-canaries", "LELU_CANARIES");
  const valueLabels = isOn("no-value-labels", "LELU_VALUE_LABELS");
  if (flags["allow-image-hosts"] === "true") {
    console.error("--allow-image-hosts needs a comma-separated list of hosts");
    process.exit(1);
  }
  const imageAllowlist = parseHostList(flags["allow-image-hosts"] ?? process.env["LELU_IMAGE_ALLOWLIST"]);
  const redactOutput = (flags["redact-output"] ?? (process.env["LELU_REDACT_OUTPUT"] || "secrets")).trim().toLowerCase() as RedactMode;
  if (!REDACT_MODES.includes(redactOutput)) {
    console.error(`${flags["redact-output"] !== undefined ? "--redact-output" : "LELU_REDACT_OUTPUT"} must be one of ${REDACT_MODES.join(", ")}; got: ${redactOutput}`);
    process.exit(1);
  }
  const filterToolsEnv = (process.env["LELU_FILTER_TOOLS"] ?? "").trim().toLowerCase();
  const filterToolsFlag = (flags["filter-tools"] ?? "").trim().toLowerCase();
  const filterTools = !OFF.includes(filterToolsFlag) && !OFF.includes(filterToolsEnv);
  return { confidence, reviewTimeoutMs, scanOutputs, redactOutput, canaries, valueLabels, imageAllowlist, filterTools };
}

// ─── Main ─────────────────────────────────────────────────────────────────────

const MIN_NODE_MAJOR = 20;

async function main() {
  const args    = process.argv.slice(2);
  const command = args[0];

  // npx only warns about package.json "engines", in a block that is easy to
  // miss among install output, so say it plainly. Older Node still runs for
  // now, but its dependencies no longer support it.
  const nodeMajor = Number(process.versions.node.split(".")[0]);
  if (nodeMajor < MIN_NODE_MAJOR) {
    console.error(
      `[lelu-mcp] WARNING: Node.js ${process.versions.node} is not supported; lelu-mcp needs Node.js ${MIN_NODE_MAJOR} or newer. ` +
      `Things may break without notice. Upgrade from https://nodejs.org.`
    );
  }

  if (!command || command === "--help" || command === "-h" || command === "help") {
    printHelp();
    process.exit(command ? 0 : 1);
  }
  if (command === "--version" || command === "-v" || command === "version") {
    console.log(LELU_MCP_VERSION);
    process.exit(0);
  }

  if (!(COMMANDS as readonly string[]).includes(command)) {
    console.error(`Unknown command: ${command}\nRun "npx lelu-mcp --help" for usage.`);
    process.exit(1);
  }

  // For proxy, everything after "--" is the upstream server's command line.
  const dashDash = args.indexOf("--");
  const upstreamArgv = command === "proxy" && dashDash >= 0 ? args.slice(dashDash + 1) : [];
  const optionArgv = command === "proxy" && dashDash >= 0 ? args.slice(1, dashDash) : args.slice(1);
  if (optionArgv.includes("--help") || optionArgv.includes("-h")) {
    printHelp();
    process.exit(0);
  }
  const flags = parseArgs(optionArgv);
  const badOption = optionError(command as Command, flags);
  if (badOption) {
    console.error(badOption);
    process.exit(1);
  }

  // The proxy's upstream: a command to start, or a remote server's URL.
  // Checked before an engine is started, so a bad URL fails fast.
  let upstream: UpstreamSpec | undefined;
  let upstreamIdentity = "";
  if (command === "proxy") {
    const hasUrl = flags["url"] !== undefined;
    const headerArgs = flagValues(optionArgv, "header");
    if (hasUrl === (upstreamArgv.length > 0)) {
      console.error(
        `Usage: npx lelu-mcp proxy [options] -- <mcp server command> [args...]\n` +
        `   or: npx lelu-mcp proxy [options] --url https://host/mcp [--header 'Name: value' ...]\n` +
        `Give exactly one of --url and "-- <command>".`,
      );
      process.exit(1);
    }
    if (hasUrl) {
      if (flags["url"] === "true") {
        console.error("--url needs the remote MCP server's URL");
        process.exit(1);
      }
      try {
        const remote = resolveRemoteUpstream({
          url: flags["url"]!,
          headers: headerArgs,
          allowInsecureHttp: flags["allow-insecure-http"] === "true",
        });
        upstream = remote.spec;
        upstreamIdentity = remote.identity;
      } catch (err) {
        console.error(`[lelu-mcp] ${err instanceof Error ? err.message : err}`);
        process.exit(1);
      }
    } else {
      if (headerArgs.length || flags["allow-insecure-http"] !== undefined) {
        console.error("--header and --allow-insecure-http only apply with --url");
        process.exit(1);
      }
      const [upstreamCommand, ...upstreamArgs] = upstreamArgv as [string, ...string[]];
      upstream = { kind: "stdio", command: upstreamCommand, args: upstreamArgs };
      upstreamIdentity = upstreamCommand;
    }
  }

  // The gateway's config, read before an engine is started so a bad file fails fast.
  let gatewayConfig: GatewayConfig | undefined;
  if (command === "gateway") {
    const file = flags["config"] ?? process.env["LELU_GATEWAY_CONFIG"];
    if (!file || file === "true") {
      console.error("Usage: npx lelu-mcp gateway --config gateway.json [options]  (or set LELU_GATEWAY_CONFIG)");
      process.exit(1);
    }
    try {
      gatewayConfig = loadGatewayConfig(file);
      const envTokens = parseEnvTokens(process.env["LELU_GATEWAY_TOKENS"]);
      gatewayConfig.tokens = [...gatewayConfig.tokens, ...envTokens];
      checkTokens(gatewayConfig.tokens);
    } catch (err) {
      console.error(`[lelu-mcp] ${err instanceof Error ? err.message : err}`);
      process.exit(1);
    }
    const gwTransport = flags["transport"] ?? process.env["MCP_TRANSPORT"] ?? "stdio";
    if (gwTransport === "http") {
      const host = flags["host"] ?? process.env["MCP_BIND_ADDR"] ?? gatewayConfig.listen.host ?? "127.0.0.1";
      const bad = gatewayListenError(host, gatewayConfig.tokens);
      if (bad) {
        console.error(`[lelu-mcp] ${bad}`);
        process.exit(1);
      }
      if (flags["approve-in-chat"] === "true") {
        console.error("--approve-in-chat only works with the stdio transport: on a shared gateway a client could approve its own calls");
        process.exit(1);
      }
    }
  }

  if (command === "reviewer-key") {
    try {
      await runReviewerKey(flags, leluHome());
    } catch (err) {
      console.error(`[lelu-mcp] ${err instanceof Error ? err.message : err}`);
      process.exit(1);
    }
    return;
  }

  if (command === "approve" || command === "deny") {
    const id = optionArgv[0]?.startsWith("-") ? undefined : optionArgv[0];
    try {
      await runReview(command, id, flags, leluHome());
    } catch (err) {
      console.error(`[lelu-mcp] ${err instanceof Error ? err.message : err}`);
      process.exit(1);
    }
    return;
  }

  if (command === "setup") process.exit(await runSetup(flags));

  if (command === "audit") {
    const bad = reportOptionError(flags);
    if (bad) {
      console.error(bad);
      process.exit(1);
    }
    // Not process.exit(): it could cut off a long report going into a pipe.
    process.exitCode = flags["report"] === "true" ? await runReport(flags) : runAudit(flags);
    return;
  }

  if (command === "add") {
    try {
      await runAdd(flags);
    } catch (err) {
      console.error(`[lelu-mcp] ${err instanceof Error ? err.message : err}`);
      process.exit(1);
    }
    return;
  }

  // An empty LELU_ENGINE_URL counts as unset, not as a URL.
  const explicitUrl = flags["engine-url"] || process.env["LELU_ENGINE_URL"] || undefined;
  let engineUrl     = explicitUrl ?? "http://localhost:8082";
  // The key for an engine the user chose. The local engine replaces it below.
  let apiKey       = chooseEngineApiKey({ flagKey: flags["api-key"], envKey: process.env["LELU_API_KEY"] }).apiKey;
  if (explicitUrl) {
    const source = flags["engine-url"] ? "--engine-url" : "LELU_ENGINE_URL";
    const allowInsecure = (flags["allow-insecure-engine"] ?? process.env["LELU_ALLOW_INSECURE_ENGINE"]) === "true";
    const badUrl = engineUrlError(explicitUrl, source) ?? insecureEngineError(explicitUrl, source, allowInsecure);
    if (badUrl) {
      console.error(badUrl);
      process.exit(1);
    }
    const hosted = hostedCloudError(command, explicitUrl);
    if (hosted) {
      console.error(`[lelu-mcp] ${hosted}`);
      process.exit(1);
    }
  }
  const timeoutMs  = flags["timeout"]    ? parseInt(flags["timeout"], 10) : 10_000;
  const transport  = flags["transport"]  ?? process.env["MCP_TRANSPORT"] ?? "stdio";
  const port       = flags["port"]       ? parseInt(flags["port"], 10)
                   : process.env["MCP_PORT"] ? parseInt(process.env["MCP_PORT"], 10)
                   : 3001;

  if (isNaN(timeoutMs) || timeoutMs < 1) {
    console.error("--timeout must be a positive integer (milliseconds)");
    process.exit(1);
  }

  if (transport !== "stdio" && transport !== "http") {
    console.error(`--transport must be 'stdio' or 'http', got: ${transport}`);
    process.exit(1);
  }

  if (transport === "http" && !(port >= 0 && port <= 65_535)) {
    console.error("--port must be a number from 0 to 65535");
    process.exit(1);
  }

  // --audit-file is a setting of the engine lelu-mcp starts. With an engine
  // someone else runs there is nothing to apply it to, so say so and stop
  // rather than accept a flag that does nothing.
  if (flags["audit-file"] !== undefined) {
    if (flags["audit-file"] === "true" || flags["audit-file"].trim() === "") {
      console.error("--audit-file needs a file path, e.g. --audit-file ~/.lelu/audit.jsonl");
      process.exit(1);
    }
    if (explicitUrl || flags["no-local"] === "true") {
      const why = flags["engine-url"] ? "--engine-url"
        : explicitUrl ? "LELU_ENGINE_URL"
        : "--no-local";
      console.error(
        `--audit-file only applies to the local engine lelu-mcp starts, and ${why} tells it not to start one. ` +
        `Set LELU_AUDIT_LOG_PATH on the engine you run instead.`,
      );
      process.exit(1);
    }
  }

  // Zero-config mode: no engine URL given → download (once) and run a local
  // engine with the starter policy. Everything stays on this machine.
  const runsLocalEngine = !explicitUrl && flags["no-local"] !== "true";
  const startEngine = async (extra: StartLocalEngineOptions) => {
    const engine = await startLocalEngine({ preset: flags["preset"], auditFile: flags["audit-file"], ...extra });
    // The launcher starts the engine with its generated per-install key,
    // the only key it accepts. A LELU_API_KEY or --api-key meant for the
    // cloud or another engine would get 401 on every call, so it is
    // ignored here, and said so once.
    const choice = chooseEngineApiKey({
      localKey: engine.apiKey,
      flagKey: flags["api-key"],
      envKey: process.env["LELU_API_KEY"],
    });
    if (choice.notice) console.error(choice.notice);
    return { engine, apiKey: choice.apiKey };
  };

  if (runsLocalEngine && command === "start" && transport === "stdio") {
    await serveWhileEngineStarts(startEngine, timeoutMs);
    return;
  }

  let localEngine: LocalEngine | undefined;
  if (runsLocalEngine) {
    try {
      const started = await startEngine({ restart: command === "start" });
      localEngine = started.engine;
      engineUrl = localEngine.url;
      apiKey = started.apiKey;
    } catch (err) {
      reportLocalEngineFailure(err);
      process.exit(1);
    }
  } else if (!explicitUrl && !(await engineIsHealthy(engineUrl))) {
    // --no-local: the user asked for the engine on localhost:8082.
    console.error(`[lelu-mcp] --no-local was given but no engine answers at ${engineUrl}/healthz; tool calls will fail until one does.`);
  }

  if (command === "gateway") {
    const cfg = gatewayConfig!;
    const { confidence, reviewTimeoutMs, scanOutputs, redactOutput, canaries, valueLabels, imageAllowlist, filterTools } = gateFlags(flags);
    const actor = flags["actor"] ?? cfg.actor ?? "mcp_gateway";
    const host = flags["host"] ?? process.env["MCP_BIND_ADDR"] ?? cfg.listen.host ?? "127.0.0.1";
    const gwPort = flags["port"] ? parseInt(flags["port"], 10)
      : process.env["MCP_PORT"] ? parseInt(process.env["MCP_PORT"], 10)
      : cfg.listen.port ?? 3002;
    let reviewApi;
    if (flags["approve-in-chat"] === "true") {
      const chat = await chatReviewerKey(localEngine !== undefined);
      console.error(`[lelu-mcp]   Chat approval: ${chat.reviewerKey ? "on; an approval is only as trustworthy as the MCP client" : `off: ${chat.unavailable}`}`);
      if (chat.reviewerKey) reviewApi = httpReviewApi(engineUrl, apiKey, chat.reviewerKey, timeoutMs);
    }
    const log = (m: string) => console.error(`[lelu-mcp gateway] ${m}`);
    console.error(`[lelu-mcp] Starting gateway`);
    console.error(`[lelu-mcp]   Engine URL : ${engineUrl}`);
    for (const s of cfg.servers) {
      const labels = Object.entries(s.labels).map(([k, v]) => `${k}=${v}`).join(", ");
      console.error(`[lelu-mcp]   Server     : ${s.name} -> ${describeUpstream(s.spec)}${s.pinName !== s.name ? ` (pins: ${s.pinName})` : ""}${labels ? ` [${labels}]` : ""}`);
    }
    console.error(`[lelu-mcp]   Output scan: ${scanOutputs ? "on" : "off"}; redact output: ${redactOutput}; canaries: ${canaries ? "on" : "off"}; value labels: ${valueLabels ? "on" : "off"}; filter tools: ${filterTools ? "on" : "off"}; shadowing: ${cfg.shadowing}`);
    const gateway = new Gateway({
      config: cfg,
      engine: httpEngine(engineUrl, apiKey, timeoutMs),
      gate: {
        actor,
        ...(confidence !== undefined ? { confidence } : {}),
        reviewTimeoutMs,
        scanOutputs,
        redactOutput,
        canaries,
        valueLabels,
        imageAllowlist,
        ...(flags["user-id"] ? { userId: flags["user-id"] } : {}),
      },
      filterTools,
      log,
      ...(reviewApi ? { reviewApi } : {}),
    });
    const shutdown = async (code: number) => {
      await gateway.close().catch(() => {});
      await localEngine?.stopAndWait();
      process.exit(code);
    };
    try {
      await gateway.start();
      if (transport === "http") {
        if (!(gwPort >= 0 && gwPort <= 65_535)) {
          console.error("--port must be a number from 0 to 65535");
          await shutdown(1);
        }
        const srv = await runGatewayHttp(gateway, {
          host,
          port: gwPort,
          ...(cfg.listen.path ? { path: cfg.listen.path } : {}),
          tokens: cfg.tokens,
          defaultActor: actor,
          version: LELU_MCP_VERSION,
          log,
        });
        const stop = () => { void srv.close().finally(() => shutdown(0)); };
        process.once("SIGTERM", stop);
        process.once("SIGINT", stop);
        await new Promise<never>(() => {});
      }
      await runGatewayStdio(gateway, actor, LELU_MCP_VERSION);
      log("client closed stdin; shutting down");
      await shutdown(0);
    } catch (err) {
      console.error("[lelu-mcp] Gateway failed:", err instanceof Error ? err.message : err);
      await shutdown(1);
    }
  }

  if (command === "proxy") {
    const { confidence, reviewTimeoutMs, scanOutputs, redactOutput, canaries, valueLabels, imageAllowlist, filterTools } = gateFlags(flags);
    // Pins are kept per server name: the command for stdio (unchanged), the
    // normalized URL (origin + path) for a remote server.
    const injectSpecsRaw = flagValues(optionArgv, "inject-credential");
    let injectCredentials: InjectCredentialSpec[] = [];
    try {
      injectCredentials = injectSpecsRaw.map(parseInjectCredentialSpec);
    } catch (err) {
      console.error(`[lelu-mcp] ${err instanceof Error ? err.message : err}`);
      process.exit(1);
    }
    const proxyApiKey = flags["proxy-api-key"] ?? process.env["LELU_PROXY_API_KEY"];
    const serverName = flags["server-name"] ?? upstreamIdentity;
    const spec = upstream!;
    for (const ic of injectCredentials) {
      if (spec.kind === "http" && ic.target === "env") {
        console.error(`[lelu-mcp] --inject-credential ${ic.provider}:env=${ic.name} is only valid for stdio upstreams (use :header=... for --url)`);
        process.exit(1);
      }
      if (spec.kind === "stdio" && ic.target === "header") {
        console.error(`[lelu-mcp] --inject-credential ${ic.provider}:header=${ic.name} is only valid for remote --url upstreams (use :env=... for stdio)`);
        process.exit(1);
      }
    }
    const chat = flags["approve-in-chat"] === "true" ? await chatReviewerKey(localEngine !== undefined) : undefined;
    console.error(`[lelu-mcp] Starting enforcing proxy`);
    console.error(`[lelu-mcp]   Engine URL : ${engineUrl}`);
    console.error(`[lelu-mcp]   Upstream   : ${describeUpstream(spec)}`);
    if (spec.kind === "http") {
      // Header names only: values are usually credentials.
      const names = Object.keys(spec.headers ?? {});
      console.error(`[lelu-mcp]   Headers    : ${names.length ? names.join(", ") : "none"}`);
    }
    console.error(`[lelu-mcp]   Output scan: ${scanOutputs ? "on" : "off"}; redact output: ${redactOutput}; canaries: ${canaries ? "on" : "off"}; value labels: ${valueLabels ? "on" : "off"}; filter tools: ${filterTools ? "on" : "off"}; image hosts allowed: ${imageAllowlist.length ? imageAllowlist.join(", ") : "none"}`);
    if (chat) {
      console.error(`[lelu-mcp]   Chat approval: ${chat.reviewerKey ? "on; an approval is only as trustworthy as the MCP client" : `off: ${chat.unavailable}`}`);
    }
    try {
      await runProxy({
        ...(chat?.reviewerKey ? { chatApproval: { reviewerKey: chat.reviewerKey } } : {}),
        engineUrl,
        apiKey,
        ...(proxyApiKey ? { proxyApiKey } : {}),
        timeoutMs,
        upstream: spec,
        filterTools,
        gate: {
          actor: flags["actor"] ?? "mcp_proxy",
          serverName,
          ...(confidence !== undefined ? { confidence } : {}),
          reviewTimeoutMs,
          scanOutputs,
          redactOutput,
          canaries,
          valueLabels,
          imageAllowlist,
          ...(injectCredentials.length > 0 ? { injectCredentials } : {}),
          ...(flags["user-id"] ? { userId: flags["user-id"] } : {}),
        },
      });
      await localEngine?.stopAndWait();
      process.exit(0);
    } catch (err) {
      console.error("[lelu-mcp] Proxy failed:", err instanceof Error ? err.message : err);
      await localEngine?.stopAndWait();
      process.exit(1);
    }
  }

  printServerBanner({ engineUrl, apiKey, timeoutMs, transport: transport === "http" ? `http (port ${port})` : transport });

  try {
    if (transport === "http") {
      await runHttp({ engineUrl, apiKey, timeoutMs }, port);
    } else {
      console.error(`[lelu-mcp] Listening on stdio…`);
      await runStdio({ engineUrl, apiKey, timeoutMs });
      // The client closed stdin: nobody is left to serve. Stop the engine we
      // spawned (if any) and exit rather than lingering until SIGTERM.
      console.error(`[lelu-mcp] stdin closed by the client; shutting down.`);
      // Wait for the engine to write out its remaining audit events first.
      await localEngine?.stopAndWait();
      process.exit(0);
    }
  } catch (err) {
    const message = err instanceof Error ? err.message : String(err);
    console.error(message.startsWith("[lelu-mcp]") ? message : `[lelu-mcp] Fatal error: ${message}`);
    process.exit(1);
  }
}

main();
