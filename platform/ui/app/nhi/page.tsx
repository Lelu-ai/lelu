"use client";

import { useMemo, useState } from "react";
import Link from "next/link";
import { CheckCircle, Info, ChevronDown, ChevronUp, Bot, Key } from "lucide-react";
import { Badge } from "@/components/Badge";
import { fmt } from "@/components/app/charts";
import { EventDetail } from "@/components/app/EventDetail";
import { LocalToolsPanel } from "@/components/app/LocalToolsPanel";
import { btnSm, Drawer, EmptyState, ErrorState, linkCls, Page, PageHeader, Panel, Segmented, SkeletonRows, TimeAgo, useApi } from "@/components/app/kit";
import type { ActivityResponse, DashboardEvent } from "@/lib/activity";
import { classifyDecision, KIND_INFO } from "@/lib/decision-explain";
import { type NHIEntry, type RiskLevel, scoreNHI } from "@/lib/nhi-scoring";
import { evaluateRules, type MatchRule } from "@/lib/policy-match";
import { DECISION_COLOR, ui } from "@/lib/ui";
import { cn } from "@/lib/utils";

type AgentStatus = "active" | "suspended" | "revoked";
interface ApiKey { id: string; name: string; keyPrefix: string; createdAt: string; lastUsedAt: string | null; expiresAt: string | null; revoked: boolean; }
interface ActivePolicy { rules: MatchRule[]; isActive: boolean; createdAt: string; }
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
        type="button"
        aria-expanded={expanded}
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

const lastEvents = (q: string) => `/api/dashboard/events?calls=1&decision=denied&range=30d&limit=25&q=${encodeURIComponent(q)}`;

function buildEntries(agents: Agent[], keys: ApiKey[], seen: Map<string, string>, policies: ActivePolicy[]): NHIEntry[] {
  // Calls are checked against active policies, oldest first; the first matching rule decides.
  const rules = policies.filter((p) => p.isActive).sort((a, b) => a.createdAt.localeCompare(b.createdAt)).flatMap((p) => p.rules);
  const isGated = (tool: string) => (evaluateRules(rules, tool)?.decision ?? "allow") !== "allow";
  const agentEntries = agents.map((a) => ({
    id: a.id,
    type: "registered_agent" as const,
    name: a.name,
    status: a.status,
    scopes: a.scopes ?? [],
    lastSeen: seen.get(a.name) ?? a.lastSeenAt ?? a.createdAt,
    createdAt: a.createdAt,
    agentType: a.agentType,
    ownerEmail: a.ownerEmail,
  }));
  const keyEntries = keys.filter((k) => !k.revoked).map((k) => ({
    id: k.id,
    type: "api_key" as const,
    name: k.name,
    status: "active",
    scopes: [],
    lastSeen: k.lastUsedAt,
    createdAt: k.createdAt,
    keyPrefix: k.keyPrefix,
    expiresAt: k.expiresAt,
  }));
  return [...agentEntries, ...keyEntries].map((e) => ({ ...e, ...scoreNHI(e, isGated) })).sort((a, b) => b.riskScore - a.riskScore);
}

export default function SecurityPage() {
  const agents = useApi<{ agents: Agent[] }>("/api/agents");
  const keys = useApi<{ keys: ApiKey[] }>("/api/dashboard/keys");
  const policies = useApi<{ policies: ActivePolicy[] }>("/api/policies");
  const activity = useApi<ActivityResponse>("/api/dashboard/activity?range=30d", 30_000);
  const injections = useApi<{ events: DashboardEvent[] }>(lastEvents("prompt injection"), 15_000);
  const destructive = useApi<{ events: DashboardEvent[] }>(lastEvents("destructive"), 15_000);
  const [filter, setFilter] = useState<RiskLevel | "all">("all");
  const [selected, setSelected] = useState<DashboardEvent | null>(null);

  const entries = useMemo(
    () => agents.data && keys.data && policies.data ? buildEntries(agents.data.agents, keys.data.keys, new Map(activity.data?.actors.map((a) => [a.name, a.lastSeen])), policies.data.policies) : null,
    [agents.data, keys.data, policies.data, activity.data],
  );
  const events = useMemo(() => {
    if (!injections.data || !destructive.data) return null;
    const all = new Map([...injections.data.events, ...destructive.data.events].map((e) => [e.id, e]));
    return [...all.values()]
      .filter((e) => KIND_INFO[classifyDecision(e.decision, e.reason)].security)
      .sort((a, b) => b.createdAt.localeCompare(a.createdAt))
      .slice(0, 12);
  }, [injections.data, destructive.data]);
  const eventsError = injections.error || destructive.error;
  const identityError = agents.error || keys.error || policies.error;
  const count = (k: string) => activity.data?.kinds.find((x) => x.kind === k)?.count ?? 0;
  const shown = entries?.filter((e) => filter === "all" || e.riskLevel === filter) ?? [];
  const levels = (["critical", "high", "medium", "low", "none"] as RiskLevel[]).map((l) => ({ level: l, n: entries?.filter((e) => e.riskLevel === l).length ?? 0 }));

  return (
    <Page>
      <PageHeader title="Security" sub="Attacks and dangerous actions Lelu stopped, and the agents and keys that carry the most risk." />

      <Panel
        flush
        className="mb-4"
        title="Blocked threats"
        sub={activity.data ? `Last 30 days: ${fmt(count("injection"))} prompt ${count("injection") === 1 ? "injection" : "injections"}, ${fmt(count("destructive"))} destructive ${count("destructive") === 1 ? "action" : "actions"}` : "Last 30 days"}
        right={<Link href="/audit?decision=denied&range=30d" className={linkCls}>All denied calls</Link>}
      >
        {events === null ? (eventsError
          ? <ErrorState message={eventsError} onRetry={() => { injections.reload(); destructive.reload(); }} />
          : <SkeletonRows rows={4} />
        ) : events.length === 0 ? <EmptyState title="No threats in the last 30 days" body="Prompt injections and attempts to delete data or run commands show up here." /> : (
          <ol className="px-4 py-3 sm:px-5">
            {events.map((e, i) => {
              const kind = classifyDecision(e.decision, e.reason);
              return (
                <li key={e.id} className="relative">
                  {i < events.length - 1 && <span aria-hidden className="absolute bottom-[-12px] left-[4px] top-[26px] w-px bg-zinc-200 dark:bg-white/[0.1]" />}
                  <button type="button" onClick={() => setSelected(e)} className="flex w-full items-start gap-3.5 rounded-lg py-2 text-left">
                    <span aria-hidden className="mt-[7px] h-[9px] w-[9px] shrink-0 rounded-full" style={{ background: kind === "injection" ? DECISION_COLOR.deny : DECISION_COLOR.human_review }} />
                    <span className="min-w-0 flex-1 text-[13.5px] text-zinc-600 dark:text-zinc-400">
                      <span className="font-medium text-zinc-950 dark:text-white">{KIND_INFO[kind].label}</span> from {e.actor}, calling <code className="break-all font-mono text-[12.5px] text-zinc-800 dark:text-zinc-200">{e.action}</code>
                    </span>
                    <span className="hidden sm:block"><Badge decision={e.decision} /></span>
                    <TimeAgo at={e.createdAt} className="w-14 pt-0.5 text-right text-[12px] text-zinc-500" />
                  </button>
                </li>
              );
            })}
          </ol>
        )}
      </Panel>

      <Panel flush title="Agents and keys by risk" sub="Scored against four checks from the OWASP non-human identity top 10, and for tools that together could leak data">
        {entries === null ? (identityError
          ? <ErrorState message={identityError} onRetry={() => { agents.reload(); keys.reload(); policies.reload(); }} />
          : <SkeletonRows />
        ) : entries.length === 0 ? (
          <EmptyState title="Nothing to score yet" body="Register an agent or create an API key and its risk shows up here.">
            <Link href="/agents?new=1" className={cn(ui.btnPrimary, btnSm)}>Register an agent</Link>
            <Link href="/api-key?new=1" className={cn(ui.btnSecondary, btnSm)}>Create an API key</Link>
          </EmptyState>
        ) : (
          <>
            <div className="no-scrollbar overflow-x-auto border-b border-zinc-200 px-4 py-3 sm:px-5 dark:border-white/[0.06]">
              <Segmented label="Risk level" value={filter} onChange={setFilter} options={[{ value: "all" as const, label: `All ${entries.length}` }, ...levels.map((l) => ({ value: l.level, label: `${l.level === "none" ? "Clean" : RISK_CONFIG[l.level].label} ${l.n}` }))]} />
            </div>
            {shown.length === 0
              ? <EmptyState title="None at this level" />
              : <div className={`divide-y ${ui.divide}`}>{shown.map((e) => <NHICard key={e.id} entry={e} />)}</div>}
          </>
        )}
      </Panel>

      <LocalToolsPanel />

      <dl className="mt-5 grid gap-x-8 gap-y-2 text-[13px] text-zinc-600 sm:grid-cols-2 dark:text-zinc-400">
        {[
          ["NHI-01", "Suspended, revoked or unused for 30 days"],
          ["NHI-05", "Wildcard, admin or too many scopes"],
          ["NHI-07", "API keys that never expire"],
          ["NHI-10", "Agents with no owner"],
          ["COMBO-01", "Can read private data, read untrusted content and send data out without review"],
        ].map(([id, text]) => (
          <div key={id} className="flex gap-3"><dt className="shrink-0 font-mono text-[12px] leading-5 text-zinc-950 dark:text-white">{id}</dt><dd>{text}</dd></div>
        ))}
      </dl>

      <Drawer open={!!selected} onClose={() => setSelected(null)} title="Blocked threat">{selected && <EventDetail event={selected} />}</Drawer>
    </Page>
  );
}
