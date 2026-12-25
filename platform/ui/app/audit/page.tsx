import { Suspense } from "react";
import { ActivityView, type LogIntegrity } from "@/components/app/ActivityView";
import { getAuditChainHead } from "@/lib/audit";
import { signingStatus } from "@/lib/audit-chain";
import { getCurrentUser } from "@/lib/auth";

export default async function AuditPage() {
  const user = await getCurrentUser();
  const head = user ? await getAuditChainHead(user.userId).catch(() => null) : null;
  const signing = signingStatus();
  const log: LogIntegrity = {
    kid: signing.signing === "enabled" ? signing.kid : null,
    startedAt: head ? new Date(head.started_at).toISOString().slice(0, 10) : null,
  };
  return <Suspense><ActivityView log={log} /></Suspense>;
}
