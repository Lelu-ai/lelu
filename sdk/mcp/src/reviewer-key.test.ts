import { describe, it, expect } from "vitest";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import { createHash } from "node:crypto";
import { setReviewerKey } from "./reviewer-key.js";
import { ensureLocalSecrets, isValidScryptDigest, reviewerKeyHashPath, reviewerKeyPath, reviewerEngineEnv } from "./local-engine.js";

const sha256 = (s: string) => createHash("sha256").update(s, "utf8").digest("hex");

async function withHome(fn: (home: string) => Promise<void>) {
  const home = fs.mkdtempSync(path.join(os.tmpdir(), "lelu-mcp-reviewer-key-"));
  try { await fn(home); } finally { fs.rmSync(home, { recursive: true, force: true }); }
}

describe("setReviewerKey", () => {
  it("keeps only the SHA-256 of a new secret, deletes the plaintext key, and start then uses the digest", async () => {
    await withHome(async (home) => {
      // An install that already ran lelu-mcp start in the default mode.
      const before = await ensureLocalSecrets(home, {});
      expect(before.reviewer.kind).toBe("file");
      expect(fs.existsSync(reviewerKeyPath(home))).toBe(true);

      const result = await setReviewerKey({ home });
      const secret = result.generatedSecret!;
      expect(secret).toMatch(/^lelu_review_[A-Za-z0-9_-]{43,}$/);
      expect(result.removedPlaintext).toBe(true);
      expect(fs.existsSync(reviewerKeyPath(home))).toBe(false);

      const stored = fs.readFileSync(reviewerKeyHashPath(home), "utf8").trim();
      expect(stored).toBe(sha256(secret));
      if (process.platform !== "win32") expect(fs.statSync(reviewerKeyHashPath(home)).mode & 0o777).toBe(0o600);
      // The secret is in no file under LELU_HOME.
      for (const f of fs.readdirSync(home)) {
        expect(fs.readFileSync(path.join(home, f), "utf8"), f).not.toContain(secret);
      }

      const after = await ensureLocalSecrets(home, {});
      expect(after.reviewer).toEqual({ kind: "hash", path: reviewerKeyHashPath(home), digest: sha256(secret), format: "sha256" });
      expect(reviewerEngineEnv(after.reviewer)).toEqual({ LELU_REVIEWER_KEY_HASHES: `human:${sha256(secret)}` });
      // Starting again does not bring a plaintext key back.
      expect(fs.existsSync(reviewerKeyPath(home))).toBe(false);
      // Other secrets are untouched.
      expect(after.apiKey).toBe(before.apiKey);
    });
  });

  it("replaces an earlier digest when run again", async () => {
    await withHome(async (home) => {
      const first = await setReviewerKey({ home });
      const second = await setReviewerKey({ home });
      expect(second.generatedSecret).not.toBe(first.generatedSecret);
      expect(second.removedPlaintext).toBe(false);
      expect(fs.readFileSync(reviewerKeyHashPath(home), "utf8").trim()).toBe(sha256(second.generatedSecret!));
      expect(fs.readdirSync(home).filter((f) => f.endsWith(".tmp"))).toEqual([]);
    });
  });

  it("hashes a secret you supply and returns nothing to print", async () => {
    await withHome(async (home) => {
      const result = await setReviewerKey({ home, secret: "  from-my-password-manager-123\n" });
      expect(result.generatedSecret).toBeUndefined();
      expect(fs.readFileSync(reviewerKeyHashPath(home), "utf8").trim()).toBe(sha256("from-my-password-manager-123"));
    });
  });

  it("refuses a supplied secret shorter than 16 characters", async () => {
    await withHome(async (home) => {
      await expect(setReviewerKey({ home, secret: "short" })).rejects.toThrow(/at least 16/);
      expect(fs.existsSync(reviewerKeyHashPath(home))).toBe(false);
    });
  });

  it("writes a salted scrypt digest when format is scrypt, and start passes it through", async () => {
    await withHome(async (home) => {
      const result = await setReviewerKey({ home, format: "scrypt" });
      const secret = result.generatedSecret!;
      expect(result.format).toBe("scrypt");
      expect(secret).toMatch(/^lelu_review_[A-Za-z0-9_-]{43,}$/);

      const stored = fs.readFileSync(reviewerKeyHashPath(home), "utf8").trim();
      expect(stored.startsWith("scrypt$32768$8$1$")).toBe(true);
      expect(isValidScryptDigest(stored)).toBe(true);
      expect(stored).not.toContain(secret);

      const after = await ensureLocalSecrets(home, {});
      expect(after.reviewer).toEqual({ kind: "hash", path: reviewerKeyHashPath(home), digest: stored, format: "scrypt" });
      expect(reviewerEngineEnv(after.reviewer)).toEqual({ LELU_REVIEWER_KEY_HASHES: `human:${stored}` });
    });
  });

  it("produces distinct random salts for identical secrets in scrypt mode", async () => {
    await withHome(async (home) => {
      const secret = "lelu_review_same-secret-different-salts";
      await setReviewerKey({ home, secret, format: "scrypt" });
      const first = fs.readFileSync(reviewerKeyHashPath(home), "utf8").trim();
      await setReviewerKey({ home, secret, format: "scrypt" });
      const second = fs.readFileSync(reviewerKeyHashPath(home), "utf8").trim();
      expect(first).not.toBe(second);
      expect(isValidScryptDigest(first)).toBe(true);
      expect(isValidScryptDigest(second)).toBe(true);
    });
  });
});
