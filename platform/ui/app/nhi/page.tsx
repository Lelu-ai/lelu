"use client";

import { useState, useEffect, useCallback } from "react";
import { Shield, RefreshCw, CheckCircle, Info, ChevronDown, ChevronUp, Bot, Key } from "lucide-react";
import { type NHIEntry, type RiskLevel, scoreNHI } from "@/lib/nhi-scoring";
import { DECISION_COLOR, ui } from "@/lib/ui";

type AgentStatus = "active" | "suspended" | "revoked";
interface ApiKey { id: string; name: string; keyPrefix: string; createdAt: string; lastUsedAt: string | null; expiresAt: string | null; revoked: boolean; }
interface Agent { id: string; name: string; description: string; agentType: string; ownerEmail: string; status: AgentStatus; scopes: string[]; lastSeenAt: string | null; createdAt: string; }

/* Risk levels reuse the decision colours: red is critical, amber needs a
   look, grey is minor, green is clean. */
const RISK_CONFIG: Record<RiskLevel, { label: string; color: string }> = {
  critical: { label: "Critical", color: DECISION_COLOR.deny },
  high: { label: "High", color: DECISION_COLOR.human_review },
  medium: { label: "Medium", color: "#A1A1AA" },
  low: { label: "Low", color: "#71717A" },
  none: { label: "None", color: DECISION_COLOR.allow },
};

function riskColor(level: string): string {
  return RISK_CONFIG[level as RiskLevel]?.color ?? "#71717A";
}

function RiskBadge({ level }: { level: RiskLevel }) {
  const cfg = RISK_CONFIG[level];
  return (
    <span className="inline-flex items-center gap-1.5 text-[12px] font-medium text-zinc-700 dark:text-zinc-300">
      <span className="h-1.5 w-1.5 rounded-full" style={{ background: cfg.color }} />
      {cfg.label}
    </span>
  );
}

function ScoreBar({ score }: { score: number }) {
  const pct = Math.round(score * 100);
  const color =
    score >= 0.8
      ? RISK_CONFIG.critical.color
      : score >= 0.55
        ? RISK_CONFIG.high.color
        : score >= 0.3
          ? RISK_CONFIG.medium.color
          : RISK_CONFIG.low.color;
  return (
    <div className="flex items-center gap-2">
      <div className="h-1 w-20 overflow-hidden rounded-full bg-zinc-200 dark:bg-white/[0.08]">
        <div className="h-full rounded-full transition-all" style={{ width: `${pct}%`, background: color }} />
      </div>
      <span className="font-mono text-[12px] tabular-nums text-zinc-500">{pct}</span>
    </div>
  );
}

function NHICard({ entry }: { entry: NHIEntry }) {
  const [expanded, setExpanded] = useState(false);

  return (
    <div className="overflow-hidden">
      <button
        onClick={() => setExpanded(v => !v)}
        className="flex w-full items-start gap-3 px-5 py-4 text-left transition-colors hover:bg-zinc-50 sm:gap-4 dark:hover:bg-white/[0.02]"
      >
        {/* Icon */}
        <div className="mt-0.5 shrink-0 text-zinc-400 dark:text-zinc-500">
          {entry.type === "registered_agent" ? <Bot className="h-4 w-4" /> : <Key className="h-4 w-4" />}
        </div>

        {/* Body */}
        <div className="min-w-0 flex-1">
          <div className="mb-1.5 flex flex-wrap items-center gap-x-3 gap-y-1">
            <span className="truncate font-mono text-[13px] font-medium text-zinc-950 dark:text-white">{entry.name}</span>
            <RiskBadge level={entry.riskLevel} />
            <span className={`${ui.badge} py-0 text-[11px]`}>
              {entry.type === "registered_agent" ? "Agent" : "API key"}
            </span>
          </div>
          <ScoreBar score={entry.riskScore} />
          {entry.findings.length > 0 && (
            <p className="mt-1.5 text-[13px] text-zinc-600 dark:text-zinc-400">
              {entry.findings.length} finding{entry.findings.length !== 1 ? "s" : ""} — {entry.findings[0].title}
              {entry.findings.length > 1 ? ` +${entry.findings.length - 1} more` : ""}
            </p>
          )}
        </div>

        {/* Expand toggle */}
        <div className="shrink-0 text-zinc-400">
          {expanded ? <ChevronUp className="h-4 w-4" /> : <ChevronDown className="h-4 w-4" />}
        </div>
      </button>

      {/* Findings detail */}
      {expanded && entry.findings.length > 0 && (
        <div className="space-y-2 px-5 pb-4 sm:pl-12">
          {entry.findings.map((f, i) => (
            <div key={i} className={`${ui.inset} p-3 sm:p-4`}>
              <div className="mb-1.5 flex flex-wrap items-center gap-2">
                <span className="inline-flex items-center gap-1.5 font-mono text-[11px] font-medium text-zinc-600 dark:text-zinc-400">
                  <span className="h-1.5 w-1.5 rounded-full" style={{ background: riskColor(f.severity) }} />
                  {f.checkId} · {f.severity}
                </span>
                <span className="text-[14px] font-medium text-zinc-950 dark:text-white">{f.title}</span>
              </div>
              <p className="mb-2 text-[13px] text-zinc-600 dark:text-zinc-400">{f.description}</p>
              <div className="flex items-start gap-1.5 text-[13px] text-zinc-500">
                <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                <span>{f.remediation}</span>
              </div>
            </div>
          ))}
        </div>
      )}

      {expanded && entry.findings.length === 0 && (
        <div className="flex items-center gap-2 px-5 pb-4 text-[13px] text-zinc-600 sm:pl-12 dark:text-zinc-400">
          <CheckCircle className="h-4 w-4" style={{ color: DECISION_COLOR.allow }} /> No risk findings detected.
        </div>
      )}
    </div>
  );
}

export default function NHIPage() {
  const [nhis, setNhis] = useState<NHIEntry[]>([]);
  const [loading, setLoading] = useState(true);
  const [scanning, setScanning] = useState(false);
  const [filter, setFilter] = useState<RiskLevel | "all">("all");

  const buildNHIs = useCallback(async () => {
    const [agentsRes, keysRes] = await Promise.all([
      fetch("/api/agents"),
      fetch("/api/dashboard/keys"),
    ]);

    const agentData = agentsRes.ok ? await agentsRes.json() : { agents: [] };
    const keyData = keysRes.ok ? await keysRes.json() : { keys: [] };

    const entries: NHIEntry[] = [];

    // Registered agents
    for (const a of (agentData.agents as Agent[]) ?? []) {
      const base = {
        id: a.id,
        type: "registered_agent" as const,
        name: a.name,
        status: a.status,
        scopes: a.scopes ?? [],
        lastSeen: a.lastSeenAt ?? a.createdAt,
        createdAt: a.createdAt,
        agentType: a.agentType,
        ownerEmail: a.ownerEmail,
      };
      const { riskScore, riskLevel, findings } = scoreNHI(base);
      entries.push({ ...base, riskScore, riskLevel, findings });
    }

    // API keys
    for (const k of (keyData.keys as ApiKey[]) ?? []) {
      if (k.revoked) continue;
      const base = {
        id: k.id,
        type: "api_key" as const,
        name: k.name,
        status: "active",
        scopes: [],
        lastSeen: k.lastUsedAt,
        createdAt: k.createdAt,
        keyPrefix: k.keyPrefix,
        expiresAt: k.expiresAt,
      };
      const { riskScore, riskLevel, findings } = scoreNHI(base);
      entries.push({ ...base, riskScore, riskLevel, findings });
    }

    // Sort by risk score descending
    entries.sort((a, b) => b.riskScore - a.riskScore);
    return entries;
  }, []);

  useEffect(() => {
    buildNHIs().then(setNhis).finally(() => setLoading(false));
  }, [buildNHIs]);

  async function handleScan() {
    setScanning(true);
    const fresh = await buildNHIs();
    setNhis(fresh);
    setScanning(false);
  }

  const filtered = filter === "all" ? nhis : nhis.filter(n => n.riskLevel === filter);

  const counts = nhis.reduce((acc, n) => {
    acc[n.riskLevel] = (acc[n.riskLevel] ?? 0) + 1;
    return acc;
  }, {} as Record<string, number>);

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

  return (
    <div className="relative">
      <main className="mx-auto max-w-6xl px-5 py-10">
        {/* Header */}
        <div className="mb-8 flex flex-col justify-between gap-4 sm:flex-row sm:items-end">
          <div>
            <h1 className="text-[28px] font-semibold tracking-tight text-zinc-950 dark:text-white">Security</h1>
            <p className="mt-1 text-[14px] text-zinc-600 dark:text-zinc-400">
              Non-human identity posture — agents and API keys scored against the OWASP NHI top 10.
            </p>
          </div>
          <button onClick={handleScan} disabled={scanning} className={`${ui.btnSecondary} self-start sm:self-auto`}>
            <RefreshCw className={`h-4 w-4 ${scanning ? "animate-spin" : ""}`} />
            {scanning ? "Scanning…" : "Rescan"}
          </button>
        </div>

        {/* Risk summary cards */}
        <div className="mb-6 grid grid-cols-2 gap-4 sm:grid-cols-4">
          {(["critical", "high", "medium", "low"] as RiskLevel[]).map(level => {
            const cfg = RISK_CONFIG[level];
            const count = counts[level] ?? 0;
            const selected = filter === level;
            return (
              <button
                key={level}
                onClick={() => setFilter(f => f === level ? "all" : level)}
                aria-pressed={selected}
                className={`rounded-2xl border bg-white p-5 text-left transition-colors dark:bg-white/[0.02] ${
                  selected
                    ? "border-zinc-950 dark:border-white/60"
                    : "border-zinc-200 hover:border-zinc-300 dark:border-white/[0.08] dark:hover:border-white/[0.16]"
                }`}
              >
                <div className="flex items-center gap-2">
                  <span className="h-1.5 w-1.5 rounded-full" style={{ background: cfg.color }} />
                  <span className="text-[13px] text-zinc-600 dark:text-zinc-400">{cfg.label}</span>
                </div>
                <p className="mt-2 text-[30px] font-semibold tabular-nums tracking-tight text-zinc-950 dark:text-white">{count}</p>
                <p className="mt-1 text-[12px] text-zinc-500">{selected ? "Filtering — click to clear" : count === 1 ? "identity" : "identities"}</p>
              </button>
            );
          })}
        </div>

        {/* Filter chips */}
        <div className="mb-4 flex flex-wrap items-center gap-1.5">
          {([["all", "All"], ["critical", "Critical"], ["high", "High"], ["medium", "Medium"], ["low", "Low"], ["none", "Clean"]] as [string, string][]).map(([val, label]) => (
            <button
              key={val}
              onClick={() => setFilter(val as RiskLevel | "all")}
              className={`h-8 rounded-lg px-3 text-[13px] font-medium transition-colors ${
                filter === val
                  ? "bg-zinc-950 text-white dark:bg-white dark:text-zinc-950"
                  : "text-zinc-600 hover:bg-zinc-100 hover:text-zinc-950 dark:text-zinc-400 dark:hover:bg-white/[0.06] dark:hover:text-white"
              }`}
            >
              {label}
            </button>
          ))}
        </div>

        {/* NHI list */}
        {nhis.length === 0 ? (
          <div className={`${ui.card} px-6 py-14 text-center`}>
            <Shield className="mx-auto mb-3 h-5 w-5 text-zinc-400" />
            <p className="text-[15px] font-medium text-zinc-950 dark:text-white">No identities found</p>
            <p className="mx-auto mt-1 max-w-sm text-[14px] text-zinc-600 dark:text-zinc-400">
              Register an agent or create an API key to get started.
            </p>
            <div className="mt-5 flex justify-center gap-2">
              <a href="/agents" className={ui.btnPrimary}>Register an agent</a>
              <a href="/api-key" className={ui.btnSecondary}>Create an API key</a>
            </div>
          </div>
        ) : filtered.length === 0 ? (
          <div className={`${ui.card} px-6 py-14 text-center`}>
            <p className="text-[15px] font-medium text-zinc-950 dark:text-white">Nothing here</p>
            <p className="mt-1 text-[14px] text-zinc-600 dark:text-zinc-400">No identities in this risk category.</p>
            <button onClick={() => setFilter("all")} className={`${ui.btnSecondary} mt-5`}>
              Show all
            </button>
          </div>
        ) : (
          <div className={`${ui.card} divide-y overflow-hidden ${ui.divide}`}>
            {filtered.map(entry => <NHICard key={entry.id} entry={entry} />)}
          </div>
        )}

        {/* OWASP legend */}
        <div className={`${ui.inset} mt-6 p-5`}>
          <h3 className="mb-3 text-[14px] font-semibold text-zinc-950 dark:text-white">OWASP NHI checks active</h3>
          <div className="grid grid-cols-1 gap-2 text-[13px] text-zinc-600 sm:grid-cols-2 dark:text-zinc-400">
            {[
              ["NHI-01", "Improper offboarding — revoked/stale identities still active"],
              ["NHI-05", "Overprivileged — wildcard or admin-level scopes"],
              ["NHI-07", "Long-lived secrets — no expiry on API keys"],
              ["NHI-10", "No accountable owner assigned"],
            ].map(([id, desc]) => (
              <div key={id} className="flex items-start gap-2">
                <span className="shrink-0 font-mono text-[12px] font-medium text-zinc-950 dark:text-white">{id}</span>
                <span>{desc}</span>
              </div>
            ))}
          </div>
        </div>
      </main>
    </div>
  );
}
