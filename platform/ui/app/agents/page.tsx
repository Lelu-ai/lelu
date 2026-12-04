"use client";

import { useState, useEffect } from "react";
import { Bot, Plus, Trash2, PauseCircle, MoreHorizontal, Shield } from "lucide-react";
import { DECISION_COLOR, ui } from "@/lib/ui";

const MODAL =
  "relative w-full rounded-2xl border border-zinc-200 bg-white p-6 shadow-2xl dark:border-white/[0.08] dark:bg-[#0E0F14]";

type AgentType = "autonomous" | "assistant" | "workflow";
type AgentStatus = "active" | "suspended" | "revoked";

interface Agent {
  id: string;
  name: string;
  description: string;
  agentType: AgentType;
  ownerEmail: string;
  status: AgentStatus;
  scopes: string[];
  lastSeenAt: string | null;
  createdAt: string;
}

const TYPE_LABELS: Record<AgentType, string> = {
  autonomous: "Autonomous",
  assistant: "Assistant",
  workflow: "Workflow",
};

const STATUS_CONFIG: Record<AgentStatus, { label: string; color: string }> = {
  active: { label: "Active", color: DECISION_COLOR.allow },
  suspended: { label: "Suspended", color: DECISION_COLOR.human_review },
  revoked: { label: "Revoked", color: DECISION_COLOR.deny },
};

function StatusBadge({ status }: { status: AgentStatus }) {
  const cfg = STATUS_CONFIG[status];
  return (
    <span className="inline-flex items-center gap-1.5 text-[13px] text-zinc-700 dark:text-zinc-300">
      <span className="h-1.5 w-1.5 rounded-full" style={{ background: cfg.color }} />
      {cfg.label}
    </span>
  );
}

function formatAgo(ts: string | null): string {
  if (!ts) return "Never";
  const delta = Math.floor((Date.now() - new Date(ts).getTime()) / 1000);
  if (delta < 60) return `${delta}s ago`;
  if (delta < 3600) return `${Math.floor(delta / 60)}m ago`;
  if (delta < 86400) return `${Math.floor(delta / 3600)}h ago`;
  return `${Math.floor(delta / 86400)}d ago`;
}

export default function AgentsPage() {
  const [agents, setAgents] = useState<Agent[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");

  // Create modal
  const [showCreate, setShowCreate] = useState(false);
  const [form, setForm] = useState({ name: "", description: "", agentType: "autonomous" as AgentType, ownerEmail: "", scopes: "" });
  const [creating, setCreating] = useState(false);
  const [createError, setCreateError] = useState("");

  // Action states
  const [actionId, setActionId] = useState<string | null>(null);
  const [actionType, setActionType] = useState<"revoke" | "suspend" | null>(null);
  const [actioning, setActioning] = useState(false);
  const [openMenuId, setOpenMenuId] = useState<string | null>(null);

  useEffect(() => { fetchAgents(); }, []);

  async function fetchAgents() {
    try {
      const res = await fetch("/api/agents");
      if (!res.ok) throw new Error();
      const data = await res.json();
      setAgents(data.agents ?? []);
    } catch {
      setError("Failed to load agents. Please refresh.");
    } finally {
      setLoading(false);
    }
  }

  async function handleCreate() {
    if (!form.name.trim()) return;
    setCreating(true);
    setCreateError("");
    try {
      const res = await fetch("/api/agents", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          name: form.name.trim(),
          description: form.description.trim(),
          agentType: form.agentType,
          ownerEmail: form.ownerEmail.trim(),
          scopes: form.scopes.split(",").map(s => s.trim()).filter(Boolean),
        }),
      });
      const data = await res.json();
      if (!res.ok) { setCreateError(data.error || "Failed to create agent"); return; }
      setAgents(prev => [data.agent, ...prev]);
      setShowCreate(false);
      setForm({ name: "", description: "", agentType: "autonomous", ownerEmail: "", scopes: "" });
    } catch {
      setCreateError("Something went wrong. Please try again.");
    } finally {
      setCreating(false);
    }
  }

  async function handleAction() {
    if (!actionId || !actionType) return;
    setActioning(true);
    try {
      const url = actionType === "revoke"
        ? `/api/agents/${actionId}`
        : `/api/agents/${actionId}/suspend`;
      const method = actionType === "revoke" ? "DELETE" : "POST";
      const res = await fetch(url, { method });
      if (!res.ok) throw new Error();
      const newStatus: AgentStatus = actionType === "revoke" ? "revoked" : "suspended";
      setAgents(prev => prev.map(a => a.id === actionId ? { ...a, status: newStatus } : a));
    } catch {
      // silently fail — stale state is acceptable
    } finally {
      setActioning(false);
      setActionId(null);
      setActionType(null);
    }
  }

  const activeCount = agents.filter(a => a.status === "active").length;
  const suspendedCount = agents.filter(a => a.status === "suspended").length;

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
    { label: "Total agents", value: agents.length, sub: "Registered in this account", icon: Bot },
    { label: "Active", value: activeCount, sub: "Allowed to request actions", icon: Shield },
    { label: "Suspended", value: suspendedCount, sub: "Blocked until reactivated", icon: PauseCircle },
  ];

  return (
    <div className="relative">
      <main className="mx-auto max-w-6xl px-5 py-10">
        {/* Header */}
        <div className="mb-8 flex flex-col justify-between gap-4 sm:flex-row sm:items-end">
          <div>
            <h1 className="text-[28px] font-semibold tracking-tight text-zinc-950 dark:text-white">Agents</h1>
            <p className="mt-1 text-[14px] text-zinc-600 dark:text-zinc-400">
              Register and govern the AI agents operating in your environment.
            </p>
          </div>
          <button onClick={() => setShowCreate(true)} className={`${ui.btnPrimary} self-start sm:self-auto`}>
            <Plus className="h-4 w-4" />
            Register agent
          </button>
        </div>

        {/* Stats */}
        <div className="mb-6 grid grid-cols-2 gap-4 sm:grid-cols-3">
          {stats.map((stat) => (
            <div key={stat.label} className={`${ui.card} p-5`}>
              <div className="flex items-center justify-between">
                <span className="text-[13px] text-zinc-600 dark:text-zinc-400">{stat.label}</span>
                <stat.icon className="h-4 w-4 text-zinc-400 dark:text-zinc-500" />
              </div>
              <p className="mt-2 text-[30px] font-semibold tabular-nums tracking-tight text-zinc-950 dark:text-white">
                {stat.value}
              </p>
              <p className="mt-1 text-[12px] text-zinc-500">{stat.sub}</p>
            </div>
          ))}
        </div>

        {/* Agents table */}
        <div className={`${ui.card} overflow-hidden`}>
          <div className="border-b border-zinc-200 px-5 py-3.5 dark:border-white/[0.06]">
            <h2 className="text-[15px] font-semibold text-zinc-950 dark:text-white">Registered agents</h2>
          </div>

          {error && <div className="px-5 py-3 text-[14px] text-red-600 dark:text-red-400">{error}</div>}

          {agents.length === 0 && !error ? (
            <div className="px-6 py-14 text-center">
              <p className="text-[15px] font-medium text-zinc-950 dark:text-white">No agents registered yet</p>
              <p className="mx-auto mt-1 max-w-sm text-[14px] text-zinc-600 dark:text-zinc-400">
                Register an agent to give it an identity, an owner and the scopes it may act within.
              </p>
              <button onClick={() => setShowCreate(true)} className={`${ui.btnPrimary} mt-5`}>
                <Plus className="h-4 w-4" />
                Register your first agent
              </button>
            </div>
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full min-w-[640px] text-left text-[14px]">
                <thead>
                  <tr className="border-b border-zinc-200 bg-zinc-50 text-[12px] text-zinc-500 dark:border-white/[0.06] dark:bg-white/[0.02]">
                    <th className="px-5 py-2.5 font-medium">Name</th>
                    <th className="px-5 py-2.5 font-medium">Type</th>
                    <th className="px-5 py-2.5 font-medium">Status</th>
                    <th className="px-5 py-2.5 font-medium">Scopes</th>
                    <th className="px-5 py-2.5 font-medium">Last seen</th>
                    <th className="px-5 py-2.5 text-right font-medium">
                      <span className="sr-only">Actions</span>
                    </th>
                  </tr>
                </thead>
                <tbody className={`divide-y ${ui.divide}`}>
                  {agents.map((agent) => (
                    <tr key={agent.id} className="group transition-colors hover:bg-zinc-50 dark:hover:bg-white/[0.02]">
                      <td className="px-5 py-3">
                        <p className="font-mono text-[13px] font-medium text-zinc-950 dark:text-white">{agent.name}</p>
                        {agent.description && (
                          <p className="mt-0.5 max-w-[220px] truncate text-[12px] text-zinc-500">{agent.description}</p>
                        )}
                      </td>
                      <td className="px-5 py-3 text-[13px] text-zinc-600 dark:text-zinc-400">
                        {TYPE_LABELS[agent.agentType] ?? agent.agentType}
                      </td>
                      <td className="px-5 py-3">
                        <StatusBadge status={agent.status} />
                      </td>
                      <td className="px-5 py-3">
                        <div className="flex flex-wrap gap-1">
                          {agent.scopes.length === 0 ? (
                            <span className="text-[13px] text-zinc-400">—</span>
                          ) : (
                            agent.scopes.slice(0, 3).map((sc) => (
                              <span
                                key={sc}
                                className="rounded-md border border-zinc-200 bg-zinc-50 px-1.5 py-0.5 font-mono text-[11px] text-zinc-700 dark:border-white/[0.08] dark:bg-white/[0.03] dark:text-zinc-300"
                              >
                                {sc}
                              </span>
                            ))
                          )}
                          {agent.scopes.length > 3 && (
                            <span className="px-1 font-mono text-[11px] text-zinc-500">+{agent.scopes.length - 3}</span>
                          )}
                        </div>
                      </td>
                      <td className="px-5 py-3 font-mono text-[12px] text-zinc-500">
                        {formatAgo(agent.lastSeenAt ?? agent.createdAt)}
                      </td>
                      <td className="px-5 py-3 text-right">
                        {agent.status === "active" && (
                          <div className="relative inline-block">
                            <button
                              onClick={() => setOpenMenuId(openMenuId === agent.id ? null : agent.id)}
                              className="flex items-center rounded-md p-1.5 text-zinc-400 transition-colors hover:bg-zinc-100 hover:text-zinc-950 dark:hover:bg-white/[0.08] dark:hover:text-white"
                              aria-label="Agent actions"
                            >
                              <MoreHorizontal className="h-4 w-4" />
                            </button>
                            {openMenuId === agent.id && (
                              <div className="absolute right-0 top-full z-20 mt-1 w-40 overflow-hidden rounded-xl border border-zinc-200 bg-white p-1 shadow-lg dark:border-white/[0.08] dark:bg-[#0E0F14]">
                                <button
                                  onClick={() => { setOpenMenuId(null); setActionId(agent.id); setActionType("suspend"); }}
                                  className="flex w-full items-center gap-2 rounded-lg px-3 py-2 text-left text-[14px] text-zinc-700 transition-colors hover:bg-zinc-100 dark:text-zinc-300 dark:hover:bg-white/[0.06]"
                                >
                                  <PauseCircle className="h-4 w-4" /> Suspend
                                </button>
                                <button
                                  onClick={() => { setOpenMenuId(null); setActionId(agent.id); setActionType("revoke"); }}
                                  className="flex w-full items-center gap-2 rounded-lg px-3 py-2 text-left text-[14px] text-red-600 transition-colors hover:bg-red-500/10 dark:text-red-400"
                                >
                                  <Trash2 className="h-4 w-4" /> Revoke
                                </button>
                              </div>
                            )}
                          </div>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      </main>

      {/* Create modal */}
      {showCreate && (
        <div className="fixed inset-0 z-[100] flex items-end justify-center p-0 sm:items-center sm:p-6">
          <div className="absolute inset-0 bg-black/50" onClick={() => setShowCreate(false)} />
          <div className={`${MODAL} max-h-[90vh] overflow-y-auto rounded-b-none sm:max-w-lg sm:rounded-b-2xl`}>
            <h3 className="mb-5 text-[18px] font-semibold text-zinc-950 dark:text-white">Register agent</h3>
            {createError && <p className="mb-4 text-[14px] text-red-600 dark:text-red-400">{createError}</p>}
            <div className="space-y-4">
              {[
                { label: "Name *", key: "name", placeholder: "e.g. billing-agent-prod", type: "text" },
                { label: "Description", key: "description", placeholder: "What does this agent do?", type: "text" },
                { label: "Owner Email", key: "ownerEmail", placeholder: "team@company.com", type: "email" },
                { label: "Scopes (comma-separated)", key: "scopes", placeholder: "payments:read, reports:write", type: "text" },
              ].map(field => (
                <div key={field.key}>
                  <label className={ui.label}>{field.label}</label>
                  <input
                    type={field.type}
                    value={form[field.key as keyof typeof form]}
                    onChange={e => setForm(f => ({ ...f, [field.key]: e.target.value }))}
                    placeholder={field.placeholder}
                    className={ui.input}
                  />
                </div>
              ))}
              <div>
                <label className={ui.label}>Agent type</label>
                <div className="grid grid-cols-3 gap-2">
                  {(["autonomous", "assistant", "workflow"] as AgentType[]).map(t => (
                    <button
                      key={t}
                      onClick={() => setForm(f => ({ ...f, agentType: t }))}
                      className={`h-10 rounded-lg border text-[14px] font-medium transition-colors ${
                        form.agentType === t
                          ? "border-zinc-950 bg-zinc-950 text-white dark:border-white dark:bg-white dark:text-zinc-950"
                          : "border-zinc-300 text-zinc-700 hover:bg-zinc-100 dark:border-white/[0.14] dark:text-zinc-300 dark:hover:bg-white/[0.06]"
                      }`}
                    >
                      {TYPE_LABELS[t]}
                    </button>
                  ))}
                </div>
              </div>
            </div>
            <div className="mt-6 flex justify-end gap-2">
              <button onClick={() => setShowCreate(false)} className={ui.btnSecondary}>
                Cancel
              </button>
              <button onClick={handleCreate} disabled={!form.name.trim() || creating} className={ui.btnPrimary}>
                {creating ? "Registering…" : "Register"}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Confirm action modal */}
      {actionId && actionType && (
        <div className="fixed inset-0 z-[100] flex items-center justify-center p-4">
          <div className="absolute inset-0 bg-black/50" onClick={() => { setActionId(null); setActionType(null); }} />
          <div className={`${MODAL} max-w-sm`}>
            <h3 className="text-[18px] font-semibold text-zinc-950 dark:text-white">
              {actionType === "revoke" ? "Revoke agent?" : "Suspend agent?"}
            </h3>
            <p className="mt-1 text-[14px] text-zinc-600 dark:text-zinc-400">
              {actionType === "revoke"
                ? "This agent will be permanently revoked. All associated tokens will stop working immediately."
                : "This agent will be suspended and cannot take actions until reactivated."}
            </p>
            <div className="mt-6 flex justify-end gap-2">
              <button onClick={() => { setActionId(null); setActionType(null); }} className={ui.btnSecondary}>
                Cancel
              </button>
              <button
                onClick={handleAction}
                disabled={actioning}
                className={
                  actionType === "revoke"
                    ? "inline-flex h-10 items-center justify-center rounded-lg bg-red-600 px-4 text-[14px] font-medium text-white transition hover:bg-red-700 disabled:opacity-50"
                    : ui.btnPrimary
                }
              >
                {actioning ? "…" : actionType === "revoke" ? "Revoke" : "Suspend"}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Close menus on outside click */}
      {openMenuId && <div className="fixed inset-0 z-10" onClick={() => setOpenMenuId(null)} />}
    </div>
  );
}
