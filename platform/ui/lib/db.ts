import postgres from "postgres";

// Cached across hot-reloads in dev, one pool per serverless instance in prod.
// Works with any standard Postgres URL:
//   Neon:          postgresql://user:pass@ep-xyz.neon.tech/dbname?sslmode=require
//   GCP Cloud SQL: postgresql://user:pass@34.x.x.x/dbname?sslmode=require
//   Local:         postgresql://postgres@localhost/dbname
let _sql: ReturnType<typeof postgres> | undefined;

export function db(): ReturnType<typeof postgres> {
  if (!_sql) {
    const url = process.env.DATABASE_URL ?? process.env.POSTGRES_URL;
    if (!url) throw new Error("DATABASE_URL is not set. Add it in Vercel → Settings → Environment Variables.");
    _sql = postgres(url, {
      max: 5,           // max connections per serverless instance
      idle_timeout: 20, // release idle connections after 20s
      connect_timeout: 10,
    });
  }
  return _sql;
}

// Run the schema setup once per server instance, not on every request. It is
// ~29 statements, several of which take an exclusive lock on lelu_users even
// when there is nothing to change, so running it per request slowed every
// route and made concurrent requests wait on each other. A failure is not
// cached: the next call tries again.
let schemaReady: Promise<void> | undefined;

export function ensureSchema(): Promise<void> {
  if (!schemaReady) {
    schemaReady = applySchema().catch((err) => {
      schemaReady = undefined;
      throw err;
    });
  }
  return schemaReady;
}

async function applySchema(): Promise<void> {
  const sql = db();

  await sql`
    CREATE TABLE IF NOT EXISTS lelu_users (
      id             TEXT PRIMARY KEY,
      name           TEXT NOT NULL,
      email          TEXT UNIQUE NOT NULL,
      password_hash  TEXT,
      email_verified BOOLEAN NOT NULL DEFAULT FALSE,
      created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
      last_login_at  TIMESTAMPTZ
    )
  `;

  // Backfill for databases created before last_login_at existed.
  await sql`
    ALTER TABLE lelu_users ADD COLUMN IF NOT EXISTS last_login_at TIMESTAMPTZ
  `;

  // Backfill for databases created before plan/quota tiers existed.
  await sql`
    ALTER TABLE lelu_users ADD COLUMN IF NOT EXISTS plan TEXT NOT NULL DEFAULT 'free'
  `;
  await sql`
    ALTER TABLE lelu_users ADD COLUMN IF NOT EXISTS plan_updated_at TIMESTAMPTZ
  `;

  // Backfill for databases created before Stripe billing existed.
  await sql`
    ALTER TABLE lelu_users ADD COLUMN IF NOT EXISTS stripe_customer_id TEXT
  `;
  await sql`
    CREATE UNIQUE INDEX IF NOT EXISTS idx_lelu_users_stripe_customer
      ON lelu_users (stripe_customer_id) WHERE stripe_customer_id IS NOT NULL
  `;

  // Provider-neutral billing columns (Paddle today). stripe_customer_id above
  // is kept for accounts created through the Stripe routes. plan_event_at is
  // the timestamp of the last billing event applied, so a retried or
  // out-of-order webhook can never overwrite a newer plan.
  await sql`ALTER TABLE lelu_users ADD COLUMN IF NOT EXISTS billing_provider TEXT`;
  await sql`ALTER TABLE lelu_users ADD COLUMN IF NOT EXISTS billing_customer_id TEXT`;
  await sql`ALTER TABLE lelu_users ADD COLUMN IF NOT EXISTS billing_subscription_id TEXT`;
  await sql`ALTER TABLE lelu_users ADD COLUMN IF NOT EXISTS plan_event_at TIMESTAMPTZ`;
  await sql`
    CREATE UNIQUE INDEX IF NOT EXISTS idx_lelu_users_billing_customer
      ON lelu_users (billing_provider, billing_customer_id) WHERE billing_customer_id IS NOT NULL
  `;

  // Per-account monthly call volume (Enterprise, or a one-off arrangement).
  // NULL means the plan's own amount. See lib/billing/plans.ts.
  await sql`ALTER TABLE lelu_users ADD COLUMN IF NOT EXISTS call_limit_override BIGINT`;

  // One row per account per month of overage billed. The primary key makes
  // the monthly job safe to re-run: a month is charged at most once, and a
  // failed charge stays 'failed' until a later run retries it.
  await sql`
    CREATE TABLE IF NOT EXISTS lelu_overage_charges (
      user_id          TEXT NOT NULL,
      period_start     DATE NOT NULL,
      plan             TEXT NOT NULL,
      included_calls   BIGINT NOT NULL,
      used_calls       BIGINT NOT NULL,
      blocks           INTEGER NOT NULL,
      status           TEXT NOT NULL DEFAULT 'pending',
      error            TEXT,
      created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
      updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
      PRIMARY KEY (user_id, period_start)
    )
  `;

  // Paddle checkouts created by our server (POST /api/billing/paddle/checkout),
  // one row per transaction. The webhook finds the account a new subscription
  // belongs to through the subscription's transaction_id, never through the
  // checkout's custom_data, which the browser could set.
  await sql`
    CREATE TABLE IF NOT EXISTS lelu_paddle_checkouts (
      transaction_id TEXT PRIMARY KEY,
      user_id        TEXT NOT NULL REFERENCES lelu_users(id) ON DELETE CASCADE,
      plan           TEXT NOT NULL,
      price_id       TEXT NOT NULL,
      created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
    )
  `;
  await sql`
    CREATE INDEX IF NOT EXISTS idx_lelu_paddle_checkouts_user ON lelu_paddle_checkouts (user_id)
  `;

  // Backfill for databases created before OAuth-only (no password) users existed.
  await sql`
    ALTER TABLE lelu_users ALTER COLUMN password_hash DROP NOT NULL
  `;

  await sql`
    CREATE TABLE IF NOT EXISTS lelu_oauth_accounts (
      id                  TEXT PRIMARY KEY,
      user_id             TEXT NOT NULL REFERENCES lelu_users(id) ON DELETE CASCADE,
      provider            TEXT NOT NULL,
      provider_account_id TEXT NOT NULL,
      created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
      UNIQUE (provider, provider_account_id)
    )
  `;

  await sql`
    CREATE INDEX IF NOT EXISTS idx_lelu_oauth_accounts_user ON lelu_oauth_accounts (user_id)
  `;

  // OpenID Connect SSO identities. (issuer, subject) is the stable key; email,
  // role and groups are refreshed from the ID token on every sign-in.
  await sql`
    CREATE TABLE IF NOT EXISTS lelu_sso_identities (
      issuer        TEXT NOT NULL,
      subject       TEXT NOT NULL,
      user_id       TEXT NOT NULL REFERENCES lelu_users(id) ON DELETE CASCADE,
      email         TEXT NOT NULL,
      role          TEXT NOT NULL,
      groups        JSONB NOT NULL DEFAULT '[]'::jsonb,
      created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
      last_login_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
      PRIMARY KEY (issuer, subject)
    )
  `;

  await sql`
    CREATE INDEX IF NOT EXISTS idx_lelu_sso_identities_user ON lelu_sso_identities (user_id)
  `;

  await sql`
    CREATE TABLE IF NOT EXISTS lelu_email_tokens (
      token      TEXT PRIMARY KEY,
      user_id    TEXT NOT NULL REFERENCES lelu_users(id) ON DELETE CASCADE,
      expires_at TIMESTAMPTZ NOT NULL,
      created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
    )
  `;

  await sql`
    CREATE TABLE IF NOT EXISTS lelu_password_reset_tokens (
      token      TEXT PRIMARY KEY,
      user_id    TEXT NOT NULL REFERENCES lelu_users(id) ON DELETE CASCADE,
      expires_at TIMESTAMPTZ NOT NULL,
      created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
    )
  `;

  // Server-side record of each login. The session cookie carries a random
  // session id; a session is valid only while its row exists, so logout and
  // password reset can end it. Only the SHA-256 of the id is stored.
  await sql`
    CREATE TABLE IF NOT EXISTS lelu_sessions (
      id_hash    TEXT PRIMARY KEY,
      user_id    TEXT NOT NULL REFERENCES lelu_users(id) ON DELETE CASCADE,
      created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
      expires_at TIMESTAMPTZ NOT NULL
    )
  `;
  await sql`
    CREATE INDEX IF NOT EXISTS idx_lelu_sessions_user ON lelu_sessions (user_id)
  `;

  await sql`
    CREATE INDEX IF NOT EXISTS idx_lelu_users_email ON lelu_users (email)
  `;

  await sql`
    CREATE TABLE IF NOT EXISTS lelu_api_keys (
      id           TEXT PRIMARY KEY,
      user_id      TEXT NOT NULL REFERENCES lelu_users(id) ON DELETE CASCADE,
      name         TEXT NOT NULL,
      key_prefix   TEXT NOT NULL,
      key_hash     TEXT NOT NULL UNIQUE,
      created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
      last_used_at TIMESTAMPTZ,
      expires_at   TIMESTAMPTZ,
      revoked      BOOLEAN NOT NULL DEFAULT FALSE,
      revoked_at   TIMESTAMPTZ
    )
  `;

  await sql`
    CREATE INDEX IF NOT EXISTS idx_lelu_api_keys_user ON lelu_api_keys (user_id, revoked)
  `;

  await sql`
    CREATE INDEX IF NOT EXISTS idx_lelu_api_keys_hash ON lelu_api_keys (key_hash)
  `;

  await sql`
    CREATE TABLE IF NOT EXISTS lelu_policies (
      id          TEXT PRIMARY KEY,
      user_id     TEXT NOT NULL REFERENCES lelu_users(id) ON DELETE CASCADE,
      name        TEXT NOT NULL,
      description TEXT NOT NULL DEFAULT '',
      rules       JSONB NOT NULL DEFAULT '[]',
      is_active   BOOLEAN NOT NULL DEFAULT TRUE,
      created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
      updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
    )
  `;

  await sql`
    CREATE INDEX IF NOT EXISTS idx_lelu_policies_user ON lelu_policies (user_id, is_active)
  `;

  await sql`
    CREATE TABLE IF NOT EXISTS lelu_audit_events (
      id            BIGSERIAL PRIMARY KEY,
      trace_id      TEXT NOT NULL DEFAULT '',
      user_id       TEXT REFERENCES lelu_users(id) ON DELETE SET NULL,
      key_id        TEXT,
      actor         TEXT NOT NULL,
      action        TEXT NOT NULL,
      decision      TEXT NOT NULL CHECK (decision IN ('allowed', 'denied', 'human_review', 'compute')),
      reason        TEXT NOT NULL DEFAULT '',
      rule          TEXT NOT NULL DEFAULT '',
      policy_name   TEXT,
      confidence    NUMERIC(4,3) NOT NULL DEFAULT 1.0,
      latency_ms    INTEGER NOT NULL DEFAULT 0,
      mode          TEXT NOT NULL DEFAULT 'live',
      input_hash    TEXT,
      output_hash   TEXT,
      policy_digest TEXT,
      trust_tier    TEXT,
      created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
    )
  `;

  // Columns added after the table was first created; CREATE TABLE IF NOT
  // EXISTS does not add them to an existing table.
  await sql`ALTER TABLE lelu_audit_events ADD COLUMN IF NOT EXISTS trust_tier TEXT`;
  // True when the engine's confidence came from a provider signal (log-probs),
  // false when it was self-reported; NULL for rows written before (#253).
  await sql`ALTER TABLE lelu_audit_events ADD COLUMN IF NOT EXISTS provider_signal_present BOOLEAN`;
  // "logprobs", "consistency" (lower assurance), "self_reported" or "none";
  // NULL for rows written before (#378).
  await sql`ALTER TABLE lelu_audit_events ADD COLUMN IF NOT EXISTS confidence_source TEXT`;

  // Each account's hash chain (#428; lib/audit-chain.ts). chain_id is the
  // account's user id ('sandbox' for the shared sandbox), seq its own gapless
  // sequence number, hash this event's chain hash, prev_hash the previous
  // event's, signature/kid the RS256 receipt signature (NULL when the
  // deployment has no signing key). Rows written before these columns existed
  // keep them NULL: they are legacy events outside the chain, and each
  // account's chain starts at seq 1 with its first event written after this
  // migration.
  await sql`ALTER TABLE lelu_audit_events ADD COLUMN IF NOT EXISTS chain_id TEXT`;
  await sql`ALTER TABLE lelu_audit_events ADD COLUMN IF NOT EXISTS seq BIGINT`;
  await sql`ALTER TABLE lelu_audit_events ADD COLUMN IF NOT EXISTS prev_hash TEXT`;
  await sql`ALTER TABLE lelu_audit_events ADD COLUMN IF NOT EXISTS hash TEXT`;
  await sql`ALTER TABLE lelu_audit_events ADD COLUMN IF NOT EXISTS signature TEXT`;
  await sql`ALTER TABLE lelu_audit_events ADD COLUMN IF NOT EXISTS kid TEXT`;
  // One event per position in a chain; also the export's index.
  await sql`
    CREATE UNIQUE INDEX IF NOT EXISTS idx_lelu_audit_chain_seq
      ON lelu_audit_events (chain_id, seq) WHERE seq IS NOT NULL
  `;
  // The head of each chain. Appending an event locks its chain's row
  // (SELECT ... FOR UPDATE), so parallel inserts for one account take
  // numbers one after another and never fork the chain; other accounts'
  // chains are not blocked.
  await sql`
    CREATE TABLE IF NOT EXISTS lelu_audit_chain_heads (
      chain_id   TEXT PRIMARY KEY,
      seq        BIGINT NOT NULL DEFAULT 0,
      hash       TEXT NOT NULL DEFAULT '',
      started_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
      updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
    )
  `;

  await sql`
    CREATE INDEX IF NOT EXISTS idx_lelu_audit_user ON lelu_audit_events (user_id, created_at DESC)
  `;

  await sql`
    CREATE INDEX IF NOT EXISTS idx_lelu_audit_decision ON lelu_audit_events (decision, created_at DESC)
  `;

  // Per-user, per-month count of live authorize calls, incremented atomically
  // before a call is served on a plan with a hard limit (lib/quota.ts
  // reserveQuota). Counting audit rows alone let parallel bursts past the
  // Free limit, since rows are written after the response.
  await sql`
    CREATE TABLE IF NOT EXISTS lelu_call_counters (
      user_id      TEXT NOT NULL REFERENCES lelu_users(id) ON DELETE CASCADE,
      period_start TIMESTAMPTZ NOT NULL,
      used         BIGINT NOT NULL DEFAULT 0,
      PRIMARY KEY (user_id, period_start)
    )
  `;

  await sql`
    CREATE TABLE IF NOT EXISTS lelu_agents (
      id           TEXT PRIMARY KEY,
      user_id      TEXT NOT NULL REFERENCES lelu_users(id) ON DELETE CASCADE,
      name         TEXT NOT NULL,
      description  TEXT NOT NULL DEFAULT '',
      agent_type   TEXT NOT NULL DEFAULT 'autonomous',
      owner_email  TEXT NOT NULL DEFAULT '',
      status       TEXT NOT NULL DEFAULT 'active',
      scopes       JSONB NOT NULL DEFAULT '[]',
      last_seen_at TIMESTAMPTZ,
      created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
      updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
    )
  `;

  await sql`
    CREATE INDEX IF NOT EXISTS idx_lelu_agents_user ON lelu_agents (user_id, status)
  `;

  // Reviewer keys for the hosted review queue (#427): a person's credential
  // to approve or deny the account's reviews from the SDKs
  // (X-Lelu-Reviewer-Key). Kept apart from lelu_api_keys so the API key an
  // agent runs with can never resolve its own reviews. Only the SHA-256 of
  // the key is stored.
  await sql`
    CREATE TABLE IF NOT EXISTS lelu_reviewer_keys (
      id           TEXT PRIMARY KEY,
      user_id      TEXT NOT NULL REFERENCES lelu_users(id) ON DELETE CASCADE,
      name         TEXT NOT NULL,
      key_prefix   TEXT NOT NULL,
      key_hash     TEXT NOT NULL UNIQUE,
      created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
      last_used_at TIMESTAMPTZ,
      revoked      BOOLEAN NOT NULL DEFAULT FALSE,
      revoked_at   TIMESTAMPTZ
    )
  `;
  await sql`
    CREATE INDEX IF NOT EXISTS idx_lelu_reviewer_keys_user ON lelu_reviewer_keys (user_id, revoked)
  `;

  // Who approved or denied each hosted review (#427). The engine records the
  // cloud's own reviewer credential as the resolver, so the person (a
  // dashboard user or a reviewer key) is kept here, and in the note the
  // engine audits. reviewer_id is the user id for a dashboard decision, the
  // reviewer key's id otherwise.
  await sql`
    CREATE TABLE IF NOT EXISTS lelu_review_decisions (
      id             BIGSERIAL PRIMARY KEY,
      review_id      TEXT NOT NULL,
      user_id        TEXT NOT NULL REFERENCES lelu_users(id) ON DELETE CASCADE,
      decision       TEXT NOT NULL CHECK (decision IN ('approved', 'denied', 'approval_vote')),
      via            TEXT NOT NULL CHECK (via IN ('dashboard', 'reviewer_key')),
      reviewer_id    TEXT NOT NULL,
      reviewer_label TEXT NOT NULL,
      note           TEXT NOT NULL DEFAULT '',
      created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
    )
  `;
  await sql`
    CREATE INDEX IF NOT EXISTS idx_lelu_review_decisions_user ON lelu_review_decisions (user_id, created_at DESC)
  `;
  await sql`
    CREATE INDEX IF NOT EXISTS idx_lelu_review_decisions_review ON lelu_review_decisions (review_id)
  `;

  await sql`
    CREATE TABLE IF NOT EXISTS lelu_rate_limits (
      key      TEXT PRIMARY KEY,
      count    INTEGER NOT NULL,
      reset_at TIMESTAMPTZ NOT NULL
    )
  `;

  await sql`
    CREATE INDEX IF NOT EXISTS idx_lelu_rate_limits_reset ON lelu_rate_limits (reset_at)
  `;
}
