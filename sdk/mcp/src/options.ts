// The options each command takes, so a mistyped one is an error.
//
// They used to be ignored: `start --prest coding-agent` ran the general policy
// and said nothing, and `start --engine-url` with no value called an engine at
// "true".

/** Options that take no value. */
const BOOLEAN = {
  engine: ["no-local", "allow-insecure-engine"],
  proxy: ["allow-insecure-http", "no-scan-output", "no-canaries", "no-value-labels", "approve-in-chat"],
  add: ["cursor", "claude", "open-code", "vscode", "manual", "write"],
  "reviewer-key": ["stdin", "allow-pipe"],
  gateway: ["no-scan-output", "no-canaries", "no-value-labels", "approve-in-chat"],
  setup: ["claude", "codex", "uninstall", "yes", "dry-run"],
  audit: ["json", "html", "report", "dry-run", "allow-insecure-engine"],
  approve: [],
  deny: [],
} as const;

/** Options that need a value. */
const VALUE = {
  engine: ["engine-url", "api-key", "timeout", "transport", "port", "preset", "audit-file"],
  proxy: [
    "url", "header", "server-name", "actor", "confidence", "review-timeout", "allow-image-hosts", "redact-output",
    "inject-credential", "user-id", "proxy-api-key", "filter-tools",
  ],
  add: ["mode", "preset", "url", "engine-url", "api-key"],
  "reviewer-key": ["format"],
  gateway: ["config", "host", "actor", "confidence", "review-timeout", "allow-image-hosts", "redact-output", "user-id", "filter-tools"],
  setup: [],
  audit: ["engine-url", "api-key", "timeout", "host"],
  approve: ["note"],
  deny: ["note"],
} as const;

export type Command = "start" | "proxy" | "gateway" | "add" | "setup" | "audit" | "reviewer-key" | "approve" | "deny";

export const COMMANDS: readonly Command[] = ["start", "setup", "audit", "add", "proxy", "gateway", "approve", "deny", "reviewer-key"];

/** These say what their value should be themselves, in cli.ts. */
const OWN_MISSING_VALUE_MESSAGE = new Set(["audit-file", "url", "header", "allow-image-hosts", "inject-credential", "config"]);

const booleans: ReadonlySet<string> = new Set(Object.values(BOOLEAN).flat());

function optionsOf(command: Command): { boolean: readonly string[]; value: readonly string[] } {
  switch (command) {
    case "start": return { boolean: BOOLEAN.engine, value: VALUE.engine };
    case "proxy": return {
      boolean: [...BOOLEAN.engine, ...BOOLEAN.proxy],
      value: [...VALUE.engine, ...VALUE.proxy],
    };
    case "gateway": return {
      boolean: [...BOOLEAN.engine, ...BOOLEAN.gateway],
      value: [...VALUE.engine, ...VALUE.gateway],
    };
    default: return { boolean: BOOLEAN[command], value: VALUE[command] };
  }
}

/** Reads `--name value`, `--name=value` and `--name`. A name with no value is stored as "true". */
export function parseArgs(argv: readonly string[]): Record<string, string> {
  const result: Record<string, string> = {};
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i]!;
    if (!arg.startsWith("--")) continue;
    const eq = arg.indexOf("=");
    if (eq !== -1) {
      result[arg.slice(2, eq)] = arg.slice(eq + 1);
      continue;
    }
    const key = arg.slice(2);
    const next = argv[i + 1];
    // An option that takes no value leaves the next word alone.
    const takesNext = next !== undefined && next !== "" && !next.startsWith("--") &&
      (!booleans.has(key) || next === "true" || next === "false");
    result[key] = takesNext ? next : "true";
    if (takesNext) i++;
  }
  return result;
}

/** Edit distance, for "did you mean". */
function distance(a: string, b: string): number {
  let row = Array.from({ length: b.length + 1 }, (_, i) => i);
  for (let i = 1; i <= a.length; i++) {
    const next = [i];
    for (let j = 1; j <= b.length; j++) {
      next[j] = Math.min(row[j]! + 1, next[j - 1]! + 1, row[j - 1]! + (a[i - 1] === b[j - 1] ? 0 : 1));
    }
    row = next;
  }
  return row[b.length]!;
}

/** What is wrong with these options, or undefined. Never includes a value: it may be a key. */
export function optionError(command: Command, flags: Record<string, string>): string | undefined {
  const { boolean, value } = optionsOf(command);
  const known = [...boolean, ...value];
  for (const [name, given] of Object.entries(flags)) {
    if (!known.includes(name)) {
      const near = known.map((k) => ({ k, d: distance(name, k) })).sort((x, y) => x.d - y.d)[0]!;
      const hint = near.d <= 2 ? ` Did you mean --${near.k}?` : "";
      return `Unknown option for "${command}": --${name}.${hint} Run "npx lelu-mcp --help" for the options.`;
    }
    if (value.includes(name) && given === "true" && !OWN_MISSING_VALUE_MESSAGE.has(name)) {
      return `--${name} needs a value`;
    }
  }
  return undefined;
}

/** What is wrong with an engine URL, or undefined. */
export function engineUrlError(url: string, source: string): string | undefined {
  let parsed: URL | undefined;
  try { parsed = new URL(url); } catch { /* reported below */ }
  if (parsed?.username || parsed?.password) {
    // Not shown back: this message, the startup log and tool errors are all read by others.
    return `${source} must not contain a user name or password; pass the engine key with --api-key or LELU_API_KEY instead`;
  }
  if (parsed?.protocol === "http:" || parsed?.protocol === "https:") return undefined;
  return `${source} must be an http:// or https:// URL, e.g. http://localhost:8082`;
}

// Names that only resolve inside a private network: a Compose or Kubernetes
// service ("engine", "lelu.default.svc"), and the suffixes reserved for private
// use. Plain http to these is the normal setup, as in our docker-compose.yml.
const PRIVATE_NAME = /^[a-z0-9_-]+$|\.(internal|local|localhost|svc|cluster\.local)$/;

/**
 * Why a plain http:// engine URL is refused, or undefined. The engine key
 * would cross the network in clear text, and anyone on the path could answer
 * "allowed". Loopback and private names are fine; anything else, IP addresses
 * included, needs --allow-insecure-engine.
 */
export function insecureEngineError(url: string, source: string, allow: boolean): string | undefined {
  let parsed: URL;
  try { parsed = new URL(url); } catch { return undefined; /* engineUrlError reports it */ }
  if (parsed.protocol !== "http:") return undefined;
  if (isHostedCloud(url)) return `${source} must use https:// for the hosted cloud: https://lelu-ai.com`;
  const host = parsed.hostname.toLowerCase().replace(/\.$/, "");
  const loopback = host === "[::1]" || /^127\.\d+\.\d+\.\d+$/.test(host);
  if (allow || loopback || PRIVATE_NAME.test(host)) return undefined;
  return (
    `${source} must use https:// for ${host}: over plain http the engine key can be read, and an "allowed" forged, by anyone ` +
    `on the network path. If you trust that network, add --allow-insecure-engine or set LELU_ALLOW_INSECURE_ENGINE=true.`
  );
}

/** True for the hosted cloud, which serves only part of the engine's API. */
export function isHostedCloud(url: string): boolean {
  try {
    const host = new URL(url).hostname.toLowerCase().replace(/\.$/, "");
    return host === "lelu-ai.com" || host === "www.lelu-ai.com";
  } catch {
    return false;
  }
}

/**
 * Why proxy and gateway don't start against the hosted cloud. It denies every
 * call without a confidence signal from the model, and they sit outside the
 * model, so they have none to send: every call would be blocked.
 */
export function hostedCloudError(command: string, url: string): string | undefined {
  if ((command !== "proxy" && command !== "gateway") || !isHostedCloud(url)) return undefined;
  return (
    `"lelu-mcp ${command}" does not work with the hosted cloud (${new URL(url).hostname}) yet. The cloud denies calls without a ` +
    `confidence signal from the model, and ${command} has none to send, so every tool call would be blocked. ` +
    `Leave out --engine-url and LELU_ENGINE_URL to use a local engine, or point it at an engine you host.`
  );
}
