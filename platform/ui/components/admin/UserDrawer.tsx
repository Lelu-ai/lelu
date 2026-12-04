"use client";

import { useEffect, useState } from "react";
import { DecisionPill } from "@/components/home/DecisionConsole";
import { MixBar, fmt } from "@/components/admin/charts";

interface Detail {
  user: {
    id: string;
    name: string;
    email: string;
    emailVerified: boolean;
    plan: string;
    createdAt: string | null;
    lastLoginAt: string | null;
    signInMethods: string[];
  };
  keys: { name: string; prefix: string; createdAt: string | null; lastUsedAt: string | null; revoked: boolean }[];
  agents: number;
  policies: number;
  decisions: {
    total: number;
    allowed: number;
    denied: number;
    humanReview: number;
    compute: number;
    firstCallAt: string | null;
    lastCallAt: string | null;
  };
  events: {
    traceId: string;
    actor: string;
    action: string;
    decision: string;
    reason: string;
    confidence: number;
    latencyMs: number;
    createdAt: string;
  }[];
}

export function timeAgo(iso: string | null | undefined) {
  if (!iso) return "never";
  const diff = Date.now() - new Date(iso).getTime();
  const mins = Math.floor(diff / 60000);
  if (mins < 1) return "just now";
  if (mins < 60) return `${mins}m ago`;
  const hrs = Math.floor(mins / 60);
  if (hrs < 24) return `${hrs}h ago`;
  const days = Math.floor(hrs / 24);
  if (days < 60) return `${days}d ago`;
  return new Date(iso).toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" });
}

/* The engine stores "allowed"/"denied"; the pill uses the API's decision names. */
export function toPill(decision: string) {
  if (decision === "allowed") return "allow" as const;
  if (decision === "denied") return "deny" as const;
  if (decision === "compute") return "compute" as const;
  return "human_review" as const;
}

export function UserDrawer({ userId, onClose }: { userId: string | null; onClose: () => void }) {
  const [detail, setDetail] = useState<Detail | null>(null);
  const [error, setError] = useState("");
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    if (!userId) return;
    setDetail(null);
    setError("");
    fetch(`/api/admin/users/${encodeURIComponent(userId)}`, { cache: "no-store" })
      .then(async (r) => {
        const body = await r.json().catch(() => null);
        if (!r.ok) throw new Error(body?.error ?? `HTTP ${r.status}`);
        setDetail(body);
      })
      .catch((e) => setError(e instanceof Error ? e.message : String(e)));
  }, [userId]);

  useEffect(() => {
    if (!userId) return;
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [userId, onClose]);

  if (!userId) return null;
  const u = detail?.user;
  const d = detail?.decisions;

  return (
    <div className="fixed inset-0 z-[6000]" role="dialog" aria-modal="true" aria-label="User details">
      <button aria-label="Close" onClick={onClose} className="absolute inset-0 h-full w-full cursor-default bg-black/50 backdrop-blur-[2px]" />
      <aside className="absolute inset-y-0 right-0 flex w-full max-w-[520px] flex-col border-l border-zinc-200 bg-[#FAFAFA] shadow-2xl dark:border-white/[0.08] dark:bg-[#0E0F14]">
        <div className="flex items-center justify-between border-b border-zinc-200 px-6 py-4 dark:border-white/[0.06]">
          <p className="font-mono text-[12px] uppercase tracking-[0.14em] text-zinc-500">Account</p>
          <button onClick={onClose} className="rounded-md p-1.5 text-zinc-500 hover:bg-zinc-100 hover:text-zinc-950 dark:hover:bg-white/[0.06] dark:hover:text-white" aria-label="Close">
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2"><line x1="18" y1="6" x2="6" y2="18" /><line x1="6" y1="6" x2="18" y2="18" /></svg>
          </button>
        </div>

        <div className="flex-1 overflow-y-auto px-6 py-6">
          {error && <p className="rounded-lg border border-red-500/30 bg-red-500/10 px-3 py-2 text-[13px] text-red-600 dark:text-red-400">{error}</p>}
          {!detail && !error && (
            <div className="space-y-3">
              {[0, 1, 2, 3].map((i) => <div key={i} className="h-16 animate-pulse rounded-xl bg-zinc-200/70 dark:bg-white/[0.04]" />)}
            </div>
          )}

          {u && d && detail && (
            <>
              <div className="flex items-start gap-4">
                <div className="flex h-12 w-12 shrink-0 items-center justify-center rounded-full bg-zinc-950 text-[15px] font-semibold text-white dark:bg-white dark:text-zinc-950">
                  {(u.name || u.email).slice(0, 1).toUpperCase()}
                </div>
                <div className="min-w-0">
                  <h2 className="truncate text-[20px] font-semibold tracking-tight">{u.name || "—"}</h2>
                  <p className="truncate text-[14px] text-zinc-500">{u.email}</p>
                  <div className="mt-2 flex flex-wrap gap-1.5">
                    <span className="rounded-full border border-zinc-200 px-2 py-0.5 text-[12px] capitalize text-zinc-600 dark:border-white/[0.1] dark:text-zinc-400">{u.plan}</span>
                    <span className={`rounded-full px-2 py-0.5 text-[12px] ${u.emailVerified ? "bg-[#30A46C]/10 text-[#30A46C]" : "bg-[#F5A623]/10 text-[#C98A12] dark:text-[#F5A623]"}`}>
                      {u.emailVerified ? "Verified" : "Unverified"}
                    </span>
                    {u.signInMethods.map((m) => (
                      <span key={m} className="rounded-full border border-zinc-200 px-2 py-0.5 text-[12px] capitalize text-zinc-600 dark:border-white/[0.1] dark:text-zinc-400">{m}</span>
                    ))}
                  </div>
                </div>
              </div>

              <div className="mt-5 flex gap-2">
                <button
                  onClick={() => navigator.clipboard.writeText(u.email).then(() => { setCopied(true); setTimeout(() => setCopied(false), 1500); })}
                  className="inline-flex h-9 items-center rounded-lg border border-zinc-300 px-3 text-[13px] font-medium hover:bg-zinc-100 dark:border-white/[0.14] dark:hover:bg-white/[0.06]"
                >
                  {copied ? "Copied" : "Copy email"}
                </button>
                <a href={`mailto:${u.email}`} className="inline-flex h-9 items-center rounded-lg bg-zinc-950 px-3 text-[13px] font-medium text-white hover:bg-zinc-800 dark:bg-white dark:text-zinc-950 dark:hover:bg-zinc-200">
                  Email user
                </a>
              </div>

              <dl className="mt-6 grid grid-cols-2 gap-px overflow-hidden rounded-xl border border-zinc-200 bg-zinc-200 text-[13px] dark:border-white/[0.06] dark:bg-white/[0.06]">
                {[
                  ["Joined", timeAgo(u.createdAt)],
                  ["Last login", timeAgo(u.lastLoginAt)],
                  ["First live call", timeAgo(d.firstCallAt)],
                  ["Last live call", timeAgo(d.lastCallAt)],
                  ["Agents", fmt(detail.agents)],
                  ["Policies", fmt(detail.policies)],
                ].map(([k, v]) => (
                  <div key={k} className="bg-white px-4 py-3 dark:bg-[#0E0F14]">
                    <dt className="text-zinc-500">{k}</dt>
                    <dd className="mt-0.5 font-medium text-zinc-950 dark:text-white">{v}</dd>
                  </div>
                ))}
              </dl>

              <section className="mt-8">
                <div className="mb-3 flex items-baseline justify-between">
                  <h3 className="text-[14px] font-semibold">Decisions</h3>
                  <span className="font-mono text-[13px] tabular-nums text-zinc-500">{fmt(d.total)} live</span>
                </div>
                <MixBar allowed={d.allowed} denied={d.denied} review={d.humanReview} compute={d.compute} />
                <div className="mt-3 grid grid-cols-4 gap-2 text-[12px]">
                  {([["allow", d.allowed], ["deny", d.denied], ["human_review", d.humanReview], ["compute", d.compute]] as const).map(([k, v]) => (
                    <div key={k}>
                      <DecisionPill decision={k} size="sm" />
                      <p className="mt-1 pl-1 font-mono tabular-nums text-zinc-950 dark:text-white">{fmt(v)}</p>
                    </div>
                  ))}
                </div>
              </section>

              <section className="mt-8">
                <h3 className="mb-3 text-[14px] font-semibold">API keys · {detail.keys.length}</h3>
                {detail.keys.length === 0 ? (
                  <p className="text-[13px] text-zinc-500">No keys created yet.</p>
                ) : (
                  <ul className="divide-y divide-zinc-200 rounded-xl border border-zinc-200 dark:divide-white/[0.06] dark:border-white/[0.06]">
                    {detail.keys.map((k) => (
                      <li key={`${k.prefix}-${k.createdAt}`} className="flex items-center justify-between gap-3 px-4 py-2.5 text-[13px]">
                        <div className="min-w-0">
                          <p className={`truncate ${k.revoked ? "text-zinc-500 line-through" : "text-zinc-950 dark:text-white"}`}>{k.name}</p>
                          <p className="font-mono text-[12px] text-zinc-500">{k.prefix}…</p>
                        </div>
                        <span className="shrink-0 text-[12px] text-zinc-500">{k.revoked ? "revoked" : `used ${timeAgo(k.lastUsedAt)}`}</span>
                      </li>
                    ))}
                  </ul>
                )}
              </section>

              <section className="mt-8">
                <h3 className="mb-3 text-[14px] font-semibold">Recent calls</h3>
                {detail.events.length === 0 ? (
                  <p className="text-[13px] text-zinc-500">No live calls yet.</p>
                ) : (
                  <ul className="space-y-2">
                    {detail.events.map((e, i) => (
                      <li key={`${e.traceId}-${i}`} className="rounded-xl border border-zinc-200 px-4 py-3 dark:border-white/[0.06]">
                        <div className="flex items-center justify-between gap-3">
                          <span className="truncate font-mono text-[13px] text-zinc-950 dark:text-white">{e.action}</span>
                          <DecisionPill decision={toPill(e.decision)} size="sm" />
                        </div>
                        <p className="mt-1 truncate font-mono text-[12px] text-zinc-500">
                          {e.actor} · conf {e.confidence.toFixed(2)} · {e.latencyMs}ms · {timeAgo(e.createdAt)}
                        </p>
                        {e.reason && <p className="mt-1 text-[12.5px] text-zinc-600 dark:text-zinc-400">{e.reason}</p>}
                      </li>
                    ))}
                  </ul>
                )}
              </section>
            </>
          )}
        </div>
      </aside>
    </div>
  );
}
