"use client";

import { Suspense, useEffect, useMemo, useState } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import Link from "next/link";
import { AlertTriangle, ChevronDown, Plus } from "lucide-react";
import { Badge } from "@/components/Badge";
import { fmt } from "@/components/app/charts";
import { api, btnSm, cardCls, ConfirmDialog, EmptyState, ErrorState, errorMessage, Field, FormError, Modal, Page, PageHeader, Panel, SkeletonRows, Switch, useApi, useToast } from "@/components/app/kit";
import { newRule, RuleEditor, rulesInvalid } from "@/components/app/RuleEditor";
import type { ActivityResponse } from "@/lib/activity";
import type { Policy } from "@/lib/policies";
import { engineNote, evaluateRules, type MatchRule, replayRules } from "@/lib/policy-match";
import { normalizeStoredRules } from "@/lib/policy-yaml";
import { ui } from "@/lib/ui";
import { cn } from "@/lib/utils";

// The API normalizes rules, but a policy that still arrives malformed (an
// older server, a rules string) must render, not take the page down.
const toPolicy = (p: Policy): Policy => ({ ...p, rules: normalizeStoredRules((p as { rules: unknown }).rules) });

const STARTER = () => [
  newRule({ pattern: "delete|drop|truncate|destroy", decision: "deny", reason: "Destructive operations are blocked." }),
  newRule({ pattern: "send_email|send_message|publish|notify", decision: "human_review", reason: "Outbound communications need human sign-off." }),
  newRule({ pattern: "transfer|payment|charge|refund", decision: "human_review", reason: "Financial operations require approval." }),
  newRule({ pattern: "read|get|list|query|search|fetch", decision: "allow", reason: "Read-only operations are permitted." }),
];
type Draft = { id: string | null; name: string; description: string; rules: MatchRule[] };

function Editor({ draft: initial, onClose, onSaved }: { draft: Draft | null; onClose: () => void; onSaved: (p: Policy, created: boolean) => void }) {
  const [draft, setDraft] = useState<Draft | null>(null);
  const [tried, setTried] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => { setDraft(initial); setTried(false); setError(""); }, [initial]);
  async function save() {
    if (!draft) return;
    setTried(true);
    if (!draft.name.trim() || rulesInvalid(draft.rules)) return;
    setBusy(true);
    setError("");
    try {
      const { policy } = await api<{ policy: Policy }>(draft.id ? `/api/policies/${draft.id}` : "/api/policies", {
        method: draft.id ? "PUT" : "POST",
        body: { name: draft.name.trim(), description: draft.description.trim(), rules: draft.rules },
      });
      onSaved(toPolicy(policy), !draft.id);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal open={!!initial} onClose={onClose} size="lg" title={initial?.id ? "Edit policy" : "New policy"} description="Rules run from top to bottom. The first one that matches the tool name decides."
      footer={<><button type="button" onClick={onClose} className={ui.btnSecondary}>Cancel</button><button type="button" onClick={save} disabled={busy} className={ui.btnPrimary}>{busy ? "Saving…" : initial?.id ? "Save changes" : "Create policy"}</button></>}>
      {draft && (
        <div className="space-y-5">
          {error && <FormError>{error}</FormError>}
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="Name" error={tried && !draft.name.trim() ? "Give the policy a name." : null}>{(p) => <input {...p} value={draft.name} onChange={(e) => setDraft({ ...draft, name: e.target.value })} maxLength={64} placeholder="Production safety" className={ui.input} />}</Field>
            <Field label="Description">{(p) => <input {...p} value={draft.description} onChange={(e) => setDraft({ ...draft, description: e.target.value })} placeholder="Optional" className={ui.input} />}</Field>
          </div>
          <div><p className={ui.label}>Rules</p><RuleEditor rules={draft.rules} onChange={(rules) => setDraft({ ...draft, rules })} showErrors={tried} /></div>
        </div>
      )}
    </Modal>
  );
}

/** Which rule a tool name would hit, across the active policies. */
function Tester({ policies, initial }: { policies: Policy[]; initial: string }) {
  const [tool, setTool] = useState(initial);
  useEffect(() => { if (initial) setTool(initial); }, [initial]);
  const rules = useMemo(() => policies.filter((p) => p.isActive).flatMap((p) => p.rules.map((r) => ({ ...r, policy: p.name }))), [policies]);
  const name = tool.trim();
  const hit = name ? evaluateRules(rules, name) : null;
  return (
    <Panel title="Test a tool name">
      <input value={tool} onChange={(e) => setTool(e.target.value)} aria-label="Tool name" placeholder="delete_records" spellCheck={false} className={cn(ui.input, "h-9 font-mono text-[13px]")} />
      <div aria-live="polite" className="mt-3 text-[13px] leading-relaxed text-zinc-600 dark:text-zinc-400">
        {!name ? "Type a tool name to see which rule decides it." : (
          <><Badge decision={hit?.decision ?? "allow"} />
            <p className="mt-2">{hit ? <>Matched <code className="break-all font-mono text-[12px] text-zinc-950 dark:text-white">{hit.pattern}</code> in {hit.policy}. {hit.reason}</> : "No active rule matches, so the engine would deny it."}</p>
            {hit && engineNote(hit.pattern) && <p className="mt-2 text-[12px] text-zinc-500">{engineNote(hit.pattern)}</p>}</>
        )}
      </div>
    </Panel>
  );
}

function PoliciesView() {
  const params = useSearchParams();
  const router = useRouter();
  const toast = useToast();
  const { data, error, loading, reload, setData } = useApi<{ policies: Policy[] }>("/api/policies");
  const activity = useApi<ActivityResponse>("/api/dashboard/activity?range=30d");
  const [draft, setDraft] = useState<Draft | null>(null);
  const [remove, setRemove] = useState<Policy | null>(null);
  const [open, setOpen] = useState<string | null>(null);
  const [saving, setSaving] = useState<string | null>(null);

  const isNew = params.get("new");
  const tool = params.get("tool") ?? "";
  useEffect(() => {
    if (isNew) { setDraft({ id: null, name: "", description: "", rules: STARTER() }); router.replace("/policies", { scroll: false }); }
  }, [isNew, router]);
  useEffect(() => {
    // From a decision's "Write a rule for this": start with that one tool.
    if (tool) setDraft({ id: null, name: `Rule for ${tool}`.slice(0, 64), description: "", rules: [newRule({ pattern: tool.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"), decision: "deny" })] });
  }, [tool]);
  const closeEditor = () => { setDraft(null); if (tool) router.replace("/policies", { scroll: false }); };

  const policies = useMemo(() => (data?.policies ?? []).map(toPolicy), [data]);
  const actions = activity.data?.actions;

  async function toggle(p: Policy, isActive: boolean) {
    setSaving(p.id);
    try {
      await api(`/api/policies/${p.id}`, { method: "PUT", body: { isActive } });
      setData((d) => ({ policies: d.policies.map((x) => (x.id === p.id ? { ...x, isActive } : x)) }));
      toast(`${p.name} is ${isActive ? "on" : "off"}`);
    } catch (err) {
      toast(errorMessage(err), "error");
    } finally {
      setSaving(null);
    }
  }

  return (
    <Page>
      <PageHeader title="Policies" sub="Rules for what your agents may do, matched on the tool name.">
        <Link href="/policies/safety" className={cn(ui.btnSecondary, btnSm)}>Preview a change</Link>
        <button type="button" onClick={() => setDraft({ id: null, name: "", description: "", rules: STARTER() })} className={cn(ui.btnPrimary, btnSm)}><Plus className="h-3.5 w-3.5" /> New policy</button>
      </PageHeader>

      {/* Not enforced on the hosted cloud yet: keep this visible until per-tenant policy ships. */}
      <div role="note" className="mb-4 flex items-start gap-3 rounded-xl border border-amber-300 bg-amber-50 px-4 py-3 dark:border-amber-500/30 dark:bg-amber-500/[0.08]">
        <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400" />
        <p className="text-[13px] leading-relaxed text-amber-900 dark:text-amber-200"><span className="font-semibold">Custom policies are not yet enforced for hosted API calls.</span> Calls to lelu-ai.com are decided by Lelu&apos;s default policy, not the rules here. To enforce your own today, self-host the engine and load them as its policy.</p>
      </div>

      <div className="grid items-start gap-4 lg:grid-cols-3">
        <div className="min-w-0 space-y-3 lg:col-span-2">
          {loading ? <Panel flush><SkeletonRows rows={4} /></Panel> : error && !data ? <Panel><ErrorState message={error} onRetry={reload} /></Panel> : policies.length === 0 ? (
            <Panel><EmptyState title="No policies yet" body="Start from a template that blocks deletes and holds payments for review."><button type="button" onClick={() => setDraft({ id: null, name: "", description: "", rules: STARTER() })} className={cn(ui.btnPrimary, btnSm)}>Create a policy</button></EmptyState></Panel>
          ) : policies.map((p) => {
            const expanded = open === p.id || policies.length === 1;
            const hits = actions ? replayRules(p.rules, actions).hits : null;
            return (
              <section key={p.id} className={cn(cardCls, "overflow-hidden")}>
                <div className="flex items-center gap-3 px-4 py-3.5 sm:px-5">
                  <button type="button" onClick={() => setOpen(expanded ? null : p.id)} aria-expanded={expanded} className="flex min-w-0 flex-1 items-center gap-3 text-left">
                    <ChevronDown aria-hidden className={cn("h-4 w-4 shrink-0 text-zinc-500 transition-transform", !expanded && "-rotate-90")} />
                    <span className="min-w-0"><span className="block truncate text-[14px] font-semibold text-zinc-950 dark:text-white">{p.name}</span><span className="block truncate text-[12.5px] text-zinc-500">{p.rules.length} {p.rules.length === 1 ? "rule" : "rules"}{p.description && ` · ${p.description}`}</span></span>
                  </button>
                  <Switch checked={p.isActive} disabled={saving === p.id} onChange={(v) => toggle(p, v)} label={`${p.name} is ${p.isActive ? "on" : "off"}`} />
                </div>
                {expanded && (
                  <div className="border-t border-zinc-200 dark:border-white/[0.06]">
                    {p.rules.length === 0 ? <p className="px-5 py-5 text-[13px] text-zinc-600 dark:text-zinc-400">No rules, so this policy changes nothing.</p> : (
                      <ol className={cn("divide-y", ui.divide)}>
                        {p.rules.map((r, i) => (
                          <li key={r.id} className="flex items-start gap-3 px-4 py-3 sm:px-5">
                            <span className="w-4 shrink-0 pt-0.5 text-right text-[12px] tabular-nums text-zinc-500">{i + 1}</span>
                            <div className="min-w-0 flex-1"><code className="break-all font-mono text-[13px] text-zinc-950 dark:text-white">{r.pattern || "(empty, matches every tool)"}</code>{r.reason && <p className="mt-0.5 text-[12.5px] text-zinc-600 dark:text-zinc-400">{r.reason}</p>}</div>
                            {hits && <span className="hidden whitespace-nowrap pt-0.5 text-[12.5px] tabular-nums text-zinc-500 sm:inline" title="Your calls from the last 30 days whose tool name this rule matches first">{fmt(hits[r.id] ?? 0)} matched</span>}
                            <Badge decision={r.decision} />
                          </li>
                        ))}
                      </ol>
                    )}
                    <div className="flex flex-wrap gap-1 border-t border-zinc-200 px-3 py-2 dark:border-white/[0.06]">
                      <button type="button" onClick={() => setDraft({ id: p.id, name: p.name, description: p.description, rules: p.rules.map((r) => ({ ...r })) })} className={cn(ui.btnGhost, "h-8 text-[13px]")}>Edit</button>
                      <Link href={`/policies/safety?policy=${p.id}`} className={cn(ui.btnGhost, "h-8 text-[13px]")}>Preview a change</Link>
                      <button type="button" onClick={() => setRemove(p)} className={cn(ui.btnGhost, "ml-auto h-8 text-[13px] hover:text-red-600 dark:hover:text-red-400")}>Delete</button>
                    </div>
                  </div>
                )}
              </section>
            );
          })}
        </div>
        <Tester policies={policies} initial={tool} />
      </div>

      <Editor draft={draft} onClose={closeEditor} onSaved={(p, created) => { setData((d) => ({ policies: created ? [p, ...d.policies] : d.policies.map((x) => (x.id === p.id ? p : x)) })); setOpen(p.id); closeEditor(); toast(created ? `${p.name} created` : `${p.name} saved`); }} />
      <ConfirmDialog open={!!remove} onClose={() => setRemove(null)} title={`Delete ${remove?.name ?? "policy"}?`} body="Its rules are removed for good. To keep them for later, turn the policy off instead." confirm="Delete policy"
        onConfirm={async () => { if (!remove) return; await api(`/api/policies/${remove.id}`, { method: "DELETE" }); setData((d) => ({ policies: d.policies.filter((x) => x.id !== remove.id) })); toast(`${remove.name} deleted`); }} />
    </Page>
  );
}

export default function PoliciesPage() {
  return <Suspense><PoliciesView /></Suspense>;
}
