import Link from "next/link";
import { LeluMark } from "@/components/ui/LeluMark";
import { ui } from "@/lib/ui";

const GITHUB = "https://github.com/lelu-ai/lelu";

const COLUMNS: { h: string; l: [string, string][] }[] = [
  {
    h: "Product",
    l: [["Docs", "/docs"], ["Quickstart", "/docs/quickstart"], ["Pricing", "/pricing"], ["Sandbox", "/sandbox"], ["Request flow", "/demo"], ["Security teams", "/security"], ["Incidents", "/incidents"]],
  },
  {
    h: "Platform",
    l: [["Dashboard", "/dashboard"], ["Agents", "/agents"], ["Policies", "/policies"], ["Audit Log", "/audit"], ["API Keys", "/api-key"]],
  },
  {
    h: "Company",
    l: [["About", "/about"], ["Blog", "/blog"], ["Discussions", `${GITHUB}/discussions`], ["Terms", "/terms"], ["Privacy", "/privacy"], ["Refund Policy", "/refund-policy"]],
  },
  { h: "Social", l: [["GitHub", GITHUB], ["X / Twitter", "https://x.com/LeluAuth"]] },
];

export function SiteFooter({ home = false }: { home?: boolean }) {
  return (
    <footer className="border-t border-zinc-200 py-14 dark:border-white/[0.06]" aria-label="Footer">
      <div className={home ? ui.containerHome : ui.container}>
        <div className="flex flex-col gap-12 lg:flex-row lg:justify-between">
          <div>
            <Link href="/" className="flex items-center gap-2.5" aria-label="Lelu home">
              <LeluMark size={18} />
              <span className="text-[14px] font-bold uppercase tracking-[0.08em] text-zinc-950 dark:text-white">Lelu</span>
            </Link>
            <p className="mt-4 max-w-[280px] text-[14px] leading-relaxed text-zinc-500">
              Open-source authorization engine for AI agents. Every action checked, every decision logged.
            </p>
          </div>
          <div className="grid grid-cols-2 gap-10 text-[14px] sm:grid-cols-4">
            {COLUMNS.map((col) => (
              <div key={col.h}>
                <p className="mb-4 text-[13px] font-medium text-zinc-950 dark:text-white">{col.h}</p>
                <ul className="space-y-2.5 text-zinc-500">
                  {col.l.map(([name, href]) => (
                    <li key={name}>
                      <Link
                        href={href}
                        {...(href.startsWith("http") ? { target: "_blank", rel: "noreferrer" } : {})}
                        className="transition-colors hover:text-zinc-950 dark:hover:text-white"
                      >
                        {name}
                      </Link>
                    </li>
                  ))}
                </ul>
              </div>
            ))}
          </div>
        </div>
        <div className="mt-14 flex flex-wrap items-center justify-between gap-3 border-t border-zinc-200 pt-6 text-[13px] text-zinc-500 dark:border-white/[0.06]">
          <span>© {new Date().getFullYear()} Lelu. MIT licensed.</span>
          <span className="font-mono text-[12px]">every action checked · every decision logged</span>
        </div>
      </div>
    </footer>
  );
}
