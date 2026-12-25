"use client";

import { Suspense, useEffect, useMemo, useState } from "react";
import { useSearchParams } from "next/navigation";
import Link from "next/link";
import { ArrowLeft, ArrowRight } from "lucide-react";
import { Badge } from "@/components/Badge";
import { fmt, Mix } from "@/components/app/charts";
import { api, btnSm, cardCls, EmptyState, ErrorState, errorMessage, FormError, linkCls, Page, PageHeader, Panel, Skeleton, SkeletonRows, useApi, useToast } from "@/components/app/kit";
import { newRule, RuleEditor, rulesInvalid } from "@/components/app/RuleEditor";
import type { ActivityResponse } from "@/lib/activity";
import type { Policy } from "@/lib/policies";
import { type MatchRule, replayRules } from "@/lib/policy-match";
import { normalizeStoredRules } from "@/lib/policy-yaml";
import { ui } from "@/lib/ui";
import { cn } from "@/lib/utils";

const NEW = "new";

/** Edit rules beside what they would have done to the account's real calls, then save. */
function Preview() {
  const params = useSearchParams();
  const toast = useToast();
  const policies = useApi<{ policies: Policy[] }>("/api/policies");
  const activity = useApi<ActivityResponse>("/api/dashboard/activity?range=30d");
  const [target, setTarget] = useState<string | null>(null);
  const [name, setName] = useState("");
  const [rules, setRules] = useState<MatchRule[]>([]);
  const [saved, setSaved] = useState("[]");
  const [tried, setTried] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  function load(id: string, list: Policy[]) {
    const p = list.find((x) => x.id === id);
    const next = p ? normalizeStoredRules(p.rules) : [newRule({ pattern: "delete|drop", reason: "Destructive operations are blocked." })];
    setTarget(p ? p.id : NEW);
    setName(p?.name ?? "");
    setRules(next);
    setSaved(p ? JSON.stringify(next) : "");
    setTried(false);
    setError("");
  }
  const wanted = params.get("policy");
  useEffect(() => {
    if (policies.data && target === null) load(wanted ?? policies.data.policies[0]?.id ?? NEW, policies.data.policies);
  }, [policies.data, target, wanted]);

  const invalid = rulesInvalid(rules);
  const dirty = JSON.stringify(rules) !== saved;
  const history = activity.data?.actions;
  const replay = useMemo(() => (history ? replayRules(rules, history) : null), [rules, history]);

  async function save() {
    setTried(true);
    if (invalid || (target === NEW && !name.trim())) return;
    setBusy(true);
    setError("");
    try {
      const { policy } = await api<{ policy: Policy }>(target === NEW ? "/api/policies" : `/api/policies/${target}`, {
        method: target === NEW ? "POST" : "PUT",
        body: target === NEW ? { name: name.trim(), description: "", rules } : { rules },
      });
      policies.setData((d) => ({ policies: target === NEW ? [policy, ...d.policies] : d.policies.map((p) => (p.id === policy.id ? policy : p)) }));
      setTarget(policy.id);
      setName(policy.name);
      setSaved(JSON.stringify(rules));
      toast(`${policy.name} saved`);
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Page>
      <Link href="/policies" className={cn(linkCls, "mb-4 inline-flex items-center gap-1.5")}><ArrowLeft className="h-3.5 w-3.5" /> Policies</Link>
      <PageHeader title="Preview a change" sub="Edit rules and see how they would have decided your real calls from the last 30 days. Nothing changes until you save.">
        <button type="button" onClick={save} disabled={busy || !dirty || target === null} className={cn(ui.btnPrimary, btnSm)}>{busy ? "Saving…" : target === NEW ? "Create policy" : "Save changes"}</button>
      </PageHeader>
      {policies.error && !policies.data ? <Panel><ErrorState message={policies.error} onRetry={policies.reload} /></Panel> : target === null ? <Skeleton className="h-80" /> : (
        <div className="grid items-start gap-4 lg:grid-cols-2">
          <Panel title="Rules" right={
            <select aria-label="Policy to edit" value={target} onChange={(e) => { if (!dirty || window.confirm("Discard your unsaved changes?")) load(e.target.value, policies.data?.policies ?? []); }} className={cn(ui.input, "h-8 max-w-[220px] text-[13px] dark:bg-[#0E0F14]")}>
              {policies.data?.policies.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}<option value={NEW}>New policy</option>
            </select>
          }>
            {error && <div className="mb-3"><FormError>{error}</FormError></div>}
            {target === NEW && (
              <div className="mb-3"><input value={name} onChange={(e) => setName(e.target.value)} maxLength={64} aria-label="Policy name" aria-invalid={tried && !name.trim()} placeholder="Policy name" className={cn(ui.input, "h-9 text-[13px]")} />{tried && !name.trim() && <p role="alert" className="mt-1.5 text-[12px] text-red-600 dark:text-red-400">Give the policy a name.</p>}</div>
            )}
            <RuleEditor rules={rules} onChange={setRules} showErrors={tried} />
          </Panel>

          <div className="min-w-0 space-y-4">
            {activity.error && !activity.data ? <Panel><ErrorState message={activity.error} onRetry={activity.reload} /></Panel> : !replay ? <Panel flush><SkeletonRows /></Panel> : replay.calls === 0 ? (
              <Panel><EmptyState title="No calls to replay yet" body="Once your agents make calls, you can test changes against them here."><Link href="/connect" className={cn(ui.btnSecondary, btnSm)}>Connect an agent</Link></EmptyState></Panel>
            ) : (
              <>
                <section aria-live="polite" className={cn(cardCls, "p-5")}>
                  <p className="text-[17px] font-semibold tracking-tight text-zinc-950 dark:text-white">{replay.changed === 0 ? "No decision would change" : `${fmt(replay.changed)} of ${fmt(replay.calls)} calls would change`}</p>
                  <p className="mt-1 text-[13.5px] leading-relaxed text-zinc-600 dark:text-zinc-400">
                    {replay.newlyBlocked > 0 && `${fmt(replay.newlyBlocked)} that ran would be stopped. `}
                    {replay.newlyAllowed > 0 && `${fmt(replay.newlyAllowed)} that were stopped would be allowed. `}
                    {replay.unmatched > 0 && `${fmt(replay.unmatched)} match no rule and would be denied.`}
                  </p>
                  <p className="mt-3 text-[12.5px] leading-relaxed text-zinc-500">This compares tool names only. The engine also checks confidence and scans for prompt injection, and those checks would still stop calls your rules allow.</p>
                </section>
                <Panel flush title="By tool" sub="What happened, then what these rules would decide">
                  <ul className={cn("max-h-[520px] divide-y overflow-y-auto", ui.divide)}>
                    {replay.rows.map((r) => (
                      <li key={r.action} className="grid grid-cols-[minmax(0,1fr)_64px_14px_104px] items-center gap-3 px-4 py-2.5 sm:px-5">
                        <div className="min-w-0"><p className="truncate font-mono text-[13px] text-zinc-950 dark:text-white">{r.action}</p><p className="text-[12px] tabular-nums text-zinc-500">{r.changed ? `${fmt(r.changed)} of ${fmt(r.calls)} change` : `${fmt(r.calls)} unchanged`}</p></div>
                        <Mix counts={{ allowed: r.before.allow, denied: r.before.deny, humanReview: r.before.human_review, compute: r.before.compute }} />
                        <ArrowRight aria-label="becomes" className="h-3.5 w-3.5 text-zinc-500" />
                        <span><Badge decision={r.after} /></span>
                      </li>
                    ))}
                  </ul>
                </Panel>
              </>
            )}
          </div>
        </div>
      )}
    </Page>
  );
}

export default function PolicySafetyPage() {
  return <Suspense><Preview /></Suspense>;
}
