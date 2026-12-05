"use client";

import { useState, useEffect } from "react";
import { useRouter } from "next/navigation";
import Link from "next/link";
import { Plus, Key, Trash2, Copy, Check, Shield, Activity, ArrowUpRight, Bot, AlertTriangle } from "lucide-react";
import PlanCard from "@/components/billing/PlanCard";
import { ui } from "@/lib/ui";

const MODAL =
  "relative w-full rounded-2xl border border-zinc-200 bg-white p-6 shadow-2xl dark:border-white/[0.08] dark:bg-[#0E0F14]";

interface ApiKey {
  id: string;
  name: string;
  keyPrefix: string;
  createdAt: string;
  lastUsedAt: string | null;
  revoked: boolean;
}

export default function DashboardPage() {
  const router = useRouter();
  const [apiKeys, setApiKeys] = useState<ApiKey[]>([]);
  const [agentCount, setAgentCount] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");

  // Create modal state
  const [showCreateModal, setShowCreateModal] = useState(false);
  const [newKeyName, setNewKeyName] = useState("");
  const [creating, setCreating] = useState(false);
  const [createError, setCreateError] = useState("");
  const [revealedKey, setRevealedKey] = useState<string | null>(null);

  // Revoke state
  const [revokeId, setRevokeId] = useState<string | null>(null);
  const [revoking, setRevoking] = useState(false);

  const [copiedKey, setCopiedKey] = useState<string | null>(null);

  useEffect(() => {
    fetchData();
  }, []);

  async function fetchData() {
    try {
      const [keysRes, agentsRes] = await Promise.all([
        fetch("/api/dashboard/keys"),
        fetch("/api/agents"),
      ]);
      // The dashboard requires an account — send anonymous visitors to sign in.
      if (keysRes.status === 401) {
        router.replace("/login?next=/dashboard");
        return;
      }
      if (!keysRes.ok) throw new Error("Failed to load keys");
      const keysData = await keysRes.json();
      setApiKeys((keysData.keys as ApiKey[]).filter((k) => !k.revoked));
      if (agentsRes.ok) {
        const agentsData = await agentsRes.json();
        setAgentCount((agentsData.agents ?? []).filter((a: { status: string }) => a.status === "active").length);
      }
    } catch {
      setError("Failed to load data. Please refresh.");
    } finally {
      setLoading(false);
    }
  }

  async function fetchKeys() {
    const res = await fetch("/api/dashboard/keys");
    if (!res.ok) return;
    const data = await res.json();
    setApiKeys((data.keys as ApiKey[]).filter((k) => !k.revoked));
  }

  async function handleCreate() {
    if (!newKeyName.trim()) return;
    setCreating(true);
    setCreateError("");
    try {
      const res = await fetch("/api/dashboard/keys", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name: newKeyName.trim() }),
      });
      const data = await res.json();
      if (!res.ok) {
        setCreateError(data.error || "Failed to create key");
        return;
      }
      setRevealedKey(data.fullKey);
      await fetchKeys();
    } catch {
      setCreateError("Something went wrong. Please try again.");
    } finally {
      setCreating(false);
    }
  }

  async function handleRevoke(id: string) {
    setRevoking(true);
    try {
      const res = await fetch(`/api/dashboard/keys/${id}`, { method: "DELETE" });
      if (!res.ok) throw new Error("Revoke failed");
      setApiKeys((prev) => prev.filter((k) => k.id !== id));
    } catch {
      // silently handled — key list will be stale but user can refresh
    } finally {
      setRevoking(false);
      setRevokeId(null);
    }
  }

  function copyToClipboard(text: string) {
    navigator.clipboard.writeText(text);
    setCopiedKey(text);
    setTimeout(() => setCopiedKey(null), 2000);
  }

  function closeCreateModal() {
    setShowCreateModal(false);
    setNewKeyName("");
    setCreateError("");
    setRevealedKey(null);
  }

  if (loading) {
    return (
      <div className="flex min-h-[60vh] items-center justify-center">
        <div className="flex flex-col items-center gap-3">
          <div className="h-6 w-6 animate-spin rounded-full border-2 border-zinc-300 border-t-zinc-950 dark:border-white/15 dark:border-t-white" />
          <p className="text-[13px] text-zinc-500">Loading…</p>
        </div>
      </div>
    );
  }

  const stats = [
    { label: "API keys", value: apiKeys.length, sub: "Active credentials", icon: Key, href: "/api-key" },
    { label: "Active agents", value: agentCount, sub: "Registered and active", icon: Bot, href: "/agents" },
    { label: "Policies", value: null, sub: "Not yet enforced on hosted calls", icon: Shield, href: "/policies" },
    { label: "Security", value: null, sub: "Non-human identity risk", icon: AlertTriangle, href: "/nhi" },
  ];

  return (
    <div className="relative">
      <main className="mx-auto max-w-6xl px-5 py-10">
        {/* Header */}
        <div className="mb-8 flex flex-col justify-between gap-4 sm:flex-row sm:items-end">
          <div>
            <h1 className="text-[28px] font-semibold tracking-tight text-zinc-950 dark:text-white">Overview</h1>
            <p className="mt-1 text-[14px] text-zinc-600 dark:text-zinc-400">
              Monitor your agent usage and manage security credentials.
            </p>
          </div>
          <div className="flex items-center gap-2">
            <Link href="/docs" className={ui.btnSecondary}>
              Docs
            </Link>
            <button onClick={() => setShowCreateModal(true)} className={ui.btnPrimary}>
              <Plus className="h-4 w-4" />
              New API key
            </button>
          </div>
        </div>

        <PlanCard />

        {/* Stat tiles */}
        <div className="mb-6 grid grid-cols-2 gap-4 lg:grid-cols-4">
          {stats.map((stat) => (
            <Link
              key={stat.label}
              href={stat.href}
              className={`${ui.card} group p-5 transition-colors hover:border-zinc-300 dark:hover:border-white/[0.16]`}
            >
              <div className="flex items-center justify-between">
                <span className="text-[13px] text-zinc-600 dark:text-zinc-400">{stat.label}</span>
                <stat.icon className="h-4 w-4 text-zinc-400 dark:text-zinc-500" />
              </div>
              {stat.value !== null ? (
                <p className="mt-2 text-[30px] font-semibold tabular-nums tracking-tight text-zinc-950 dark:text-white">
                  {stat.value}
                </p>
              ) : (
                <p className="mt-2 flex h-[45px] items-center gap-1 text-[15px] font-medium text-zinc-950 dark:text-white">
                  Open
                  <ArrowUpRight className="h-4 w-4 text-zinc-400 transition-colors group-hover:text-zinc-950 dark:group-hover:text-white" />
                </p>
              )}
              <p className="mt-1 text-[12px] text-zinc-500">{stat.sub}</p>
            </Link>
          ))}
        </div>

        {/* Audit log callout */}
        <div className={`${ui.card} mb-6 flex flex-col gap-4 p-5 sm:flex-row sm:items-center sm:justify-between`}>
          <div className="flex items-start gap-3">
            <Activity className="mt-0.5 h-4 w-4 shrink-0 text-zinc-400 dark:text-zinc-500" />
            <div>
              <h2 className="text-[15px] font-semibold text-zinc-950 dark:text-white">Live audit log</h2>
              <p className="mt-0.5 text-[14px] text-zinc-600 dark:text-zinc-400">
                Every authorization decision your agents make, in real time, enforced by Lelu&apos;s policy engine.
              </p>
            </div>
          </div>
          <Link href="/audit" className={`${ui.btnSecondary} shrink-0`}>
            View audit log
            <ArrowUpRight className="h-4 w-4" />
          </Link>
        </div>

        {/* API keys */}
        <div className={`${ui.card} overflow-hidden`}>
          <div className="flex items-center justify-between border-b border-zinc-200 px-5 py-3.5 dark:border-white/[0.06]">
            <h2 className="text-[15px] font-semibold text-zinc-950 dark:text-white">API keys</h2>
            <Link
              href="/api-key"
              className="text-[13px] text-zinc-600 transition-colors hover:text-zinc-950 dark:text-zinc-400 dark:hover:text-white"
            >
              Manage
            </Link>
          </div>

          {error && <div className="px-5 py-3 text-[14px] text-red-600 dark:text-red-400">{error}</div>}

          {apiKeys.length === 0 && !error ? (
            <div className="px-6 py-14 text-center">
              <p className="text-[15px] font-medium text-zinc-950 dark:text-white">No API keys yet</p>
              <p className="mx-auto mt-1 max-w-sm text-[14px] text-zinc-600 dark:text-zinc-400">
                Create a key so your agents can call Lelu to authorize their actions.
              </p>
              <button onClick={() => setShowCreateModal(true)} className={`${ui.btnPrimary} mt-5`}>
                <Plus className="h-4 w-4" />
                Create your first key
              </button>
            </div>
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full min-w-[480px] border-collapse text-left text-[14px]">
                <thead>
                  <tr className="border-b border-zinc-200 bg-zinc-50 text-[12px] text-zinc-500 dark:border-white/[0.06] dark:bg-white/[0.02]">
                    <th className="px-5 py-2.5 font-medium">Name</th>
                    <th className="px-5 py-2.5 font-medium">Key</th>
                    <th className="hidden px-5 py-2.5 font-medium sm:table-cell">Created</th>
                    <th className="hidden px-5 py-2.5 font-medium sm:table-cell">Last used</th>
                    <th className="px-5 py-2.5 text-right font-medium">
                      <span className="sr-only">Actions</span>
                    </th>
                  </tr>
                </thead>
                <tbody className={`divide-y ${ui.divide}`}>
                  {apiKeys.map((key) => (
                    <tr key={key.id} className="group transition-colors hover:bg-zinc-50 dark:hover:bg-white/[0.02]">
                      <td className="px-5 py-3 font-medium text-zinc-950 dark:text-white">{key.name}</td>
                      <td className="px-5 py-3">
                        <div className="flex items-center gap-2 font-mono text-[13px] text-zinc-500">
                          <span>lelu_sk_{key.keyPrefix}…</span>
                          <button
                            onClick={() => copyToClipboard(`lelu_sk_${key.keyPrefix}`)}
                            className="opacity-0 transition-opacity hover:text-zinc-950 group-hover:opacity-100 dark:hover:text-white"
                            title="Copy prefix"
                          >
                            {copiedKey === `lelu_sk_${key.keyPrefix}` ? (
                              <Check className="h-3.5 w-3.5 text-zinc-950 dark:text-white" />
                            ) : (
                              <Copy className="h-3.5 w-3.5" />
                            )}
                          </button>
                        </div>
                      </td>
                      <td className="hidden px-5 py-3 text-[13px] text-zinc-500 sm:table-cell">
                        {new Date(key.createdAt).toLocaleDateString()}
                      </td>
                      <td className="hidden px-5 py-3 text-[13px] text-zinc-500 sm:table-cell">
                        {key.lastUsedAt ? new Date(key.lastUsedAt).toLocaleDateString() : "Never"}
                      </td>
                      <td className="px-5 py-3 text-right">
                        <button
                          onClick={() => setRevokeId(key.id)}
                          className="rounded-md p-1.5 text-zinc-400 transition-colors hover:bg-red-500/10 hover:text-red-600 dark:hover:text-red-400"
                          title="Revoke key"
                        >
                          <Trash2 className="h-4 w-4" />
                        </button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>

        {/* Quick start */}
        <div className={`${ui.card} mt-6 p-5`}>
          <div className="flex flex-col gap-1 sm:flex-row sm:items-end sm:justify-between">
            <div>
              <h3 className="text-[15px] font-semibold text-zinc-950 dark:text-white">Connect in production</h3>
              <p className="mt-0.5 text-[14px] text-zinc-600 dark:text-zinc-400">
                Use your API key to enforce Lelu policies across your agents.
              </p>
            </div>
            <Link
              href="/docs/quickstart"
              className="text-[13px] text-zinc-600 transition-colors hover:text-zinc-950 dark:text-zinc-400 dark:hover:text-white"
            >
              Quickstart →
            </Link>
          </div>
          <div className={`${ui.code} mt-4 overflow-x-auto whitespace-nowrap`}>
            <span className="text-zinc-500">const</span> lelu = createClient({"{"} baseUrl:{" "}
            <span className="text-zinc-950 dark:text-white">&quot;https://lelu-ai.com&quot;</span>, apiKey:{" "}
            <span className="text-zinc-950 dark:text-white">process.env.LELU_API_KEY</span> {"}"});
          </div>
        </div>
      </main>

      {/* Create Key Modal */}
      {showCreateModal && (
        <div className="fixed inset-0 z-[100] flex items-center justify-center p-6">
          <div className="absolute inset-0 bg-black/50" onClick={closeCreateModal} />
          <div className={`${MODAL} max-w-md`}>
            {revealedKey ? (
              <div className="flex flex-col gap-5">
                <div>
                  <h3 className="text-[18px] font-semibold text-zinc-950 dark:text-white">Key created</h3>
                  <p className="mt-1 text-[14px] text-zinc-600 dark:text-zinc-400">
                    Copy this key now. It will never be shown again.
                  </p>
                </div>
                <div className={`${ui.code} relative break-all pr-12`}>
                  {revealedKey}
                  <button
                    onClick={() => copyToClipboard(revealedKey)}
                    className="absolute right-2 top-2 rounded-md p-2 text-zinc-500 transition-colors hover:bg-zinc-200 hover:text-zinc-950 dark:hover:bg-white/[0.08] dark:hover:text-white"
                  >
                    {copiedKey === revealedKey ? <Check className="h-4 w-4" /> : <Copy className="h-4 w-4" />}
                  </button>
                </div>
                <button onClick={closeCreateModal} className={`${ui.btnPrimary} w-full`}>
                  Done
                </button>
              </div>
            ) : (
              <div className="flex flex-col gap-5">
                <h3 className="text-[18px] font-semibold text-zinc-950 dark:text-white">New API key</h3>
                {createError && <p className="text-[14px] text-red-600 dark:text-red-400">{createError}</p>}
                <div>
                  <label className={ui.label}>Name</label>
                  <input
                    type="text"
                    value={newKeyName}
                    onChange={(e) => setNewKeyName(e.target.value)}
                    onKeyDown={(e) => e.key === "Enter" && handleCreate()}
                    placeholder="e.g. Production Server"
                    className={ui.input}
                    autoFocus
                  />
                </div>
                <div className="flex justify-end gap-2">
                  <button onClick={closeCreateModal} className={ui.btnSecondary}>
                    Cancel
                  </button>
                  <button
                    onClick={handleCreate}
                    disabled={!newKeyName.trim() || creating}
                    className={`${ui.btnPrimary} disabled:cursor-not-allowed`}
                  >
                    {creating ? "Creating…" : "Create key"}
                  </button>
                </div>
              </div>
            )}
          </div>
        </div>
      )}

      {/* Revoke Confirm Modal */}
      {revokeId && (
        <div className="fixed inset-0 z-[100] flex items-center justify-center p-6">
          <div className="absolute inset-0 bg-black/50" onClick={() => setRevokeId(null)} />
          <div className={`${MODAL} max-w-sm`}>
            <h3 className="text-[18px] font-semibold text-zinc-950 dark:text-white">Revoke API key?</h3>
            <p className="mt-1 text-[14px] text-zinc-600 dark:text-zinc-400">
              This key will stop working immediately. This action cannot be undone.
            </p>
            <div className="mt-6 flex justify-end gap-2">
              <button onClick={() => setRevokeId(null)} className={ui.btnSecondary}>
                Cancel
              </button>
              <button
                onClick={() => handleRevoke(revokeId)}
                disabled={revoking}
                className="inline-flex h-10 items-center justify-center rounded-lg bg-red-600 px-4 text-[14px] font-medium text-white transition hover:bg-red-700 disabled:opacity-50"
              >
                {revoking ? "Revoking…" : "Revoke"}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
