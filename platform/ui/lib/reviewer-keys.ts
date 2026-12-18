import { createHash, randomBytes } from "crypto";
import { db, ensureSchema } from "./db";
import { REVIEWER_KEY_PREFIX } from "./hosted-review-queue";

// Reviewer keys for the hosted review queue (#427). A reviewer key lets a
// person approve or deny the account's reviews from the SDKs:
//   lelu.approveQueueItem(id, "", note, { reviewerKey })
// It is a separate credential from the account's API keys on purpose: the
// API key an agent runs with can read and redeem its reviews, never resolve
// them. Format: lelu_rk_<12-hex prefix>_<43-char secret>; only the SHA-256
// is stored.

export interface ReviewerKey {
  id: string;
  name: string;
  keyPrefix: string;
  createdAt: string;
  lastUsedAt: string | null;
  revoked: boolean;
  revokedAt: string | null;
}

const hashKey = (key: string) => createHash("sha256").update(key).digest("hex");

/** Most reviewer keys an account may hold at once. */
export const MAX_REVIEWER_KEYS = 25;

export async function createReviewerKey(
  userId: string,
  name: string,
): Promise<{ key: ReviewerKey; fullKey: string } | { error: string }> {
  await ensureSchema();
  const sql = db();
  const [{ n }] = await sql`
    SELECT COUNT(*)::int AS n FROM lelu_reviewer_keys WHERE user_id = ${userId} AND revoked = FALSE
  `;
  if ((n as number) >= MAX_REVIEWER_KEYS) {
    return { error: `An account can have at most ${MAX_REVIEWER_KEYS} reviewer keys. Revoke one first.` };
  }
  const prefix = randomBytes(6).toString("hex");
  const fullKey = `${REVIEWER_KEY_PREFIX}${prefix}_${randomBytes(32).toString("base64url")}`;
  const id = randomBytes(16).toString("hex");
  await sql`
    INSERT INTO lelu_reviewer_keys (id, user_id, name, key_prefix, key_hash)
    VALUES (${id}, ${userId}, ${name}, ${prefix}, ${hashKey(fullKey)})
  `;
  return {
    key: { id, name, keyPrefix: prefix, createdAt: new Date().toISOString(), lastUsedAt: null, revoked: false, revokedAt: null },
    fullKey,
  };
}

export async function listReviewerKeys(userId: string): Promise<ReviewerKey[]> {
  await ensureSchema();
  const rows = await db()`
    SELECT id, name, key_prefix, created_at, last_used_at, revoked, revoked_at
    FROM lelu_reviewer_keys WHERE user_id = ${userId}
    ORDER BY created_at DESC
  `;
  return rows.map((r) => ({
    id: r.id as string,
    name: r.name as string,
    keyPrefix: r.key_prefix as string,
    createdAt: r.created_at as string,
    lastUsedAt: (r.last_used_at as string) ?? null,
    revoked: r.revoked as boolean,
    revokedAt: (r.revoked_at as string) ?? null,
  }));
}

export async function revokeReviewerKey(id: string, userId: string): Promise<boolean> {
  await ensureSchema();
  const res = await db()`
    UPDATE lelu_reviewer_keys SET revoked = TRUE, revoked_at = NOW()
    WHERE id = ${id} AND user_id = ${userId} AND revoked = FALSE
  `;
  return res.count > 0;
}

/** The account and name a valid, unrevoked reviewer key belongs to. */
export async function validateReviewerKey(
  fullKey: string,
): Promise<{ userId: string; keyId: string; name: string } | null> {
  if (!fullKey.startsWith(REVIEWER_KEY_PREFIX)) return null;
  await ensureSchema();
  const sql = db();
  const rows = await sql`
    SELECT id, user_id, name FROM lelu_reviewer_keys
    WHERE key_hash = ${hashKey(fullKey)} AND revoked = FALSE
  `;
  if (rows.length === 0) return null;
  await sql`UPDATE lelu_reviewer_keys SET last_used_at = NOW() WHERE id = ${rows[0].id}`;
  return { userId: rows[0].user_id as string, keyId: rows[0].id as string, name: rows[0].name as string };
}
