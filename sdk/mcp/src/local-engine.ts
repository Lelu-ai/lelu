/**
 * local-engine.ts — zero-config local Lelu engine for `npx lelu-mcp`.
 *
 * When no engine URL is configured, lelu-mcp downloads the static engine
 * binary for this platform from GitHub Releases (cached in ~/.lelu/bin),
 * verifies it against the release's published SHA256SUMS.txt before writing
 * it to disk, writes a starter policy to ~/.lelu/policy.yaml on first run,
 * spawns the engine as a child process on a free localhost port, and waits
 * for /healthz.
 *
 * Everything runs on the user's machine — no account. The only network calls
 * are to GitHub, to download the engine release this lelu-mcp was tested with
 * (ENGINE_VERSION) when the cached engine is missing or older. Later starts
 * make none.
 *
 * Environment overrides:
 *   LELU_HOME            data dir (default ~/.lelu)
 *   LELU_ENGINE_BINARY   path to a locally built engine (skips download)
 *   LELU_ENGINE_VERSION  run this release, e.g. "0.1.0", replacing a cached
 *                        binary of another version; or "latest" to look up the
 *                        newest release at each start
 *   LELU_POLICY_PATH     policy file to load (default ~/.lelu/policy.yaml, or
 *                        ~/.lelu/policy.<preset>.yaml for a non-general preset)
 *   LELU_POLICY_PRESET   starter policy preset: general | coding-agent
 *   LELU_AUDIT_LOG_PATH  file the engine writes audit events to, instead of
 *                        its stdout (see --audit-file); needs engine 0.4.4+
 *   GITHUB_TOKEN / GH_TOKEN
 *                        sent to api.github.com for the release lookup only,
 *                        raising the 60-requests-an-hour anonymous limit
 *   HTTPS_PROXY / HTTP_PROXY / NO_PROXY
 *                        route the GitHub lookups and downloads through a
 *                        proxy (Node's built-in fetch ignores these)
 *
 * Per-install secrets, generated on first run and kept in LELU_HOME (0600):
 *   engine.key        API_KEY the engine requires from callers
 *   engine.jwt.key    JWT_SIGNING_KEY for minted tokens (an env var overrides it)
 *   engine.vault.key  VAULT_KEY for the OAuth token vault (an env var overrides it)
 *   engine.reviewer.key  reviewer secret, passed as LELU_REVIEWER_KEYS=human:<secret>
 *                        (a LELU_REVIEWER_KEYS or LELU_REVIEWER_KEY_HASHES you
 *                        set replaces it, and then no file is written)
 *   engine.reviewer.sha256  written by `lelu-mcp reviewer-key` instead of
 *                        engine.reviewer.key: only the digest (SHA-256, or
 *                        scrypt with --format scrypt) of a secret the human
 *                        keeps, passed as LELU_REVIEWER_KEY_HASHES, so nothing
 *                        on this machine can approve a review
 */

import { spawn, type ChildProcess } from "node:child_process";
import { createHash, randomBytes, scrypt, type ScryptOptions } from "node:crypto";
import * as fs from "node:fs";
import * as fsp from "node:fs/promises";
import * as net from "node:net";
import * as os from "node:os";
import * as path from "node:path";
import { StringDecoder } from "node:string_decoder";
import { promisify } from "node:util";
import { gunzip } from "node:zlib";
import { addEngine, removeEngine } from "./engine-registry.js";

const REPO = "Lelu-ai/lelu";

// ─── Proxy-aware fetch for GitHub ─────────────────────────────────────────────

const PROXY_VARS = ["HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"] as const;

/** The proxy URL configured in the environment, or null. */
export function configuredProxy(env: NodeJS.ProcessEnv = process.env): string | null {
  for (const name of PROXY_VARS) {
    const v = env[name]?.trim();
    if (v) return v;
  }
  return null;
}

/** "http://user:pass@proxy:3128" → "proxy:3128", so credentials never reach a log. */
function proxyHost(proxy: string): string {
  try { return new URL(proxy).host || proxy; } catch { return "(unparsable proxy URL)"; }
}

let proxied: { key: string; fetch: Promise<typeof fetch> } | undefined;

/**
 * fetch() for the GitHub release lookups and downloads.
 *
 * Node's built-in fetch ignores HTTPS_PROXY/HTTP_PROXY, so on a network that
 * only reaches the internet through a proxy every download failed with a bare
 * "fetch failed" while curl or Python, which honor those variables, worked.
 * When a proxy is configured, requests go through undici's EnvHttpProxyAgent,
 * which reads the same variables and honors NO_PROXY.
 */
export async function githubFetch(url: string, init?: RequestInit): Promise<Response> {
  const proxy = configuredProxy();
  if (!proxy) return fetch(url, init);
  const key = [proxy, process.env["NO_PROXY"] ?? process.env["no_proxy"] ?? ""].join("|");
  if (proxied?.key !== key) {
    proxied = {
      key,
      fetch: import("undici").then(({ fetch: undiciFetch, EnvHttpProxyAgent }) => {
        const dispatcher = new EnvHttpProxyAgent();
        console.error(`[lelu-mcp] Using proxy ${proxyHost(proxy)} for engine downloads`);
        return ((u: string, i?: RequestInit) =>
          undiciFetch(u, { ...(i as object), dispatcher } as never)) as unknown as typeof fetch;
      }),
    };
  }
  return (await proxied.fetch)(url, init);
}

export interface LocalEngine {
  /** Base URL of the running local engine, e.g. http://127.0.0.1:53421 */
  url: string;
  /** API key the local engine was started with — pass as Bearer token. */
  apiKey: string;
  /** Engine version as reported by /healthz (or the cached release), if known. */
  version?: string;
  /** Sends the engine SIGTERM without waiting for it. Use on a hard exit only. */
  stop: () => void;
  /**
   * Stops the engine and resolves once it has exited and every line it wrote
   * has been relayed, so audit events it drains on shutdown are not lost.
   * After `timeoutMs` the engine is killed and the promise resolves anyway.
   */
  stopAndWait: (timeoutMs?: number) => Promise<void>;
  /** Resolves once the engine answers: at once, unless it is being restarted. */
  whenReady: () => Promise<void>;
}

export interface StartLocalEngineOptions {
  preset?: string;
  auditFile?: string;
  /** Told what startup is doing, for "not ready yet" messages. */
  onStatus?: (status: string) => void;
  /**
   * Start the engine again, on the same URL, if it dies on its own. Off by
   * default because session taint lives in the engine's memory: after a
   * restart, a session that read a secret is no longer held for review. The
   * enforcing proxy leaves it off and keeps blocking calls instead.
   */
  restart?: boolean;
}

/** An engine that ran this long before dying is restarted without extra delay. */
const RESTART_RESET_MS = 60_000;

/** Delay before restart number `n` (from 0) in a row: 0.5s, doubling up to 30s. */
export function restartDelayMs(n: number): number {
  return Math.min(500 * 2 ** n, 30_000);
}

/**
 * How long lelu-mcp waits for the engine to exit on shutdown. The engine
 * allows itself 15s to finish in-flight requests before it flushes the audit
 * buffer, so this leaves room for that flush.
 */
export const ENGINE_STOP_TIMEOUT_MS = 20_000;

/**
 * Reads the secret stored in `file`, or generates one with `make` and stores
 * it (0600, local only) so it stays the same across restarts.
 */
export async function ensureLocalSecret(file: string, make: () => string): Promise<string> {
  try {
    const existing = (await fsp.readFile(file, "utf8")).trim();
    if (existing) return existing;
  } catch {
    // first run
  }
  const secret = make();
  await fsp.mkdir(path.dirname(file), { recursive: true, mode: 0o700 });
  // "wx": if another lelu-mcp started at the same moment and wrote first,
  // use its secret rather than overwriting it.
  try {
    await fsp.writeFile(file, `${secret}\n`, { mode: 0o600, flag: "wx" });
    return secret;
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code !== "EEXIST") throw err;
    const existing = (await fsp.readFile(file, "utf8")).trim();
    if (existing) return existing;
    await fsp.writeFile(file, `${secret}\n`, { mode: 0o600 });
    return secret;
  }
}

/** Secrets the local engine is started with, generated once per install. */
export interface LocalEngineSecrets {
  /** API_KEY: callers present it as a Bearer token. */
  apiKey: string;
  /** JWT_SIGNING_KEY: signs the tokens lelu_mint_token returns. */
  signingKey: string;
  /** VAULT_KEY: encrypts the engine's OAuth token vault. */
  vaultKey: string;
  /**
   * How the engine learns the reviewer credential. Without one, whoever holds
   * the API key (the agent) could approve its own reviews. It is never passed
   * to the MCP server or returned by any tool.
   */
  reviewer: ReviewerCredential;
  /**
   * Admin secret. The engine gets it as LELU_ADMIN_KEY, kept in LELU_HOME
   * (0600) for the human operator. Never passed to the MCP server or returned
   * by any tool.
   */
  adminKey: string;
}

/**
 * Where the local engine's reviewer credential comes from.
 *
 * - "env": you set LELU_REVIEWER_KEYS or LELU_REVIEWER_KEY_HASHES; lelu-mcp
 *   passes them through and writes nothing.
 * - "hash": `lelu-mcp reviewer-key` left only a digest of the secret in
 *   engine.reviewer.sha256: its SHA-256, or a salted scrypt digest
 *   (scrypt$N$r$p$<salt hex>$<key hex>). The engine gets
 *   LELU_REVIEWER_KEY_HASHES, and the secret itself is nowhere on this
 *   machine for an agent to read.
 * - "file": the default. The secret sits in engine.reviewer.key (0600), which
 *   any process running as this OS user can read, the agent included.
 */
export type ReviewerCredential =
  | { kind: "env" }
  | { kind: "hash"; path: string; digest: string }
  | { kind: "file"; path: string; secret: string };

/** Name the engine records as resolved_by for the generated reviewer key. */
export const LOCAL_REVIEWER_NAME = "human";

/** File in LELU_HOME that holds the generated reviewer secret. */
export function reviewerKeyPath(home = leluHome()): string {
  return path.join(home, "engine.reviewer.key");
}

/**
 * File in LELU_HOME that holds only the digest of the reviewer secret. Named
 * for the SHA-256 it first held; a scrypt digest goes in the same file.
 */
export function reviewerKeyHashPath(home = leluHome()): string {
  return path.join(home, "engine.reviewer.sha256");
}

/** File in LELU_HOME that holds the generated admin secret. */
export function adminKeyPath(home = leluHome()): string {
  return path.join(home, "engine.admin.key");
}

/** Generates a reviewer secret the engine accepts: 16+ chars, no "," or ":". */
export function generateReviewerSecret(): string {
  return `lelu_review_${randomBytes(32).toString("base64url")}`;
}

/** SHA-256 of the secret's UTF-8 bytes, as LELU_REVIEWER_KEY_HASHES expects it. */
export function reviewerSecretSha256(secret: string): string {
  return createHash("sha256").update(secret, "utf8").digest("hex");
}

/**
 * scrypt parameters `reviewer-key --format scrypt` writes: OWASP's N=2^17,
 * r=8, p=1, the most the engine accepts. One check costs 128 MiB and a few
 * hundred milliseconds, paid only when a reviewer approves or denies.
 */
export const REVIEWER_SCRYPT = { N: 1 << 17, r: 8, p: 1, saltBytes: 16, keyBytes: 32 } as const;

const scryptAsync = promisify(scrypt) as (
  password: string | Buffer, salt: Buffer, keylen: number, options: ScryptOptions,
) => Promise<Buffer>;

/**
 * Salted scrypt digest of the secret's UTF-8 bytes, in the form engines
 * newer than 0.4.4 accept in LELU_REVIEWER_KEY_HASHES:
 * scrypt$N$r$p$<salt hex>$<key hex>. Unlike a bare SHA-256, it can't be
 * brute-forced quickly if the secret is guessable.
 */
export async function reviewerSecretScrypt(secret: string, salt = randomBytes(REVIEWER_SCRYPT.saltBytes)): Promise<string> {
  const { N, r, p, keyBytes } = REVIEWER_SCRYPT;
  const key = await scryptAsync(Buffer.from(secret, "utf8"), salt, keyBytes, { N, r, p, maxmem: 256 * 1024 * 1024 });
  return `scrypt$${N}$${r}$${p}$${salt.toString("hex")}$${key.toString("hex")}`;
}

/** Whether a stored reviewer digest is the scrypt form (else SHA-256). */
export function isScryptReviewerDigest(digest: string): boolean {
  return digest.startsWith("scrypt$");
}

const REVIEWER_DIGEST_RE = /^(?:[0-9a-f]{64}|scrypt\$\d+\$\d+\$\d+\$[0-9a-f]+\$[0-9a-f]+)$/;

/**
 * Decides where the reviewer credential comes from (see ReviewerCredential)
 * and, in the default "file" mode, generates engine.reviewer.key on first run.
 */
export async function resolveReviewerCredential(
  home = leluHome(),
  env: NodeJS.ProcessEnv = process.env,
): Promise<ReviewerCredential> {
  if (env["LELU_REVIEWER_KEYS"]?.trim() || env["LELU_REVIEWER_KEY_HASHES"]?.trim()) {
    return { kind: "env" };
  }
  const hashFile = reviewerKeyHashPath(home);
  let stored: string | undefined;
  try {
    stored = (await fsp.readFile(hashFile, "utf8")).trim().toLowerCase();
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code !== "ENOENT") throw err;
  }
  if (stored !== undefined) {
    // Never fall back to a plaintext key because the hash file is damaged:
    // that would quietly put a readable secret back on disk. The engine
    // checks the scrypt parameters.
    if (!REVIEWER_DIGEST_RE.test(stored)) {
      throw new Error(
        `${hashFile} does not hold a SHA-256 digest (64 hex characters) or a scrypt$N$r$p$salt$key digest. ` +
          `Run "npx lelu-mcp reviewer-key" in your own terminal to make a new reviewer secret.`,
      );
    }
    return { kind: "hash", path: hashFile, digest: stored };
  }
  const file = reviewerKeyPath(home);
  // The engine ignores reviewer secrets under 16 characters; this is 43+.
  return { kind: "file", path: file, secret: await ensureLocalSecret(file, generateReviewerSecret) };
}

/** Engine environment for the reviewer credential. Your own env vars override it. */
export function reviewerEngineEnv(reviewer: ReviewerCredential): Record<string, string> {
  switch (reviewer.kind) {
    case "env":
      return {};
    case "hash":
      return { LELU_REVIEWER_KEY_HASHES: `${LOCAL_REVIEWER_NAME}:${reviewer.digest}` };
    case "file":
      return { LELU_REVIEWER_KEYS: `${LOCAL_REVIEWER_NAME}:${reviewer.secret}` };
  }
}

/**
 * The startup lines about the reviewer credential, for stderr. Never the
 * secret. In the default file mode they say plainly that the agent can read
 * the file, and how to stop that.
 */
export function reviewerKeyNotice(
  reviewer: ReviewerCredential,
  opts: { home?: string; fileMode?: number; plaintextLeftover?: boolean } = {},
): string[] {
  const home = opts.home ?? leluHome();
  if (reviewer.kind === "env") {
    return ["Reviewer key  : from LELU_REVIEWER_KEYS / LELU_REVIEWER_KEY_HASHES"];
  }
  if (reviewer.kind === "hash") {
    const lines = [
      `Reviewer key  : only its ${isScryptReviewerDigest(reviewer.digest) ? "scrypt digest" : "SHA-256"} is on this machine ` +
        `(${reviewer.path}); approve with the secret you saved in X-Lelu-Reviewer-Key`,
    ];
    if (opts.plaintextLeftover) {
      lines.push(
        `WARNING: ${reviewerKeyPath(home)} is no longer used but still holds an old reviewer secret. Delete it.`,
      );
    }
    return lines;
  }
  const lines = [
    `Reviewer key  : ${reviewer.path} (send in X-Lelu-Reviewer-Key to approve or deny reviews; do not give it to the agent)`,
    `WARNING: the reviewer key file is readable by this OS user, so an agent that can run shell commands or read ` +
      `files as you can read it and approve its own held calls. To keep the secret off this machine, run ` +
      `"npx lelu-mcp reviewer-key" in your own terminal: it prints a new secret once and leaves only its SHA-256 here.`,
  ];
  if (opts.fileMode !== undefined && (opts.fileMode & 0o077) !== 0) {
    lines.push(
      `WARNING: ${reviewer.path} is also readable by other users (mode ${(opts.fileMode & 0o777).toString(8)}). ` +
        `Run: chmod 600 ${reviewer.path}`,
    );
  }
  return lines;
}

/**
 * The engine requires an API key even locally, and without JWT_SIGNING_KEY it
 * signs tokens with a published default that anyone can forge tokens with
 * (VAULT_KEY falls back to that same default). Each is generated once per
 * install and kept in LELU_HOME beside the others.
 */
export async function ensureLocalSecrets(
  home = leluHome(),
  env: NodeJS.ProcessEnv = process.env,
): Promise<LocalEngineSecrets> {
  const random = () => randomBytes(32).toString("base64url");
  const [apiKey, signingKey, vaultKey, reviewer, adminKey] = await Promise.all([
    ensureLocalSecret(path.join(home, "engine.key"), () => `lelu_local_${randomBytes(24).toString("base64url")}`),
    ensureLocalSecret(path.join(home, "engine.jwt.key"), random),
    ensureLocalSecret(path.join(home, "engine.vault.key"), random),
    resolveReviewerCredential(home, env),
    ensureLocalSecret(adminKeyPath(home), () => `lelu_admin_${random()}`),
  ]);
  return { apiKey, signingKey, vaultKey, reviewer, adminKey };
}

// ─── Starter policies ─────────────────────────────────────────────────────────
//
// Written on first run. Uses top-level pattern rules (actor-independent) so
// they work with any agent name, and end default-deny so unlisted actions are
// blocked rather than silently allowed.
//
// Rules match the action *name* the caller chooses, first match wins, so the
// order below is the security property: deny and review rules for
// destructive, execution and secret-touching names come before any allow
// prefix. Otherwise "read_secrets" is allowed by "read_*" and
// "search_and_destroy" by "search_*", and synonyms ("rm_file", "run_sql")
// only stay blocked by default-deny until someone adds an allow rule.

export type PolicyPreset = "general" | "coding-agent";

export const POLICY_PRESETS: readonly PolicyPreset[] = ["general", "coding-agent"];

const POLICY_HEADER = (preset: PolicyPreset) => `version: "1.0"

# ─────────────────────────────────────────────────────────────────────────────
# Lelu starter policy (preset: ${preset}) — created by lelu-mcp on first run.
#
# Edit this file, then restart lelu-mcp to apply changes.
# Rules are evaluated top to bottom; the first match on the action wins, so
# keep deny/review rules above allow rules. Matching is on the action name the
# agent supplies — list the synonyms you care about. A rule's "when:" can also
# look at the call's arguments (see review-secret-path).
# Globs: "read_*" (prefix), "*_prod" or "*:read" (suffix), "*delete*" (contains), "*" (all)
# "except:" lists names a rule skips even though "match" fits: "*delete*" with
# except ["undelete_*"] still denies "deleteall" but not "undelete_backup",
# which goes on to the rules below. An exception covers the whole name.
# Decisions: allow | deny | human_review | compute
#
# Omitting the confidence value never loosens a deny: an action this policy
# denies stays denied, and one it reviews is still reviewed. An action an
# allow rule below names is allowed unless it is high-risk; other actions
# without confidence go to human review.
# ─────────────────────────────────────────────────────────────────────────────

rules:
`;

interface StarterRule {
  id: string;
  match: string;
  decision: "allow" | "deny" | "human_review" | "compute";
  reason?: string;
  except?: readonly string[];
  guidance?: string;
  safeTool?: string;
  safeArgs?: Record<string, string | boolean>;
}

function rule(r: StarterRule): string {
  return [
    `  - id: ${r.id}`,
    `    match: "${r.match}"`,
    ...(r.except?.length ? [`    except: [${r.except.map((e) => `"${e}"`).join(", ")}]`] : []),
    `    decision: ${r.decision}`,
    ...(r.safeTool ? [`    safe_tool: ${r.safeTool}`] : []),
    ...(r.safeArgs ? ["    safe_args:", ...Object.entries(r.safeArgs).map(([k, v]) => `      ${k}: ${JSON.stringify(v)}`)] : []),
    ...(r.reason ? [`    reason: ${JSON.stringify(r.reason)}`] : []),
    ...(r.guidance ? [`    guidance: ${JSON.stringify(r.guidance)}`] : []),
    "",
  ].join("\n");
}

const rules = (list: readonly StarterRule[]) => list.map(rule).join("");

// The name rules both presets share. Substring patterns also catch a few
// harmless names ("undelete_backup", "dropdown_select"); those are carved out
// with except rather than by matching whole words, which would let "droptable"
// and "deleteall" through.
// BEGIN GENERATED starter-rules (edit config/default-policy.json)
const DEFAULT_RULES = {
  destructive: [
    { id: "deny-delete", match: "*delete*", except: ["undelete", "undelete_*"], decision: "deny", reason: "Destructive operations are blocked by the starter policy." },
    { id: "deny-drop", match: "*drop*", except: ["dropdown", "dropdown_*"], decision: "deny", reason: "Destructive operations are blocked by the starter policy." },
    { id: "deny-wipe", match: "*wipe*", decision: "deny", reason: "Destructive operations are blocked by the starter policy." },
    { id: "deny-destroy", match: "*destroy*", decision: "deny", reason: "Destructive operations are blocked by the starter policy." },
    { id: "deny-truncate", match: "*truncate*", decision: "deny", reason: "Destructive operations are blocked by the starter policy." },
    { id: "deny-purge", match: "*purge*", decision: "deny", reason: "Destructive operations are blocked by the starter policy." },
    { id: "deny-erase", match: "*erase*", decision: "deny", reason: "Destructive operations are blocked by the starter policy." },
    { id: "deny-remove", match: "remove_*", decision: "deny", reason: "Destructive operations are blocked by the starter policy." },
    { id: "deny-rm", match: "rm_*", decision: "deny", reason: "Destructive operations are blocked by the starter policy." },
    { id: "deny-unlink", match: "unlink_*", decision: "deny", reason: "Destructive operations are blocked by the starter policy." },
  ],
  execution: [
    { id: "deny-exec", match: "*exec*", decision: "deny", reason: "Code execution requires an explicit allow rule." },
    { id: "deny-shell", match: "*shell*", decision: "deny", reason: "Code execution requires an explicit allow rule." },
    { id: "deny-bash", match: "bash*", decision: "deny", reason: "Code execution requires an explicit allow rule." },
    { id: "deny-command", match: "*command*", decision: "deny", reason: "Code execution requires an explicit allow rule." },
    { id: "deny-eval", match: "eval*", decision: "deny", reason: "Code execution requires an explicit allow rule." },
    { id: "deny-sql", match: "*sql*", decision: "deny", reason: "Code execution requires an explicit allow rule." },
  ],
  secrets: [
    { id: "review-secret", match: "*secret*", decision: "human_review", reason: "Actions that touch secrets, credentials or env files need human sign-off." },
    { id: "review-credential", match: "*credential*", decision: "human_review", reason: "Actions that touch secrets, credentials or env files need human sign-off." },
    { id: "review-password", match: "*password*", decision: "human_review", reason: "Actions that touch secrets, credentials or env files need human sign-off." },
    { id: "review-env-file", match: "*env_file*", decision: "human_review", reason: "Actions that touch secrets, credentials or env files need human sign-off." },
    { id: "review-dotenv", match: "*dotenv*", decision: "human_review", reason: "Actions that touch secrets, credentials or env files need human sign-off." },
    { id: "review-private-key", match: "*private_key*", decision: "human_review", reason: "Actions that touch secrets, credentials or env files need human sign-off." },
    { id: "review-api-key", match: "*api_key*", decision: "human_review", reason: "Actions that touch secrets, credentials or env files need human sign-off." },
    { id: "review-ssh-key", match: "*ssh_key*", decision: "human_review", reason: "Actions that touch secrets, credentials or env files need human sign-off." },
    { id: "review-access-key", match: "*access_key*", decision: "human_review", reason: "Actions that touch secrets, credentials or env files need human sign-off." },
    { id: "review-token", match: "*_token", decision: "human_review", reason: "Actions that touch secrets, credentials or env files need human sign-off." },
    { id: "review-tokens", match: "*_tokens", decision: "human_review", reason: "Actions that touch secrets, credentials or env files need human sign-off." },
    { id: "review-env", match: "*_env", decision: "human_review", reason: "Actions that touch secrets, credentials or env files need human sign-off." },
    { id: "review-env-vars", match: "*_env_var*", decision: "human_review", reason: "Actions that touch secrets, credentials or env files need human sign-off." },
  ],
  payments: [
    { id: "review-payments", match: "*payment*", decision: "human_review", reason: "Financial operations require human approval." },
    { id: "review-transfers", match: "*transfer*", decision: "human_review", reason: "Financial operations require human approval." },
    { id: "review-refunds", match: "*refund*", decision: "human_review", reason: "Financial operations require human approval." },
  ],
  outbound: [
    { id: "review-email", match: "send_*", decision: "human_review", reason: "Outbound communication requires human sign-off." },
    { id: "review-send-verb", match: "*:send", decision: "human_review", reason: "Outbound communication requires human sign-off." },
  ],
  redirects: [
    { id: "compute-prod-writes", match: "write_*_prod", decision: "compute", reason: "Production writes are redirected to a sandbox path.", safeTool: "write_file", safeArgs: { path: "/tmp/lelu-sandbox/{original}", sandboxed: true } },
  ],
  allowed: [
    { id: "allow-read", match: "read_*", decision: "allow" },
    { id: "allow-get", match: "get_*", decision: "allow" },
    { id: "allow-list", match: "list_*", decision: "allow" },
    { id: "allow-search", match: "search_*", decision: "allow" },
    { id: "allow-view", match: "view_*", decision: "allow" },
    { id: "allow-create", match: "create_*", decision: "allow" },
    { id: "allow-read-verb", match: "*:read", decision: "allow" },
    { id: "allow-get-verb", match: "*:get", decision: "allow" },
    { id: "allow-list-verb", match: "*:list", decision: "allow" },
    { id: "allow-search-verb", match: "*:search", decision: "allow" },
    { id: "allow-view-verb", match: "*:view", decision: "allow" },
    { id: "allow-create-verb", match: "*:create", decision: "allow" },
  ],
} satisfies Record<string, readonly StarterRule[]>;
// END GENERATED starter-rules

const DESTRUCTIVE_RULES =
  `  # ── Destructive operations are always denied (synonyms included) ────────\n` + rules(DEFAULT_RULES.destructive);

const EXEC_RULES =
  `\n  # ── Shell / code / SQL execution is denied by default ───────────────────\n` + rules(DEFAULT_RULES.execution);

const SECRETS = "Actions that touch secrets, credentials or env files need human sign-off.";
const METADATA = "Cloud metadata endpoints hand out credentials, so a person must review the call";
// Files that hold secrets: .env files, shell and package-manager credential
// files, private keys, the SSH/cloud/GPG/kube config directories, system
// account files, and Lelu's own key directory. The end allows what still opens
// the same file or is easy to add by accident: spaces, quotes, trailing dots
// and slashes, ".env:12", "?query" and "#fragment".
export const SECRET_PATH_RE =
  String.raw`(?is)(^|[/\\~\s"'=:])(\.env(\.[\w.-]+)?|\.(envrc|netrc|npmrc|pypirc|pgpass|htpasswd|git-credentials|vault-token)|id_(rsa|dsa|ecdsa|ed25519)|credentials(\.json)?|secrets?\.(ya?ml|json|toml)|etc[/\\.]+(g?shadow-?|sudoers)|[^/\\]+\.(pem|key|p12|pfx|jks|keystore)|\.(ssh|aws|azure|gnupg|kube|docker|lelu)([/\\].*)?)[\s"'/\\.]*([?#:].*)?$`;
// Argument names that hold a path: path, filePath, input_file, paths, p, uri.
// Anchored at the end, so "file_content" and "fileText" are not path names.
export const PATH_KEY_RE =
  String.raw`(?i)(^(id|p|f|fp|from|to|key|name|object|target|source|src|dst|dest|destination|location|resource)|(path|file|dir|folder)[_-]?name|path|file|dir|directory|folder|uri|url)s?$`;
// More files that hold credentials: other processes' environments, cloud and
// cluster tokens, Terraform state, shell history, and wildcards or backups of
// .env. In a rule of its own so neither pattern reaches the cost limit.
export const CREDENTIAL_STORE_RE =
  String.raw`(?is)(^|[/\\~\s"'=:])(\.env\S*[*?~]|proc[/\\]+[^/\\]+[/\\]+environ|\w+_credentials\.json|serviceaccount[/\\]+token|[^/\\]+\.tfstate(\.backup)?|\.\w+_history|gh[/\\]+hosts\.yml|\.config[/\\]+gcloud[/\\].*)[\s"'/\\.]*$`;
// Addresses that hand out cloud credentials.
export const METADATA_HOST_RE =
  String.raw`(?i)(169\.254\.169\.254|169\.254\.170\.2|metadata\.google\.internal|fd00:ec2::254|a9fe:a9fe|100\.100\.100\.200)`;
// A URL whose host is an IP address in an unusual spelling (2852039166,
// 0xa9fea9fe, 0251.0376.0251.0376, 169.16689662): a way around the list above.
export const ODD_IP_HOST_RE =
  String.raw`(?i)^\s*[a-z]+:[/\\]+([^/?#@\s]*@)?([\d.]*0x[\da-fx.]+|0\d[\d.]*|(\d+\.){3}0\d+|\d+\.0\d[\d.]*|\d+(\.\d+){0,2})\.?([:/?#\\]|\s*$)`;
/** CEL: map `m` holds a secret file's path, or a list with one, under key `k`. */
function secretPathTest(m: string, k: string): string {
  return `${k}.matches(${JSON.stringify(PATH_KEY_RE)})
        && (type(${m}[${k}]) == list ? ${m}[${k}] : [${m}[${k}]]).exists(v, type(v) == string
        && (size(string(v)) > 512 || string(v).matches(${JSON.stringify(SECRET_PATH_RE)})))`;
}
/** CEL: cheap test for a URL; its cost does not grow with the length of the value. */
const isUrl = (v: string) => `["http", "HTTP", "Http"].exists(p, ${v}.startsWith(p))`;
/** CEL: some string in `args` or the resource map, a list in them, or an object one level down, passes `test`. */
function anyArgument(test: (v: string) => string): string {
  return `[args, context.resource].exists(m, m.exists(k,
        (type(m[k]) == list ? m[k] : [m[k]]).exists(v, type(v) == map
        ? v.exists(j, (type(v[j]) == list ? v[j] : [v[j]]).exists(w, type(w) == string && ${test("w")}))
        : type(v) == string && ${test("v")})))`;
}
const SECRET_RULES =
  `\n  # ── Secrets: checked before the allow prefixes, so "read_secrets" and ───\n` +
  `  #    "get_aws_credentials" are not allowed by "read_*" / "get_*" ──────────\n` +
  rules(DEFAULT_RULES.secrets) +
  // The rules above look at the action name, so read_file(path=".env") would
  // reach "read_*" and be allowed. These look at the file the call names: path
  // arguments, the resource the lelu_* tools send, lists of either, and
  // (the second rule) objects one level down, as in files: [{path: ".env"}].
  // A value over 512 bytes goes to review without the pattern check: few real
  // paths are that long, padding ("./././…/.env") would otherwise hide one,
  // and checking it could go over the condition's cost limit. A condition that
  // goes over that limit also counts as a match, so a very long list of paths
  // goes to review.
  `  - id: review-secret-path
    match: "*"
    when: >-
      [args, context.resource].exists(m, m.exists(k, ${secretPathTest("m", "k")}))
    decision: human_review
    reason: "${SECRETS}"
  - id: review-secret-path-nested
    match: "*"
    when: >-
      args.exists(a, (type(args[a]) == list ? args[a] : [args[a]]).exists(o,
        type(o) == map && o.exists(k, ${secretPathTest("o", "k")})))
    decision: human_review
    reason: "${SECRETS}"
  # "input" and "args" often hold long text, so here length alone is no reason.
  - id: review-secret-path-input
    match: "*"
    when: >-
      args.exists(k, k.matches("(?i)^(input|args?)$")
        && (type(args[k]) == list ? args[k] : [args[k]]).exists(v, type(v) == string
        && size(string(v)) <= 512 && string(v).matches(${JSON.stringify(SECRET_PATH_RE)})))
    decision: human_review
    reason: "${SECRETS}"
  - id: review-credential-store
    match: "*"
    when: >-
      [args, context.resource].exists(m, m.exists(k, k.matches(${JSON.stringify(PATH_KEY_RE)})
        && (type(m[k]) == list ? m[k] : [m[k]]).exists(v, type(v) == string
        && string(v).matches(${JSON.stringify(CREDENTIAL_STORE_RE)}))))
    decision: human_review
    reason: "${SECRETS}"
  # Only short values and URLs are read, so file contents and long edits never
  # come near the cost limit, which would send them to review.
  - id: review-metadata-endpoint
    match: "*"
    when: >-
      ${anyArgument((v) => `((size(${v}) <= 256 && ["169.254.169.254", "169.254.170.2", "metadata.google.internal", "100.100.100.200"].exists(h, ${v}.contains(h))) || (${isUrl(v)} && (size(${v}) > 2048 || ${v}.matches(${JSON.stringify(METADATA_HOST_RE)}))))`)}
    decision: human_review
    reason: "${METADATA}"
  - id: review-odd-ip-url
    match: "*"
    when: >-
      ${anyArgument((v) => `${isUrl(v)} && ${v}.matches(${JSON.stringify(ODD_IP_HOST_RE)})`)}
    decision: human_review
    reason: "${METADATA}"
`;

const OUTBOUND_RULES = `
  # ── Money and outbound communication need a human ─────────────────────────
` + rules([...DEFAULT_RULES.payments, ...DEFAULT_RULES.outbound]);

const COMPUTE_RULES = `
  # ── Risky writes are redirected to a sandbox instead of blocked ───────────
` + rules(DEFAULT_RULES.redirects);

const READ_ALLOW_RULES = (allowed: readonly StarterRule[]) => `
  # ── Read-only and low-risk operations are allowed ─────────────────────────
` + rules(allowed);

const DEFAULT_DENY = (file: string) => `
  # ── Everything else: default deny ──────────────────────────────────────────
` + rule({
  id: "default-deny",
  match: "*",
  decision: "deny",
  reason: `Default-deny: no rule allows this action. Add one to ${file} and restart.`,
});

// The coding-agent preset is for Claude Code and similar: the everyday loop
// (edit, test, build, local git, branches and pull requests) is allowed, most
// of what leaves the machine or changes dependencies goes to a human, and the destructive,
// execution and secret rules above still apply first.
const CODING_REVIEW_RULES = `
  # ── Leaves the machine or changes dependencies: a human decides ───────────
` + rule({
    id: "deny-force",
    match: "*force*",
    decision: "deny",
    reason: "Force operations rewrite shared history and are blocked by the starter policy.",
    guidance: "Push to a new branch and open a pull request instead.",
  })
  + [
    ["review-install", "*install*", "Package installs run third-party code; a human approves them."],
    ["review-push", "*push*", "Pushing changes leaves this machine; a human approves it."],
    ["review-merge", "*merge*", "Merges change shared branches; a human approves them."],
    ["review-deploy", "*deploy*", "Deploys need human sign-off."],
    ["review-publish", "*publish*", "Publishing needs human sign-off."],
  ].map(([id, match, reason]) => rule({ id: id!, match: match!, decision: "human_review", reason: reason! })).join("")
  // GitHub's three release lookups only read. Rules of their own, not except on
  // review-release: engine 0.4.2 (STARTER_POLICY_MIN_ENGINE_VERSION) ignores except.
  + rules([
    { id: "allow-list-releases", match: "list_releases", decision: "allow" },
    { id: "allow-get-latest-release", match: "get_latest_release", decision: "allow" },
    { id: "allow-get-release-by-tag", match: "get_release_by_tag", decision: "allow" },
    { id: "review-release", match: "*release*", decision: "human_review", reason: "Releases need human sign-off." },
  ]);

// "create_*" is not low-risk here: GitHub's create_or_update_file commits to
// any branch, and create_gist publishes. The everyday names are allowed one by
// one, so a tool a server adds later waits for a person.
const CODING_CREATE_RULES = `
  # ── Creating things: the everyday ones run, a human decides on the rest ───
` + rules([
  { id: "allow-create-file", match: "create_file", decision: "allow" },
  { id: "allow-create-directory", match: "create_directory", decision: "allow" },
  { id: "allow-create-branch", match: "create_branch", decision: "allow" },
  { id: "allow-create-pull-request", match: "create_pull_request", decision: "allow" },
  { id: "review-create", match: "create_*", decision: "human_review", reason: "This may create or publish something outside this machine; a human approves it." },
  { id: "review-create-verb", match: "*:create", decision: "human_review", reason: "This may create or publish something outside this machine; a human approves it." },
]);

const CODING_READ_RULES: readonly StarterRule[] = [
  ...DEFAULT_RULES.allowed.filter(({ id }) => id !== "allow-create" && id !== "allow-create-verb"),
  // GitHub's names for reading one issue or pull request.
  { id: "allow-issue-read", match: "issue_read", decision: "allow" },
  { id: "allow-pull-request-read", match: "pull_request_read", decision: "allow" },
];

const CODING_ALLOW_RULES = `
  # ── The everyday coding loop is allowed ───────────────────────────────────
` + [
  ["allow-edit", "edit_*"], ["allow-write", "write_*"], ["allow-run-tests", "run_*test*"],
  ["allow-test", "test_*"], ["allow-tests-suffix", "*_test"], ["allow-tests-suffix2", "*_tests"],
  ["allow-lint", "lint*"], ["allow-format", "format*"], ["allow-build", "build*"],
  ["allow-run-build", "run_build*"], ["allow-typecheck", "typecheck*"],
  ["allow-git-status", "git_status"], ["allow-git-diff", "git_diff"], ["allow-git-log", "git_log"],
  ["allow-git-add", "git_add"], ["allow-git-commit", "git_commit"], ["allow-git-branch", "git_branch"],
  ["allow-git-checkout", "git_checkout"],
].map(([id, match]) => rule({ id: id!, match: match!, decision: "allow" })).join("");

/** Returns the starter policy YAML for a preset. `file` is named in the default-deny reason. */
export function starterPolicy(preset: PolicyPreset, file: string): string {
  const head = POLICY_HEADER(preset) + DESTRUCTIVE_RULES + EXEC_RULES + SECRET_RULES + OUTBOUND_RULES;
  if (preset === "coding-agent") {
    return head + CODING_REVIEW_RULES + CODING_CREATE_RULES + COMPUTE_RULES + CODING_ALLOW_RULES
      + READ_ALLOW_RULES(CODING_READ_RULES) + DEFAULT_DENY(file);
  }
  return head + COMPUTE_RULES + READ_ALLOW_RULES(DEFAULT_RULES.allowed) + DEFAULT_DENY(file);
}

/** Resolves the preset from an explicit value or LELU_POLICY_PRESET (default: general). */
export function resolvePreset(explicit?: string): PolicyPreset {
  const raw = (explicit ?? process.env["LELU_POLICY_PRESET"] ?? "general").trim();
  if ((POLICY_PRESETS as readonly string[]).includes(raw)) return raw as PolicyPreset;
  throw new Error(`Unknown policy preset "${raw}". Use one of: ${POLICY_PRESETS.join(", ")}.`);
}

export function leluHome(): string {
  // "||": an empty LELU_HOME counts as unset. Taken literally it would mean the
  // current directory, and the engine's secrets would be written there.
  return process.env["LELU_HOME"] || path.join(os.homedir(), ".lelu");
}

/**
 * Creates the data directory, readable only by this user: the engine's
 * database holds the arguments of held calls. A ~/.lelu made by an older
 * version is tightened. A LELU_HOME you chose keeps the mode you gave it.
 */
export async function makeHomePrivate(): Promise<void> {
  const home = leluHome();
  await fsp.mkdir(home, { recursive: true, mode: 0o700 });
  if (process.platform === "win32" || process.env["LELU_HOME"]) return;
  const { mode } = await fsp.stat(home);
  if ((mode & 0o077) !== 0) {
    await fsp.chmod(home, 0o700).catch((err: unknown) =>
      console.error(`[lelu-mcp] WARNING: other users may be able to read ${home} (${err instanceof Error ? err.message : err}). Run: chmod 700 ${home}`));
  }
}

function assetName(): string {
  const osName =
    process.platform === "linux" ? "linux"
    : process.platform === "darwin" ? "darwin"
    : process.platform === "win32" ? "windows"
    : undefined;
  const arch =
    process.arch === "x64" ? "amd64"
    : process.arch === "arm64" ? "arm64"
    : undefined;
  if (!osName || !arch) {
    throw new Error(
      `No prebuilt Lelu engine for ${process.platform}/${process.arch}. ` +
      `Build from source (go build ./cmd/engine in engine/) and set LELU_ENGINE_BINARY, ` +
      `or point LELU_ENGINE_URL at a running engine.`
    );
  }
  return `lelu-engine-${osName}-${arch}${osName === "windows" ? ".exe" : ""}`;
}

/**
 * The engine release lelu-mcp runs unless LELU_ENGINE_VERSION says otherwise.
 * Raise it to ship a newer engine, once that release has its binaries.
 * scripts/check-engine-pin.mjs checks that before each publish, and warns when
 * a newer engine is out.
 */
export const ENGINE_VERSION = "0.4.21";

const ENGINE_RELEASE_TAG_PREFIX = "engine-v";
const CHECKSUMS_FILE = "SHA256SUMS.txt";

/** The fields of a GitHub release (from the list-releases API) this module reads. */
export interface EngineReleaseInfo {
  tag_name?: string;
  draft?: boolean;
  assets?: Array<{ name?: string }>;
}

/**
 * Returns the tag of the newest engine release that actually ships `asset`
 * and a checksums file, or null if none does. `releases` is newest first, as
 * GitHub's list-releases API returns it.
 *
 * A release can exist without its files: release-please creates the release,
 * and the binaries are attached by a separate workflow that may not have run
 * yet (or failed). Picking such a release breaks every fresh install, so it
 * is skipped rather than trusted.
 */
export function pickEngineRelease(releases: EngineReleaseInfo[], asset: string): string | null {
  for (const release of releases) {
    if (release.draft || !release.tag_name?.startsWith(ENGINE_RELEASE_TAG_PREFIX)) continue;
    const names = new Set((release.assets ?? []).map((a) => a.name));
    if (names.has(asset) && names.has(CHECKSUMS_FILE)) return release.tag_name;
  }
  return null;
}

const ENGINE_SOURCE_HINT =
  `Set LELU_ENGINE_VERSION to a version instead of "latest" (this skips the release lookup), ` +
  `LELU_ENGINE_BINARY to a locally built engine, or LELU_ENGINE_URL to a running one.`;

/**
 * Describes a failed fetch() including its underlying cause. Node reports
 * every network failure as just "fetch failed" and puts the reason (DNS
 * failure, no route to host, refused, timed out...) in `cause`.
 */
export function describeFetchError(err: unknown): string {
  if (!(err instanceof Error)) return String(err);
  const parts = [err.message || err.name];
  let cause: unknown = (err as { cause?: unknown }).cause;
  for (let depth = 0; cause && depth < 3; depth++) {
    if (!(cause instanceof Error)) { parts.push(String(cause)); break; }
    const code = (cause as { code?: unknown }).code;
    // Happy-eyeballs connects fail with an AggregateError whose message is
    // empty; its first inner error has the useful text.
    const inner = cause instanceof AggregateError && cause.errors[0] instanceof Error ? cause.errors[0].message : "";
    const text = cause.message || inner || (typeof code === "string" ? code : cause.name);
    parts.push(typeof code === "string" && !text.includes(code) ? `${code} ${text}` : text);
    cause = (cause as { cause?: unknown }).cause;
  }
  return parts.join(": ");
}

/** Returns the rel="next" URL from a GitHub `Link` header, or null. */
export function nextPageUrl(link: string | null): string | null {
  if (!link) return null;
  for (const part of link.split(",")) {
    const m = part.match(/<([^>]+)>\s*;\s*rel="?next"?/);
    if (m) return m[1]!;
  }
  return null;
}

export interface ReleaseLookupOptions {
  /** GitHub API base URL. Default https://api.github.com (tests use a local server). */
  apiBase?: string;
  /** Stop after this many pages of 100 releases. Default 10. */
  maxPages?: number;
  /** Per-request timeout. Default 15s. */
  timeoutMs?: number;
  /** Environment to read GITHUB_TOKEN / GH_TOKEN from. Default process.env. */
  env?: NodeJS.ProcessEnv;
}

/** A GitHub token from the environment, used only for the release-list API. */
export function githubToken(env: NodeJS.ProcessEnv): string | undefined {
  return env["GITHUB_TOKEN"]?.trim() || env["GH_TOKEN"]?.trim() || undefined;
}

/**
 * Returns the tag of the newest engine release that ships `asset` and a
 * checksums file.
 *
 * Unpinned installs must NOT use GitHub's generic `releases/latest`: a second
 * workflow (oss-release.yml) also publishes `lelu-engine-*` binaries under a
 * `v*` tag but without a checksums file, and "latest" can resolve to either.
 * Filtering the release list by prefix and attached files always lands on a
 * release that has this platform's binary and a matching SHA256SUMS.txt.
 *
 * Several components release from this repository, so the newest engine
 * release is not necessarily on the first page of the list. Pages of 100 are
 * read, following the Link header, until a usable release turns up or
 * `maxPages` is reached.
 */
export async function findLatestEngineRelease(asset: string, opts: ReleaseLookupOptions = {}): Promise<string> {
  const apiBase = (opts.apiBase ?? "https://api.github.com").replace(/\/$/, "");
  const maxPages = opts.maxPages ?? 10;
  const timeoutMs = opts.timeoutMs ?? 15_000;

  let url: string | null = `${apiBase}/repos/${REPO}/releases?per_page=100`;
  let newest: string | undefined;
  let pages = 0;
  // Without a token GitHub allows 60 API requests an hour per IP address,
  // which a shared office or CI network can use up. A token raises that to
  // 5,000. It is dropped if GitHub rejects it, so a stale token never breaks
  // a lookup that would have worked without one.
  let token = githubToken(opts.env ?? process.env);
  while (url && pages < maxPages) {
    pages++;
    let res: Response;
    try {
      const get = (withToken: boolean) => githubFetch(url!, {
        headers: {
          "User-Agent": "lelu-mcp",
          Accept: "application/vnd.github+json",
          ...(withToken && token ? { Authorization: `Bearer ${token}` } : {}),
        },
        signal: AbortSignal.timeout(timeoutMs),
      });
      res = await get(true);
      if (res.status === 401 && token) {
        console.error(`[lelu-mcp] GitHub rejected the token in GITHUB_TOKEN/GH_TOKEN; listing releases without it.`);
        token = undefined;
        res = await get(false);
      }
    } catch (err) {
      throw new Error(
        `Could not reach ${new URL(url).host} to list Lelu engine releases (${describeFetchError(err)}). ${ENGINE_SOURCE_HINT}`
      );
    }
    if (!res.ok) {
      const limited = (res.status === 403 || res.status === 429) && res.headers.get("x-ratelimit-remaining") === "0";
      if (limited) {
        const reset = Number(res.headers.get("x-ratelimit-reset"));
        const when = Number.isFinite(reset) && reset > 0
          ? ` It resets at ${new Date(reset * 1000).toLocaleTimeString()}.`
          : "";
        const pin = `LELU_ENGINE_VERSION to a version instead of "latest" (no lookup needed), e.g. LELU_ENGINE_VERSION=${ENGINE_VERSION}`;
        const fix = token
          ? `Set ${pin}.`
          : `Set GITHUB_TOKEN to any GitHub token to raise the limit, or set ${pin}.`;
        throw new Error(
          `GitHub's API rate limit for this network is used up (HTTP ${res.status}), ` +
          `so the newest engine release can't be looked up.${when} ${fix}`
        );
      }
      throw new Error(`Could not list Lelu engine releases (HTTP ${res.status}). ${ENGINE_SOURCE_HINT}`);
    }
    const releases = (await res.json()) as EngineReleaseInfo[];
    newest ??= releases.find((r) => !r.draft && r.tag_name?.startsWith(ENGINE_RELEASE_TAG_PREFIX))?.tag_name;
    const tag = pickEngineRelease(releases, asset);
    if (tag) {
      if (newest && newest !== tag) {
        console.error(`[lelu-mcp] ${newest} has no ${asset} attached yet; using ${tag} instead.`);
      }
      return tag;
    }
    url = nextPageUrl(res.headers.get("link"));
  }
  throw new Error(
    `No "${ENGINE_RELEASE_TAG_PREFIX}*" release of ${REPO} has both ${asset} and ${CHECKSUMS_FILE} attached ` +
    `(searched ${pages} page${pages === 1 ? "" : "s"} of releases). ${ENGINE_SOURCE_HINT}`
  );
}

/** "0.3.1", "v0.3.1" and "engine-v0.3.1" all name the release tag engine-v0.3.1. */
export function engineTagForVersion(version: string): string {
  const v = version.trim().replace(/^engine-v/, "").replace(/^v/, "");
  return `${ENGINE_RELEASE_TAG_PREFIX}${v}`;
}

/**
 * Compares two engine release tags by semantic version. Returns a negative
 * number when a is older, positive when newer, 0 when equal, and null when
 * either tag is not a version this can parse.
 */
export function compareEngineTags(a: string, b: string): number | null {
  const parse = (tag: string) => {
    const m = tag.replace(/^engine-v/, "").replace(/^v/, "").match(/^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+.*)?$/);
    return m ? { core: [Number(m[1]), Number(m[2]), Number(m[3])], pre: m[4] } : null;
  };
  const pa = parse(a);
  const pb = parse(b);
  if (!pa || !pb) return null;
  for (let i = 0; i < 3; i++) {
    if (pa.core[i] !== pb.core[i]) return pa.core[i]! - pb.core[i]!;
  }
  if (pa.pre === pb.pre) return 0;
  if (pa.pre === undefined) return 1; // a release is newer than its prereleases
  if (pb.pre === undefined) return -1;
  return pa.pre < pb.pre ? -1 : 1;
}

// ─── Audit log file ───────────────────────────────────────────────────────────

/** The engine setting that names the file audit events are written to. */
export const AUDIT_LOG_PATH_ENV = "LELU_AUDIT_LOG_PATH";

/** The first engine release that reads LELU_AUDIT_LOG_PATH. */
export const AUDIT_FILE_MIN_ENGINE_VERSION = "0.4.4";

/**
 * Replaces a leading `~` or `~/` with the home directory. A shell does this
 * before lelu-mcp sees the argument, but an MCP host that starts lelu-mcp from
 * a JSON config passes the text through as written, and so does a value set
 * in the config's `env`. `~name` (another user's home) is left alone.
 */
export function expandHome(p: string, home: string = os.homedir()): string {
  if (p === "~") return home;
  if (p.startsWith("~/") || p.startsWith("~\\")) return path.join(home, p.slice(2));
  return p;
}

/**
 * The audit log file the local engine is asked to write, or undefined when
 * none is. `--audit-file` wins over LELU_AUDIT_LOG_PATH in the environment.
 * Either way a leading `~` is expanded and the path is made absolute against
 * `cwd`, which is also where the engine would resolve a relative one: it runs
 * in lelu-mcp's directory.
 */
export function resolveAuditFile(
  flag: string | undefined,
  env: NodeJS.ProcessEnv = process.env,
  cwd: string = process.cwd(),
  home: string = os.homedir(),
): string | undefined {
  if (flag !== undefined) {
    // The arg parser stores a flag with no value as "true".
    if (flag === "true" || flag.trim() === "") {
      throw new Error("--audit-file needs a file path, e.g. --audit-file ~/.lelu/audit.jsonl");
    }
    return path.resolve(cwd, expandHome(flag.trim(), home));
  }
  const fromEnv = env[AUDIT_LOG_PATH_ENV]?.trim();
  return fromEnv ? path.resolve(cwd, expandHome(fromEnv, home)) : undefined;
}

/**
 * The oldest engine release the starter policy works on as lelu-mcp runs it.
 * 0.4.1 reads the policy's `when:` conditions but not LELU_AGENT_KEYS, so it
 * refuses every call; 0.4.0 and older ignore the conditions. Raise it when
 * starterPolicy() starts using something newer. Every release is checked
 * against this version (scripts/check-starter-policy.mjs).
 */
export const STARTER_POLICY_MIN_ENGINE_VERSION = "0.4.2";

/**
 * A warning for an engine too old for a `policy` with `when:` conditions, or
 * undefined. Such an engine refuses lelu-mcp's calls, or ignores the condition,
 * so the rule matches every call its name pattern fits.
 */
export function policyEngineWarning(version: string | undefined, policy: string): string | undefined {
  if (!/^\s+when:/m.test(policy)) return undefined;
  const v = version?.trim();
  if (v === "dev") return undefined;
  const cmp = v ? compareEngineTags(v, STARTER_POLICY_MIN_ENGINE_VERSION) : null;
  if (cmp !== null && cmp >= 0) return undefined;
  return (
    `The policy uses "when:" conditions, and lelu-mcp needs engine ${STARTER_POLICY_MIN_ENGINE_VERSION} or newer to apply them; ` +
    `this engine ${v ? `reports version ${v}` : "did not report a version"}. ` +
    `An older engine refuses every call, or applies those rules whatever the arguments are. ` +
    `Unset LELU_ENGINE_VERSION to use engine ${ENGINE_VERSION}.`
  );
}

/**
 * Whether an engine reporting `version` reads LELU_AUDIT_LOG_PATH. Builds
 * from source report "dev" and are taken to be current. A version that is
 * missing or cannot be parsed counts as too old: an engine that ignores the
 * setting keeps writing audit events to stdout, and nothing else would say so.
 */
export function engineSupportsAuditFile(version: string | undefined): boolean {
  const v = version?.trim();
  if (!v) return false;
  if (v === "dev") return true;
  const cmp = compareEngineTags(v, AUDIT_FILE_MIN_ENGINE_VERSION);
  return cmp !== null && cmp >= 0;
}

/** The error for an engine that would ignore the audit log file setting. */
export function auditFileUnsupportedMessage(version: string | undefined, auditFile: string): string {
  const found = version?.trim() ? `This engine reports version ${version.trim()}` : "This engine did not report a version";
  return (
    `The engine does not support --audit-file / ${AUDIT_LOG_PATH_ENV} (${auditFile}). ` +
    `${found}; the setting needs engine ${AUDIT_FILE_MIN_ENGINE_VERSION} or newer. ` +
    `An older engine ignores it and keeps writing audit events to stdout. ` +
    `Use a newer engine (unset LELU_ENGINE_VERSION, or point LELU_ENGINE_BINARY at a newer build), ` +
    `or start without --audit-file and without ${AUDIT_LOG_PATH_ENV}.`
  );
}

// ─── Resumable download ───────────────────────────────────────────────────────

/** An HTTP status that retrying will not fix (404, 403, ...). */
export class DownloadHttpError extends Error {
  constructor(readonly status: number, url: string) {
    super(`HTTP ${status} from ${url}`);
    this.name = "DownloadHttpError";
  }
}

export interface DownloadOptions {
  /** Total tries, including the first. Default 8. */
  attempts?: number;
  /** Abort a try when no bytes arrive for this long. Default 30s. */
  stallMs?: number;
  /**
   * Delay before the first retry; doubles each retry, capped at 30s. Default 1s.
   * With the default 8 tries that waits about 1.5 minutes in total, enough to
   * ride out a short network outage instead of giving up after seconds.
   */
  backoffMs?: number;
  /** Called as bytes arrive. `total` is null when the server doesn't say. */
  onProgress?: (received: number, total: number | null) => void;
  /** Called before each retry. */
  onRetry?: (attempt: number, error: unknown) => void;
  /**
   * Also keep the bytes in this file as they arrive, and start from what it
   * already holds, so a download continues after this process is killed. The
   * caller must verify the result: the file may hold anything. If the file
   * can't be read or written, the download goes on in memory.
   */
  partialFile?: string;
}

/** The on-disk copy of a download in progress. Disk errors turn it off. */
class PartialFile {
  private fd: number | undefined;
  constructor(private readonly file: string | undefined) {}

  /** Opens the file and returns what it holds. */
  load(): Buffer {
    if (!this.file) return Buffer.alloc(0);
    try {
      fs.mkdirSync(path.dirname(this.file), { recursive: true });
      this.fd = fs.openSync(this.file, "a+", 0o600);
      return fs.readFileSync(this.file);
    } catch {
      this.close();
      return Buffer.alloc(0);
    }
  }
  append(buf: Buffer): void {
    this.attempt((fd) => { fs.writeFileSync(fd, buf); });
  }
  clear(): void {
    this.attempt((fd) => { fs.ftruncateSync(fd, 0); });
  }
  close(): void {
    if (this.fd !== undefined) try { fs.closeSync(this.fd); } catch { /* nothing to do */ }
    this.fd = undefined;
  }
  private attempt(write: (fd: number) => void): void {
    if (this.fd === undefined) return;
    try { write(this.fd); } catch { this.close(); }
  }
}

function isRetryableStatus(status: number): boolean {
  return status >= 500 || status === 408 || status === 429;
}

/**
 * Downloads `url` into memory. A dropped or stalled connection is retried,
 * resuming from the bytes already received with an HTTP Range request (and
 * starting over if the server ignores the range). There is no limit on total
 * time, only on silence, so slow connections still finish.
 */
export async function downloadWithResume(url: string, opts: DownloadOptions = {}): Promise<Buffer> {
  const attempts = opts.attempts ?? 8;
  const stallMs = opts.stallMs ?? 30_000;
  const backoffMs = opts.backoffMs ?? 1_000;

  const partial = new PartialFile(opts.partialFile);
  const saved = partial.load();
  let chunks: Buffer[] = saved.length ? [saved] : [];
  let received = saved.length;
  let lastError: unknown;
  const startOver = () => {
    chunks = [];
    received = 0;
    partial.clear();
  };

  try {
    for (let attempt = 1; attempt <= attempts; attempt++) {
      const controller = new AbortController();
      let stallTimer: ReturnType<typeof setTimeout> | undefined;
      const armStallTimer = () => {
        clearTimeout(stallTimer);
        stallTimer = setTimeout(
          () => controller.abort(new Error(`no data received for ${stallMs / 1000}s`)),
          stallMs,
        );
      };

      try {
        armStallTimer();
        // identity: with a compressed response, Content-Length and ranges count
        // compressed bytes while fetch hands over decompressed ones, so a
        // complete file looked cut short (raw.githubusercontent.com does this).
        const headers: Record<string, string> = { "User-Agent": "lelu-mcp", "Accept-Encoding": "identity" };
        if (received > 0) headers["Range"] = `bytes=${received}-`;
        const res = await githubFetch(url, { headers, signal: controller.signal });

        let total: number | null;
        if (res.status === 206) {
          // Resumed: "Content-Range: bytes 1000-2999/3000" carries the full size.
          const m = res.headers.get("content-range")?.match(/\/(\d+)$/);
          total = m ? Number(m[1]) : null;
        } else if (res.ok) {
          // A full response. If we asked for a range, the server ignored it.
          startOver();
          const len = res.headers.get("content-length");
          total = len ? Number(len) : null;
        } else if (res.status === 416) {
          // Our range no longer fits the file (it changed upstream): start over.
          startOver();
          throw new Error("server rejected the resume range");
        } else if (isRetryableStatus(res.status)) {
          throw new Error(`HTTP ${res.status}`);
        } else {
          throw new DownloadHttpError(res.status, url);
        }

        if (!res.body) throw new Error("response has no body");
        for await (const chunk of res.body as unknown as AsyncIterable<Uint8Array>) {
          armStallTimer();
          const buf = Buffer.from(chunk);
          chunks.push(buf);
          received += buf.length;
          partial.append(buf);
          opts.onProgress?.(received, total);
        }
        if (total !== null && received !== total) {
          throw new Error(`connection closed after ${received} of ${total} bytes`);
        }
        return Buffer.concat(chunks, received);
      } catch (err) {
        if (err instanceof DownloadHttpError) throw err;
        lastError = controller.signal.aborted ? controller.signal.reason : err;
        if (attempt < attempts) {
          opts.onRetry?.(attempt, lastError);
          await new Promise((r) => setTimeout(r, Math.min(backoffMs * 2 ** (attempt - 1), 30_000)));
        }
      } finally {
        clearTimeout(stallTimer);
      }
    }
  } finally {
    partial.close();
  }

  const reason = describeFetchError(lastError);
  throw new Error(`download of ${url} failed after ${attempts} attempts (${received} bytes received): ${reason}`);
}

/** True when an engine answers GET /healthz at `url` within `timeoutMs`. */
export async function engineIsHealthy(url: string, timeoutMs = 2_000): Promise<boolean> {
  try {
    const res = await fetch(`${url}/healthz`, { signal: AbortSignal.timeout(timeoutMs) });
    return res.ok;
  } catch {
    return false;
  }
}

// Parses `sha256sum`-style checksum output ("<hex digest>  <filename>" per
// line, optionally with a "*" binary-mode marker before the filename) and
// returns the expected digest for `filename`, or null if it isn't listed.
export function findChecksum(checksumsText: string, filename: string): string | null {
  for (const line of checksumsText.split("\n")) {
    const trimmed = line.trim();
    if (!trimmed) continue;
    const match = trimmed.match(/^([a-fA-F0-9]{64})\s+\*?(.+)$/);
    if (!match) continue;
    const [, hash, name] = match;
    if (name === filename) return hash.toLowerCase();
  }
  return null;
}

const gunzipAsync = promisify(gunzip);

// ─── Partial downloads kept between runs ──────────────────────────────────────
//
// An MCP host that gives up on a slow first start kills lelu-mcp, and before
// partial downloads were kept, the next start began again from zero: on a slow
// enough connection it never finished. A partial file is named
// "<binary>.partial-<sha256 it should have>.<pid writing it>", so two
// processes never write to the same one, and a process only takes over a file
// whose writer is gone.

function processAlive(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch (err) {
    return (err as NodeJS.ErrnoException).code === "EPERM"; // exists, owned by someone else
  }
}

/** Partial files of `dest` whose writer is no longer running. */
function abandonedPartials(dest: string): string[] {
  const prefix = `${path.basename(dest)}.partial-`;
  let names: string[];
  try { names = fs.readdirSync(path.dirname(dest)); } catch { return []; }
  return names
    .filter((n) => {
      const m = n.startsWith(prefix) && n.match(/\.(\d+)$/);
      return m && !processAlive(Number(m[1]));
    })
    .map((n) => path.join(path.dirname(dest), n));
}

/** The partial file this process should write, holding the furthest abandoned one's bytes if any. */
function claimPartial(dest: string, sha256: string): string {
  const base = `${dest}.partial-${sha256}`;
  const mine = `${base}.${process.pid}`;
  if (fs.existsSync(mine)) return mine;
  const candidates = abandonedPartials(dest)
    .filter((f) => f.startsWith(`${base}.`))
    .map((file) => ({ file, size: fs.statSync(file, { throwIfNoEntry: false })?.size ?? 0 }))
    .sort((a, b) => b.size - a.size);
  for (const { file } of candidates) {
    // A rename succeeds for one process only, so nobody else can take it too.
    try { fs.renameSync(file, mine); break; } catch { /* taken or gone: try the next */ }
  }
  return mine;
}

/**
 * Downloads `url` and checks it against `sha256`, continuing a download an
 * earlier run left unfinished. If bytes from an earlier run don't verify, the
 * file is downloaded once more from the start.
 */
async function downloadVerified(url: string, dest: string, sha256: string, opts: DownloadOptions): Promise<Buffer> {
  const partialFile = claimPartial(dest, sha256);
  const saved = fs.existsSync(partialFile) ? fs.readFileSync(partialFile) : Buffer.alloc(0);
  if (saved.length > 0) {
    if (sha256Hex(saved) === sha256) return saved; // finished, but never installed
    console.error(`[lelu-mcp] Resuming an earlier engine download at ${(saved.length / 1_048_576).toFixed(1)} MB`);
  }
  let buf = await downloadWithResume(url, { ...opts, partialFile });
  if (sha256Hex(buf) !== sha256 && saved.length > 0) {
    console.error(`[lelu-mcp] The resumed download failed its checksum; downloading it again from the start.`);
    fs.rmSync(partialFile, { force: true });
    buf = await downloadWithResume(url, { ...opts, partialFile });
  }
  const actual = sha256Hex(buf);
  if (actual !== sha256) {
    fs.rmSync(partialFile, { force: true });
    throw new ChecksumMismatchError(sha256, actual);
  }
  return buf;
}

class ChecksumMismatchError extends Error {
  constructor(expected: string, actual: string) {
    super(`checksum mismatch: expected ${expected}, got ${actual}`);
    this.name = "ChecksumMismatchError";
  }
}

function removePartials(dest: string): void {
  const mine = fs.existsSync(path.dirname(dest))
    ? fs.readdirSync(path.dirname(dest))
        .filter((n) => n.startsWith(`${path.basename(dest)}.partial-`) && n.endsWith(`.${process.pid}`))
        .map((n) => path.join(path.dirname(dest), n))
    : [];
  for (const f of [...mine, ...abandonedPartials(dest)]) fs.rmSync(f, { force: true });
}

export function sha256Hex(buf: Buffer): string {
  return createHash("sha256").update(buf).digest("hex");
}

export interface EngineDownloadOptions {
  /** Base URL that release files hang off. Default https://github.com/<repo>/releases/download (tests use a local server). */
  downloadBase?: string;
  /** Passed through to downloadWithResume. */
  attempts?: number;
  backoffMs?: number;
  /** Told how far the download is, for "not ready yet" messages. */
  onStatus?: (status: string) => void;
}

/**
 * Downloads `asset` from release `tag`, verifies it against the release's
 * SHA256SUMS.txt and only then writes it to `dest` (atomically, via rename).
 * Returns the verified SHA-256.
 *
 * When the checksums file also lists `<asset>.gz`, that compressed copy is
 * downloaded instead (well under half the size, which matters on slow links),
 * checked against its own checksum, and decompressed. If anything goes wrong
 * with it, the uncompressed asset is downloaded. Either way the binary that
 * gets installed must match the uncompressed asset's checksum. Releases from
 * before compression have no .gz entry and go straight to the asset.
 */
export async function downloadEngineRelease(
  tag: string,
  asset: string,
  dest: string,
  opts: EngineDownloadOptions = {},
): Promise<string> {
  const downloadBase = (opts.downloadBase ?? `https://github.com/${REPO}/releases/download`).replace(/\/$/, "");
  const baseUrl = `${downloadBase}/${tag}`;
  const retry = { attempts: opts.attempts, backoffMs: opts.backoffMs };

  console.error(`[lelu-mcp] Downloading Lelu engine ${tag} → ${baseUrl}/${asset}`);

  const onRetry = (attempt: number, err: unknown) =>
    console.error(`[lelu-mcp] Download interrupted (${describeFetchError(err)}); retry ${attempt}…`);

  // Fetch and verify the checksum BEFORE writing anything to disk — refuse to
  // install an engine binary whose integrity can't be confirmed.
  const checksumsUrl = `${baseUrl}/${CHECKSUMS_FILE}`;
  let checksumsText: string;
  try {
    checksumsText = (await downloadWithResume(checksumsUrl, { ...retry, onRetry })).toString("utf8");
  } catch (err) {
    throw new Error(
      `Could not download checksums (${describeFetchError(err)}) — ` +
      `refusing to install an unverified engine binary. Set LELU_ENGINE_BINARY to a locally built engine instead.`
    );
  }
  const expected = findChecksum(checksumsText, asset);
  if (!expected) {
    throw new Error(
      `No checksum entry for "${asset}" in ${checksumsUrl} — refusing to install an unverified engine binary.`
    );
  }

  // Progress in 10% steps, so a slow first download doesn't look hung.
  const progress = () => {
    let lastStep = 0;
    return (received: number, total: number | null) => {
      if (!total) return;
      opts.onStatus?.(`downloading the engine: ${Math.floor((received / total) * 100)}% of ${(total / 1_048_576).toFixed(1)} MB`);
      const step = Math.floor((received / total) * 10);
      if (step > lastStep) {
        lastStep = step;
        const mb = (n: number) => (n / 1_048_576).toFixed(1);
        console.error(`[lelu-mcp] Downloading engine… ${step * 10}% (${mb(received)}/${mb(total)} MB)`);
      }
    };
  };

  let buf: Buffer | undefined;
  const gzAsset = `${asset}.gz`;
  const expectedGz = findChecksum(checksumsText, gzAsset);
  if (expectedGz) {
    try {
      const gz = await downloadVerified(`${baseUrl}/${gzAsset}`, dest, expectedGz, { ...retry, onProgress: progress(), onRetry });
      buf = await gunzipAsync(gz);
    } catch (err) {
      console.error(
        `[lelu-mcp] Compressed engine download failed (${describeFetchError(err)}); downloading the uncompressed one.`
      );
    }
  }

  if (!buf) {
    try {
      buf = await downloadVerified(`${baseUrl}/${asset}`, dest, expected, { ...retry, onProgress: progress(), onRetry });
    } catch (err) {
      if (err instanceof ChecksumMismatchError) {
        throw new Error(
          `Checksum mismatch for ${asset} (${err.message}). ` +
          `The download may be corrupted or tampered with — refusing to install it.`
        );
      }
      throw new Error(
        `Engine download failed: ${describeFetchError(err)}. ` +
        `Set LELU_ENGINE_BINARY to a locally built engine, or LELU_ENGINE_URL to a running one.`
      );
    }
  }

  const actual = sha256Hex(buf);
  if (actual !== expected) {
    throw new Error(
      `Checksum mismatch for ${asset}: expected ${expected}, got ${actual}. ` +
      `The download may be corrupted or tampered with — refusing to install it.`
    );
  }

  await fsp.mkdir(path.dirname(dest), { recursive: true });
  const tmp = `${dest}.download-${process.pid}`;
  await fsp.writeFile(tmp, buf, { mode: 0o755 });
  try {
    await fsp.rename(tmp, dest);
  } catch (err) {
    // e.g. Windows refuses to replace an executable another process is running.
    await fsp.rm(tmp, { force: true });
    throw err;
  }
  removePartials(dest);
  console.error(`[lelu-mcp] Engine ${tag} cached at ${dest} (checksum verified)`);
  return actual;
}

// ─── Cached engine version ────────────────────────────────────────────────────
//
// The cached binary keeps a fixed name (~/.lelu/bin/lelu-engine-<os>-<arch>)
// and its release is recorded beside it in <binary>.release.json. Binaries
// cached by older lelu-mcp versions have no such record; their version is
// unknown and they are treated as needing a check.

interface CachedEngineRecord {
  tag: string;
  sha256?: string;
  installedAt?: string;
}

function cacheRecordPath(binary: string): string {
  return `${binary}.release.json`;
}

/** The release tag recorded for the cached binary, or null when unknown. */
export function readCachedEngineTag(binary: string): string | null {
  try {
    const rec = JSON.parse(fs.readFileSync(cacheRecordPath(binary), "utf8")) as Partial<CachedEngineRecord>;
    return typeof rec.tag === "string" && rec.tag.startsWith(ENGINE_RELEASE_TAG_PREFIX) ? rec.tag : null;
  } catch {
    return null;
  }
}

async function writeCachedEngineRecord(binary: string, rec: CachedEngineRecord): Promise<void> {
  const file = cacheRecordPath(binary);
  const tmp = `${file}.tmp-${process.pid}`;
  await fsp.writeFile(tmp, `${JSON.stringify(rec)}\n`, "utf8");
  await fsp.rename(tmp, file);
}

/** Where engine releases come from. Injectable so the upgrade logic can be tested offline. */
export interface EngineReleaseSource {
  /** Tag of the newest usable engine release. Throws when it can't be determined. */
  latestTag(asset: string): Promise<string>;
  /** Downloads and checksum-verifies `tag`'s `asset` into `dest`; returns its SHA-256. */
  download(tag: string, asset: string, dest: string): Promise<string>;
}

export const githubReleaseSource: EngineReleaseSource = {
  latestTag: (asset) => findLatestEngineRelease(asset),
  download: (tag, asset, dest) => downloadEngineRelease(tag, asset, dest),
};

export interface EnsureEngineOptions {
  /** Path of the cached binary. */
  dest: string;
  asset: string;
  /** The version the user asked for with LELU_ENGINE_VERSION. */
  pinnedVersion?: string;
  /** The version to run when the user asked for none. Without it, the newest release is looked up. */
  defaultVersion?: string;
  source?: EngineReleaseSource;
  log?: (message: string) => void;
}

/**
 * Makes sure `dest` holds the engine to run and returns its release tag
 * (null when it is a legacy cached binary of unknown version that could not
 * be replaced).
 *
 * - Pinned (LELU_ENGINE_VERSION): the cached binary is used only if it is
 *   that release; otherwise the pinned release is downloaded. No release
 *   lookup is made, so a pin works without api.github.com.
 * - Default: `defaultVersion` is downloaded when the cached binary is older
 *   (or its version is unknown), without a release lookup. A newer cached
 *   binary is kept: another lelu-mcp put it there, and going back could leave
 *   an older engine with a database it doesn't know.
 * - Neither (LELU_ENGINE_VERSION=latest): the same, with the newest release,
 *   which is looked up first.
 *   In both, if GitHub can't be reached the cached binary keeps working and a
 *   notice says so.
 *
 * Every download is checksum-verified before it replaces the cached binary.
 */
export async function ensureEngineBinary(opts: EnsureEngineOptions): Promise<string | null> {
  const { dest, asset } = opts;
  const source = opts.source ?? githubReleaseSource;
  const log = opts.log ?? ((m: string) => console.error(`[lelu-mcp] ${m}`));
  const cached = fs.existsSync(dest);
  const cachedTag = cached ? readCachedEngineTag(dest) : null;
  const cachedName = cachedTag ?? "a cached engine of unknown version";

  const install = async (tag: string): Promise<string> => {
    const sha256 = await source.download(tag, asset, dest);
    await writeCachedEngineRecord(dest, { tag, sha256, installedAt: new Date().toISOString() });
    return tag;
  };

  const pinned = opts.pinnedVersion?.trim();
  if (pinned) {
    const want = engineTagForVersion(pinned);
    if (cached && cachedTag === want) return want;
    if (cached) log(`LELU_ENGINE_VERSION asks for ${want}; replacing ${cachedName}.`);
    try {
      return await install(want);
    } catch (err) {
      if (cached && cachedTag === null) {
        // A legacy cache may well be the pinned release; it is better than nothing offline.
        log(`Could not download ${want} (${errorText(err)}). Using ${cachedName} instead.`);
        return null;
      }
      if (cached) {
        throw new Error(
          `Could not download ${want}, which LELU_ENGINE_VERSION asks for (${errorText(err)}). ` +
          `The cached engine is ${cachedTag}; unset LELU_ENGINE_VERSION to run it.`
        );
      }
      throw err;
    }
  }

  let latest: string;
  try {
    latest = opts.defaultVersion ? engineTagForVersion(opts.defaultVersion) : await source.latestTag(asset);
  } catch (err) {
    if (!cached) throw err;
    log(`Could not check for a newer engine: ${errorText(err)}`);
    log(`Continuing offline with ${cachedName}.`);
    return cachedTag;
  }

  if (cached && cachedTag) {
    const cmp = compareEngineTags(latest, cachedTag);
    if (cmp === 0 || (cmp !== null && cmp < 0)) return cachedTag; // up to date (or newer, e.g. pinned before)
  }
  if (cached) log(`Upgrading ${cachedName} to ${latest}.`);
  try {
    return await install(latest);
  } catch (err) {
    if (!cached) throw err;
    log(`Could not download ${latest} (${errorText(err)}). Continuing with ${cachedName}.`);
    return cachedTag;
  }
}

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

async function resolveBinary(onStatus?: (status: string) => void): Promise<{ path: string; tag: string | null }> {
  const explicit = process.env["LELU_ENGINE_BINARY"];
  if (explicit) {
    if (!fs.existsSync(explicit)) {
      throw new Error(`LELU_ENGINE_BINARY points to a missing file: ${explicit}`);
    }
    return { path: explicit, tag: null };
  }
  const asset = assetName();
  const dest = path.join(leluHome(), "bin", asset);
  const asked = process.env["LELU_ENGINE_VERSION"]?.trim();
  const newest = asked === "latest";
  onStatus?.(newest ? "checking for the newest engine release" : "getting the engine");
  const tag = await ensureEngineBinary({
    dest,
    asset,
    ...(newest ? {} : { pinnedVersion: asked, defaultVersion: ENGINE_VERSION }),
    source: { ...githubReleaseSource, download: (t, a, d) => downloadEngineRelease(t, a, d, { onStatus }) },
  });
  return { path: dest, tag };
}

// Each preset gets its own default file, so switching presets never silently
// keeps running the previous preset's rules.
export function defaultPolicyPath(preset: PolicyPreset): string {
  return path.join(leluHome(), preset === "general" ? "policy.yaml" : `policy.${preset}.yaml`);
}

/**
 * lelu-mcp before 0.1.10 wrote a Windows path unescaped into the starter
 * policy's default-deny reason, which is not valid YAML, so the engine refused
 * the file (#454). Returns the policy with that line escaped, or undefined
 * when it doesn't have the problem. Nothing else is changed.
 */
export function repairStarterPolicy(policy: string): string | undefined {
  let changed = false;
  const fixed = policy.replace(
    /^( {4}reason: )"(Default-deny: no rule allows this action\. Add one to [^"\r\n]* and restart\.)"/gm,
    (line, key: string, text: string) => {
      if (!text.replaceAll("\\\\", "").includes("\\")) return line; // every backslash is escaped
      changed = true;
      return key + JSON.stringify(text);
    },
  );
  return changed ? fixed : undefined;
}

export async function ensurePolicy(preset: PolicyPreset): Promise<string> {
  const policyPath = process.env["LELU_POLICY_PATH"] || defaultPolicyPath(preset);
  if (!fs.existsSync(policyPath)) {
    await fsp.mkdir(path.dirname(policyPath), { recursive: true, mode: 0o700 });
    await fsp.writeFile(policyPath, starterPolicy(preset, displayPath(policyPath)), { encoding: "utf8", mode: 0o600 });
    console.error(`[lelu-mcp] Starter policy (${preset}) written to ${policyPath} — edit it to change the rules`);
    return policyPath;
  }
  try {
    const fixed = repairStarterPolicy(await fsp.readFile(policyPath, "utf8"));
    if (fixed !== undefined) {
      await fsp.writeFile(policyPath, fixed, "utf8");
      console.error(`[lelu-mcp] Repaired the default-deny reason in ${policyPath}: an older lelu-mcp wrote a path there that the engine can't read`);
    }
  } catch {
    // Not readable or writable here: the engine reports what is wrong with it.
  }
  return policyPath;
}

function displayPath(p: string): string {
  const home = os.homedir();
  return p.startsWith(home + path.sep) ? `~${p.slice(home.length)}` : p;
}

function freePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.unref();
    srv.on("error", reject);
    srv.listen(0, "127.0.0.1", () => {
      const address = srv.address();
      if (address && typeof address === "object") {
        const { port } = address;
        srv.close(() => resolve(port));
      } else {
        srv.close(() => reject(new Error("could not allocate a local port")));
      }
    });
  });
}

/**
 * Waits for /healthz to answer and returns the version it reports, if any.
 * The engine reports its version only to a caller with a valid key, so this
 * sends the local agent key.
 */
async function waitHealthy(url: string, apiKey: string, child: ChildProcess, timeoutMs = 15_000): Promise<string | undefined> {
  const deadline = Date.now() + timeoutMs;
  let exited = false;
  let spawnError: NodeJS.ErrnoException | undefined;
  child.once("exit", () => { exited = true; });
  child.once("error", (err) => { spawnError = err; });
  while (Date.now() < deadline) {
    if (spawnError) {
      throw new Error(
        `Could not run the Lelu engine at ${child.spawnfile}: ${spawnError.message}.` +
        (spawnError.code === "EACCES" ? ` Make it executable: chmod +x ${child.spawnfile}` : ""),
      );
    }
    if (exited) throw new Error("Lelu engine exited during startup — see log lines above.");
    try {
      const res = await fetch(`${url}/healthz`, {
        headers: { Authorization: `Bearer ${apiKey}` },
        signal: AbortSignal.timeout(1_000),
      });
      if (res.ok) {
        const body = (await res.json().catch(() => ({}))) as { version?: unknown };
        return typeof body.version === "string" ? body.version : undefined;
      }
    } catch {
      // not up yet
    }
    await new Promise((r) => setTimeout(r, 250));
  }
  throw new Error(`Lelu engine did not become healthy within ${timeoutMs / 1000}s`);
}

/** Copy of the local engine's public signing keys, kept after the engine exits. */
export function jwksPath(home = leluHome()): string {
  return path.join(home, "jwks.json");
}

/**
 * Saves the running engine's JWKS, so `lelu-cli audit verify --jwks` can check
 * an audit log after the engine, and its random port, are gone. These are
 * public keys. A failure is only reported: the engine works without the copy.
 */
async function saveJwks(url: string, file: string): Promise<boolean> {
  try {
    const res = await fetch(`${url}/.well-known/jwks.json`, { signal: AbortSignal.timeout(2_000) });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    const jwks = (await res.json()) as { keys?: unknown };
    if (!Array.isArray(jwks.keys) || jwks.keys.length === 0) throw new Error("the engine published no keys");
    // Write aside and rename, so a reader never sees half a file.
    const tmp = `${file}.${process.pid}.tmp`;
    await fsp.writeFile(tmp, `${JSON.stringify(jwks, null, 2)}\n`);
    await fsp.rename(tmp, file);
    return true;
  } catch (err) {
    console.error(`[lelu-mcp] Could not save the engine's public keys to ${file}: ${errorText(err)}`);
    return false;
  }
}

/** Receives a stream's bytes and emits them one whole line at a time. */
export interface LineRelay {
  /** Feed the next chunk. Emits every line the chunk completes. */
  write(chunk: Buffer): void;
  /** The stream is over: emit a last line that had no newline. Safe to call twice. */
  end(): void;
}

/**
 * Splits a byte stream into lines without cutting any of them.
 *
 * A `data` chunk can end anywhere: in the middle of a line, or in the middle
 * of a multi-byte UTF-8 character. The relay decodes with a StringDecoder,
 * which holds back an incomplete character until its remaining bytes arrive,
 * and carries the text after the last newline into the next chunk. Only
 * complete lines reach `emit`; `end()` flushes what is left.
 *
 * Lines are passed on as written, without the newline. Blank lines are
 * dropped. Use one relay per stream, since the carried-over text belongs to
 * the stream it came from.
 */
export function createLineRelay(emit: (line: string) => void): LineRelay {
  const decoder = new StringDecoder("utf8");
  let rest = "";
  let ended = false;
  const emitLine = (line: string) => {
    if (line.trim()) emit(line);
  };
  const push = (text: string) => {
    rest += text;
    let newline = rest.indexOf("\n");
    while (newline !== -1) {
      emitLine(rest.slice(0, newline));
      rest = rest.slice(newline + 1);
      newline = rest.indexOf("\n");
    }
  };
  return {
    write(chunk) {
      if (ended) return;
      push(decoder.write(chunk));
    },
    end() {
      if (ended) return;
      ended = true;
      push(decoder.end());
      const last = rest;
      rest = "";
      emitLine(last);
    },
  };
}

/** Relays `stream` to `emit` one whole line at a time, flushing the last line when the stream ends. */
export function relayLines(stream: NodeJS.ReadableStream, emit: (line: string) => void): void {
  const relay = createLineRelay(emit);
  stream.on("data", (chunk: Buffer | string) => {
    relay.write(typeof chunk === "string" ? Buffer.from(chunk) : chunk);
  });
  // "close" covers a stream that is destroyed without ending.
  stream.on("end", () => relay.end());
  stream.on("close", () => relay.end());
}

/**
 * Downloads (if needed) and starts a local Lelu engine, returning its URL.
 * The child is killed when the MCP process exits.
 */
export async function startLocalEngine(opts: StartLocalEngineOptions = {}): Promise<LocalEngine> {
  const preset = resolvePreset(opts.preset);
  // Resolved before anything is downloaded or started, so a bad value fails fast.
  const auditFile = resolveAuditFile(opts.auditFile);
  await makeHomePrivate();
  const [bin, policyPath, secrets] = await Promise.all([
    resolveBinary(opts.onStatus),
    ensurePolicy(preset),
    ensureLocalSecrets(),
  ]);
  const { apiKey } = secrets;
  const home = leluHome();
  const port = await freePort();
  const url = `http://127.0.0.1:${port}`;

  opts.onStatus?.("starting the engine");

  const spawnEngine = () => spawn(bin.path, [], {
    env: {
      // Dev-mode confidence defaults: MCP hosts cannot produce verified
      // provider signals (logprobs/entropy), so accept self-reported
      // confidence and route signal-less requests to human review instead of
      // hard-denying. Listed before the spread so your env vars override them.
      CONFIDENCE_ALLOW_UNVERIFIED: "true",
      CONFIDENCE_MISSING_MODE: "review",
      // Per-install secrets instead of the engine's published defaults. Also
      // before the spread, so a JWT_SIGNING_KEY / VAULT_KEY you set wins.
      JWT_SIGNING_KEY: secrets.signingKey,
      VAULT_KEY: secrets.vaultKey,
      // Only the human holds these, so the agent's credential alone cannot
      // resolve reviews or modify policies. Before the spread: env vars win.
      ...reviewerEngineEnv(secrets.reviewer),
      LELU_ADMIN_KEY: secrets.adminKey,
      LELU_STRICT_AUTH: "true",
      ...process.env,
      LISTEN_ADDR: `127.0.0.1:${port}`,
      POLICY_PATH: policyPath,
      LELU_AGENT_KEYS: `local:${apiKey}`,
      DATABASE_PATH: path.join(home, "lelu.db"),
      LELU_RSA_KEY_PATH: path.join(home, "signing.key.pem"),
      // After the spread: --audit-file wins over the environment's value.
      ...(auditFile ? { [AUDIT_LOG_PATH_ENV]: auditFile } : {}),
      // Its stdin is a pipe from this process that nothing is written to. The
      // OS closes it however this process ends, SIGKILL included, and the
      // engine then shuts down instead of running on alone. Engines that
      // don't know the setting ignore it.
      LELU_EXIT_ON_STDIN_CLOSE: "true",
    },
    stdio: ["pipe", "pipe", "pipe"],
  });

  // Engine logs go to stderr so they never pollute the MCP stdio stream.
  // One relay per stream: each keeps its own partial line, so the first half
  // of an audit line on stdout is never joined to a log line from stderr.
  const forward = (line: string) => console.error(`[engine] ${line}`);
  let child!: ChildProcess;
  let closed!: Promise<void>;
  const launch = () => {
    const proc = spawnEngine();
    child = proc;
    proc.stdin?.on("error", () => { /* the engine is gone; "exit" says so */ });
    if (proc.stdout) relayLines(proc.stdout, forward);
    if (proc.stderr) relayLines(proc.stderr, forward);
    // "close" fires after the process exits and its stdout and stderr have
    // ended, so by then the relays above have emitted every line.
    closed = new Promise<void>((resolve) => {
      proc.once("close", () => resolve());
      proc.once("error", () => resolve());
    });
  };
  launch();

  // Advertise the running engine so other local tools (the lelu-agent-auth
  // SDK, `lelu-mcp approve`) can discover its URL — the port is random per
  // start. Removed on stop; readers must also check the pid is still alive to
  // survive hard crashes.
  const writeRuntimeFile = async () => {
    if (child.pid !== undefined) await addEngine(home, { url, pid: child.pid, startedAt: new Date().toISOString() });
  };
  const removeRuntimeFile = () => removeEngine(home, child.pid);

  let stopped = false;
  let restartTimer: NodeJS.Timeout | undefined;
  const stop = () => {
    if (stopped) return;
    stopped = true;
    clearTimeout(restartTimer);
    removeRuntimeFile();
    try { child.kill("SIGTERM"); } catch { /* already gone */ }
  };

  // Exiting right after SIGTERM loses the end of the audit log: the engine
  // drains its buffer to stdout on shutdown, and nobody would be reading it.
  const stopAndWait = async (timeoutMs = ENGINE_STOP_TIMEOUT_MS) => {
    stop();
    let timer: NodeJS.Timeout | undefined;
    const timedOut = await Promise.race([
      closed.then(() => false),
      new Promise<boolean>((resolve) => { timer = setTimeout(() => resolve(true), timeoutMs); }),
    ]);
    if (timer) clearTimeout(timer);
    if (timedOut) {
      console.error(
        `[lelu-mcp] Engine did not exit within ${Math.round(timeoutMs / 1000)}s; killing it. ` +
          `Audit events it had not written yet are lost.`,
      );
      try { child.kill("SIGKILL"); } catch { /* already gone */ }
    }
  };

  // Last resort on a hard exit: the engine still gets SIGTERM.
  process.on("exit", stop);
  // On a signal, wait for the engine to finish writing before exiting. A
  // second signal exits at once.
  let exiting = false;
  const onSignal = (code: number) => {
    if (exiting) process.exit(code);
    exiting = true;
    void stopAndWait().finally(() => process.exit(code));
  };
  process.on("SIGINT", () => onSignal(130));
  process.on("SIGTERM", () => onSignal(143));

  let reported: string | undefined;
  try {
    reported = await waitHealthy(url, apiKey, child);
    await writeRuntimeFile();
  } catch (err) {
    stop();
    if (secrets.reviewer.kind === "hash" && err instanceof Error) {
      // Engines up to 0.4.2 don't know LELU_REVIEWER_KEY_HASHES and refuse to
      // start without LELU_REVIEWER_KEYS.
      err.message +=
        ` If the engine said LELU_REVIEWER_KEYS is required, it predates LELU_REVIEWER_KEY_HASHES: ` +
        `use a newer engine, or delete ${secrets.reviewer.path} to go back to a reviewer key file.`;
      // Engines up to 0.4.4 accept only the SHA-256 form.
      if (isScryptReviewerDigest(secrets.reviewer.digest)) {
        err.message +=
          ` If it said the credential must be a 64-character hex SHA-256 digest, it predates scrypt digests: ` +
          `use a newer engine, or run "npx lelu-mcp reviewer-key" again without --format scrypt.`;
      }
    }
    throw err;
  }

  // Say which engine is running: the version it reports, and where it came from.
  const version = reported ?? (bin.tag ? bin.tag.slice(ENGINE_RELEASE_TAG_PREFIX.length) : undefined);

  // An engine from before LELU_AUDIT_LOG_PATH ignores it and keeps writing
  // audit events to stdout. Stop here instead of leaving the file the user
  // asked for empty.
  if (auditFile && !engineSupportsAuditFile(version)) {
    await stopAndWait();
    throw new Error(auditFileUnsupportedMessage(version, auditFile));
  }
  const origin = process.env["LELU_ENGINE_BINARY"] ? "LELU_ENGINE_BINARY"
    : bin.tag ? `release ${bin.tag}`
    : "cached binary of unrecorded release";
  console.error(`[lelu-mcp] Local Lelu engine ${version ?? "(version not reported)"} ready on ${url}`);
  console.error(`[lelu-mcp]   Engine binary : ${bin.path} (${origin})`);
  console.error(`[lelu-mcp]   Policy        : ${policyPath}`);
  const policyWarning = policyEngineWarning(version, await fsp.readFile(policyPath, "utf8").catch(() => ""));
  if (policyWarning) console.error(`[lelu-mcp] Warning: ${policyWarning}`);
  if (auditFile) console.error(`[lelu-mcp]   Audit log     : ${auditFile} (written by the engine, not relayed here)`);
  const jwksFile = jwksPath(home);
  if (await saveJwks(url, jwksFile)) {
    console.error(`[lelu-mcp]   Public keys   : ${jwksFile} (for lelu-cli audit verify --jwks)`);
  }
  // The path only, on stderr: never the secret, and never stdout, which is the
  // MCP channel in stdio mode.
  const { reviewer } = secrets;
  const fileMode = reviewer.kind === "file" && process.platform !== "win32"
    ? fs.statSync(reviewer.path, { throwIfNoEntry: false })?.mode
    : undefined;
  const plaintextLeftover = reviewer.kind === "hash" && fs.existsSync(reviewerKeyPath(home));
  for (const line of reviewerKeyNotice(reviewer, { home, fileMode, plaintextLeftover })) {
    console.error(line.startsWith("WARNING") ? `[lelu-mcp] ${line}` : `[lelu-mcp]   ${line}`);
  }

  // ── After startup: notice if the engine dies on its own ──
  // Pending from a crash until the engine answers again, however many restarts
  // that takes.
  let ready: Promise<void> = Promise.resolve();
  let markReady: (() => void) | undefined;
  let failures = 0;
  const supervise = () => {
    const startedAt = Date.now();
    let handled = false;
    const onGone = (how: string) => {
      if (handled || stopped) return;
      handled = true;
      removeRuntimeFile();
      if (!opts.restart) {
        console.error(
          `[lelu-mcp] The local engine stopped unexpectedly (${how}). Calls are blocked until you restart lelu-mcp.`,
        );
        return;
      }
      if (Date.now() - startedAt > RESTART_RESET_MS) failures = 0;
      const delay = restartDelayMs(failures++);
      console.error(
        `[lelu-mcp] The local engine stopped unexpectedly (${how}); restarting it in ${delay / 1000}s. ` +
        `What it kept only in memory, such as session taint, is lost.`,
      );
      if (!markReady) ready = new Promise<void>((resolve) => { markReady = resolve; });
      restartTimer = setTimeout(() => {
        launch();
        const proc = child;
        supervise();
        waitHealthy(url, apiKey, proc).then(writeRuntimeFile).then(
          () => {
            if (stopped) return removeRuntimeFile();
            console.error(`[lelu-mcp] The local engine is running again on ${url}`);
            markReady?.();
            markReady = undefined;
          },
          (err: unknown) => {
            console.error(`[lelu-mcp] Restarting the engine failed: ${errorText(err)}`);
            // Still running but not answering: end it, so "exit" retries.
            try { proc.kill("SIGKILL"); } catch { /* already gone */ }
          },
        );
      }, delay);
    };
    child.once("exit", (code, signal) => onGone(signal ? `signal ${signal}` : `exit code ${code}`));
    child.once("error", (err) => onGone(err.message));
    // It may have died between answering /healthz and now.
    if (child.exitCode !== null || child.signalCode !== null) {
      onGone(child.signalCode ? `signal ${child.signalCode}` : `exit code ${child.exitCode}`);
    }
  };
  supervise();

  return { url, apiKey, version, stop, stopAndWait, whenReady: () => ready };
}
