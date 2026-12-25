"use client";

import Link from "next/link";
import { useContext, useState } from "react";
import { AlertTriangle, Check, Clock, Plus, RefreshCw, X } from "lucide-react";
import { Badge } from "@/components/Badge";
import {
  api, btnSm, cardCls, CodeBlock, ConfirmDialog, EmptyState, ErrorState, errorMessage, Field, FormError,
  Modal, Page, PageHeader, Panel, SkeletonRows, TimeAgo, useApi, useToast,
} from "@/components/app/kit";
import { ReviewQueueContext } from "@/components/app/review-queue";
import type { ReviewItem } from "@/lib/review-queue";
import { DECISION_COLOR, ui } from "@/lib/ui";
import { cn } from "@/lib/utils";
import { hasHiddenChars, visibleText } from "@/lib/visible-text";

// Review queue: calls the engine held for a person, why each was held, and
// approve or deny. On the hosted cloud every account sees and decides its own
// reviews (#427, lib/hosted-review-queue.ts), and creates reviewer keys for
// the SDKs here. On a self-hosted dashboard it is served to admins when
// LELU_DASHBOARD_REVIEW_QUEUE is on (#381, lib/review-queue.ts). Everything an
// agent controls is shown through visibleText: React escapes markup, and
// visibleText writes out characters a reader would not see.

const ARGS_PREVIEW_CHARS = 600;
const codeCls = "font-mono text-[12.5px]";
const preCls =
  "mt-1.5 max-h-96 overflow-auto whitespace-pre-wrap break-all rounded-lg border border-zinc-200 bg-zinc-50 p-3 font-mono text-[12.5px] leading-relaxed text-zinc-800 dark:border-white/[0.08] dark:bg-black/30 dark:text-zinc-300";
const labelCls = "text-[12.5px] font-medium text-zinc-600 dark:text-zinc-400";

function until(ts: string): string {
  const s = Math.floor((new Date(ts).getTime() - Date.now()) / 1000);
  if (s <= 0) return "now";
  if (s < 3600) return `in ${Math.ceil(s / 60)}m`;
  if (s < 86400) return `in ${Math.floor(s / 3600)}h`;
  return `in ${Math.floor(s / 86400)}d`;
}

/** Agent-controlled text: hidden characters written out, never markup. */
function Untrusted({ text, className }: { text: string; className?: string }) {
  return <span className={className}>{visibleText(text)}</span>;
}

function itemHasHiddenChars(item: ReviewItem): boolean {
  const parts = [item.actor, item.action, item.reason, item.acting_for ?? "", item.scope ?? ""];
  if (item.args) parts.push(JSON.stringify(item.args));
  if (item.resource) parts.push(JSON.stringify(item.resource));
  return parts.some(hasHiddenChars);
}

function Why({ item }: { item: ReviewItem }) {
  const why = item.why;
  if (!why) return <p className="mt-1.5 text-[13.5px] leading-relaxed text-zinc-800 dark:text-zinc-200"><Untrusted text={item.reason} /></p>;
  const facts = [
    why.confidence_missing
      ? "No confidence sent"
      : `Confidence ${(why.confidence * 100).toFixed(0)}%, ${why.provider_signal_present ? "from a provider signal" : why.confidence_source === "consistency" ? "from consistency (lower assurance)" : "reported by the agent itself"}`,
    why.risk_score ? `Risk ${why.risk_score.toFixed(2)}` : "",
    why.recent_denials ? `${why.recent_denials} recent denial${why.recent_denials === 1 ? "" : "s"}` : "",
  ].filter(Boolean);
  return (
    <>
      <ul className="mt-1.5 space-y-1.5">
        {why.checks.map((c, i) => (
          <li key={`${c.check}-${i}`} className="grid gap-x-4 text-[13.5px] leading-relaxed sm:grid-cols-[180px_1fr]">
            <span className="font-mono text-[12.5px] leading-[1.7] text-zinc-500">{c.check} {c.outcome}</span>
            <Untrusted text={c.reason} className="min-w-0 break-words text-zinc-800 dark:text-zinc-200" />
          </li>
        ))}
      </ul>
      <p className="mt-2 text-[12.5px] text-zinc-500">{facts.join(". ")}.</p>
    </>
  );
}

function Args({ item }: { item: ReviewItem }) {
  if (!item.args) return null;
  // args_exact is shown as sent: parsing it would round the number it is there for.
  const json = visibleText(item.args_exact ?? JSON.stringify(item.args, null, 2));
  return (
    <div>
      <p className={labelCls}>
        Arguments
        {item.args_truncated && ". This is a preview of a larger payload; the approval covers all of it"}
        {item.args_redacted && ". Some values are redacted"}
      </p>
      {json.length > ARGS_PREVIEW_CHARS ? (
        <details>
          <summary className="mt-1 w-fit cursor-pointer rounded text-[13px] text-zinc-600 dark:text-zinc-400">Show all {json.length.toLocaleString()} characters</summary>
          <pre tabIndex={0} className={preCls}>{json}</pre>
        </details>
      ) : (
        <pre tabIndex={0} className={preCls}>{json}</pre>
      )}
    </div>
  );
}

type Mode = "hosted" | "self-hosted";
interface Decision {
  reviewId: string;
  decision: "approved" | "denied" | "approval_vote";
  via: "dashboard" | "reviewer_key";
  reviewerLabel: string;
  note: string;
  createdAt: string;
}
interface ReviewerKey {
  id: string;
  name: string;
  keyPrefix: string;
  createdAt: string;
  lastUsedAt: string | null;
  revoked: boolean;
}
interface ReviewsResponse {
  items: ReviewItem[];
  total: number;
  canResolve: boolean;
  mode: Mode;
  decisions?: Decision[];
}

function ReviewCard({ item, mode, canResolve, onResolved }: { item: ReviewItem; mode: Mode; canResolve: boolean; onResolved: () => void }) {
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState<"" | "approve" | "deny">("");
  const [noteError, setNoteError] = useState("");
  const [error, setError] = useState("");
  const toast = useToast();
  const approvals = item.approvals?.length ?? 0;
  const required = item.approvals_required && item.approvals_required > 1 ? item.approvals_required : 0;

  async function resolve(decision: "approve" | "deny") {
    if (decision === "deny" && !note.trim()) {
      setNoteError("Say why you are denying it.");
      document.getElementById(`note-${item.id}`)?.focus();
      return;
    }
    setBusy(decision);
    setError("");
    try {
      await api(`/api/reviews/${encodeURIComponent(item.id)}`, { method: "POST", body: { decision, note } });
      const name = visibleText(item.action);
      toast(decision === "deny" ? `${name} denied` : required > approvals + 1 ? `Approval recorded. ${name} needs ${required - approvals - 1} more` : `${name} approved`);
      onResolved();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy("");
    }
  }

  return (
    <article className={cn(cardCls, "overflow-hidden")} aria-label={`Held call: ${visibleText(item.action)}`}>
      <header className="flex flex-wrap items-start justify-between gap-3 px-5 pt-4">
        <div className="min-w-0">
          <h2 className="break-all font-mono text-[15px] font-medium text-zinc-950 dark:text-white"><Untrusted text={item.action} /></h2>
          <p className="mt-0.5 text-[13px] text-zinc-600 dark:text-zinc-400">
            {/* The cloud calls the engine as itself, for the account: on the hosted queue both names are the same on every item. */}
            {mode === "hosted" ? "Held " : <><Untrusted text={item.actor} />{item.acting_for && <> for <Untrusted text={item.acting_for} /></>}, held </>}<TimeAgo at={item.enqueued_at} />
            {mode === "self-hosted" && item.tenant_id && <>, tenant <Untrusted text={item.tenant_id} /></>}
            {required > 0 && `, ${approvals} of ${required} approvals`}
          </p>
        </div>
        {item.due_at && (
          <span className="inline-flex items-center gap-1.5 text-[12.5px] text-zinc-600 dark:text-zinc-400" style={item.sla_breached ? { color: DECISION_COLOR.deny } : undefined}>
            <Clock aria-hidden className="h-3.5 w-3.5" />{item.sla_breached ? <>Overdue, was due <TimeAgo at={item.due_at} /></> : `Due ${until(item.due_at)}`}
          </span>
        )}
      </header>

      <div className="space-y-4 px-5 py-4">
        {itemHasHiddenChars(item) && (
          <p role="alert" className="flex items-start gap-2 rounded-lg bg-amber-50 px-3 py-2 text-[13px] text-amber-900 dark:bg-amber-500/10 dark:text-amber-200">
            <AlertTriangle aria-hidden className="mt-0.5 h-4 w-4 shrink-0" />
            This call contains characters you would not normally see, shown as [U+XXXX]. Read it carefully.
          </p>
        )}
        <div><p className={labelCls}>Why it was held</p><Why item={item} /></div>
        {item.scope && <p className={labelCls}>Scope <Untrusted text={item.scope} className={cn(codeCls, "text-zinc-800 dark:text-zinc-200")} /></p>}
        {item.resource && Object.keys(item.resource).length > 0 && (
          <div><p className={labelCls}>Resource</p><pre tabIndex={0} className={preCls}>{visibleText(JSON.stringify(item.resource, null, 2))}</pre></div>
        )}
        <Args item={item} />
      </div>

      <footer className="border-t border-zinc-200 bg-zinc-50 px-5 py-4 dark:border-white/[0.06] dark:bg-white/[0.02]">
        {canResolve ? (
          <div className="flex flex-col gap-3 sm:flex-row sm:items-start">
            <div className="flex-1">
              <input
                id={`note-${item.id}`}
                aria-label="Note, required to deny"
                aria-invalid={!!noteError}
                className={cn(ui.input, "h-9 text-[13.5px]")}
                value={note}
                maxLength={1000}
                onChange={(e) => { setNote(e.target.value); setNoteError(""); }}
                placeholder="Note (required to deny)"
              />
              {noteError && <p role="alert" className="mt-1.5 text-[12.5px] text-red-600 dark:text-red-400">{noteError}</p>}
            </div>
            <div className="flex gap-2">
              <button type="button" className={cn(ui.btnSecondary, "h-9 text-[13.5px]")} disabled={busy !== ""} onClick={() => resolve("deny")}><X aria-hidden className="h-4 w-4" />{busy === "deny" ? "Denying…" : "Deny"}</button>
              <button type="button" className={cn(ui.btnPrimary, "h-9 text-[13.5px]")} disabled={busy !== ""} onClick={() => resolve("approve")}><Check aria-hidden className="h-4 w-4" />{busy === "approve" ? "Approving…" : "Approve once"}</button>
            </div>
          </div>
        ) : (
          <p className="text-[13px] leading-relaxed text-zinc-600 dark:text-zinc-400">
            Set <code className={codeCls}>LELU_DASHBOARD_REVIEWER_KEY</code> to approve or deny from here. Until then, resolve it through the API: <code className={cn(codeCls, "break-all")}>POST /v1/queue/{item.id}/approve</code>.
          </p>
        )}
        {error && <div className="mt-3"><FormError>{error}</FormError></div>}
      </footer>
    </article>
  );
}

function RecentDecisions({ decisions }: { decisions: Decision[] }) {
  if (decisions.length === 0) return null;
  return (
    <Panel flush title="Recently decided">
      <ul className={cn("divide-y", ui.divide)}>
        {decisions.map((d, i) => (
          <li key={`${d.reviewId}-${i}`} className="px-5 py-3 text-[13px]">
            <p className="flex flex-wrap items-center gap-x-3 gap-y-1">
              <span className="inline-flex items-center gap-1.5 font-medium text-zinc-950 dark:text-white"><span aria-hidden className="h-2 w-2 rounded-full" style={{ background: d.decision === "denied" ? DECISION_COLOR.deny : DECISION_COLOR.allow }} />{d.decision === "approval_vote" ? "Approval recorded" : d.decision === "denied" ? "Denied" : "Approved"}</span>
              <span className="text-zinc-600 dark:text-zinc-400">by <Untrusted text={d.reviewerLabel} />{d.via === "reviewer_key" && " with a reviewer key"}</span>
              <TimeAgo at={d.createdAt} className="ml-auto text-[12.5px] text-zinc-500" />
            </p>
            {d.note && <p className="mt-1 break-words text-zinc-700 dark:text-zinc-300"><Untrusted text={d.note} /></p>}
            <p className="mt-0.5 break-all font-mono text-[12px] text-zinc-500">{d.reviewId}</p>
          </li>
        ))}
      </ul>
    </Panel>
  );
}

/** Reviewer keys: approve and deny from the SDKs (X-Lelu-Reviewer-Key). Hosted only. */
function ReviewerKeys() {
  const keys = useApi<{ keys: ReviewerKey[] }>("/api/reviewer-keys");
  const toast = useToast();
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [created, setCreated] = useState("");
  const [nameError, setNameError] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [revoking, setRevoking] = useState<ReviewerKey | null>(null);

  const close = () => { setOpen(false); setName(""); setCreated(""); setNameError(""); setError(""); };
  async function create(e: React.FormEvent) {
    e.preventDefault();
    if (!name.trim()) return setNameError("Name the person or tool that will use it.");
    setBusy(true);
    setError("");
    try {
      setCreated((await api<{ fullKey: string }>("/api/reviewer-keys", { method: "POST", body: { name } })).fullKey);
      keys.reload();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }

  const active = keys.data?.keys.filter((k) => !k.revoked) ?? [];
  return (
    <div id="reviewer-keys" className="scroll-mt-20">
      <Panel flush title="Reviewer keys" sub="For people who approve from code or chat. An agent's API key can't decide a review, so an agent can't approve its own call." right={<button type="button" onClick={() => setOpen(true)} className={cn(ui.btnSecondary, btnSm)}><Plus aria-hidden className="h-3.5 w-3.5" /> New reviewer key</button>}>
        {keys.error && !keys.data ? <ErrorState message={keys.error} onRetry={keys.reload} /> : keys.loading ? <SkeletonRows rows={2} /> : active.length === 0 ? (
          <p className="px-5 py-6 text-[13px] text-zinc-600 dark:text-zinc-400">No reviewer keys. You can decide everything on this page without one.</p>
        ) : (
          <ul className={cn("divide-y", ui.divide)}>
            {active.map((k) => (
              <li key={k.id} className="flex items-center gap-4 px-5 py-3 text-[13px]">
                <div className="min-w-0 flex-1">
                  <p className="truncate font-medium text-zinc-950 dark:text-white"><Untrusted text={k.name} /></p>
                  <p className="truncate font-mono text-[12px] text-zinc-500">lelu_rk_{k.keyPrefix}_••••</p>
                </div>
                <span className="text-zinc-500">{k.lastUsedAt ? <>Used <TimeAgo at={k.lastUsedAt} /></> : "Never used"}</span>
                <button type="button" className={cn(ui.btnGhost, btnSm)} onClick={() => setRevoking(k)} aria-label={`Revoke ${visibleText(k.name)}`}>Revoke</button>
              </li>
            ))}
          </ul>
        )}
      </Panel>

      <Modal
        open={open}
        onClose={close}
        dismissable={!created}
        title={created ? "Copy the reviewer key now" : "New reviewer key"}
        description={created ? "It won't be shown again. Send it as X-Lelu-Reviewer-Key, or the SDKs' reviewerKey option." : "Every decision made with it is recorded under its name."}
        footer={created
          ? <button type="button" onClick={close} className={cn(ui.btnPrimary, "h-9 text-[13.5px]")}>I&apos;ve saved it</button>
          : <><button type="button" onClick={close} className={cn(ui.btnSecondary, "h-9 text-[13.5px]")}>Cancel</button><button type="submit" form="new-reviewer-key" disabled={busy} className={cn(ui.btnPrimary, "h-9 text-[13.5px]")}>{busy ? "Creating…" : "Create reviewer key"}</button></>}
      >
        {created ? <CodeBlock title={name} code={created} /> : (
          <form id="new-reviewer-key" onSubmit={create} className="space-y-4" noValidate>
            {error && <FormError>{error}</FormError>}
            <Field label="Who will use it" error={nameError}>{(p) => <input {...p} className={ui.input} value={name} maxLength={64} autoFocus onChange={(e) => { setName(e.target.value); setNameError(""); }} placeholder="alice" />}</Field>
          </form>
        )}
      </Modal>
      <ConfirmDialog
        open={!!revoking}
        onClose={() => setRevoking(null)}
        title={`Revoke ${revoking ? visibleText(revoking.name) : "key"}?`}
        body="It stops working right away. Decisions already made with it stay in the log."
        confirm="Revoke reviewer key"
        onConfirm={async () => {
          if (!revoking) return;
          await api(`/api/reviewer-keys/${encodeURIComponent(revoking.id)}`, { method: "DELETE" });
          toast(`${visibleText(revoking.name)} revoked`);
          keys.reload();
        }}
      />
    </div>
  );
}

function Queue() {
  const { data, error, loading, reload } = useApi<ReviewsResponse>("/api/reviews?limit=50", 15_000);
  const queue = useContext(ReviewQueueContext);
  const refresh = () => { reload(); queue.reload(); };
  const overdue = data?.items.filter((i) => i.sla_breached).length ?? 0;
  return (
    <>
      <PageHeader title="Reviews" sub="Calls held until a person decides. An approval covers that exact call, once.">
        <button type="button" className={cn(ui.btnSecondary, btnSm)} onClick={refresh}><RefreshCw aria-hidden className="h-3.5 w-3.5" /> Refresh</button>
      </PageHeader>
      <div className="space-y-4">
        {error && !data ? <Panel><ErrorState message={error} onRetry={refresh} /></Panel> : loading || !data ? <Panel flush><SkeletonRows rows={4} /></Panel> : (
          <>
            {error && <FormError>Couldn&apos;t refresh the queue, so this list may be out of date. {error}</FormError>}
            {data.items.length === 0 ? (
              <Panel><EmptyState title="Nothing is waiting for review" body={<>Calls that come back as <Badge decision="human_review" /> show up here within 15 seconds.</>} /></Panel>
            ) : (
              <>
                <p role="status" className="text-[13px] text-zinc-600 dark:text-zinc-400">{data.total} waiting{overdue ? `, ${overdue} overdue` : ""}{data.total > data.items.length ? `, showing the first ${data.items.length}` : ""}</p>
                {data.items.map((item) => <ReviewCard key={item.id} item={item} mode={data.mode} canResolve={data.canResolve} onResolved={refresh} />)}
              </>
            )}
            {data.mode === "hosted" && <RecentDecisions decisions={data.decisions ?? []} />}
          </>
        )}
        {data?.mode === "hosted" && <ReviewerKeys />}
      </div>
    </>
  );
}

export default function ReviewsPage() {
  const { status } = useContext(ReviewQueueContext);
  return (
    <Page>
      {status === null ? <><PageHeader title="Reviews" /><Panel flush><SkeletonRows rows={4} /></Panel></> : status.enabled ? <Queue /> : (
        <>
          <PageHeader title="Reviews" sub="Calls held until a person decides." />
          <Panel>
            <EmptyState title="The review queue is not turned on here" body={<>Until it is, treat a <code className={codeCls}>human_review</code> answer as not allowed. On a self-hosted dashboard, admins turn it on with <code className={codeCls}>LELU_DASHBOARD_REVIEW_QUEUE=on</code>.</>}>
              <Link href="/docs/approvals" className={cn(ui.btnSecondary, btnSm)}>Read the approvals docs</Link>
            </EmptyState>
          </Panel>
        </>
      )}
    </Page>
  );
}
