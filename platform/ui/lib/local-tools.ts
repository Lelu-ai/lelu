// MCP servers and Skills that machines reported with `lelu-mcp audit --report`
// (#475), for the Security page of a self-hosted dashboard.
//
// Off unless LELU_DASHBOARD_LOCAL_TOOLS is on, and only for dashboard admins:
// the engine key the dashboard uses (LELU_API_KEY) is the admin key, which sees
// every tenant's machines. Leave it off on a multi-tenant deployment.

export interface LocalTool {
  id: string;
  host: string;
  agent: string;
  kind: string;
  name: string;
  source: string;
  launch: string;
  coverage: string;
  /** "enforced", "unenforced", or "stale" when no report has had it for 30 days. */
  status: string;
  lastSeen: string;
}

export interface LocalToolHost {
  host: string;
  enforced: number;
  unenforced: number;
  stale: number;
  /** Unenforced first. */
  tools: LocalTool[];
}

export interface LocalToolsConfig {
  enabled: boolean;
  engineUrl: string;
  apiKey: string;
}

export function localToolsConfig(env: Record<string, string | undefined> = process.env): LocalToolsConfig {
  return {
    enabled: ["on", "true", "1", "yes"].includes((env.LELU_DASHBOARD_LOCAL_TOOLS ?? "").trim().toLowerCase()),
    engineUrl: (env.LELU_ENGINE_URL ?? "http://localhost:8082").replace(/\/$/, ""),
    apiKey: env.LELU_API_KEY ?? "",
  };
}

const RANK: Record<string, number> = { unenforced: 0, stale: 1, enforced: 2 };

/** Groups the engine's GET /v1/nhi answer by machine, those with the most unenforced tools first. */
export function groupByHost(body: unknown): LocalToolHost[] {
  const nhis = (body as { nhis?: unknown } | null)?.nhis;
  const hosts = new Map<string, LocalToolHost>();
  for (const e of Array.isArray(nhis) ? (nhis as Record<string, unknown>[]) : []) {
    if (e.type !== "local_tool") continue;
    const s = (k: string) => (typeof e[k] === "string" ? (e[k] as string) : "");
    const host = hosts.get(s("host")) ?? { host: s("host"), enforced: 0, unenforced: 0, stale: 0, tools: [] };
    hosts.set(host.host, host);
    const status = s("status");
    if (status === "enforced" || status === "unenforced" || status === "stale") host[status]++;
    host.tools.push({
      id: s("id"), host: s("host"), agent: s("agent"), kind: s("kind"), name: s("name"),
      source: s("source"), launch: s("launch"), coverage: s("coverage"), status, lastSeen: s("last_seen"),
    });
  }
  for (const h of hosts.values()) {
    h.tools.sort((a, b) => (RANK[a.status] ?? 0) - (RANK[b.status] ?? 0) || a.agent.localeCompare(b.agent) || a.name.localeCompare(b.name));
  }
  return [...hosts.values()].sort((a, b) => b.unenforced - a.unenforced || a.host.localeCompare(b.host));
}

export async function listLocalTools(cfg: LocalToolsConfig): Promise<LocalToolHost[]> {
  let res: Response;
  try {
    res = await fetch(`${cfg.engineUrl}/v1/nhi`, { headers: { Authorization: `Bearer ${cfg.apiKey}` }, cache: "no-store" });
  } catch {
    throw new Error("The engine could not be reached.");
  }
  if (!res.ok) throw new Error(`The engine answered ${res.status}.`);
  return groupByHost(await res.json().catch(() => null));
}
