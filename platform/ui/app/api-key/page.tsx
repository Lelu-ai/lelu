"use client";

import { Suspense, useEffect, useState, type FormEvent } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import Link from "next/link";
import { AlertTriangle, ChevronDown, Plus } from "lucide-react";
import { fmt } from "@/components/app/charts";
import { api, btnSm, ConfirmDialog, CopyButton, EmptyState, ErrorState, errorMessage, Field, FormError, Modal, Page, PageHeader, Panel, SkeletonRows, TimeAgo, useApi, useToast } from "@/components/app/kit";
import type { ActivityResponse } from "@/lib/activity";
import type { ApiKey } from "@/lib/apikeys";
import { DECISION_COLOR, ui } from "@/lib/ui";
import { cn } from "@/lib/utils";

const date = (iso: string) => new Date(iso).toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric" });
const EXPIRY = [{ value: "30", label: "30 days" }, { value: "90", label: "90 days" }, { value: "365", label: "1 year" }, { value: "", label: "Never" }];

function CreateDialog({ open, onClose, onCreated }: { open: boolean; onClose: () => void; onCreated: (k: ApiKey, full: string) => void }) {
  const [name, setName] = useState("");
  const [days, setDays] = useState("90");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => { if (open) { setName(""); setDays("90"); setError(""); } }, [open]);
  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!name.trim()) return setError("Give the key a name.");
    setBusy(true);
    setError("");
    try {
      const d = await api<{ key: ApiKey; fullKey: string }>("/api/dashboard/keys", { method: "POST", body: { name: name.trim(), ...(days ? { expiresInDays: Number(days) } : {}) } });
      onCreated(d.key, d.fullKey);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal open={open} onClose={onClose} title="Create an API key" size="sm"
      footer={<><button type="button" onClick={onClose} className={ui.btnSecondary}>Cancel</button><button type="submit" form="create-key" disabled={busy} className={ui.btnPrimary}>{busy ? "Creating…" : "Create key"}</button></>}>
      <form id="create-key" onSubmit={submit} className="space-y-4">
        {error && <FormError>{error}</FormError>}
        <Field label="Name" hint="One key per agent or environment makes it easy to cut off just one.">{(p) => <input {...p} value={name} onChange={(e) => setName(e.target.value)} maxLength={64} autoFocus placeholder="billing-agent, production" className={ui.input} />}</Field>
        <Field label="Expires after" hint={days ? "Calls with the key are refused once it expires." : "A leaked key that never expires works until someone revokes it."}>{(p) => <select {...p} value={days} onChange={(e) => setDays(e.target.value)} className={cn(ui.input, "dark:bg-[#0E0F14]")}>{EXPIRY.map((o) => <option key={o.value} value={o.value}>{o.label}</option>)}</select>}</Field>
      </form>
    </Modal>
  );
}

function expiryState(k: ApiKey): { text: string; color?: string } {
  if (!k.expiresAt) return { text: "Never expires" };
  const left = new Date(k.expiresAt).getTime() - Date.now();
  if (left <= 0) return { text: `Expired ${date(k.expiresAt)}`, color: DECISION_COLOR.deny };
  if (left < 7 * 86_400_000) return { text: `Expires in ${Math.ceil(left / 86_400_000)}d`, color: DECISION_COLOR.human_review };
  return { text: `Expires ${date(k.expiresAt)}` };
}

function KeysView() {
  const params = useSearchParams();
  const router = useRouter();
  const toast = useToast();
  const keys = useApi<{ keys: ApiKey[] }>("/api/dashboard/keys");
  const activity = useApi<ActivityResponse>("/api/dashboard/activity?range=30d");
  const [create, setCreate] = useState(false);
  const [reveal, setReveal] = useState<{ name: string; full: string } | null>(null);
  const [revoke, setRevoke] = useState<ApiKey | null>(null);
  useEffect(() => {
    if (params.get("new")) { setCreate(true); router.replace("/api-key", { scroll: false }); }
  }, [params, router]);

  const all = keys.data?.keys ?? [];
  const active = all.filter((k) => !k.revoked);
  const revoked = all.filter((k) => k.revoked);
  const usage = new Map(activity.data?.keys.map((k) => [k.id, k.total]));

  return (
    <Page>
      <PageHeader title="API keys" sub="Your agents sign in with these. Lelu stores only a hash, so a key can be seen once, when you create it.">
        <button type="button" onClick={() => setCreate(true)} className={cn(ui.btnPrimary, btnSm)}><Plus className="h-3.5 w-3.5" /> New API key</button>
      </PageHeader>

      <Panel flush title="Active keys">
        {keys.loading ? <SkeletonRows rows={3} /> : keys.error && !keys.data ? <ErrorState message={keys.error} onRetry={keys.reload} /> : active.length === 0 ? (
          <EmptyState title="No active keys" body="Create one so your agents can call Lelu."><button type="button" onClick={() => setCreate(true)} className={cn(ui.btnPrimary, btnSm)}>Create an API key</button></EmptyState>
        ) : (
          <ul className={cn("divide-y", ui.divide)}>
            {active.map((k) => {
              const exp = expiryState(k);
              return (
                <li key={k.id} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-5 gap-y-1.5 px-4 py-3.5 sm:px-5 md:grid-cols-[minmax(0,1fr)_120px_120px_140px_auto]">
                  <div className="min-w-0"><p className="truncate text-[14px] font-medium text-zinc-950 dark:text-white">{k.name}</p><p className="mt-0.5 truncate font-mono text-[12.5px] text-zinc-500">lelu_sk_{k.keyPrefix}_••••</p></div>
                  <Link href={`/audit?key=${k.id}`} className="hidden text-[13px] tabular-nums text-zinc-600 underline-offset-4 hover:underline md:block dark:text-zinc-400" title="Calls in the last 30 days">{activity.data ? `${fmt(usage.get(k.id) ?? 0)} calls` : ""}</Link>
                  <span className="hidden text-[13px] text-zinc-600 md:block dark:text-zinc-400">{k.lastUsedAt ? <>Used <TimeAgo at={k.lastUsedAt} /></> : "Never used"}</span>
                  <span className="order-last col-span-2 flex items-center gap-2 text-[13px] text-zinc-600 md:order-none md:col-span-1 dark:text-zinc-400">{exp.color && <span aria-hidden className="h-2 w-2 rounded-full" style={{ background: exp.color }} />}{exp.text}</span>
                  <button type="button" onClick={() => setRevoke(k)} className="rounded-md px-2.5 py-1.5 text-[13px] text-zinc-600 transition-colors hover:bg-red-500/10 hover:text-red-600 dark:text-zinc-400 dark:hover:text-red-400" aria-label={`Revoke ${k.name}`}>Revoke</button>
                </li>
              );
            })}
          </ul>
        )}
      </Panel>

      {revoked.length > 0 && (
        <details className="group mt-4">
          <summary className="flex w-fit cursor-pointer list-none items-center gap-1.5 text-[13px] text-zinc-600 hover:text-zinc-950 dark:text-zinc-400 dark:hover:text-white"><ChevronDown className="h-3.5 w-3.5 transition-transform group-open:rotate-180" /> {revoked.length} revoked</summary>
          <ul className="mt-2 space-y-1.5 pl-5 text-[13px] text-zinc-500">{revoked.map((k) => <li key={k.id}><span className="text-zinc-700 dark:text-zinc-300">{k.name}</span> <span className="font-mono text-[12px]">lelu_sk_{k.keyPrefix}</span>{k.revokedAt && `, revoked ${date(k.revokedAt)}`}</li>)}</ul>
        </details>
      )}

      <CreateDialog open={create} onClose={() => setCreate(false)} onCreated={(key, full) => { keys.setData((d) => ({ keys: [key, ...d.keys] })); setCreate(false); setReveal({ name: key.name, full }); }} />
      <Modal open={!!reveal} onClose={() => setReveal(null)} dismissable={false} title="Copy your key" description={reveal ? `This is the only time you'll see the key for ${reveal.name}.` : ""}
        footer={<><Link href="/connect" className={ui.btnSecondary}>How to use it</Link><button type="button" onClick={() => setReveal(null)} className={ui.btnPrimary}>I&apos;ve saved it</button></>}>
        {reveal && <>
          <div className={cn(ui.inset, "flex items-start gap-2 p-3")}><code className="min-w-0 flex-1 select-all break-all font-mono text-[13px] leading-relaxed text-zinc-950 dark:text-white">{reveal.full}</code><CopyButton text={reveal.full} label="Copy key" /></div>
          <p className="mt-3 flex gap-2 text-[13px] text-zinc-600 dark:text-zinc-400"><AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" style={{ color: DECISION_COLOR.human_review }} /> Keep it in a secret store or environment variable, never in code or a prompt.</p>
        </>}
      </Modal>
      <ConfirmDialog open={!!revoke} onClose={() => setRevoke(null)} title={`Revoke ${revoke?.name ?? "key"}?`} confirm="Revoke key" body="Every agent using this key stops working right away. This can't be undone."
        onConfirm={async () => {
          if (!revoke) return;
          await api(`/api/dashboard/keys/${revoke.id}`, { method: "DELETE" });
          keys.setData((d) => ({ keys: d.keys.map((k) => (k.id === revoke.id ? { ...k, revoked: true, revokedAt: new Date().toISOString() } : k)) }));
          toast(`${revoke.name} revoked`);
        }} />
    </Page>
  );
}

export default function ApiKeyPage() {
  return <Suspense><KeysView /></Suspense>;
}
