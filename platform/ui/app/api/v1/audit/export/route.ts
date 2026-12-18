import { NextRequest, NextResponse } from "next/server";
import { validateApiKey } from "@/lib/apikeys";
import { getAuditChainHead, listChainEvents, toReceiptEvent } from "@/lib/audit";
import { signingStatus } from "@/lib/audit-chain";
import { getCurrentUser } from "@/lib/auth";
import { PLANS } from "@/lib/billing/plans";
import { getUserPlan } from "@/lib/quota";

// GET /api/v1/audit/export: the caller's hash-chained audit log as JSON
// lines, oldest first, in the engine's receipt format, so it is checked with
//   lelu-cli audit verify hosted-audit.jsonl \
//     --jwks https://<host>/api/v1/audit/jwks --high-water <X-Lelu-Audit-Head-Seq>
//
// Auth: an API key (Bearer), or the dashboard session. after_seq (optional)
// starts after that sequence number, for incremental exports; verify such a
// segment with --genesis-prev-hash set to the last hash you already hold.
// Events from before the chain existed (legacy) are not included.
export const dynamic = "force-dynamic";

const BATCH = 1000;

export async function GET(req: NextRequest) {
  let userId: string | null = null;
  let isSandbox = false;
  const authHeader = req.headers.get("authorization");
  if (authHeader) {
    if (!authHeader.startsWith("Bearer ")) {
      return NextResponse.json({ error: "Invalid Authorization header. Use: Bearer <api_key>" }, { status: 401 });
    }
    const apiKey = authHeader.slice(7).trim();
    if (apiKey.startsWith("lelu_sk_sandbox_")) {
      isSandbox = true;
    } else {
      const result = await validateApiKey(apiKey);
      if (!result) return NextResponse.json({ error: "Invalid or revoked API key." }, { status: 401 });
      userId = result.userId;
    }
  } else {
    userId = (await getCurrentUser())?.userId ?? null;
    if (!userId) return NextResponse.json({ error: "Sign in, or send an API key as Bearer <api_key>." }, { status: 401 });
  }

  const afterParam = new URL(req.url).searchParams.get("after_seq");
  const afterSeq = afterParam === null || afterParam === "" ? 0 : Number(afterParam);
  if (!Number.isSafeInteger(afterSeq) || afterSeq < 0) {
    return NextResponse.json({ error: "'after_seq' must be a non-negative integer." }, { status: 400 });
  }

  const chainId = isSandbox ? "sandbox" : (userId as string);
  let head: Awaited<ReturnType<typeof getAuditChainHead>>;
  let sinceDays: number | null = null;
  try {
    head = await getAuditChainHead(chainId);
    if (userId) sinceDays = PLANS[await getUserPlan(userId)].auditRetentionDays;
  } catch (err) {
    console.error("[api/v1/audit/export]", err);
    return NextResponse.json({ error: "Failed to export audit events." }, { status: 500 });
  }
  // Events up to the head as it is now; later ones belong to the next export.
  const headSeq = head?.seq ?? 0;
  const signing = signingStatus();

  const encoder = new TextEncoder();
  let cursor = afterSeq;
  const body = new ReadableStream<Uint8Array>({
    async pull(controller) {
      try {
        const rows = cursor >= headSeq ? [] : await listChainEvents({ chainId, afterSeq: cursor, upToSeq: headSeq, sinceDays, limit: BATCH });
        if (rows.length === 0) {
          controller.close();
          return;
        }
        cursor = rows[rows.length - 1].seq as number;
        controller.enqueue(encoder.encode(rows.map((r) => `${JSON.stringify(toReceiptEvent(r))}\n`).join("")));
      } catch (err) {
        console.error("[api/v1/audit/export]", err);
        // A cut export is reported by the verifier (--high-water).
        controller.error(err);
      }
    },
  });

  return new NextResponse(body, {
    headers: {
      "Content-Type": "application/x-ndjson; charset=utf-8",
      "Content-Disposition": `attachment; filename="lelu-audit-${isSandbox ? "sandbox" : "account"}.jsonl"`,
      "Cache-Control": "no-store",
      "X-Lelu-Audit-Chain-Id": chainId,
      "X-Lelu-Audit-Head-Seq": String(headSeq),
      "X-Lelu-Audit-Head-Hash": head?.hash ?? "",
      "X-Lelu-Audit-Signing": signing.signing === "enabled" ? `enabled; kid=${signing.kid}` : `disabled; reason=${signing.reason}`,
      ...(sinceDays ? { "X-Lelu-Audit-History-Days": String(sinceDays) } : {}),
    },
  });
}
