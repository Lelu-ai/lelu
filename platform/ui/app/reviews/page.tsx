"use client";

import { useCallback, useEffect, useState } from "react";
import { AlertTriangle, Check, Clock, RefreshCw, X } from "lucide-react";
import { DECISION_COLOR, ui } from "@/lib/ui";
import { hasHiddenChars, visibleText } from "@/lib/visible-text";
import type { ReviewItem } from "@/lib/review-queue";

// Self-hosted review queue (#381): calls the engine held for a person, why
// each was held, and approve or deny. Served only to dashboard admins when
// LELU_DASHBOARD_REVIEW_QUEUE is on (see lib/review-queue.ts). Everything an
// agent controls is shown through visibleText: React escapes markup, and
// visibleText writes out characters a reader would not see.

const ARGS_PREVIEW_CHARS = 600;

function ago(ts: string): string {
  const s = Math.floor((Date.now() - new Date(ts).getTime()) / 1000);
  if (s < 60) return `${Math.max(s, 0)}s ago`;
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  return `${Math.floor(s / 86400)}d ago`;
}

function until(ts: string): string {
  const s = Math.floor((new Date(ts).getTime() - Date.now()) / 1000);
  if (s <= 0) return "now";
  if (s < 3600) return `in ${Math.ceil(s / 60)}m`;
  if (s < 86400) return `in ${Math.floor(s / 3600)}h`;
  return `in ${Math.floor(s / 86400)}d`;
}

/** Agent-controlled text: hidden characters written out, never markup. */
function Untrusted({ text, className = "" }: { text: string; className?: string }) {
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
  if (!why) {
    return (
      <p className="text-[13px] text-zinc-600 dark:text-zinc-400">
        <Untrusted text={item.reason} />
      </p>
    );
  }
  return (
    <div className="space-y-2">
      <ul className="space-y-1.5">
        {why.checks.map((c, i) => (
          <li key={`${c.check}-${i}`} className="flex gap-2 text-[13px]">
            <span className="shrink-0 rounded bg-zinc-100 px-1.5 py-0.5 font-mono text-[11px] text-zinc-700 dark:bg-white/[0.06] dark:text-zinc-300">
              {c.check}
            </span>
            <span className="shrink-0 font-mono text-[11px] leading-5 text-zinc-500">{c.outcome}</span>
            <Untrusted text={c.reason} className="text-zinc-700 dark:text-zinc-300" />
          </li>
        ))}
      </ul>
      <div className="flex flex-wrap gap-x-4 gap-y-1 text-[12px] text-zinc-500">
        {why.confidence_missing ? (
          <span>No confidence sent</span>
        ) : (
          <span>
            Confidence {(why.confidence * 100).toFixed(0)}%{" "}
            {why.provider_signal_present ? (
              <span className="text-emerald-700 dark:text-emerald-300">(provider signal)</span>
            ) : why.confidence_source === "consistency" ? (
              <span className="text-sky-700 dark:text-sky-300">(consistency, lower assurance)</span>
            ) : (
              <span className="text-amber-700 dark:text-amber-300">(self-reported)</span>
            )}
          </span>
        )}
        {why.risk_score ? <span>Risk {why.risk_score.toFixed(2)}</span> : null}
        {why.recent_denials ? <span>{why.recent_denials} recent denials</span> : null}
      </div>
    </div>
  );
}

function Args({ item }: { item: ReviewItem }) {
  if (!item.args) return null;
  // args_exact is shown as sent: parsing it would round the number it is there for.
  const json = visibleText(item.args_exact ?? JSON.stringify(item.args, null, 2));
  const long = json.length > ARGS_PREVIEW_CHARS;
  return (
    <div>
      <p className="mb-1 text-[12px] font-medium text-zinc-500">
        Arguments
        {item.args_truncated && " · preview of a larger payload; the approval covers all of it"}
        {item.args_redacted && " · some values redacted"}
      </p>
      {long ? (
        <details>
          <summary className="cursor-pointer text-[12px] text-zinc-500">
            {json.length.toLocaleString()} characters, show all
          </summary>
          <pre className={`${ui.code} mt-2 max-h-96 overflow-auto whitespace-pre-wrap break-all`}>{json}</pre>
        </details>
      ) : (
        <pre className={`${ui.code} max-h-96 overflow-auto whitespace-pre-wrap break-all`}>{json}</pre>
      )}
    </div>
  );
}

function ReviewCard({ item, canResolve, onResolved }: { item: ReviewItem; canResolve: boolean; onResolved: () => void }) {
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState<"" | "approve" | "deny">("");
  const [error, setError] = useState("");
  const hidden = itemHasHiddenChars(item);
  const approvals = item.approvals?.length ?? 0;
  const required = item.approvals_required && item.approvals_required > 1 ? item.approvals_required : 0;

  async function resolve(decision: "approve" | "deny") {
    setBusy(decision);
    setError("");
    try {
      const res = await fetch(`/api/reviews/${encodeURIComponent(item.id)}`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ decision, note }),
      });
      const body = (await res.json().catch(() => ({}))) as { error?: string };
      if (!res.ok) throw new Error(body.error ?? `Failed (${res.status})`);
      onResolved();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed");
    } finally {
      setBusy("");
    }
  }

  return (
    <article className={`${ui.card} p-5`}>
      <header className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <p className="font-mono text-[14px] text-zinc-950 dark:text-white">
            <Untrusted text={item.actor} /> <span className="text-zinc-400">→</span> <Untrusted text={item.action} />
          </p>
          <p className="mt-0.5 text-[12px] text-zinc-500">
            Held {ago(item.enqueued_at)}
            {item.acting_for ? (
              <>
                {" "}· for <Untrusted text={item.acting_for} />
              </>
            ) : null}
            {item.tenant_id ? (
              <>
                {" "}· tenant <Untrusted text={item.tenant_id} />
              </>
            ) : null}
            {required ? ` · ${approvals} of ${required} approvals` : ""}
          </p>
        </div>
        {item.due_at ? (
          <span
            className="inline-flex items-center gap-1.5 rounded-full px-2.5 py-1 text-[12px]"
            style={{
              color: item.sla_breached ? DECISION_COLOR.deny : undefined,
              background: item.sla_breached ? "rgba(229,72,77,0.08)" : undefined,
            }}
          >
            <Clock className="h-3.5 w-3.5" />
            {item.sla_breached ? `Overdue since ${ago(item.due_at)}` : `Due ${until(item.due_at)}`}
          </span>
        ) : null}
      </header>

      {hidden && (
        <p className="mt-3 flex items-center gap-2 rounded-lg bg-amber-50 px-3 py-2 text-[12px] text-amber-800 dark:bg-amber-500/10 dark:text-amber-200">
          <AlertTriangle className="h-4 w-4 shrink-0" />
          This call contains characters you would not normally see, shown as [U+XXXX]. Read it carefully.
        </p>
      )}

      <section className="mt-4">
        <p className="mb-1.5 text-[12px] font-medium text-zinc-500">Why it was held</p>
        <Why item={item} />
      </section>

      <section className="mt-4 space-y-3">
        {item.scope ? (
          <p className="text-[12px] text-zinc-500">
            Scope <Untrusted text={item.scope} className="font-mono text-zinc-700 dark:text-zinc-300" />
          </p>
        ) : null}
        {item.resource && Object.keys(item.resource).length > 0 ? (
          <pre className={`${ui.code} overflow-auto whitespace-pre-wrap break-all`}>
            {visibleText(JSON.stringify(item.resource, null, 2))}
          </pre>
        ) : null}
        <Args item={item} />
      </section>

      <footer className="mt-4 border-t border-zinc-200 pt-4 dark:border-white/[0.06]">
        {canResolve ? (
          <div className="flex flex-col gap-3 sm:flex-row sm:items-end">
            <label className="flex-1">
              <span className={ui.label}>Note (required to deny)</span>
              <input
                className={ui.input}
                value={note}
                maxLength={1000}
                onChange={(e) => setNote(e.target.value)}
                placeholder="What you checked"
              />
            </label>
            <div className="flex gap-2">
              <button
                type="button"
                className={ui.btnSecondary}
                disabled={busy !== "" || !note.trim()}
                onClick={() => resolve("deny")}
              >
                <X className="h-4 w-4" />
                {busy === "deny" ? "Denying…" : "Deny"}
              </button>
              <button type="button" className={ui.btnPrimary} disabled={busy !== ""} onClick={() => resolve("approve")}>
                <Check className="h-4 w-4" />
                {busy === "approve" ? "Approving…" : "Approve once"}
              </button>
            </div>
          </div>
        ) : (
          <p className="text-[12px] text-zinc-500">
            Set LELU_DASHBOARD_REVIEWER_KEY to approve or deny from here. Until then, resolve it through the API:
            POST /v1/queue/{item.id}/approve.
          </p>
        )}
        {error && <p className="mt-2 text-[12px] text-red-600 dark:text-red-400">{error}</p>}
      </footer>
    </article>
  );
}

export default function ReviewsPage() {
  const [items, setItems] = useState<ReviewItem[]>([]);
  const [total, setTotal] = useState(0);
  const [canResolve, setCanResolve] = useState(false);
  const [state, setState] = useState<"loading" | "ready" | "unavailable" | "error">("loading");
  const [error, setError] = useState("");

  const load = useCallback(async () => {
    try {
      const res = await fetch("/api/reviews?limit=50", { cache: "no-store" });
      if (res.status === 404) {
        setState("unavailable");
        return;
      }
      const body = (await res.json().catch(() => ({}))) as {
        items?: ReviewItem[];
        total?: number;
        canResolve?: boolean;
        error?: string;
      };
      if (!res.ok) throw new Error(body.error ?? `Failed (${res.status})`);
      setItems(body.items ?? []);
      setTotal(body.total ?? 0);
      setCanResolve(Boolean(body.canResolve));
      setState("ready");
    } catch (e) {
      setError(e instanceof Error ? e.message : "Failed");
      setState("error");
    }
  }, []);

  useEffect(() => {
    load();
    const t = setInterval(load, 15_000);
    return () => clearInterval(t);
  }, [load]);

  const overdue = items.filter((i) => i.sla_breached).length;

  return (
    <main className="mx-auto max-w-6xl px-5 py-10">
      <div className="mb-8 flex flex-col justify-between gap-4 sm:flex-row sm:items-end">
        <div>
          <h1 className="text-[28px] font-semibold tracking-tight text-zinc-950 dark:text-white">Reviews</h1>
          <p className="mt-1 text-[14px] text-zinc-600 dark:text-zinc-400">
            Calls your engine held for a person, and why each one was held.
          </p>
        </div>
        {state === "ready" && (
          <button type="button" className={`${ui.btnSecondary} self-start sm:self-auto`} onClick={load}>
            <RefreshCw className="h-4 w-4" />
            Refresh
          </button>
        )}
      </div>

      {state === "loading" && <p className="text-[13px] text-zinc-500">Loading…</p>}

      {state === "unavailable" && (
        <div className={`${ui.card} p-6 text-[14px] text-zinc-600 dark:text-zinc-400`}>
          The review queue is available on self-hosted dashboards, to admins, when{" "}
          <code className="font-mono">LELU_DASHBOARD_REVIEW_QUEUE=on</code>. See the approvals docs.
        </div>
      )}

      {state === "error" && (
        <div className={`${ui.card} p-6 text-[14px] text-red-600 dark:text-red-400`}>{error}</div>
      )}

      {state === "ready" && (
        <>
          <p className="mb-4 text-[13px] text-zinc-500">
            {total} waiting{overdue ? ` · ${overdue} overdue` : ""}
            {total > items.length ? ` · showing the newest ${items.length}` : ""}
          </p>
          {items.length === 0 ? (
            <div className={`${ui.card} px-6 py-14 text-center text-[14px] text-zinc-600 dark:text-zinc-400`}>
              Nothing is waiting for review.
            </div>
          ) : (
            <div className="space-y-4">
              {items.map((item) => (
                <ReviewCard key={item.id} item={item} canResolve={canResolve} onResolved={load} />
              ))}
            </div>
          )}
        </>
      )}
    </main>
  );
}
