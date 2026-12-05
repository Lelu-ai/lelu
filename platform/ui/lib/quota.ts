import { db, ensureSchema } from "./db";
import { decideQuota, monthRange, normalizePlan, PLANS, type PlanId, type QuotaDecision } from "./billing/plans";

// Monthly authorize-call quotas. The numbers live in lib/billing/plans.ts.
// Free stops at its limit; paid plans keep going and the extra calls are
// billed at the end of the month (lib/billing/overage.ts). Agents and team
// members are unlimited on every plan: pricing is per call, not per seat.

// Count of live (non-sandbox) authorize calls a user made in [from, to),
// computed on demand from lelu_audit_events rather than a separate counter
// table, which avoids write-amplification on the hot authorize path.
export async function countLiveCalls(userId: string, from: Date, to: Date): Promise<number> {
  await ensureSchema();
  const sql = db();
  const rows = await sql`
    SELECT COUNT(*) AS count
    FROM lelu_audit_events
    WHERE user_id = ${userId}
      AND mode = 'live'
      AND created_at >= ${from}
      AND created_at < ${to}
  `;
  return Number(rows[0]?.count ?? 0);
}

// Current calendar-month (UTC) count of live authorize calls for a user.
export async function getMonthlyUsage(userId: string): Promise<number> {
  const { start, end } = monthRange(new Date());
  return countLiveCalls(userId, start, end);
}

export interface UserPlan {
  plan: PlanId;
  /** Per-account monthly call volume, or null for the plan's own amount. */
  callLimitOverride: number | null;
}

export async function getUserPlanInfo(userId: string): Promise<UserPlan> {
  await ensureSchema();
  const sql = db();
  const rows = await sql`SELECT plan, call_limit_override FROM lelu_users WHERE id = ${userId}`;
  const override = rows[0]?.call_limit_override;
  return {
    plan: normalizePlan(rows[0]?.plan as string | undefined),
    callLimitOverride: override === null || override === undefined ? null : Number(override),
  };
}

export async function getUserPlan(userId: string): Promise<PlanId> {
  return (await getUserPlanInfo(userId)).plan;
}

export type QuotaStatus = QuotaDecision;

// Checks whether a user may make another authorize call this month. Call
// before proxying a request to the engine, never after, since the point is to
// avoid engine load for requests that shouldn't happen.
export async function checkQuota(userId: string): Promise<QuotaStatus> {
  const [info, used] = await Promise.all([getUserPlanInfo(userId), getMonthlyUsage(userId)]);
  return decideQuota(info.plan, used, info.callLimitOverride);
}

export interface QuotaReservation extends QuotaStatus {
  /**
   * Gives the reserved call back. Call it when the request ends without being
   * served (engine unreachable or erroring), so failed calls don't use up the
   * month. Safe to call more than once; a no-op when nothing was reserved.
   */
  release(): Promise<void>;
}

const NOOP = async () => {};

/**
 * Like checkQuota, but safe under concurrency for plans that stop at their
 * limit (Free). checkQuota counts audit rows, which are written after the
 * response, so N parallel calls all see the same count and all pass. Here
 * the call is reserved first with one atomic increment of
 * lelu_call_counters, so exactly the calls left in the month get through.
 *
 * Plans that bill overage never stop, so they keep the cheaper read-only
 * check and no counter write on the hot path.
 */
export async function reserveQuota(userId: string): Promise<QuotaReservation> {
  const info = await getUserPlanInfo(userId);
  if (PLANS[info.plan].overage) {
    const used = await getMonthlyUsage(userId);
    return { ...decideQuota(info.plan, used, info.callLimitOverride), release: NOOP };
  }

  const sql = db();
  const { start, end } = monthRange(new Date());
  // Increment this month's counter; on the first call of the month it is
  // created, seeded from the audit log so calls made before the counter
  // existed still count.
  let rows = await sql`
    UPDATE lelu_call_counters SET used = used + 1
    WHERE user_id = ${userId} AND period_start = ${start}
    RETURNING used
  `;
  if (rows.length === 0) {
    rows = await sql`
      INSERT INTO lelu_call_counters (user_id, period_start, used)
      VALUES (
        ${userId}, ${start},
        (SELECT COUNT(*) FROM lelu_audit_events
          WHERE user_id = ${userId} AND mode = 'live'
            AND created_at >= ${start} AND created_at < ${end}) + 1
      )
      ON CONFLICT (user_id, period_start) DO UPDATE SET used = lelu_call_counters.used + 1
      RETURNING used
    `;
  }
  const usedAfter = Number(rows[0]?.used ?? 1);

  let released = false;
  const release = async () => {
    if (released) return;
    released = true;
    try {
      await sql`
        UPDATE lelu_call_counters SET used = GREATEST(used - 1, 0)
        WHERE user_id = ${userId} AND period_start = ${start}
      `;
    } catch (err) {
      console.error("[quota] release failed", err);
    }
  };

  // `used` is the count before this call, as checkQuota reports it.
  const decision = decideQuota(info.plan, usedAfter - 1, info.callLimitOverride);
  // A refused call was never served: hand the slot straight back.
  if (!decision.allowed) await release();
  return { ...decision, release };
}
