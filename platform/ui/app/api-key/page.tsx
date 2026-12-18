"use client";

import { useState, useEffect, FormEvent } from "react";
import { useRouter } from "next/navigation";
import Link from "next/link";
import { DECISION_COLOR, ui } from "@/lib/ui";

const MODAL =
  "relative w-full rounded-2xl border border-zinc-200 bg-white p-6 shadow-2xl dark:border-white/[0.08] dark:bg-[#0E0F14]";
const DANGER_BTN =
  "inline-flex h-10 items-center justify-center gap-2 rounded-lg bg-red-600 px-4 text-[14px] font-medium text-white transition hover:bg-red-700 disabled:cursor-not-allowed disabled:opacity-50";

interface ApiKey {
  id: string;
  name: string;
  keyPrefix: string;
  createdAt: string;
  lastUsedAt: string | null;
  revoked: boolean;
}

// ── Helpers ───────────────────────────────────────────────────────────────────

function formatDate(iso: string | null): string {
  if (!iso) return "Never";
  return new Date(iso).toLocaleDateString("en-US", {
    month: "short",
    day: "numeric",
    year: "numeric",
  });
}

function KeyRow({
  k,
  onRevoke,
}: {
  k: ApiKey;
  onRevoke: (id: string, name: string) => void;
}) {
  return (
    <div className="flex items-center gap-4 px-5 py-3.5">
      <div className="flex-1 min-w-0">
        <div className="flex items-center gap-2 mb-1">
          <span className="text-[14px] font-medium text-zinc-950 dark:text-white truncate">
            {k.name}
          </span>
          {k.revoked && (
            <span className={`${ui.badge} shrink-0 py-0 text-[11px]`}>
              <span className="h-1.5 w-1.5 rounded-full" style={{ background: DECISION_COLOR.deny }} />
              Revoked
            </span>
          )}
        </div>
        <div className="flex items-center gap-x-3 gap-y-1 flex-wrap">
          <code className="text-[13px] font-mono text-zinc-600 dark:text-zinc-400">
            lelu_sk_{k.keyPrefix}••••••••••••••
          </code>
          <span className="text-[12px] text-zinc-500">
            Created {formatDate(k.createdAt)}
          </span>
          <span className="text-[12px] text-zinc-500">
            Last used {formatDate(k.lastUsedAt)}
          </span>
        </div>
      </div>
      {!k.revoked && (
        <button
          onClick={() => onRevoke(k.id, k.name)}
          className="shrink-0 rounded-md px-2.5 py-1.5 text-[13px] text-zinc-600 transition-colors hover:bg-red-500/10 hover:text-red-600 dark:text-zinc-400 dark:hover:text-red-400"
        >
          Revoke
        </button>
      )}
    </div>
  );
}

// ── Create Modal ──────────────────────────────────────────────────────────────

function CreateModal({
  onClose,
  onCreated,
}: {
  onClose: () => void;
  onCreated: (key: ApiKey, fullKey: string) => void;
}) {
  const [name, setName] = useState("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError("");
    setLoading(true);
    try {
      const res = await fetch("/api/dashboard/keys", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name }),
      });
      const data = await res.json();
      if (!res.ok) {
        setError(data.error || "Failed to create key");
        return;
      }
      onCreated(data.key, data.fullKey);
    } catch {
      setError("Something went wrong. Please try again.");
    } finally {
      setLoading(false);
    }
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4">
      <div className="absolute inset-0 bg-black/50" onClick={onClose} />
      <div className={`${MODAL} max-w-[420px]`}>
        <h2 className="mb-1 text-[18px] font-semibold text-zinc-950 dark:text-white">
          Create API key
        </h2>
        <p className="mb-5 text-[14px] text-zinc-600 dark:text-zinc-400">
          Give your key a name so you can identify it later.
        </p>

        <form onSubmit={submit} className="space-y-4">
          {error && (
            <div className="rounded-lg border border-red-200 bg-red-50 px-3.5 py-3 text-[13px] text-red-700 dark:border-red-500/20 dark:bg-red-500/10 dark:text-red-400">
              {error}
            </div>
          )}

          <div>
            <label htmlFor="key-name" className={ui.label}>
              Key name
            </label>
            <input
              id="key-name"
              type="text"
              autoFocus
              required
              maxLength={64}
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="e.g. Production, Local dev, CI"
              className={ui.input}
            />
          </div>

          <div className="flex justify-end gap-2 pt-1">
            <button type="button" onClick={onClose} className={ui.btnSecondary}>
              Cancel
            </button>
            <button
              type="submit"
              disabled={loading || !name.trim()}
              className={`${ui.btnPrimary} disabled:cursor-not-allowed`}
            >
              {loading ? "Creating…" : "Create key"}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}

// ── Reveal Modal ──────────────────────────────────────────────────────────────

function RevealModal({
  keyName,
  fullKey,
  onClose,
}: {
  keyName: string;
  fullKey: string;
  onClose: () => void;
}) {
  const [copied, setCopied] = useState(false);

  function copy() {
    navigator.clipboard.writeText(fullKey);
    setCopied(true);
    setTimeout(() => setCopied(false), 2000);
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4">
      <div className="absolute inset-0 bg-black/50" />
      <div className={`${MODAL} max-w-[480px]`}>
        {/* Header */}
        <div className="mb-5 flex items-center gap-3">
          <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-full border border-zinc-200 dark:border-white/[0.08]">
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke={DECISION_COLOR.allow} strokeWidth="2">
              <path d="M20 6 9 17l-5-5" />
            </svg>
          </div>
          <div>
            <h2 className="text-[18px] font-semibold text-zinc-950 dark:text-white">
              Key created
            </h2>
            <p className="text-[13px] text-zinc-600 dark:text-zinc-400">{keyName}</p>
          </div>
        </div>

        {/* Warning */}
        <div className={`${ui.inset} mb-4 flex items-start gap-2.5 px-3.5 py-3 text-[13px] text-zinc-700 dark:text-zinc-300`}>
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke={DECISION_COLOR.human_review} strokeWidth="2" className="shrink-0 mt-0.5">
            <path d="m21.73 18-8-14a2 2 0 0 0-3.46 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3Z" />
            <line x1="12" y1="9" x2="12" y2="13" />
            <line x1="12" y1="17" x2="12.01" y2="17" />
          </svg>
          <span>
            <strong>Copy this key now.</strong> It won&apos;t be shown again — we only store a hash.
          </span>
        </div>

        {/* Key block */}
        <div className={`${ui.code} mb-4`}>
          <code className="block break-all text-zinc-950 dark:text-white">
            {fullKey}
          </code>
        </div>

        <div className="flex gap-2">
          <button onClick={copy} className={`${ui.btnPrimary} flex-1`}>
            {copied ? (
              <>
                <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5">
                  <path d="M20 6 9 17l-5-5" />
                </svg>
                Copied
              </>
            ) : (
              <>
                <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
                  <rect x="9" y="9" width="13" height="13" rx="2" />
                  <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
                </svg>
                Copy key
              </>
            )}
          </button>
          <button onClick={onClose} className={`${ui.btnSecondary} flex-1`}>
            Done
          </button>
        </div>
      </div>
    </div>
  );
}

// ── Revoke Confirm Modal ──────────────────────────────────────────────────────

function RevokeModal({
  keyName,
  onConfirm,
  onClose,
  loading,
}: {
  keyName: string;
  onConfirm: () => void;
  onClose: () => void;
  loading: boolean;
}) {
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4">
      <div className="absolute inset-0 bg-black/50" onClick={onClose} />
      <div className={`${MODAL} max-w-[400px]`}>
        <h2 className="mb-1 text-[18px] font-semibold text-zinc-950 dark:text-white">
          Revoke key?
        </h2>
        <p className="text-[14px] text-zinc-600 dark:text-zinc-400 mb-6 leading-relaxed">
          <strong className="text-zinc-950 dark:text-white">{keyName}</strong> will
          stop working immediately. Any application using it will lose access.
          This cannot be undone.
        </p>
        <div className="flex justify-end gap-2">
          <button onClick={onClose} className={ui.btnSecondary}>
            Cancel
          </button>
          <button onClick={onConfirm} disabled={loading} className={DANGER_BTN}>
            {loading ? "Revoking…" : "Yes, revoke"}
          </button>
        </div>
      </div>
    </div>
  );
}

// ── Main Page ─────────────────────────────────────────────────────────────────

export default function ApiKeyPage() {
  const router = useRouter();
  const [keys, setKeys] = useState<ApiKey[]>([]);
  const [loading, setLoading] = useState(true);
  const [showCreate, setShowCreate] = useState(false);
  const [revealData, setRevealData] = useState<{ key: ApiKey; fullKey: string } | null>(null);
  const [revokeTarget, setRevokeTarget] = useState<{ id: string; name: string } | null>(null);
  const [revoking, setRevoking] = useState(false);

  useEffect(() => {
    fetch("/api/dashboard/keys")
      .then((r) => {
        // API keys require an account — send anonymous visitors to sign in.
        if (r.status === 401) {
          router.replace("/login?next=/api-key");
          return null;
        }
        return r.json();
      })
      .then((d) => {
        if (d) setKeys(d.keys ?? []);
      })
      .catch(() => {})
      .finally(() => setLoading(false));
  }, [router]);

  function handleCreated(key: ApiKey, fullKey: string) {
    setShowCreate(false);
    setKeys((prev) => [key, ...prev]);
    setRevealData({ key, fullKey });
  }

  async function handleRevoke() {
    if (!revokeTarget) return;
    setRevoking(true);
    try {
      await fetch(`/api/dashboard/keys/${revokeTarget.id}`, { method: "DELETE" });
      setKeys((prev) =>
        prev.map((k) =>
          k.id === revokeTarget.id ? { ...k, revoked: true } : k
        )
      );
    } finally {
      setRevoking(false);
      setRevokeTarget(null);
    }
  }

  const activeKeys = keys.filter((k) => !k.revoked);
  const revokedKeys = keys.filter((k) => k.revoked);

  return (
    <>
      {showCreate && (
        <CreateModal
          onClose={() => setShowCreate(false)}
          onCreated={handleCreated}
        />
      )}
      {revealData && (
        <RevealModal
          keyName={revealData.key.name}
          fullKey={revealData.fullKey}
          onClose={() => setRevealData(null)}
        />
      )}
      {revokeTarget && (
        <RevokeModal
          keyName={revokeTarget.name}
          onConfirm={handleRevoke}
          onClose={() => setRevokeTarget(null)}
          loading={revoking}
        />
      )}

      <main className="mx-auto max-w-6xl px-5 py-10">
        {/* Header */}
        <div className="mb-8 flex flex-col justify-between gap-4 sm:flex-row sm:items-end">
          <div>
            <h1 className="text-[28px] font-semibold tracking-tight text-zinc-950 dark:text-white">API keys</h1>
            <p className="mt-1 text-[14px] text-zinc-600 dark:text-zinc-400">
              Keys authenticate your application with the Lelu engine. Each key is shown only once at creation.
            </p>
          </div>
          <button onClick={() => setShowCreate(true)} className={`${ui.btnPrimary} shrink-0 self-start sm:self-auto`}>
            <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5">
              <path d="M12 5v14M5 12h14" />
            </svg>
            New key
          </button>
        </div>

        <div className="grid grid-cols-1 gap-6 lg:grid-cols-5">
          <div className="space-y-6 lg:col-span-3">
            {/* Active Keys */}
            <div className={`${ui.card} overflow-hidden`}>
              <div className="flex items-center justify-between border-b border-zinc-200 px-5 py-3.5 dark:border-white/[0.06]">
                <h2 className="text-[15px] font-semibold text-zinc-950 dark:text-white">Active keys</h2>
                <span className="font-mono text-[12px] tabular-nums text-zinc-500">
                  {activeKeys.length} {activeKeys.length === 1 ? "key" : "keys"}
                </span>
              </div>

              {loading ? (
                <div className="py-12 text-center text-[14px] text-zinc-500">Loading…</div>
              ) : activeKeys.length === 0 ? (
                <div className="px-6 py-14 text-center">
                  <p className="text-[15px] font-medium text-zinc-950 dark:text-white">No active keys</p>
                  <p className="mx-auto mt-1 max-w-sm text-[14px] text-zinc-600 dark:text-zinc-400">
                    Create your first key to start making API requests.
                  </p>
                  <button onClick={() => setShowCreate(true)} className={`${ui.btnPrimary} mt-5`}>
                    Create key
                  </button>
                </div>
              ) : (
                <div className={`divide-y ${ui.divide}`}>
                  {activeKeys.map((k) => (
                    <KeyRow key={k.id} k={k} onRevoke={(id, name) => setRevokeTarget({ id, name })} />
                  ))}
                </div>
              )}
            </div>

            {/* Revoked Keys (collapsed section) */}
            {revokedKeys.length > 0 && (
              <details className={`${ui.card} group overflow-hidden`}>
                <summary className="flex cursor-pointer select-none list-none items-center justify-between px-5 py-3.5">
                  <span className="text-[14px] font-medium text-zinc-600 dark:text-zinc-400">
                    Revoked keys ({revokedKeys.length})
                  </span>
                  <svg
                    width="14"
                    height="14"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="2"
                    className="text-zinc-400 transition-transform group-open:rotate-180"
                  >
                    <path d="m6 9 6 6 6-6" />
                  </svg>
                </summary>
                <div className={`divide-y border-t border-zinc-200 dark:border-white/[0.06] ${ui.divide}`}>
                  {revokedKeys.map((k) => (
                    <KeyRow key={k.id} k={k} onRevoke={() => {}} />
                  ))}
                </div>
              </details>
            )}
          </div>

          {/* Quick Start (visible only when there are active keys) */}
          {activeKeys.length > 0 && (
            <div className={`${ui.card} self-start p-5 lg:col-span-2`}>
              <h3 className="mb-4 text-[15px] font-semibold text-zinc-950 dark:text-white">Quick start</h3>
              <div className="space-y-4">
                {[
                  { label: "1. Install the SDK", code: "npm install lelu-agent-auth openai" },
                  { label: "2. Add to your .env", code: "LELU_API_KEY=lelu_sk_••••••••••••••\nOPENAI_API_KEY=sk-••••••••" },
                ].map((item) => (
                  <div key={item.label}>
                    <p className="mb-1.5 text-[13px] text-zinc-600 dark:text-zinc-400">{item.label}</p>
                    <div className={`${ui.code} overflow-x-auto px-3 py-2.5`}>
                      <pre>{item.code}</pre>
                    </div>
                  </div>
                ))}
                <div>
                  <p className="mb-1.5 text-[13px] text-zinc-600 dark:text-zinc-400">3. Authorize an agent action</p>
                  <p className="mb-1.5 text-[12px] leading-relaxed text-zinc-500">
                    The hosted engine requires a confidence signal from your model&apos;s response; a call without one is
                    denied. Custom policies and human review are not available on hosted calls yet.
                  </p>
                  <div className={`${ui.code} overflow-x-auto px-3 py-2.5`}>
                    <pre>{`import OpenAI from "openai";
import { LeluClient } from "lelu-agent-auth";

// baseUrl is required for the hosted cloud: the SDK
// never picks it from an API key alone.
const lelu = new LeluClient({
  baseUrl: "https://lelu-ai.com",
  apiKey: process.env.LELU_API_KEY,
});

// The model response that proposed the action, with logprobs.
const completion = await new OpenAI().chat.completions.create({
  model: "gpt-4o-mini",
  messages: [{ role: "user", content: "Refund invoice INV-1042 ($500)?" }],
  logprobs: true,
});
const signal = LeluClient.signalFrom.openai(completion);

const decision = await lelu.authorize({
  tool: "approve_refund",
  actor: "invoice_bot",
  args: { invoice: "INV-1042", amount: 500 },
  context: signal ? { signal } : {}, // no signal: denied
});

switch (decision.decision) {
  case "allow":
    // run the action
    break;
  case "compute":
    // run decision.safeTool with decision.safeArgs instead
    break;
  case "human_review":
    // waits on the Reviews page: don't run it until approved and redeemed
    break;
  case "deny":
    console.log("Denied:", decision.reason);
}`}</pre>
                  </div>
                </div>
              </div>
              <div className="mt-5 flex gap-2">
                <Link href="/docs/quickstart" className={`${ui.btnPrimary} flex-1`}>
                  Full documentation
                </Link>
                <Link href="/docs" className={`${ui.btnSecondary} flex-1`}>
                  View examples
                </Link>
              </div>
            </div>
          )}
        </div>
      </main>
    </>
  );
}
