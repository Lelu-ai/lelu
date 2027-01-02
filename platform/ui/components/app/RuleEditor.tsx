"use client";

import { ArrowDown, ArrowUp, Plus, X } from "lucide-react";
import { iconBtn } from "@/components/app/kit";
import { engineNote, type MatchRule, patternError, type RuleDecision } from "@/lib/policy-match";
import { DECISION_COLOR, ui } from "@/lib/ui";
import { cn } from "@/lib/utils";

export const DECISION_LABEL: Record<RuleDecision, string> = { allow: "Allow", deny: "Deny", human_review: "Human review", compute: "Redirect" };
export const newRule = (r: Partial<MatchRule> = {}): MatchRule => ({ id: Math.random().toString(36).slice(2, 10), pattern: "", decision: "deny", reason: "", ...r });
export const rulesInvalid = (rules: readonly MatchRule[]) => rules.some((r) => patternError(r.pattern));

const field = cn(ui.input, "h-9 text-[13px] dark:bg-[#0E0F14]");

/** Ordered rules: the first match decides, so order is part of the policy. */
export function RuleEditor({ rules, onChange, showErrors }: { rules: MatchRule[]; onChange: (r: MatchRule[]) => void; showErrors: boolean }) {
  const patch = (id: string, p: Partial<MatchRule>) => onChange(rules.map((r) => (r.id === id ? { ...r, ...p } : r)));
  const move = (i: number, by: number) => { const next = [...rules]; [next[i], next[i + by]] = [next[i + by], next[i]]; onChange(next); };
  return (
    <div>
      <ol className="space-y-2">
        {rules.map((r, i) => {
          const problem = patternError(r.pattern);
          const error = problem && (showErrors || r.pattern) ? problem : null;
          return (
            <li key={r.id} className={cn(ui.inset, "relative py-3 pl-4 pr-2")}>
              <span aria-hidden className="absolute inset-y-3 left-0 w-[3px] rounded-r" style={{ background: DECISION_COLOR[r.decision] }} />
              <div className="flex items-start gap-2">
                <div className="grid min-w-0 flex-1 gap-2 sm:grid-cols-[minmax(0,1fr)_140px]">
                  <input value={r.pattern} onChange={(e) => patch(r.id, { pattern: e.target.value })} maxLength={256} aria-label={`Rule ${i + 1} pattern`} aria-invalid={!!error} placeholder="Tool name pattern, like delete|drop" spellCheck={false} className={cn(field, "font-mono", error && "border-red-500 dark:border-red-500/60")} />
                  <select value={r.decision} onChange={(e) => patch(r.id, { decision: e.target.value as RuleDecision })} aria-label={`Rule ${i + 1} decision`} className={field}>
                    {(Object.keys(DECISION_LABEL) as RuleDecision[]).map((d) => <option key={d} value={d}>{DECISION_LABEL[d]}</option>)}
                  </select>
                  <input value={r.reason} onChange={(e) => patch(r.id, { reason: e.target.value })} maxLength={500} aria-label={`Rule ${i + 1} reason`} placeholder="Reason your agent is given" className={cn(field, "sm:col-span-2")} />
                </div>
                <div className="flex flex-col sm:flex-row">
                  <button type="button" disabled={i === 0} onClick={() => move(i, -1)} aria-label={`Move rule ${i + 1} up`} className={iconBtn}><ArrowUp className="h-3.5 w-3.5" /></button>
                  <button type="button" disabled={i === rules.length - 1} onClick={() => move(i, 1)} aria-label={`Move rule ${i + 1} down`} className={iconBtn}><ArrowDown className="h-3.5 w-3.5" /></button>
                  <button type="button" onClick={() => onChange(rules.filter((x) => x.id !== r.id))} aria-label={`Remove rule ${i + 1}`} className={iconBtn}><X className="h-3.5 w-3.5" /></button>
                </div>
              </div>
              {error ? <p role="alert" className="mt-2 text-[12px] text-red-600 dark:text-red-400">{error}</p>
                : engineNote(r.pattern) && <p className="mt-2 text-[12px] text-zinc-500">{engineNote(r.pattern)}</p>}
            </li>
          );
        })}
      </ol>
      <button type="button" onClick={() => onChange([...rules, newRule()])} className={cn(ui.btnSecondary, "mt-3 h-8 px-3 text-[13px]")}><Plus className="h-3.5 w-3.5" /> Add rule</button>
    </div>
  );
}
