/**
 * `lelu-mcp reviewer-key` — keeps the local reviewer secret off this machine.
 *
 * By default `lelu-mcp start` stores the reviewer secret in
 * ~/.lelu/engine.reviewer.key, readable by the OS user the coding agent runs
 * as. This command makes a new secret, prints it once for the human to keep
 * (a password manager, another account), and leaves only its SHA-256 in
 * ~/.lelu/engine.reviewer.sha256. `lelu-mcp start` then passes the engine
 * LELU_REVIEWER_KEY_HASHES instead of LELU_REVIEWER_KEYS, so neither the files
 * nor the engine's environment hold anything that approves a review.
 *
 * Run it in your own terminal, not through the agent: whoever sees the output
 * holds the secret. It refuses to print the secret when stdout is not a
 * terminal unless --allow-pipe is given.
 */

import { randomBytes } from "node:crypto";
import * as fsp from "node:fs/promises";
import * as path from "node:path";
import {
  generateReviewerSecret, LOCAL_REVIEWER_NAME, type ReviewerDigestFormat,
  reviewerKeyHashPath, reviewerKeyPath, reviewerSecretScrypt, reviewerSecretSha256,
} from "./local-engine.js";

export interface ReviewerKeyOptions {
  home: string;
  /** Use this secret (read from stdin) instead of generating one; nothing is printed. */
  secret?: string;
  /**
   * Digest format to store in engine.reviewer.sha256.
   *
   * Defaults to "sha256" during rollout so lelu-mcp stays compatible with
   * already-shipped engine releases; pass "scrypt" once the engine release
   * supporting scrypt digests is installed.
   */
  format?: ReviewerDigestFormat;
}

export interface ReviewerKeyResult {
  /** The secret the human must keep. Only set when it was generated here. */
  generatedSecret?: string;
  hashPath: string;
  format: ReviewerDigestFormat;
  /** True when an old plaintext engine.reviewer.key was deleted. */
  removedPlaintext: boolean;
}

/**
 * Writes the digest of a new (or the given) reviewer secret to
 * engine.reviewer.sha256, replacing any earlier one, and deletes the plaintext
 * engine.reviewer.key so it can't be read later.
 */
export async function setReviewerKey(opts: ReviewerKeyOptions): Promise<ReviewerKeyResult> {
  const format: ReviewerDigestFormat = opts.format ?? "sha256";
  if (format !== "sha256" && format !== "scrypt") {
    throw new Error(`Unsupported digest format "${String(format)}". Expected "sha256" or "scrypt".`);
  }
  let secret = opts.secret;
  if (secret !== undefined) {
    secret = secret.trim();
    if (secret.length < 16) throw new Error("The reviewer secret must be at least 16 characters.");
  }
  const generatedSecret = secret === undefined ? generateReviewerSecret() : undefined;
  const rawSecret = secret ?? generatedSecret!;
  const digest = format === "scrypt" ? reviewerSecretScrypt(rawSecret) : reviewerSecretSha256(rawSecret);

  const hashPath = reviewerKeyHashPath(opts.home);
  await fsp.mkdir(opts.home, { recursive: true });
  // Write then rename, so a running start never reads half a digest.
  const tmp = path.join(opts.home, `.engine.reviewer.sha256.${randomBytes(6).toString("hex")}.tmp`);
  await fsp.writeFile(tmp, `${digest}\n`, { mode: 0o600 });
  await fsp.rename(tmp, hashPath);

  let removedPlaintext = false;
  try {
    await fsp.unlink(reviewerKeyPath(opts.home));
    removedPlaintext = true;
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code !== "ENOENT") throw err;
  }
  return { generatedSecret, hashPath, format, removedPlaintext };
}

async function readStdin(): Promise<string> {
  const chunks: Buffer[] = [];
  for await (const chunk of process.stdin) chunks.push(Buffer.from(chunk as Buffer));
  return Buffer.concat(chunks).toString("utf8");
}

/** Runs `lelu-mcp reviewer-key [--stdin] [--allow-pipe] [--format sha256|scrypt]`. */
export async function runReviewerKey(flags: Record<string, string>, home: string): Promise<void> {
  const fromStdin = flags["stdin"] === "true";
  const rawFormat = flags["format"];
  let format: ReviewerDigestFormat = "sha256";
  if (rawFormat !== undefined) {
    if (rawFormat !== "sha256" && rawFormat !== "scrypt") {
      throw new Error(`Invalid --format "${rawFormat}". Expected "sha256" or "scrypt".`);
    }
    format = rawFormat;
  }
  if (!fromStdin && !process.stdout.isTTY && flags["allow-pipe"] !== "true") {
    throw new Error(
      "stdout is not a terminal, so the new reviewer secret could end up in a log or in an agent's context. " +
        "Run this in your own terminal, pass --allow-pipe to print it anyway, or pass --stdin to hash a secret you supply.",
    );
  }
  const result = await setReviewerKey({ home, secret: fromStdin ? await readStdin() : undefined, format });
  const digestLabel = result.format === "scrypt" ? "scrypt digest" : "SHA-256";

  if (result.generatedSecret) {
    // The secret alone on stdout, so it can be piped into a password manager.
    process.stdout.write(`${result.generatedSecret}\n`);
    console.error(
      `\n[lelu-mcp] That is your new reviewer secret. It is shown once and is not stored anywhere: ` +
        `save it now, somewhere the agent can't read.`,
    );
  } else {
    console.error(`[lelu-mcp] Stored the ${digestLabel} of the secret from stdin.`);
  }
  console.error(`[lelu-mcp] Only its ${digestLabel} is kept, in ${result.hashPath}.`);
  if (result.removedPlaintext) {
    console.error(`[lelu-mcp] Deleted the old plaintext ${reviewerKeyPath(home)}.`);
  }
  const engineReq = result.format === "scrypt"
    ? `The engine must support scrypt digests in LELU_REVIEWER_KEY_HASHES.`
    : `The engine must support LELU_REVIEWER_KEY_HASHES (newer than 0.4.2).`;
  console.error(
    `[lelu-mcp] Restart your MCP client (or lelu-mcp start) to apply it. Approve or deny a review with the secret in the ` +
      `X-Lelu-Reviewer-Key header; the engine records the reviewer as "${LOCAL_REVIEWER_NAME}". ` +
      `${engineReq} To go back, delete ${result.hashPath}.`,
  );
}
