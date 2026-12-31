// Pure NHI risk-scoring logic — no Node.js imports, safe to use in Client Components.
// DB-dependent functions (listAgents, createAgent, etc.) stay in lib/agents.ts.

export type RiskLevel = "critical" | "high" | "medium" | "low" | "none";

export interface NHIFinding {
  checkId: string;
  title: string;
  severity: "critical" | "high" | "medium" | "low";
  description: string;
  remediation: string;
}

export interface NHIEntry {
  id: string;
  type: "registered_agent" | "api_key";
  name: string;
  status: string;
  scopes: string[];
  riskScore: number;
  riskLevel: RiskLevel;
  findings: NHIFinding[];
  lastSeen: string | null;
  createdAt: string;
  agentType?: string;
  ownerEmail?: string;
  keyPrefix?: string;
  expiresAt?: string | null;
}

type ScoringInput = Omit<NHIEntry, "riskScore" | "riskLevel" | "findings">;

// ── COMBO-01: tools that together can leak data ─────────────────────────────

export type ToolCapability = "private_read" | "untrusted_input" | "egress";

/**
 * The engine's built-in patterns (engine/internal/nhi/posture.go), kept the
 * same by scripts/nhi-scoring.test.mjs. "destructive" is not part of this check.
 */
export const CAPABILITY_PATTERNS: Record<ToolCapability, readonly string[]> = {
  private_read: [
    "*secret*", "*vault*", "*credential*", "*password*", "*keychain*", "*.env*", "*.ssh*", "*private*",
    "*gmail*", "*inbox*", "read_email*", "email_read*", "get_email*", "list_email*", "search_email*",
    "mail_read*", "read_mail*", "read_file*", "file_read*", "fs_read*", "cat_file*", "db_read*", "db_query*",
    "sql_query*", "query_db*", "select_*", "database_read*", "database_query*", "crm_read*", "crm_get*",
    "customer_read*", "customer_db*", "user_read*", "read_user*", "get_user*", "drive_read*", "docs_read*",
    "slack_read*", "calendar_read*", "notes_read*", "kb_read*", "wiki_read*", "notion_read*", "jira_read*",
    "read_private*", "*_read_private*",
  ],
  untrusted_input: [
    "*web_fetch*", "*web_search*", "*web_browse*", "*web_scrape*", "*web_crawl*", "*web_read*", "fetch_url*",
    "url_fetch*", "fetch_page*", "fetch_web*", "get_url*", "load_url*", "browse*", "scrape*", "crawl*",
    "search_web*", "internet_search*", "http_get*", "rss_*", "feed_read*", "read_feed*", "*untrusted*",
    "external_fetch*", "external_read*", "read_issue*", "issue_read*", "github_issue*", "read_comment*",
    "comment_read*", "read_ticket*", "ticket_read*", "support_ticket*", "read_webpage*", "webpage_*",
    "html_fetch*",
  ],
  egress: [
    "send_*", "*_send", "*_send_*", "post", "post_*", "*_post", "*_post_*", "http_put*", "http_patch*",
    "http_request*", "http_call*", "http_send*", "*upload*", "*webhook*", "*exfil*", "email_send*",
    "compose_email*", "mail_send*", "smtp_*", "publish*", "*_publish", "notify*", "*_notify", "broadcast*",
    "tweet*", "git_push*", "push_*", "curl*", "wget*", "export_*", "*_export", "slack_message*",
    "slack_notify*", "discord_send*", "discord_post*", "teams_send*", "teams_post*",
  ],
};

/** A tool name as the engine matches it: separators become "_", camelCase is split when asked. */
function normalizeName(s: string, splitCamel: boolean): string {
  const t = s.normalize("NFKC");
  return (splitCamel ? t.replace(/([a-z0-9])([A-Z])/g, "$1_$2").replace(/([A-Z])([A-Z][a-z])/g, "$1_$2") : t)
    .toLowerCase()
    .replace(/[_\-.\s]+/g, "_");
}

function globMatches(pattern: string, name: string): boolean {
  const re = pattern.split("*").map((p) => p.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join(".*");
  return new RegExp(`^${re}$`, "s").test(name);
}

export function toolCapabilities(tool: string): ToolCapability[] {
  if (!tool.trim() || tool.trim() === "*") return [];
  const names = [true, false].map((split) => normalizeName(tool.trim(), split));
  return (Object.keys(CAPABILITY_PATTERNS) as ToolCapability[]).filter((c) =>
    CAPABILITY_PATTERNS[c].some((p) => names.some((n, i) => globMatches(normalizeName(p, i === 0), n))),
  );
}

/** isGated: the account's policy blocks, reviews or redirects every call to this tool. */
function exfiltrationPath(entry: ScoringInput, isGated: (tool: string) => boolean): NHIFinding | null {
  if (entry.type !== "registered_agent") return null;
  const can = (c: ToolCapability) => entry.scopes.filter((s) => toolCapabilities(s).includes(c));
  const reads = can("private_read");
  const inputs = can("untrusted_input");
  const egress = can("egress").filter((t) => !isGated(t));
  if (!reads.length || !inputs.length || !egress.length) return null;
  return {
    checkId: "COMBO-01",
    title: "Data Exfiltration Path",
    severity: "high",
    description: `"${entry.name}" can read private data (${reads.join(", ")}), read untrusted content (${inputs.join(", ")}) and send data out without review (${egress.join(", ")}). Text in the untrusted content could steer it into leaking the data.`,
    remediation: "Add a policy rule that sends the outgoing tools to human review, or split these tools between separate agents.",
  };
}

export function scoreNHI(entry: ScoringInput, isGated: (tool: string) => boolean = () => false): {
  riskScore: number;
  riskLevel: RiskLevel;
  findings: NHIFinding[];
} {
  const findings: NHIFinding[] = [];

  // NHI-01: Improper offboarding
  if (entry.status === "revoked" || entry.status === "suspended") {
    findings.push({
      checkId: "NHI-01",
      title: "Improper Offboarding",
      severity: "critical",
      description: `Identity "${entry.name}" has status "${entry.status}" but may still have active grants.`,
      remediation: "Rotate all credentials and verify downstream access has been revoked.",
    });
  }
  const lastSeenDate = entry.lastSeen ? new Date(entry.lastSeen) : null;
  const staleDays = lastSeenDate
    ? Math.floor((Date.now() - lastSeenDate.getTime()) / 86_400_000)
    : null;
  if (staleDays !== null && staleDays > 30 && entry.status === "active") {
    findings.push({
      checkId: "NHI-01",
      title: "Stale Identity Not Decommissioned",
      severity: "medium",
      description: `"${entry.name}" has had no activity in ${staleDays} days but remains active.`,
      remediation: "Review whether this identity is still needed. If not, revoke it.",
    });
  }

  // NHI-05: Overprivileged
  const wildcards = entry.scopes.filter(
    (s) => s === "*" || s.endsWith(":*") || s.endsWith("/*")
  );
  const adminScopes = entry.scopes.filter((s) =>
    /admin|:write$|:delete$|:manage$|root/i.test(s)
  );
  if (wildcards.length > 0) {
    findings.push({
      checkId: "NHI-05",
      title: "Overprivileged — Wildcard Scope",
      severity: "critical",
      description: `"${entry.name}" has wildcard scope(s): ${wildcards.join(", ")}.`,
      remediation: "Replace wildcards with minimum specific scopes.",
    });
  }
  if (adminScopes.length > 0) {
    findings.push({
      checkId: "NHI-05",
      title: "Overprivileged — Admin Scope",
      severity: "high",
      description: `"${entry.name}" holds admin/write/delete scope(s): ${adminScopes.join(", ")}.`,
      remediation: "Scope down to read-only where possible.",
    });
  }
  if (entry.scopes.length > 5) {
    findings.push({
      checkId: "NHI-05",
      title: "Scope Sprawl",
      severity: "medium",
      description: `"${entry.name}" has ${entry.scopes.length} scopes — increases blast radius.`,
      remediation: "Audit and remove unused scopes. Target ≤ 3 per identity.",
    });
  }

  // NHI-07: Long-lived secrets (API keys)
  if (entry.type === "api_key" && !entry.expiresAt) {
    findings.push({
      checkId: "NHI-07",
      title: "Long-Lived Secret — No Expiry",
      severity: "high",
      description: `API key "${entry.name}" has no expiry date.`,
      remediation: "Set a maximum 90-day expiry and enable rotation.",
    });
  }

  // NHI-10: No owner
  if (entry.type === "registered_agent" && !entry.ownerEmail) {
    findings.push({
      checkId: "NHI-10",
      title: "No Accountable Owner",
      severity: "medium",
      description: `Agent "${entry.name}" has no owner email set.`,
      remediation: "Assign an owner when registering agents.",
    });
  }

  const path = exfiltrationPath(entry, isGated);
  if (path) findings.push(path);

  // Compute score
  const weights: Record<string, number> = {
    critical: 1.0,
    high: 0.7,
    medium: 0.4,
    low: 0.15,
  };
  let total = 0;
  let maxW = 0;
  for (const f of findings) {
    const w = weights[f.severity] ?? 0;
    total += w;
    if (w > maxW) maxW = w;
  }
  let score = findings.length > 0 ? (total / findings.length + maxW) / 2 : 0;
  if (entry.status === "active" && staleDays !== null && staleDays > 30) score += 0.1;
  score = Math.min(1, score);

  const riskLevel: RiskLevel =
    score >= 0.8 ? "critical"
    : score >= 0.55 ? "high"
    : score >= 0.3 ? "medium"
    : score > 0 ? "low"
    : "none";

  return { riskScore: score, riskLevel, findings };
}
