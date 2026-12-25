import { NextRequest, NextResponse } from "next/server";
import { getCurrentUser } from "@/lib/auth";
import { getAgent, setAgentStatus } from "@/lib/agents";

type Params = { params: Promise<{ id: string }> };

/** Undoes a suspension. Revoking is permanent, so a revoked agent stays revoked. */
export async function POST(_req: NextRequest, { params }: Params) {
  const session = await getCurrentUser();
  if (!session) return NextResponse.json({ error: "Unauthorized" }, { status: 401 });

  const { id } = await params;
  const agent = await getAgent(id, session.userId);
  if (!agent) return NextResponse.json({ error: "Agent not found" }, { status: 404 });
  if (agent.status === "revoked") {
    return NextResponse.json({ error: "A revoked agent can't be reactivated. Register it again." }, { status: 409 });
  }
  await setAgentStatus(id, session.userId, "active");
  return NextResponse.json({ success: true, status: "active" });
}
