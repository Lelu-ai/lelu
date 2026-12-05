"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import Link from "next/link";
import { DecisionPill } from "@/components/home/DecisionConsole";
import {
  DailyBars,
  DecisionDonut,
  Delta,
  Funnel,
  MixBar,
  SERIES,
  StackedDecisionBars,
  compact,
  fmt,
  type DecisionDay,
} from "@/components/admin/charts";
import { UserDrawer, timeAgo, toPill } from "@/components/admin/UserDrawer";
import { ui } from "@/lib/ui";

// Every section can be null: the API loads each one on its own and reports a
// failed section in `errors` instead of failing the whole page.
interface Stats {
  generatedAt: string;
  days: number;
  users: {
    total: number;
    verified: number;
    unverified: number;
    new24h: number;
    new7d: number;
    new30d: number;
    newWindow: number;
    newPrevWindow: number;
  } | null;
  active: { d1: number; d7: number; d30: number } | null;
  resources: { activeKeys: number; totalKeys: number; activeAgents: number; totalAgents: number; activePolicies: number } | null;
  decisions: {
    total: number;
    total24h: number;
    totalWindow: number;
    totalPrevWindow: number;
    allowed: number;
    denied: number;
    humanReview: number;
    compute: number;
    sandbox: number;
  } | null;
  signupTrend: { day: string; count: number }[] | null;
  decisionTrend: DecisionDay[] | null;
  health: {
    calls: number;
    p50: number | null;
    p95: number | null;
    avgConfidence: number | null;
    denyRate: number | null;
    reviewRate: number | null;
    actors: number;
    accounts: number;
  } | null;
  funnel: { signedUp: number; verified: number; createdKey: number; liveCall: number; retained: number } | null;
  plans: { plan: string; count: number }[] | null;
  topActions: { action: string; total: number; allowed: number; denied: number; review: number; compute: number }[] | null;
  recentEvents:
    | {
        traceId: string;
        actor: string;
        action: string;
        decision: string;
        reason: string;
        confidence: number;
        latencyMs: number;
        createdAt: string;
        email: string | null;
      }[]
    | null;
  userList:
    | {
        id: string;
        name: string;
        email: string;
        emailVerified: boolean;
        plan: string;
        createdAt: string;
        lastLoginAt: string | null;
        keys: number;
        calls30d: number;
        lastCallAt: string | null;
      }[]
    | null;
  userListLimit: number;
  topActive: { id: string; email: string; name: string; events: number }[] | null;
  errors: Record<string, string>;
}

type Tab = "overview" | "users" | "decisions" | "activity";
type UserFilter = "all" | "verified" | "unverified" | "active" | "dormant";
type SortKey = "createdAt" | "lastActive" | "calls30d" | "keys" | "name";
type UserRow = NonNullable<Stats["userList"]>[number];

const RANGES = [7, 14, 30, 90] as const;
const PAGE_SIZE = 25;
const AUTO_REFRESH_MS = 30_000;

const pct = (n: number | null | undefined, digits = 1) => (n == null ? "—" : `${(n * 100).toFixed(digits)}%`);
const lastActive = (u: UserRow) => {
  const ts = [u.lastLoginAt, u.lastCallAt].filter(Boolean).map((t) => new Date(t as string).getTime());
  return ts.length ? Math.max(...ts) : 0;
};

/* ── small pieces ─────────────────────────────────────────────────── */

function Panel({
  title,
  sub,
  right,
  children,
  className = "",
}: {
  title: string;
  sub?: string;
  right?: React.ReactNode;
  children: React.ReactNode;
  className?: string;
}) {
  return (
    <section className={`${ui.card} p-5 sm:p-6 ${className}`}>
      <div className="mb-5 flex items-start justify-between gap-4">
        <div>
          <h2 className="text-[15px] font-semibold tracking-tight">{title}</h2>
          {sub && <p className="mt-0.5 text-[13px] text-zinc-500">{sub}</p>}
        </div>
        {right}
      </div>
      {children}
    </section>
  );
}

function Kpi({ label, value, sub, delta }: { label: string; value: string; sub?: string; delta?: React.ReactNode }) {
  return (
    <div className={`${ui.card} p-5`}>
      <p className="text-[13px] text-zinc-500">{label}</p>
      <div className="mt-2 flex items-baseline gap-2">
        <p className="text-[30px] font-semibold leading-none tracking-tight tabular-nums">{value}</p>
        {delta}
      </div>
      {sub && <p className="mt-2 text-[12.5px] text-zinc-500">{sub}</p>}
    </div>
  );
}

function Empty({ children }: { children: React.ReactNode }) {
  return <p className="py-10 text-center text-[13px] text-zinc-500">{children}</p>;
}

function Segmented<T extends string | number>({
  value,
  options,
  onChange,
  label,
}: {
  value: T;
  options: { v: T; label: string }[];
  onChange: (v: T) => void;
  label: string;
}) {
  return (
    <div role="radiogroup" aria-label={label} className="inline-flex rounded-lg border border-zinc-200 p-0.5 dark:border-white/[0.08]">
      {options.map((o) => (
        <button
          key={String(o.v)}
          role="radio"
          aria-checked={value === o.v}
          onClick={() => onChange(o.v)}
          className={`rounded-md px-2.5 py-1 text-[13px] transition-colors ${
            value === o.v
              ? "bg-zinc-950 text-white dark:bg-white dark:text-zinc-950"
              : "text-zinc-600 hover:text-zinc-950 dark:text-zinc-400 dark:hover:text-white"
          }`}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}

function toCsv(rows: UserRow[]) {
  const head = ["name", "email", "verified", "plan", "api_keys", "live_calls_30d", "joined", "last_login", "last_call"];
  const esc = (v: unknown) => {
    const s = v == null ? "" : String(v);
    return /[",\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s;
  };
  return [
    head.join(","),
    ...rows.map((u) =>
      [u.name, u.email, u.emailVerified, u.plan, u.keys, u.calls30d, u.createdAt, u.lastLoginAt, u.lastCallAt].map(esc).join(","),
    ),
  ].join("\n");
}

const verifiedBadge = (v: boolean) =>
  `rounded-full px-2 py-0.5 text-[12px] ${v ? "bg-[#30A46C]/10 text-[#30A46C]" : "bg-[#F5A623]/10 text-[#C98A12] dark:text-[#F5A623]"}`;

/* ── page ─────────────────────────────────────────────────────────── */

export default function AdminPage() {
  const [stats, setStats] = useState<Stats | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [forbidden, setForbidden] = useState(false);
  const [error, setError] = useState("");
  const [days, setDays] = useState<number>(30);
  const [auto, setAuto] = useState(false);
  const [tab, setTab] = useState<Tab>("overview");
  const [, setTick] = useState(0);

  const [userFilter, setUserFilter] = useState<UserFilter>("all");
  const [planFilter, setPlanFilter] = useState("all");
  const [query, setQuery] = useState("");
  const [sort, setSort] = useState<{ key: SortKey; dir: 1 | -1 }>({ key: "createdAt", dir: -1 });
  const [page, setPage] = useState(0);
  const [openUser, setOpenUser] = useState<string | null>(null);
  const loaded = useRef(false);

  const load = useCallback(async (range: number) => {
    if (loaded.current) setRefreshing(true);
    try {
      const res = await fetch(`/api/admin/stats?days=${range}`, { cache: "no-store" });
      if (res.status === 401 || res.status === 404) {
        setForbidden(true);
        return;
      }
      if (!res.ok) {
        // Show what the server said, not a generic message, so the cause can
        // be tracked down (a 504 here means the request timed out).
        const body = await res.json().catch(() => null);
        const detail = body && typeof body.error === "string" ? body.error : res.statusText || "no details";
        throw new Error(`HTTP ${res.status}: ${detail}`);
      }
      setStats(await res.json());
      setForbidden(false);
      setError("");
      loaded.current = true;
    } catch (err) {
      setError(`Failed to load analytics (${err instanceof Error ? err.message : String(err)}).`);
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, []);

  useEffect(() => {
    load(days);
  }, [days, load]);

  useEffect(() => {
    if (!auto) return;
    const t = setInterval(() => load(days), AUTO_REFRESH_MS);
    return () => clearInterval(t);
  }, [auto, days, load]);

  // Keep "updated Xs ago" fresh.
  useEffect(() => {
    const t = setInterval(() => setTick((n) => n + 1), 15_000);
    return () => clearInterval(t);
  }, []);

  const userList = stats?.userList ?? null;
  const planOptions = useMemo(() => Array.from(new Set((userList ?? []).map((u) => u.plan))).sort(), [userList]);

  const filteredUsers = useMemo(() => {
    const q = query.trim().toLowerCase();
    const monthAgo = Date.now() - 30 * 86_400_000;
    const rows = (userList ?? []).filter((u) => {
      if (userFilter === "verified" && !u.emailVerified) return false;
      if (userFilter === "unverified" && u.emailVerified) return false;
      if (userFilter === "active" && lastActive(u) < monthAgo) return false;
      if (userFilter === "dormant" && lastActive(u) >= monthAgo) return false;
      if (planFilter !== "all" && u.plan !== planFilter) return false;
      return !q || u.email.toLowerCase().includes(q) || u.name.toLowerCase().includes(q);
    });
    const val = (u: UserRow): number | string => {
      switch (sort.key) {
        case "name":
          return (u.name || u.email).toLowerCase();
        case "calls30d":
          return u.calls30d;
        case "keys":
          return u.keys;
        case "lastActive":
          return lastActive(u);
        default:
          return new Date(u.createdAt).getTime() || 0;
      }
    };
    return [...rows].sort((a, b) => (val(a) > val(b) ? 1 : val(a) < val(b) ? -1 : 0) * sort.dir);
  }, [userList, userFilter, planFilter, query, sort]);

  // Any filter/sort change starts from the first page.
  const pages = Math.max(1, Math.ceil(filteredUsers.length / PAGE_SIZE));
  const safePage = Math.min(page, pages - 1);

  if (loading) {
    return (
      <div className="mx-auto max-w-6xl px-5 py-10">
        <div className="mb-8 h-10 w-64 animate-pulse rounded-lg bg-zinc-200 dark:bg-white/[0.05]" />
        <div className="grid grid-cols-2 gap-4 lg:grid-cols-4">
          {[0, 1, 2, 3].map((i) => (
            <div key={i} className="h-28 animate-pulse rounded-2xl bg-zinc-200 dark:bg-white/[0.04]" />
          ))}
        </div>
        <div className="mt-4 h-72 animate-pulse rounded-2xl bg-zinc-200 dark:bg-white/[0.04]" />
      </div>
    );
  }

  if (forbidden) {
    return (
      <div className="flex min-h-[70vh] items-center justify-center px-6">
        <div className="flex max-w-sm flex-col items-center gap-4 text-center">
          <div className="flex h-14 w-14 items-center justify-center rounded-2xl border border-zinc-200 dark:border-white/[0.08]">
            <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" className="text-zinc-500">
              <rect x="3" y="11" width="18" height="11" rx="2" />
              <path d="M7 11V7a5 5 0 0 1 10 0v4" />
            </svg>
          </div>
          <h1 className="text-[22px] font-semibold tracking-tight">Restricted</h1>
          <p className="text-[14px] text-zinc-500">This dashboard is only available to platform administrators.</p>
          <Link href="/dashboard" className={ui.btnSecondary}>
            Back to dashboard
          </Link>
        </div>
      </div>
    );
  }

  const users = stats?.users ?? null;
  const active = stats?.active ?? null;
  const decisions = stats?.decisions ?? null;
  const resources = stats?.resources ?? null;
  const health = stats?.health ?? null;
  const funnel = stats?.funnel ?? null;
  const trend = stats?.decisionTrend ?? null;
  const sectionErrors = Object.entries(stats?.errors ?? {});
  const rangeLabel = `${stats?.days ?? days}d`;

  const windowMix = trend
    ? trend.reduce(
        (a, d) => ({
          allowed: a.allowed + d.allowed,
          denied: a.denied + d.denied,
          humanReview: a.humanReview + d.humanReview,
          compute: a.compute + d.compute,
        }),
        { allowed: 0, denied: 0, humanReview: 0, compute: 0 },
      )
    : null;
  const windowTotal = windowMix ? windowMix.allowed + windowMix.denied + windowMix.humanReview + windowMix.compute : 0;

  const pageRows = filteredUsers.slice(safePage * PAGE_SIZE, (safePage + 1) * PAGE_SIZE);

  function exportCsv() {
    const blob = new Blob([toCsv(filteredUsers)], { type: "text/csv" });
    const a = document.createElement("a");
    a.href = URL.createObjectURL(blob);
    a.download = `lelu-users-${new Date().toISOString().slice(0, 10)}.csv`;
    a.click();
    URL.revokeObjectURL(a.href);
  }

  const setFilterAndReset = <T,>(set: (v: T) => void) => (v: T) => {
    set(v);
    setPage(0);
  };

  function SortHead({ k, children }: { k: SortKey; children: React.ReactNode }) {
    const on = sort.key === k;
    return (
      <button
        onClick={() => {
          setSort((s) => ({ key: k, dir: s.key === k ? (s.dir === 1 ? -1 : 1) : -1 }));
          setPage(0);
        }}
        className={`inline-flex items-center gap-1 hover:text-zinc-950 dark:hover:text-white ${on ? "text-zinc-950 dark:text-white" : ""}`}
      >
        {children}
        <span className="w-2 text-[10px]">{on ? (sort.dir === 1 ? "↑" : "↓") : ""}</span>
      </button>
    );
  }

  const TABS: { id: Tab; label: string; count?: number }[] = [
    { id: "overview", label: "Overview" },
    { id: "users", label: "Users", count: users?.total },
    { id: "decisions", label: "Decisions", count: decisions?.totalWindow },
    { id: "activity", label: "Live activity" },
  ];

  return (
    <div className="mx-auto max-w-6xl px-5 py-10">
      {/* Header */}
      <div className="flex flex-col gap-5 lg:flex-row lg:items-end lg:justify-between">
        <div>
          <p className="inline-flex items-center gap-1.5 font-mono text-[12px] uppercase tracking-[0.14em] text-zinc-500">
            <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2">
              <rect x="3" y="11" width="18" height="11" rx="2" />
              <path d="M7 11V7a5 5 0 0 1 10 0v4" />
            </svg>
            Admin
          </p>
          <h1 className="mt-2 text-[30px] font-semibold tracking-[-0.03em]">Platform analytics</h1>
          <p className="mt-1 text-[14px] text-zinc-500">
            Every Lelu account and every live authorization call.{" "}
            {stats && (
              <span className="inline-flex items-center gap-1.5">
                <span className={`h-1.5 w-1.5 rounded-full ${auto ? "animate-pulse bg-[#30A46C]" : "bg-zinc-400"}`} />
                Updated {timeAgo(stats.generatedAt)}
              </span>
            )}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Segmented label="Time range" value={days} onChange={setDays} options={RANGES.map((r) => ({ v: r, label: `${r}d` }))} />
          <button
            onClick={() => setAuto((v) => !v)}
            aria-pressed={auto}
            className={`inline-flex h-9 items-center gap-2 rounded-lg border px-3 text-[13px] transition-colors ${
              auto
                ? "border-[#30A46C]/50 text-[#30A46C]"
                : "border-zinc-200 text-zinc-600 hover:text-zinc-950 dark:border-white/[0.08] dark:text-zinc-400 dark:hover:text-white"
            }`}
          >
            Auto-refresh {auto ? "on" : "off"}
          </button>
          <button
            onClick={() => load(days)}
            disabled={refreshing}
            className="inline-flex h-9 items-center gap-2 rounded-lg border border-zinc-200 px-3 text-[13px] text-zinc-600 transition-colors hover:text-zinc-950 disabled:opacity-50 dark:border-white/[0.08] dark:text-zinc-400 dark:hover:text-white"
          >
            <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" className={refreshing ? "animate-spin" : ""}>
              <path d="M21 12a9 9 0 1 1-3-6.7L21 8" />
              <path d="M21 3v5h-5" />
            </svg>
            Refresh
          </button>
        </div>
      </div>

      {error && (
        <p className="mt-6 rounded-lg border border-red-500/30 bg-red-500/10 px-4 py-3 text-[13px] text-red-600 dark:text-red-400">{error}</p>
      )}

      {sectionErrors.length > 0 && (
        <div className="mt-6 rounded-xl border border-red-500/30 bg-red-500/[0.06] p-4 text-[13px]">
          <p className="mb-2 font-medium text-red-600 dark:text-red-400">Some sections could not load</p>
          <ul className="space-y-1 font-mono text-[12px] text-red-600/90 dark:text-red-300/90">
            {sectionErrors.map(([name, msg]) => (
              <li key={name} className="break-words">
                <span className="font-semibold">{name}:</span> {msg}
              </li>
            ))}
          </ul>
        </div>
      )}

      {/* Tabs */}
      <div className="no-scrollbar mt-8 flex gap-1 overflow-x-auto border-b border-zinc-200 dark:border-white/[0.06]">
        {TABS.map((t) => (
          <button
            key={t.id}
            onClick={() => setTab(t.id)}
            className={`relative whitespace-nowrap px-3 pb-3 text-[14px] transition-colors ${
              tab === t.id ? "text-zinc-950 dark:text-white" : "text-zinc-500 hover:text-zinc-950 dark:hover:text-white"
            }`}
          >
            {t.label}
            {t.count != null && (
              <span className="ml-1.5 rounded-full bg-zinc-200 px-1.5 py-0.5 font-mono text-[11px] text-zinc-600 dark:bg-white/[0.06] dark:text-zinc-400">
                {compact(t.count)}
              </span>
            )}
            {tab === t.id && <span className="absolute inset-x-3 -bottom-px h-0.5 rounded-full bg-zinc-950 dark:bg-white" />}
          </button>
        ))}
      </div>

      {/* ── OVERVIEW ─────────────────────────────────────────────── */}
      {tab === "overview" && (
        <div className="mt-6 space-y-4">
          <div className="grid grid-cols-2 gap-4 lg:grid-cols-4">
            <Kpi
              label="Total users"
              value={users ? fmt(users.total) : "—"}
              delta={users && <Delta now={users.newWindow} prev={users.newPrevWindow} />}
              sub={users ? `+${fmt(users.newWindow)} in ${rangeLabel} · ${fmt(users.new24h)} today` : undefined}
            />
            <Kpi
              label="Active users · 7d"
              value={active ? fmt(active.d7) : "—"}
              sub={active ? `${fmt(active.d1)} today · ${fmt(active.d30)} in 30d` : undefined}
            />
            <Kpi
              label={`Live decisions · ${rangeLabel}`}
              value={decisions ? compact(decisions.totalWindow) : "—"}
              delta={decisions && <Delta now={decisions.totalWindow} prev={decisions.totalPrevWindow} />}
              sub={decisions ? `${fmt(decisions.total24h)} in 24h · ${compact(decisions.total)} all-time` : undefined}
            />
            <Kpi
              label={`Deny rate · ${rangeLabel}`}
              value={pct(health?.denyRate)}
              sub={health ? `${pct(health.reviewRate)} sent to human review` : undefined}
            />
          </div>

          <div className="grid gap-4 lg:grid-cols-3">
            <Panel
              className="lg:col-span-2"
              title="Decisions over time"
              sub={`Live calls per day, last ${rangeLabel}. Sandbox traffic excluded.`}
              right={
                <div className="hidden flex-wrap justify-end gap-x-3 gap-y-1 sm:flex">
                  {SERIES.map((s) => (
                    <span key={s.key} className="inline-flex items-center gap-1.5 text-[12px] text-zinc-500">
                      <span className="h-2 w-2 rounded-sm" style={{ background: s.color }} />
                      {s.label}
                    </span>
                  ))}
                </div>
              }
            >
              {trend ? <StackedDecisionBars data={trend} height={290} /> : <Empty>Not available.</Empty>}
            </Panel>

            <Panel title="Decision mix" sub={`Last ${rangeLabel}`}>
              {windowMix ? (
                <div className="flex flex-col items-center gap-5">
                  <DecisionDonut values={windowMix} />
                  <ul className="w-full space-y-2 text-[13px]">
                    {SERIES.map((s) => (
                      <li key={s.key} className="flex items-center gap-2">
                        <span className="h-2 w-2 rounded-sm" style={{ background: s.color }} />
                        <span className="text-zinc-600 dark:text-zinc-400">{s.label}</span>
                        <span className="ml-auto font-mono tabular-nums">{fmt(windowMix[s.key])}</span>
                        <span className="w-12 text-right font-mono tabular-nums text-zinc-500">
                          {windowTotal ? pct(windowMix[s.key] / windowTotal, 0) : "—"}
                        </span>
                      </li>
                    ))}
                  </ul>
                </div>
              ) : (
                <Empty>Not available.</Empty>
              )}
            </Panel>
          </div>

          <div className="grid gap-4 lg:grid-cols-2">
            <Panel title="Activation funnel" sub="How far accounts get, all-time. % is conversion from the step above.">
              {funnel ? (
                <Funnel
                  steps={[
                    { label: "Signed up", value: funnel.signedUp, hint: "created an account" },
                    { label: "Verified email", value: funnel.verified, hint: "clicked the link" },
                    { label: "Created an API key", value: funnel.createdKey, hint: "ready to integrate" },
                    { label: "Made a live call", value: funnel.liveCall, hint: "real traffic" },
                    { label: "Retained", value: funnel.retained, hint: "calls on 3+ days" },
                  ]}
                />
              ) : (
                <Empty>Not available.</Empty>
              )}
            </Panel>
            <Panel
              title="Signups"
              sub={`New accounts per day, last ${rangeLabel}`}
              right={users && <span className="font-mono text-[13px] tabular-nums text-zinc-500">{fmt(users.newWindow)} total</span>}
            >
              {stats?.signupTrend ? <DailyBars data={stats.signupTrend} unit="signups" height={170} /> : <Empty>Not available.</Empty>}
            </Panel>
          </div>

          <div className="grid gap-4 lg:grid-cols-3">
            <Panel title="Engine health" sub={`Live calls, last ${rangeLabel}`} className="lg:col-span-2">
              {health ? (
                <div className="grid grid-cols-2 gap-px overflow-hidden rounded-xl border border-zinc-200 bg-zinc-200 sm:grid-cols-3 dark:border-white/[0.06] dark:bg-white/[0.06]">
                  {[
                    ["Latency p50", health.p50 == null ? "—" : `${health.p50} ms`],
                    ["Latency p95", health.p95 == null ? "—" : `${health.p95} ms`],
                    ["Avg. confidence", health.avgConfidence == null ? "—" : health.avgConfidence.toFixed(2)],
                    ["Human review rate", pct(health.reviewRate)],
                    ["Distinct agents", fmt(health.actors)],
                    ["Accounts calling", fmt(health.accounts)],
                  ].map(([k, v]) => (
                    <div key={k} className="bg-white px-4 py-4 dark:bg-[#0E0F14]">
                      <p className="text-[12.5px] text-zinc-500">{k}</p>
                      <p className="mt-1 text-[20px] font-semibold tabular-nums tracking-tight">{v}</p>
                    </div>
                  ))}
                </div>
              ) : (
                <Empty>Not available.</Empty>
              )}
            </Panel>
            <Panel title="Plans & resources">
              <ul className="space-y-2.5 text-[13px]">
                {(stats?.plans ?? []).map((p) => (
                  <li key={p.plan}>
                    <div className="mb-1 flex justify-between">
                      <span className="capitalize text-zinc-600 dark:text-zinc-400">{p.plan}</span>
                      <span className="font-mono tabular-nums">{fmt(p.count)}</span>
                    </div>
                    <div className="h-1.5 overflow-hidden rounded-full bg-zinc-200 dark:bg-white/[0.06]">
                      <div
                        className="h-full rounded-full bg-zinc-950 dark:bg-white"
                        style={{ width: `${users?.total ? (p.count / users.total) * 100 : 0}%` }}
                      />
                    </div>
                  </li>
                ))}
              </ul>
              {resources && (
                <dl className="mt-5 space-y-2 border-t border-zinc-200 pt-4 text-[13px] dark:border-white/[0.06]">
                  {(
                    [
                      ["Active API keys", resources.activeKeys, resources.totalKeys],
                      ["Active agents", resources.activeAgents, resources.totalAgents],
                      ["Active policies", resources.activePolicies, null],
                    ] as const
                  ).map(([k, v, t]) => (
                    <div key={k} className="flex justify-between">
                      <dt className="text-zinc-600 dark:text-zinc-400">{k}</dt>
                      <dd className="font-mono tabular-nums">
                        {fmt(v)}
                        {t != null && <span className="text-zinc-500"> / {fmt(t)}</span>}
                      </dd>
                    </div>
                  ))}
                </dl>
              )}
            </Panel>
          </div>
        </div>
      )}

      {/* ── USERS ────────────────────────────────────────────────── */}
      {tab === "users" && (
        <div className={`${ui.card} mt-6 overflow-hidden`}>
          <div className="flex flex-col gap-3 border-b border-zinc-200 p-4 lg:flex-row lg:items-center lg:justify-between dark:border-white/[0.06]">
            <Segmented
              label="Filter users"
              value={userFilter}
              onChange={setFilterAndReset(setUserFilter)}
              options={[
                { v: "all", label: "All" },
                { v: "verified", label: "Verified" },
                { v: "unverified", label: "Unverified" },
                { v: "active", label: "Active 30d" },
                { v: "dormant", label: "Dormant" },
              ]}
            />
            <div className="flex flex-wrap items-center gap-2">
              <select
                value={planFilter}
                onChange={(e) => setFilterAndReset(setPlanFilter)(e.target.value)}
                aria-label="Filter by plan"
                className="h-9 rounded-lg border border-zinc-200 bg-transparent px-2.5 text-[13px] capitalize text-zinc-700 outline-none dark:border-white/[0.08] dark:bg-[#0E0F14] dark:text-zinc-300"
              >
                <option value="all">All plans</option>
                {planOptions.map((p) => (
                  <option key={p} value={p}>
                    {p}
                  </option>
                ))}
              </select>
              <label className="flex h-9 items-center gap-2 rounded-lg border border-zinc-200 px-3 text-[13px] dark:border-white/[0.08]">
                <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" className="text-zinc-400">
                  <circle cx="11" cy="11" r="7" />
                  <path d="m20 20-3.5-3.5" />
                </svg>
                <input
                  value={query}
                  onChange={(e) => setFilterAndReset(setQuery)(e.target.value)}
                  placeholder="Search name or email"
                  className="w-44 bg-transparent outline-none placeholder:text-zinc-400"
                />
              </label>
              <button
                onClick={exportCsv}
                disabled={!filteredUsers.length}
                className="inline-flex h-9 items-center gap-2 rounded-lg border border-zinc-200 px-3 text-[13px] text-zinc-700 hover:bg-zinc-100 disabled:opacity-50 dark:border-white/[0.08] dark:text-zinc-300 dark:hover:bg-white/[0.05]"
              >
                <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
                  <path d="M12 3v12m0 0-4-4m4 4 4-4M4 21h16" />
                </svg>
                Export CSV
              </button>
            </div>
          </div>

          {!userList ? (
            <Empty>Not available.</Empty>
          ) : filteredUsers.length === 0 ? (
            <Empty>No users match these filters.</Empty>
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full min-w-[820px] text-left text-[13.5px]">
                <thead className="border-b border-zinc-200 text-[12px] text-zinc-500 dark:border-white/[0.06]">
                  <tr>
                    <th className="px-4 py-2.5 font-normal">
                      <SortHead k="name">User</SortHead>
                    </th>
                    <th className="px-4 py-2.5 font-normal">Plan</th>
                    <th className="px-4 py-2.5 font-normal">Status</th>
                    <th className="px-4 py-2.5 text-right font-normal">
                      <SortHead k="keys">Keys</SortHead>
                    </th>
                    <th className="px-4 py-2.5 text-right font-normal">
                      <SortHead k="calls30d">Calls 30d</SortHead>
                    </th>
                    <th className="px-4 py-2.5 font-normal">
                      <SortHead k="lastActive">Last active</SortHead>
                    </th>
                    <th className="px-4 py-2.5 font-normal">
                      <SortHead k="createdAt">Joined</SortHead>
                    </th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-zinc-200 dark:divide-white/[0.05]">
                  {pageRows.map((u) => {
                    const la = lastActive(u);
                    return (
                      <tr
                        key={u.id}
                        onClick={() => setOpenUser(u.id)}
                        className="cursor-pointer transition-colors hover:bg-zinc-50 dark:hover:bg-white/[0.02]"
                      >
                        <td className="px-4 py-3">
                          <div className="flex items-center gap-3">
                            <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-full bg-zinc-200 text-[12px] font-semibold text-zinc-700 dark:bg-white/[0.08] dark:text-zinc-300">
                              {(u.name || u.email).slice(0, 1).toUpperCase()}
                            </span>
                            <div className="min-w-0">
                              <p className="max-w-[220px] truncate font-medium text-zinc-950 dark:text-white">{u.name || "—"}</p>
                              <p className="max-w-[220px] truncate text-[12.5px] text-zinc-500">{u.email}</p>
                            </div>
                          </div>
                        </td>
                        <td className="px-4 py-3 capitalize text-zinc-600 dark:text-zinc-400">{u.plan}</td>
                        <td className="px-4 py-3">
                          <span className={verifiedBadge(u.emailVerified)}>{u.emailVerified ? "Verified" : "Unverified"}</span>
                        </td>
                        <td className="px-4 py-3 text-right font-mono tabular-nums">{u.keys}</td>
                        <td className="px-4 py-3 text-right font-mono tabular-nums">
                          {u.calls30d ? fmt(u.calls30d) : <span className="text-zinc-400 dark:text-zinc-600">0</span>}
                        </td>
                        <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">{la ? timeAgo(new Date(la).toISOString()) : "never"}</td>
                        <td className="px-4 py-3 text-zinc-600 dark:text-zinc-400">{timeAgo(u.createdAt)}</td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}

          {userList && filteredUsers.length > 0 && (
            <div className="flex items-center justify-between border-t border-zinc-200 px-4 py-3 text-[13px] text-zinc-500 dark:border-white/[0.06]">
              <span>
                {fmt(safePage * PAGE_SIZE + 1)}–{fmt(Math.min((safePage + 1) * PAGE_SIZE, filteredUsers.length))} of{" "}
                {fmt(filteredUsers.length)}
                {stats && userList.length >= stats.userListLimit && ` · newest ${fmt(stats.userListLimit)} loaded`}
              </span>
              <div className="flex gap-2">
                <button
                  disabled={safePage === 0}
                  onClick={() => setPage(safePage - 1)}
                  className="rounded-md border border-zinc-200 px-2.5 py-1 disabled:opacity-40 dark:border-white/[0.08]"
                >
                  Previous
                </button>
                <button
                  disabled={safePage >= pages - 1}
                  onClick={() => setPage(safePage + 1)}
                  className="rounded-md border border-zinc-200 px-2.5 py-1 disabled:opacity-40 dark:border-white/[0.08]"
                >
                  Next
                </button>
              </div>
            </div>
          )}
        </div>
      )}

      {/* ── DECISIONS ────────────────────────────────────────────── */}
      {tab === "decisions" && (
        <div className="mt-6 space-y-4">
          <div className="grid grid-cols-2 gap-4 lg:grid-cols-4">
            {SERIES.map((s) => (
              <div key={s.key} className={`${ui.card} relative overflow-hidden p-5`}>
                <div className="absolute inset-x-0 top-0 h-0.5" style={{ background: s.color }} />
                <p className="text-[13px] text-zinc-500">
                  {s.label} · {rangeLabel}
                </p>
                <p className="mt-2 text-[28px] font-semibold leading-none tabular-nums tracking-tight">
                  {windowMix ? compact(windowMix[s.key]) : "—"}
                </p>
                <p className="mt-2 text-[12.5px] text-zinc-500">
                  {windowMix && windowTotal ? `${pct(windowMix[s.key] / windowTotal)} of calls` : "no calls"}
                </p>
              </div>
            ))}
          </div>

          <Panel title="Decisions over time" sub={`Live calls per day, last ${rangeLabel}. Hover a bar for the breakdown.`}>
            {trend ? <StackedDecisionBars data={trend} height={260} /> : <Empty>Not available.</Empty>}
          </Panel>

          <Panel title="Top actions" sub={`The 10 most-requested actions in the last ${rangeLabel}, and how Lelu answered them.`}>
            {stats?.topActions && stats.topActions.length > 0 ? (
              <div className="overflow-x-auto">
                <table className="w-full min-w-[640px] text-left text-[13.5px]">
                  <thead className="text-[12px] text-zinc-500">
                    <tr>
                      <th className="pb-2 font-normal">Action</th>
                      <th className="pb-2 text-right font-normal">Calls</th>
                      <th className="w-[38%] pb-2 pl-6 font-normal">Outcome mix</th>
                      <th className="pb-2 text-right font-normal">Denied</th>
                      <th className="pb-2 text-right font-normal">Review</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-zinc-200 dark:divide-white/[0.05]">
                    {stats.topActions.map((a) => (
                      <tr key={a.action}>
                        <td className="max-w-[240px] truncate py-3 font-mono text-[13px] text-zinc-950 dark:text-white">{a.action}</td>
                        <td className="py-3 text-right font-mono tabular-nums">{fmt(a.total)}</td>
                        <td className="py-3 pl-6">
                          <MixBar allowed={a.allowed} denied={a.denied} review={a.review} compute={a.compute} />
                        </td>
                        <td className="py-3 text-right font-mono tabular-nums" style={{ color: a.denied ? "#E5484D" : undefined }}>
                          {pct(a.denied / a.total, 0)}
                        </td>
                        <td className="py-3 text-right font-mono tabular-nums" style={{ color: a.review ? "#F5A623" : undefined }}>
                          {pct(a.review / a.total, 0)}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            ) : (
              <Empty>{stats?.topActions ? `No live calls in the last ${rangeLabel}.` : "Not available."}</Empty>
            )}
          </Panel>

          {decisions && (
            <p className="text-center text-[12.5px] text-zinc-500">
              Live API calls only. {fmt(decisions.sandbox)} sandbox demo calls are not counted.
            </p>
          )}
        </div>
      )}

      {/* ── LIVE ACTIVITY ────────────────────────────────────────── */}
      {tab === "activity" && (
        <div className="mt-6 grid gap-4 lg:grid-cols-3">
          <Panel
            className="lg:col-span-2"
            title="Latest decisions"
            sub="The most recent live calls across all accounts."
            right={
              <span className="inline-flex items-center gap-1.5 text-[12px] text-zinc-500">
                <span className={`h-1.5 w-1.5 rounded-full ${auto ? "animate-pulse bg-[#30A46C]" : "bg-zinc-400"}`} />
                {auto ? "auto-refreshing" : "paused"}
              </span>
            }
          >
            {stats?.recentEvents && stats.recentEvents.length > 0 ? (
              <ul className="-mx-2 divide-y divide-zinc-200 dark:divide-white/[0.05]">
                {stats.recentEvents.map((e, i) => (
                  <li key={`${e.traceId}-${i}`} className="grid grid-cols-[1fr_auto] gap-x-4 gap-y-1 px-2 py-3 sm:grid-cols-[110px_1fr_auto]">
                    <span className="hidden font-mono text-[12px] text-zinc-500 sm:block">{timeAgo(e.createdAt)}</span>
                    <div className="min-w-0">
                      <p className="truncate font-mono text-[13px] text-zinc-950 dark:text-white">{e.action}</p>
                      <p className="truncate text-[12.5px] text-zinc-500">
                        {e.actor}
                        {e.email && <> · {e.email}</>} · conf {e.confidence.toFixed(2)} · {e.latencyMs}ms
                      </p>
                      {e.reason && <p className="mt-0.5 truncate text-[12.5px] text-zinc-600 dark:text-zinc-400">{e.reason}</p>}
                    </div>
                    <div className="self-start">
                      <DecisionPill decision={toPill(e.decision)} size="sm" />
                    </div>
                  </li>
                ))}
              </ul>
            ) : (
              <Empty>{stats?.recentEvents ? "No live calls yet." : "Not available."}</Empty>
            )}
          </Panel>

          <Panel title="Most active accounts" sub={`By live calls, last ${rangeLabel}`}>
            {stats?.topActive && stats.topActive.length > 0 ? (
              <ol className="space-y-1">
                {stats.topActive.map((u, i) => {
                  const max = stats.topActive?.[0]?.events || 1;
                  return (
                    <li key={u.id}>
                      <button
                        onClick={() => setOpenUser(u.id)}
                        className="w-full rounded-lg px-2 py-2 text-left transition-colors hover:bg-zinc-100 dark:hover:bg-white/[0.04]"
                      >
                        <div className="flex items-center gap-3">
                          <span className="w-4 shrink-0 font-mono text-[12px] text-zinc-500">{i + 1}</span>
                          <div className="min-w-0 flex-1">
                            <p className="truncate text-[13.5px] font-medium">{u.name || u.email}</p>
                            <p className="truncate text-[12px] text-zinc-500">{u.email}</p>
                          </div>
                          <span className="shrink-0 font-mono text-[13px] tabular-nums">{compact(u.events)}</span>
                        </div>
                        <div className="ml-7 mt-1.5 h-1 overflow-hidden rounded-full bg-zinc-200 dark:bg-white/[0.06]">
                          <div className="h-full rounded-full bg-zinc-950 dark:bg-white" style={{ width: `${(u.events / max) * 100}%` }} />
                        </div>
                      </button>
                    </li>
                  );
                })}
              </ol>
            ) : (
              <Empty>{stats?.topActive ? "No live activity yet." : "Not available."}</Empty>
            )}
          </Panel>
        </div>
      )}

      <UserDrawer userId={openUser} onClose={() => setOpenUser(null)} />
    </div>
  );
}
