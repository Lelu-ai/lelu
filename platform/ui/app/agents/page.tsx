"use client";

import { Suspense, useEffect, useState, type FormEvent } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import Link from "next/link";
import { DropdownMenu } from "radix-ui";
import { MoreHorizontal, Plus, Search } from "lucide-react";
import { fmt, Mix, percent } from "@/components/app/charts";
import { api, btnSm, ConfirmDialog, EmptyState, ErrorState, errorMessage, Field, FormError, iconBtn, Modal, Page, PageHeader, Panel, SkeletonRows, TimeAgo, useApi, useToast } from "@/components/app/kit";
import type { ActivityResponse, ActorActivity } from "@/lib/activity";
import type { AgentRow, AgentStatus, AgentType } from "@/lib/agents";
import { DECISION_COLOR, ui } from "@/lib/ui";
import { cn } from "@/lib/utils";

const TYPES: Record<AgentType, string> = { autonomous: "Autonomous", assistant: "Assistant", workflow: "Workflow" };
const STATUS: Record<AgentStatus, { label: string; color: string }> = {
  active: { label: "Active", color: DECISION_COLOR.allow },
  suspended: { label: "Suspended", color: DECISION_COLOR.human_review },
  revoked: { label: "Revoked", color: DECISION_COLOR.deny },
};
type Action = "suspend" | "revoke";

function RegisterDialog({ name, onClose, onCreated }: { name: string | null; onClose: () => void; onCreated: (a: AgentRow) => void }) {
  const empty = { name: "", description: "", ownerEmail: "", scopes: "", agentType: "autonomous" as AgentType };
  const [form, setForm] = useState(empty);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => { if (name !== null) { setForm({ ...empty, name }); setError(""); } }, [name]);
  const set = (k: keyof typeof form) => (e: { target: { value: string } }) => setForm((f) => ({ ...f, [k]: e.target.value }));

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!form.name.trim()) return setError("Give the agent a name.");
    setBusy(true);
    setError("");
    try {
      const { agent } = await api<{ agent: AgentRow }>("/api/agents", {
        method: "POST",
        body: { ...form, name: form.name.trim(), description: form.description.trim(), ownerEmail: form.ownerEmail.trim(), scopes: form.scopes.split(",").map((s) => s.trim()).filter(Boolean) },
      });
      onCreated(agent);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal open={name !== null} onClose={onClose} title="Register an agent" description="Records who owns the agent and what it's for."
      footer={<><button type="button" onClick={onClose} className={ui.btnSecondary}>Cancel</button><button type="submit" form="register-agent" disabled={busy} className={ui.btnPrimary}>{busy ? "Registering…" : "Register agent"}</button></>}>
      <form id="register-agent" onSubmit={submit} className="space-y-4">
        {error && <FormError>{error}</FormError>}
        <Field label="Name" hint="Use the same name your code sends as the actor, so its calls are matched to it.">{(p) => <input {...p} value={form.name} onChange={set("name")} maxLength={80} autoFocus placeholder="billing-agent" className={cn(ui.input, "font-mono text-[13px]")} />}</Field>
        <Field label="Owner email" hint="Who to ask when this agent does something odd.">{(p) => <input {...p} type="email" value={form.ownerEmail} onChange={set("ownerEmail")} placeholder="team@company.com" className={ui.input} />}</Field>
        <Field label="Description">{(p) => <input {...p} value={form.description} onChange={set("description")} placeholder="Issues refunds under $500" className={ui.input} />}</Field>
        <Field label="Scopes" hint="Separate with commas. Used to score risk on the Security page.">{(p) => <input {...p} value={form.scopes} onChange={set("scopes")} placeholder="invoices:read, refunds:create" className={cn(ui.input, "font-mono text-[13px]")} />}</Field>
        <Field label="Type">{(p) => <select {...p} value={form.agentType} onChange={set("agentType")} className={cn(ui.input, "dark:bg-[#0E0F14]")}>{Object.entries(TYPES).map(([v, l]) => <option key={v} value={v}>{l}</option>)}</select>}</Field>
      </form>
    </Modal>
  );
}

function CallStats({ actor }: { actor: ActorActivity | undefined }) {
  if (!actor) return <span className="text-[12.5px] text-zinc-500">No calls</span>;
  return (
    <Link href={`/audit?actor=${encodeURIComponent(actor.name)}`} className="block max-w-[180px]">
      <span className="mb-1.5 flex justify-between gap-3 text-[12.5px] tabular-nums"><span className="text-zinc-800 dark:text-zinc-200">{fmt(actor.total)} {actor.total === 1 ? "call" : "calls"}</span><span className="text-zinc-500">{percent(actor.allowed, actor.total)} allowed</span></span>
      <Mix counts={actor} />
    </Link>
  );
}

function AgentsView() {
  const params = useSearchParams();
  const router = useRouter();
  const toast = useToast();
  const agents = useApi<{ agents: AgentRow[] }>("/api/agents");
  const activity = useApi<ActivityResponse>("/api/dashboard/activity?range=30d", 30_000);
  const [register, setRegister] = useState<string | null>(null);
  const [confirm, setConfirm] = useState<{ agent: AgentRow; action: Action } | null>(null);
  const [q, setQ] = useState("");

  useEffect(() => {
    if (params.get("new")) { setRegister(""); router.replace("/agents", { scroll: false }); }
  }, [params, router]);

  const setStatus = (id: string, status: AgentStatus) => agents.setData((d) => ({ agents: d.agents.map((a) => (a.id === id ? { ...a, status } : a)) }));
  async function reactivate(a: AgentRow) {
    try {
      await api(`/api/agents/${a.id}/activate`, { method: "POST" });
      setStatus(a.id, "active");
      toast(`${a.name} is active`);
    } catch (err) {
      toast(errorMessage(err), "error");
    }
  }
  async function act() {
    if (!confirm) return;
    const { agent, action } = confirm;
    await api(action === "revoke" ? `/api/agents/${agent.id}` : `/api/agents/${agent.id}/suspend`, { method: action === "revoke" ? "DELETE" : "POST" });
    setStatus(agent.id, action === "revoke" ? "revoked" : "suspended");
    toast(`${agent.name} is ${action === "revoke" ? "revoked" : "suspended"}`);
  }

  const list = agents.data?.agents ?? [];
  const byName = new Map(activity.data?.actors.map((a) => [a.name, a]));
  const registered = new Set(list.map((a) => a.name));
  const unregistered = agents.data ? (activity.data?.actors ?? []).filter((a) => !registered.has(a.name)) : [];
  const term = q.trim().toLowerCase();
  const shown = list.filter((a) => !term || `${a.name} ${a.description} ${a.ownerEmail} ${a.scopes.join(" ")}`.toLowerCase().includes(term));
  const item = "flex h-9 cursor-pointer items-center rounded-lg px-2.5 text-[13.5px] text-zinc-700 outline-none data-[highlighted]:bg-zinc-100 dark:text-zinc-300 dark:data-[highlighted]:bg-white/[0.06]";

  return (
    <Page>
      <PageHeader title="Agents" sub="Who is calling Lelu, who owns each agent, and how its calls went over the last 30 days.">
        <button type="button" onClick={() => setRegister("")} className={cn(ui.btnPrimary, btnSm)}><Plus className="h-3.5 w-3.5" /> Register agent</button>
      </PageHeader>

      {unregistered.length > 0 && (
        <Panel flush className="mb-4" title="Seen but not registered" sub="These names appear in your calls but have no owner on record.">
          <ul className={cn("divide-y", ui.divide)}>
            {unregistered.slice(0, 10).map((a) => (
              <li key={a.name} className="flex flex-wrap items-center gap-x-5 gap-y-2 px-4 py-3 sm:px-5">
                <span className="min-w-0 basis-full truncate font-mono text-[13px] text-zinc-950 dark:text-white sm:flex-1 sm:basis-0">{a.name}</span>
                <div className="w-[180px]"><CallStats actor={a} /></div>
                <TimeAgo at={a.lastSeen} className="w-16 text-[12px] text-zinc-500" />
                <button type="button" onClick={() => setRegister(a.name)} className={cn(ui.btnSecondary, btnSm)}>Register</button>
              </li>
            ))}
          </ul>
        </Panel>
      )}

      <Panel flush title="Registered agents" right={list.length > 5 && (
        <div className="relative"><Search aria-hidden className="absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-zinc-500" /><input type="search" value={q} onChange={(e) => setQ(e.target.value)} aria-label="Search agents" placeholder="Search" className={cn(ui.input, "h-8 w-40 pl-8 text-[13px] sm:w-56")} /></div>
      )}>
        {agents.loading ? <SkeletonRows /> : agents.error && !agents.data ? <ErrorState message={agents.error} onRetry={agents.reload} /> : list.length === 0 ? (
          <EmptyState title="No agents registered" body="Register an agent to record its owner and purpose."><button type="button" onClick={() => setRegister("")} className={cn(ui.btnPrimary, btnSm)}>Register agent</button></EmptyState>
        ) : shown.length === 0 ? <EmptyState title={`No agents match “${q.trim()}”`} /> : (
          <ul className={cn("divide-y", ui.divide)}>
            {shown.map((a) => {
              const seen = byName.get(a.name);
              return (
                <li key={a.id} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-5 gap-y-3 px-4 py-3.5 sm:px-5 md:grid-cols-[minmax(0,1fr)_180px_110px_72px_32px]">
                  <div className="min-w-0">
                    <p className="flex flex-wrap items-baseline gap-x-2.5"><span className="truncate font-mono text-[13.5px] font-medium text-zinc-950 dark:text-white">{a.name}</span><span className="text-[12px] text-zinc-500">{TYPES[a.agentType] ?? a.agentType}</span></p>
                    <p className="mt-0.5 truncate text-[12.5px] text-zinc-600 dark:text-zinc-400">{[a.description, a.ownerEmail || "No owner"].filter(Boolean).join(" · ")}</p>
                    {a.scopes.length > 0 && <p className="mt-1 truncate font-mono text-[12px] text-zinc-500" title={a.scopes.join(", ")}>{a.scopes.join(", ")}</p>}
                  </div>
                  <div className="order-last col-span-2 md:order-none md:col-span-1">{activity.error && !activity.data ? <span className="text-[12.5px] text-zinc-500">Calls unavailable</span> : <CallStats actor={seen} />}</div>
                  <span className="hidden items-center gap-2 text-[13px] text-zinc-700 md:flex dark:text-zinc-300"><span aria-hidden className="h-2 w-2 rounded-full" style={{ background: STATUS[a.status].color }} />{STATUS[a.status].label}</span>
                  <TimeAgo at={seen?.lastSeen} className="hidden text-[12px] text-zinc-500 md:block" />
                  {a.status === "revoked" ? <span className="text-[12px] text-zinc-500 md:invisible">Revoked</span> : (
                    <DropdownMenu.Root>
                      <DropdownMenu.Trigger aria-label={`Actions for ${a.name}`} className={iconBtn}><MoreHorizontal className="h-4 w-4" /></DropdownMenu.Trigger>
                      <DropdownMenu.Portal><DropdownMenu.Content align="end" sideOffset={4} className="z-[6000] w-44 rounded-xl border border-zinc-200 bg-white p-1.5 shadow-xl dark:border-white/[0.1] dark:bg-[#111218]">
                        <DropdownMenu.Item asChild><Link href={`/audit?actor=${encodeURIComponent(a.name)}`} className={item}>View calls</Link></DropdownMenu.Item>
                        {a.status === "active"
                          ? <DropdownMenu.Item onSelect={() => setConfirm({ agent: a, action: "suspend" })} className={item}>Suspend</DropdownMenu.Item>
                          : <DropdownMenu.Item onSelect={() => reactivate(a)} className={item}>Reactivate</DropdownMenu.Item>}
                        <DropdownMenu.Item onSelect={() => setConfirm({ agent: a, action: "revoke" })} className={cn(item, "text-red-600 dark:text-red-400")}>Revoke</DropdownMenu.Item>
                      </DropdownMenu.Content></DropdownMenu.Portal>
                    </DropdownMenu.Root>
                  )}
                </li>
              );
            })}
          </ul>
        )}
      </Panel>

      <p className="mt-4 max-w-[76ch] text-[13px] leading-relaxed text-zinc-500">Status is a record for your team. It doesn&apos;t block calls. To cut an agent off, <Link href="/api-key" className="underline underline-offset-4 hover:text-zinc-950 dark:hover:text-white">revoke the API key</Link> it uses.</p>

      <RegisterDialog name={register} onClose={() => setRegister(null)} onCreated={(agent) => { agents.setData((d) => ({ agents: [agent, ...d.agents] })); setRegister(null); toast(`${agent.name} registered`); }} />
      <ConfirmDialog
        open={!!confirm}
        onClose={() => setConfirm(null)}
        onConfirm={act}
        danger={confirm?.action === "revoke"}
        title={confirm ? `${confirm.action === "revoke" ? "Revoke" : "Suspend"} ${confirm.agent.name}?` : ""}
        confirm={confirm?.action === "revoke" ? "Revoke agent" : "Suspend agent"}
        body={confirm?.action === "revoke" ? "This marks the agent as revoked for good. Its calls keep working until you revoke the API key it uses." : "This marks the agent as suspended. Its calls keep working until you revoke the API key it uses. You can reactivate it later."}
      />
    </Page>
  );
}

export default function AgentsPage() {
  return <Suspense><AgentsView /></Suspense>;
}
