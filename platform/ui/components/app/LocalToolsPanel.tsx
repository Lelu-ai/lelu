"use client";

import { EmptyState, ErrorState, Panel, TimeAgo, useApi } from "@/components/app/kit";
import type { LocalTool, LocalToolHost } from "@/lib/local-tools";
import { DECISION_COLOR, ui } from "@/lib/ui";
import { visibleText } from "@/lib/visible-text";

const COVERAGE: Record<string, string> = {
  proxy: "Lelu's proxy",
  hook: "Lelu's hook",
  hook_shadow: "Hook in shadow mode",
  lelu: "Lelu's own server",
  none: "Nothing",
};

const STATUS_COLOR: Record<string, string> = { enforced: DECISION_COLOR.allow, unenforced: DECISION_COLOR.human_review, stale: "#71717A" };

const counts = (h: LocalToolHost) => [`${h.unenforced} unenforced`, `${h.enforced} enforced`, ...(h.stale ? [`${h.stale} stale`] : [])].join(", ");

/** Names and paths come from config files on other machines, so hidden characters are written out. */
function ToolRow({ tool }: { tool: LocalTool }) {
  return (
    <li className="flex flex-wrap items-baseline gap-x-3 gap-y-1 px-5 py-3 text-[13px] text-zinc-600 dark:text-zinc-400">
      <span className="inline-flex items-center gap-1.5 text-[12px] font-medium text-zinc-700 dark:text-zinc-300">
        <span aria-hidden className="h-1.5 w-1.5 rounded-full" style={{ background: STATUS_COLOR[tool.status] ?? "#71717A" }} />
        {tool.status}
      </span>
      <span className="break-all font-mono text-[13px] font-medium text-zinc-950 dark:text-white">{visibleText(tool.name)}</span>
      <span className={`${ui.badge} py-0 text-[11px]`}>{tool.kind === "skill" ? "Skill" : "MCP server"}</span>
      <span>{tool.agent}</span>
      <span>Checked by: {COVERAGE[tool.coverage] ?? "Unknown"}</span>
      <span className="min-w-0 basis-full break-all font-mono text-[12px] text-zinc-500">
        {visibleText(tool.source)}{tool.launch ? ` · ${visibleText(tool.launch)}` : ""}
      </span>
    </li>
  );
}

/** Servers and Skills found on people's machines. Shows nothing where the feature is off (404). */
export function LocalToolsPanel() {
  const { data, error, reload } = useApi<{ hosts: LocalToolHost[] }>("/api/local-tools");
  if (!data && (!error || error === "Not found")) return null;
  return (
    <Panel flush className="mt-4" title="Tools on machines" sub="MCP servers and Skills found by lelu-mcp audit --report, and whether Lelu checks them">
      {!data ? <ErrorState message={error} onRetry={reload} />
        : data.hosts.length === 0 ? <EmptyState title="No machine has reported yet" body="Run npx -y lelu-mcp audit --report --engine-url with your engine's URL on a machine to list its MCP servers and Skills here." />
        : (
          <div className={`divide-y ${ui.divide}`}>
            {data.hosts.map((h) => (
              <details key={h.host}>
                <summary className="cursor-pointer px-5 py-4 text-[13px] text-zinc-600 dark:text-zinc-400">
                  <span className="break-all font-mono font-medium text-zinc-950 dark:text-white">{visibleText(h.host)}</span>{" "}
                  <span>{counts(h)}</span>{" "}
                  <TimeAgo at={h.tools.reduce((last, t) => (t.lastSeen > last ? t.lastSeen : last), "")} className="text-[12px] text-zinc-500" />
                </summary>
                <ul className={`divide-y ${ui.divide}`}>{h.tools.map((t) => <ToolRow key={t.id} tool={t} />)}</ul>
              </details>
            ))}
          </div>
        )}
    </Panel>
  );
}
