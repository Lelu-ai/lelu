"use client";

import { useState, useEffect, useCallback } from "react";
import { AlertTriangle, Plus, Trash2, Shield, ToggleLeft, ToggleRight, ChevronDown, ChevronRight, Edit2, Check, X } from "lucide-react";
import { Badge } from "@/components/Badge";
import { normalizeStoredRules } from "@/lib/policy-yaml";
import { DECISION_COLOR, ui } from "@/lib/ui";

const FIELD =
  "rounded-lg border border-zinc-300 bg-white text-zinc-950 outline-none transition placeholder:text-zinc-400 focus:border-zinc-950 focus:ring-2 focus:ring-zinc-950/10 dark:border-white/[0.12] dark:bg-[#0E0F14] dark:text-white dark:placeholder:text-zinc-600 dark:focus:border-white/40 dark:focus:ring-white/10";
const SMALL_FIELD = `h-8 px-2.5 text-[12px] ${FIELD}`;
const MODAL =
  "relative w-full rounded-2xl border border-zinc-200 bg-white shadow-2xl dark:border-white/[0.08] dark:bg-[#0E0F14]";

type Decision = "allow" | "deny" | "human_review" | "compute";

interface PolicyRule {
  id: string;
  pattern: string;
  decision: Decision;
  reason: string;
}

interface Policy {
  id: string;
  name: string;
  description: string;
  rules: PolicyRule[];
  isActive: boolean;
  createdAt: string;
  updatedAt: string;
}

const DEFAULT_RULES: Omit<PolicyRule, "id">[] = [
  { pattern: "delete|drop|truncate|destroy", decision: "deny", reason: "Destructive operations are blocked." },
  { pattern: "send_email|send_message|publish|notify", decision: "human_review", reason: "Outbound communications need human sign-off." },
  { pattern: "transfer|payment|charge|refund", decision: "human_review", reason: "Financial operations require approval." },
  { pattern: "read|get|list|query|search|fetch", decision: "allow", reason: "Read-only operations are permitted." },
];

// The API normalizes rules, but a policy that still arrives malformed (an
// older server, a rules string) must render, not take the page down.
function toPolicy(p: Policy): Policy {
  return { ...p, rules: normalizeStoredRules((p as { rules: unknown }).rules) };
}

function makeRuleId() { return Math.random().toString(36).slice(2, 10); }

export default function PoliciesPage() {
  const [policies, setPolicies] = useState<Policy[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [expandedId, setExpandedId] = useState<string | null>(null);

  // Create modal
  const [showCreate, setShowCreate] = useState(false);
  const [creating, setCreating] = useState(false);
  const [createError, setCreateError] = useState("");
  const [newName, setNewName] = useState("");
  const [newDesc, setNewDesc] = useState("");
  const [newRules, setNewRules] = useState<PolicyRule[]>(
    DEFAULT_RULES.map(r => ({ ...r, id: makeRuleId() }))
  );

  // Edit state (inline, per-policy)
  const [editingPolicyId, setEditingPolicyId] = useState<string | null>(null);
  const [editDraft, setEditDraft] = useState<Policy | null>(null);
  const [saving, setSaving] = useState(false);

  // Test state (inline, per-policy)
  const [testTool, setTestTool] = useState<Record<string, string>>({});
  const [testResult, setTestResult] = useState<Record<string, { decision: Decision; reason: string; rule: string } | null>>({});
  const [testing, setTesting] = useState<string | null>(null);

  // Delete confirm
  const [deleteId, setDeleteId] = useState<string | null>(null);
  const [deleting, setDeleting] = useState(false);

  const fetchPolicies = useCallback(async () => {
    try {
      const res = await fetch("/api/policies");
      if (!res.ok) throw new Error("Failed to load");
      const data = await res.json();
      setPolicies(Array.isArray(data.policies) ? data.policies.map(toPolicy) : []);
    } catch {
      setError("Failed to load policies. Please refresh.");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => { fetchPolicies(); }, [fetchPolicies]);

  async function handleCreate() {
    if (!newName.trim()) return;
    setCreating(true);
    setCreateError("");
    try {
      const res = await fetch("/api/policies", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name: newName.trim(), description: newDesc.trim(), rules: newRules }),
      });
      const data = await res.json();
      if (!res.ok) { setCreateError(data.error || "Failed to create"); return; }
      setPolicies(prev => [toPolicy(data.policy), ...prev]);
      setExpandedId(data.policy.id);
      setShowCreate(false);
      setNewName(""); setNewDesc("");
      setNewRules(DEFAULT_RULES.map(r => ({ ...r, id: makeRuleId() })));
    } catch { setCreateError("Something went wrong."); }
    finally { setCreating(false); }
  }

  async function handleToggleActive(policy: Policy) {
    const updated = { ...policy, isActive: !policy.isActive };
    setPolicies(prev => prev.map(p => p.id === policy.id ? updated : p));
    try {
      await fetch(`/api/policies/${policy.id}`, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ isActive: !policy.isActive }),
      });
    } catch {
      setPolicies(prev => prev.map(p => p.id === policy.id ? policy : p)); // revert
    }
  }

  function startEdit(policy: Policy) {
    setEditingPolicyId(policy.id);
    setEditDraft({ ...policy, rules: policy.rules.map(r => ({ ...r })) });
    setExpandedId(policy.id);
  }

  async function saveEdit() {
    if (!editDraft) return;
    setSaving(true);
    try {
      const res = await fetch(`/api/policies/${editDraft.id}`, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name: editDraft.name, description: editDraft.description, rules: editDraft.rules }),
      });
      const data = await res.json();
      if (!res.ok) return;
      setPolicies(prev => prev.map(p => p.id === editDraft.id ? toPolicy(data.policy) : p));
      setEditingPolicyId(null);
      setEditDraft(null);
    } finally { setSaving(false); }
  }

  async function handleDelete(id: string) {
    setDeleting(true);
    try {
      await fetch(`/api/policies/${id}`, { method: "DELETE" });
      setPolicies(prev => prev.filter(p => p.id !== id));
      setDeleteId(null);
      if (expandedId === id) setExpandedId(null);
    } finally { setDeleting(false); }
  }

  async function testPolicy(policyId: string, policy: Policy) {
    const tool = (testTool[policyId] || "").trim();
    if (!tool) return;
    setTesting(policyId);
    setTestResult(prev => ({ ...prev, [policyId]: null }));
    try {
      // Evaluate locally against this policy's rules (instant, no network needed)
      let matched = false;
      for (const rule of policy.rules) {
        try {
          if (new RegExp(rule.pattern, "i").test(tool)) {
            setTestResult(prev => ({
              ...prev,
              [policyId]: { decision: rule.decision, reason: rule.reason, rule: `rule:${rule.id}` },
            }));
            matched = true;
            break;
          }
        } catch { /* invalid regex */ }
      }
      if (!matched) {
        setTestResult(prev => ({
          ...prev,
          [policyId]: { decision: "allow", reason: "No rule matched — default allow.", rule: "default-fallthrough" },
        }));
      }
    } finally { setTesting(null); }
  }

  // Rule editor helpers for both create modal and edit draft
  function addRule(
    rules: PolicyRule[],
    setRules: (r: PolicyRule[]) => void
  ) {
    setRules([...rules, { id: makeRuleId(), pattern: "", decision: "allow", reason: "" }]);
  }
  function updateRule(
    rules: PolicyRule[],
    setRules: (r: PolicyRule[]) => void,
    id: string,
    field: keyof PolicyRule,
    value: string
  ) {
    setRules(rules.map(r => r.id === id ? { ...r, [field]: value } : r));
  }
  function removeRule(
    rules: PolicyRule[],
    setRules: (r: PolicyRule[]) => void,
    id: string
  ) {
    setRules(rules.filter(r => r.id !== id));
  }

  const inputCls = `w-full h-10 px-3 text-[14px] ${FIELD}`;

  if (loading) return (
    <div className="flex min-h-[60vh] items-center justify-center">
      <div className="h-6 w-6 animate-spin rounded-full border-2 border-zinc-300 border-t-zinc-950 dark:border-white/15 dark:border-t-white" />
    </div>
  );

  return (
    <div className="mx-auto max-w-6xl px-5 py-10">
      {/* Header */}
      <div className="mb-8 flex flex-col justify-between gap-4 sm:flex-row sm:items-end">
        <div>
          <h1 className="text-[28px] font-semibold tracking-tight text-zinc-950 dark:text-white">Policies</h1>
          <p className="mt-1 text-[14px] text-zinc-600 dark:text-zinc-400">
            Rules that control what your agents can do. Evaluated top-to-bottom — first match wins.
          </p>
        </div>
        <button onClick={() => setShowCreate(true)} className={`${ui.btnPrimary} self-start sm:self-auto`}>
          <Plus className="w-4 h-4" />
          New policy
        </button>
      </div>

      {error && <p className="mb-6 text-[14px] text-red-600 dark:text-red-400">{error}</p>}

      {/* Not enforced on the hosted cloud yet: keep this visible until per-tenant policy ships. */}
      <div
        role="note"
        className="mb-4 flex items-start gap-3 rounded-xl border border-amber-300 bg-amber-50 px-4 py-3 dark:border-amber-500/30 dark:bg-amber-500/[0.08]"
      >
        <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400" />
        <p className="text-[13px] leading-relaxed text-amber-900 dark:text-amber-200">
          <span className="font-semibold">Custom policies are not yet enforced for hosted API calls.</span>{" "}
          Requests to the hosted API (<code className="font-mono text-[12px]">/api/v1/authorize</code> and the SDKs&apos;{" "}
          <code className="font-mono text-[12px]">/v1/agent/authorize</code>) are evaluated against Lelu&apos;s default
          policy, not the rules on this page. To enforce your own rules today, self-host the engine and load them as its policy.
        </p>
      </div>

      {/* How it works banner */}
      <div className={`${ui.inset} mb-6 flex items-start gap-3 px-4 py-3`}>
        <Shield className="w-4 h-4 text-zinc-500 shrink-0 mt-0.5" />
        <p className="text-[13px] text-zinc-600 dark:text-zinc-400 leading-relaxed">
          Each rule has a pattern (matched against the tool name) and a decision.
          The first matching rule wins. If no rule matches, the request is allowed.
        </p>
      </div>

      {/* Empty state */}
      {policies.length === 0 && (
        <div className={`${ui.card} px-6 py-14 text-center`}>
          <p className="text-[15px] font-medium text-zinc-950 dark:text-white">No policies yet</p>
          <p className="mx-auto mt-1 max-w-sm text-[14px] text-zinc-600 dark:text-zinc-400">
            Create your first policy to start controlling agent authorization.
          </p>
          <button onClick={() => setShowCreate(true)} className={`${ui.btnPrimary} mt-5`}>
            <Plus className="w-4 h-4" />
            Create policy
          </button>
        </div>
      )}

      {/* Policy list */}
      <div className="space-y-3">
        {policies.map(policy => {
          const isExpanded = expandedId === policy.id;
          const isEditing = editingPolicyId === policy.id;
          const draft = isEditing ? editDraft! : policy;
          const result = testResult[policy.id];

          return (
            <div key={policy.id} className={`${ui.card} overflow-hidden`}>
              {/* Policy header */}
              <div className="flex items-center gap-3 px-5 py-4">
                <button
                  onClick={() => setExpandedId(isExpanded ? null : policy.id)}
                  className="shrink-0 text-zinc-400 hover:text-zinc-950 dark:hover:text-white transition-colors"
                >
                  {isExpanded ? <ChevronDown className="w-4 h-4" /> : <ChevronRight className="w-4 h-4" />}
                </button>

                <div className="flex-1 min-w-0">
                  {isEditing ? (
                    <input
                      value={draft.name}
                      onChange={e => setEditDraft(d => d ? { ...d, name: e.target.value } : d)}
                      className={`h-8 w-full px-2.5 text-[14px] font-semibold ${FIELD}`}
                    />
                  ) : (
                    <p className="text-[14px] font-semibold text-zinc-950 dark:text-white truncate">{policy.name}</p>
                  )}
                  {policy.description && !isEditing && (
                    <p className="text-[12px] text-zinc-600 dark:text-zinc-400 truncate mt-0.5">{policy.description}</p>
                  )}
                </div>

                <div className="flex items-center gap-2 shrink-0">
                  <span className="hidden font-mono text-[12px] text-zinc-500 sm:inline">{policy.rules.length} rule{policy.rules.length !== 1 ? "s" : ""}</span>

                  {/* Active toggle */}
                  <button
                    onClick={() => handleToggleActive(policy)}
                    className={`transition-colors ${policy.isActive ? "" : "text-zinc-400 hover:text-zinc-600 dark:hover:text-zinc-300"}`}
                    style={policy.isActive ? { color: DECISION_COLOR.allow } : undefined}
                    title={policy.isActive ? "Active — click to deactivate" : "Inactive — click to activate"}
                  >
                    {policy.isActive ? <ToggleRight className="w-5 h-5" /> : <ToggleLeft className="w-5 h-5" />}
                  </button>

                  {isEditing ? (
                    <>
                      <button onClick={() => { setEditingPolicyId(null); setEditDraft(null); }} className="p-1.5 text-zinc-600 dark:text-zinc-400 hover:text-zinc-950 dark:hover:text-white"><X className="w-4 h-4" /></button>
                      <button onClick={saveEdit} disabled={saving} className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-zinc-950 px-3 text-[13px] font-medium text-white transition hover:bg-zinc-800 disabled:opacity-50 dark:bg-white dark:text-zinc-950 dark:hover:bg-zinc-200">
                        {saving ? "Saving…" : <><Check className="w-3 h-3" />Save</>}
                      </button>
                    </>
                  ) : (
                    <>
                      <button onClick={() => startEdit(policy)} className="p-1.5 text-zinc-600 dark:text-zinc-400 hover:text-zinc-950 dark:hover:text-white transition-colors"><Edit2 className="w-3.5 h-3.5" /></button>
                      <button onClick={() => setDeleteId(policy.id)} className="p-1.5 text-zinc-600 dark:text-zinc-400 hover:text-red-600 dark:hover:text-red-400 transition-colors"><Trash2 className="w-3.5 h-3.5" /></button>
                    </>
                  )}
                </div>
              </div>

              {/* Expanded body */}
              {isExpanded && (
                <div className="border-t border-zinc-200 dark:border-white/[0.06] px-5 py-4 space-y-4">
                  {/* Description edit */}
                  {isEditing && (
                    <div className="space-y-1">
                      <label className={ui.label}>Description</label>
                      <input
                        value={draft.description}
                        onChange={e => setEditDraft(d => d ? { ...d, description: e.target.value } : d)}
                        placeholder="What does this policy do?"
                        className={inputCls}
                      />
                    </div>
                  )}

                  {/* Rules */}
                  <div>
                    <div className="flex items-center justify-between mb-3">
                      <span className="text-[13px] font-medium text-zinc-700 dark:text-zinc-300">Rules</span>
                      {isEditing && (
                        <button
                          onClick={() => addRule(draft.rules, rules => setEditDraft(d => d ? { ...d, rules } : d))}
                          className="flex items-center gap-1 text-[13px] font-medium text-zinc-950 transition-colors hover:text-zinc-600 dark:text-white dark:hover:text-zinc-300"
                        >
                          <Plus className="w-3 h-3" /> Add rule
                        </button>
                      )}
                    </div>

                    {draft.rules.length === 0 && (
                      <p className="text-[13px] text-zinc-500">No rules — all requests default to allow.</p>
                    )}

                    <div className="space-y-2">
                      {draft.rules.map((rule, idx) => {
                        return (
                          <div key={rule.id} className={`${ui.inset} p-3`}>
                            {isEditing ? (
                              <div className="space-y-2">
                                <div className="flex items-center gap-2">
                                  <span className="w-6 shrink-0 font-mono text-[11px] text-zinc-500">{idx + 1}</span>
                                  <input
                                    value={rule.pattern}
                                    onChange={e => updateRule(draft.rules, rules => setEditDraft(d => d ? { ...d, rules } : d), rule.id, "pattern", e.target.value)}
                                    placeholder="Pattern (e.g. delete|drop)"
                                    className={`min-w-0 flex-1 font-mono ${SMALL_FIELD}`}
                                  />
                                  <select
                                    value={rule.decision}
                                    onChange={e => updateRule(draft.rules, rules => setEditDraft(d => d ? { ...d, rules } : d), rule.id, "decision", e.target.value)}
                                    className={SMALL_FIELD}
                                  >
                                    <option value="allow">Allow</option>
                                    <option value="deny">Deny</option>
                                    <option value="human_review">Human Review</option>
                                    <option value="compute">Compute</option>
                                  </select>
                                  <button onClick={() => removeRule(draft.rules, rules => setEditDraft(d => d ? { ...d, rules } : d), rule.id)} className="text-zinc-400 hover:text-red-600 dark:hover:text-red-400 transition-colors"><X className="w-3.5 h-3.5" /></button>
                                </div>
                                <input
                                  value={rule.reason}
                                  onChange={e => updateRule(draft.rules, rules => setEditDraft(d => d ? { ...d, rules } : d), rule.id, "reason", e.target.value)}
                                  placeholder="Reason shown in the API response"
                                  className={`w-full ${SMALL_FIELD}`}
                                />
                              </div>
                            ) : (
                              <div className="flex items-start gap-3">
                                <span className="w-4 shrink-0 pt-0.5 font-mono text-[11px] text-zinc-500">{idx + 1}</span>
                                <div className="flex-1 min-w-0">
                                  <div className="flex items-center gap-2 flex-wrap">
                                    <code className="font-mono text-[13px] text-zinc-950 dark:text-white">{rule.pattern}</code>
                                    <span className="text-zinc-400 text-[12px]">→</span>
                                    <Badge decision={rule.decision} />
                                  </div>
                                  {rule.reason && <p className="mt-1 text-[13px] text-zinc-600 dark:text-zinc-400">{rule.reason}</p>}
                                </div>
                              </div>
                            )}
                          </div>
                        );
                      })}
                    </div>
                  </div>

                  {/* Test this policy */}
                  {!isEditing && (
                    <div className="pt-4 border-t border-zinc-200 dark:border-white/[0.06]">
                      <p className={ui.label}>Test this policy</p>
                      <div className="flex gap-2">
                        <input
                          type="text"
                          value={testTool[policy.id] || ""}
                          onChange={e => setTestTool(prev => ({ ...prev, [policy.id]: e.target.value }))}
                          onKeyDown={e => e.key === "Enter" && testPolicy(policy.id, policy)}
                          placeholder="Enter a tool name (e.g. delete_records)"
                          className={inputCls + " flex-1"}
                        />
                        <button
                          onClick={() => testPolicy(policy.id, policy)}
                          disabled={testing === policy.id || !testTool[policy.id]?.trim()}
                          className={`${ui.btnPrimary} shrink-0`}
                        >
                          {testing === policy.id ? "…" : "Test"}
                        </button>
                      </div>
                      {result && (
                        <div className={`${ui.inset} mt-2 flex flex-col gap-1.5 px-3 py-2.5`}>
                          <div className="flex items-center gap-2">
                            <Badge decision={result.decision} size="md" />
                            <code className="font-mono text-[11px] text-zinc-500">{result.rule}</code>
                          </div>
                          <p className="text-[13px] text-zinc-600 dark:text-zinc-400">{result.reason}</p>
                        </div>
                      )}
                    </div>
                  )}
                </div>
              )}
            </div>
          );
        })}
      </div>

      {/* Create Policy Modal */}
      {showCreate && (
        <div className="fixed inset-0 flex items-center justify-center p-4 z-[100]">
          <div className="absolute inset-0 bg-black/50" onClick={() => setShowCreate(false)} />
          <div className={`${MODAL} flex max-h-[90vh] max-w-2xl flex-col`}>
            <div className="flex items-center justify-between px-6 py-4 border-b border-zinc-200 dark:border-white/[0.06]">
              <h2 className="text-[18px] font-semibold text-zinc-950 dark:text-white">New policy</h2>
              <button onClick={() => setShowCreate(false)} className="text-zinc-400 hover:text-zinc-950 dark:hover:text-white"><X className="w-4 h-4" /></button>
            </div>

            <div className="flex-1 overflow-y-auto px-6 py-5 space-y-5">
              {createError && <p className="text-[14px] text-red-600 dark:text-red-400">{createError}</p>}

              <div className="space-y-1.5">
                <label className={ui.label}>Name <span className="text-red-500">*</span></label>
                <input value={newName} onChange={e => setNewName(e.target.value)} placeholder="e.g. Production Safety Policy" className={inputCls} autoFocus />
              </div>
              <div className="space-y-1.5">
                <label className={ui.label}>Description</label>
                <input value={newDesc} onChange={e => setNewDesc(e.target.value)} placeholder="Optional description" className={inputCls} />
              </div>

              <div className="space-y-2">
                <div className="flex items-center justify-between">
                  <label className="block text-[13px] font-medium text-zinc-700 dark:text-zinc-300">Rules</label>
                  <button
                    onClick={() => addRule(newRules, setNewRules)}
                    className="flex items-center gap-1 text-[13px] font-medium text-zinc-950 transition-colors hover:text-zinc-600 dark:text-white dark:hover:text-zinc-300"
                  >
                    <Plus className="w-3 h-3" /> Add rule
                  </button>
                </div>

                <div className="space-y-2">
                  {newRules.map((rule, idx) => (
                    <div key={rule.id} className={`${ui.inset} space-y-2 p-3`}>
                      <div className="flex items-center gap-2">
                        <span className="w-5 shrink-0 font-mono text-[11px] text-zinc-500">{idx + 1}</span>
                        <input
                          value={rule.pattern}
                          onChange={e => updateRule(newRules, setNewRules, rule.id, "pattern", e.target.value)}
                          placeholder="Pattern (e.g. delete|drop|truncate)"
                          className={`min-w-0 flex-1 font-mono ${SMALL_FIELD}`}
                        />
                        <select
                          value={rule.decision}
                          onChange={e => updateRule(newRules, setNewRules, rule.id, "decision", e.target.value)}
                          className={SMALL_FIELD}
                        >
                          <option value="allow">Allow</option>
                          <option value="deny">Deny</option>
                          <option value="human_review">Human Review</option>
                        </select>
                        <button onClick={() => removeRule(newRules, setNewRules, rule.id)} className="text-zinc-400 transition-colors hover:text-red-600 dark:hover:text-red-400"><X className="w-3.5 h-3.5" /></button>
                      </div>
                      <input
                        value={rule.reason}
                        onChange={e => updateRule(newRules, setNewRules, rule.id, "reason", e.target.value)}
                        placeholder="Reason shown in the API response"
                        className={`w-full ${SMALL_FIELD}`}
                      />
                    </div>
                  ))}
                </div>
              </div>
            </div>

            <div className="flex justify-end gap-2 border-t border-zinc-200 px-6 py-4 dark:border-white/[0.06]">
              <button onClick={() => setShowCreate(false)} className={ui.btnSecondary}>Cancel</button>
              <button
                onClick={handleCreate}
                disabled={creating || !newName.trim()}
                className={ui.btnPrimary}
              >
                {creating ? "Creating…" : "Create policy"}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Delete Confirm */}
      {deleteId && (
        <div className="fixed inset-0 flex items-center justify-center p-4 z-[100]">
          <div className="absolute inset-0 bg-black/50" onClick={() => setDeleteId(null)} />
          <div className={`${MODAL} max-w-sm p-6`}>
            <h3 className="text-[18px] font-semibold text-zinc-950 dark:text-white">Delete policy?</h3>
            <p className="mt-1 mb-6 text-[14px] text-zinc-600 dark:text-zinc-400">This cannot be undone. The policy will stop affecting authorization immediately.</p>
            <div className="flex justify-end gap-2">
              <button onClick={() => setDeleteId(null)} className={ui.btnSecondary}>Cancel</button>
              <button onClick={() => handleDelete(deleteId)} disabled={deleting} className="inline-flex h-10 items-center justify-center rounded-lg bg-red-600 px-4 text-[14px] font-medium text-white transition hover:bg-red-700 disabled:opacity-50">
                {deleting ? "Deleting…" : "Delete"}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
