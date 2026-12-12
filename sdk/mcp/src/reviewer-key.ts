/**
 * `lelu-mcp reviewer-key` — keeps the local reviewer secret off this machine.
 *
 * By default `lelu-mcp start` stores the reviewer secret in
 * ~/.lelu/engine.reviewer.key, readable by the OS user the coding agent runs
 * as. This command makes a new secret, prints it once for the human to keep
 * (a password manager, another account), and leaves only its digest in
 * ~/.lelu/engine.reviewer.sha256. `lelu-mcp start` then passes the engine
 * LELU_REVIEWER_KEY_HASHES instead of LELU_REVIEWER_KEYS, so neither the files
 * nor the engine's environment hold anything that approves a review.
 *
 * The digest is a SHA-256 by default. That is enough for the random secret
 * this command generates, but a guessable secret given with --stdin can be
 * recovered from its SHA-256 offline. --format scrypt writes a salted, slow
 * scrypt digest instead. It is not the default yet because lelu-mcp starts the
 * newest engine release (or the one LELU_ENGINE_VERSION pins), and engines up
 * to 0.4.4 accept only SHA-256: with a scrypt digest they refuse to start.
 *
 * Run it in your own terminal, not through the agent: whoever sees the output
 * holds the secret. It refuses to print the secret when stdout is not a
 * terminal unless --allow-pipe is given.
 */

import { randomBytes } from "node:crypto";
import * as fsp from "node:fs/promises";
import * as path from "node:path";
import {
  generateReviewerSecret, LOCAL_REVIEWER_NAME, reviewerKeyHashPath, reviewerKeyPath, reviewerSecretScrypt,
  reviewerSecretSha256,
} from "./local-engine.js";

/** How the stored digest is computed. */
export type ReviewerDigestFormat = "sha256" | "scrypt";

export interface ReviewerKeyOptions {
  home: string;
  /** Use this secret (read from stdin) instead of generating one; nothing is printed. */
  secret?: string;
  /** Default "sha256", which every engine with LELU_REVIEWER_KEY_HASHES reads. */
  format?: ReviewerDigestFormat;
}

export interface ReviewerKeyResult {
  /** The secret the human must keep. Only set when it was generated here. */
  generatedSecret?: string;
  hashPath: string;
  /** True when an old plaintext engine.reviewer.key was deleted. */
  removedPlaintext: boolean;
}

/**
 * Writes the digest of a new (or the given) reviewer secret to
 * engine.reviewer.sha256, replacing any earlier one, and deletes the plaintext
 * engine.reviewer.key so it can't be read later.
 */
export async function setReviewerKey(opts: ReviewerKeyOptions): Promise<ReviewerKeyResult> {
  let secret = opts.secret;
  if (secret !== undefined) {
    secret = secret.trim();
    if (secret.length < 16) throw new Error("The reviewer secret must be at least 16 characters.");
  }
  const generatedSecret = secret === undefined ? generateReviewerSecret() : undefined;
  const plain = secret ?? generatedSecret!;
  const digest = opts.format === "scrypt" ? await reviewerSecretScrypt(plain) : reviewerSecretSha256(plain);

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
  return { generatedSecret, hashPath, removedPlaintext };
}

async function readStdin(): Promise<string> {
  const chunks: Buffer[] = [];
  for await (const chunk of process.stdin) chunks.push(Buffer.from(chunk as Buffer));
  return Buffer.concat(chunks).toString("utf8");
}

/** Runs `lelu-mcp reviewer-key [--stdin] [--allow-pipe] [--format sha256|scrypt]`. */
export async function runReviewerKey(flags: Record<string, string>, home: string): Promise<void> {
  const format = flags["format"] ?? "sha256";
  if (format !== "sha256" && format !== "scrypt") {
    throw new Error(`--format must be sha256 or scrypt, not "${format}".`);
  }
  const fromStdin = flags["stdin"] === "true";
  if (!fromStdin && !process.stdout.isTTY && flags["allow-pipe"] !== "true") {
    throw new Error(
      "stdout is not a terminal, so the new reviewer secret could end up in a log or in an agent's context. " +
        "Run this in your own terminal, pass --allow-pipe to print it anyway, or pass --stdin to hash a secret you supply.",
    );
  }
  const result = await setReviewerKey({ home, secret: fromStdin ? await readStdin() : undefined, format });
  const kind = format === "scrypt" ? "scrypt digest" : "SHA-256";

  if (result.generatedSecret) {
    // The secret alone on stdout, so it can be piped into a password manager.
    process.stdout.write(`${result.generatedSecret}\n`);
    console.error(
      `\n[lelu-mcp] That is your new reviewer secret. It is shown once and is not stored anywhere: ` +
        `save it now, somewhere the agent can't read.`,
    );
  } else {
    console.error(`[lelu-mcp] Stored the ${kind} of the secret from stdin.`);
    if (format === "sha256") {
      console.error(
        `[lelu-mcp] A SHA-256 only protects a random secret: if yours could be guessed, an agent that reads the ` +
          `digest can find it offline. Use a random secret, or --format scrypt once your engine supports it.`,
      );
    }
  }
  console.error(`[lelu-mcp] Only its ${kind} is kept, in ${result.hashPath}.`);
  if (result.removedPlaintext) {
    console.error(`[lelu-mcp] Deleted the old plaintext ${reviewerKeyPath(home)}.`);
  }
  console.error(
    `[lelu-mcp] Restart your MCP client (or lelu-mcp start) to apply it. Approve or deny a review with the secret in the ` +
      `X-Lelu-Reviewer-Key header; the engine records the reviewer as "${LOCAL_REVIEWER_NAME}". ` +
      `The engine must support LELU_REVIEWER_KEY_HASHES (newer than 0.4.2)` +
      (format === "scrypt" ? ` and scrypt digests in it (newer than 0.4.4)` : ``) +
      `. To go back, delete ${result.hashPath}.`,
  );
}
