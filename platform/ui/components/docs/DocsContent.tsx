import type { ReactNode } from "react";

// Shared building blocks for docs pages. The class names are the ones the
// existing hand-written pages use, so a page built from these looks the same.

export const GITHUB = "https://github.com/Lelu-ai/lelu/blob/main";

export function DocPage({
  title,
  intro,
  children,
  prev,
  next,
}: {
  title: string;
  intro: ReactNode;
  children: ReactNode;
  prev?: { href: string; label: string };
  next?: { href: string; label: string };
}) {
  return (
    <div className="max-w-3xl">
      <div className="mb-10">
        <h1 className="text-4xl font-bold text-zinc-900 dark:text-white mb-4 tracking-tight">{title}</h1>
        <p className="text-lg text-zinc-600 dark:text-zinc-400 leading-relaxed">{intro}</p>
      </div>

      <div className="space-y-12">{children}</div>

      {(prev || next) && (
        <div className="flex justify-between items-center pt-12 mt-12 border-t border-zinc-200 dark:border-white/10">
          {prev ? (
            <a href={prev.href} className="inline-flex items-center gap-2 text-sm font-medium text-zinc-600 dark:text-zinc-400 hover:text-zinc-900 dark:hover:text-white transition-colors">
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2"><path d="M19 12H5M12 19l-7-7 7-7" /></svg>
              Previous: {prev.label}
            </a>
          ) : (
            <span />
          )}
          {next ? (
            <a href={next.href} className="inline-flex items-center gap-2 text-sm font-medium text-zinc-900 dark:text-white hover:text-blue-600 dark:hover:text-blue-400 transition-colors">
              Next: {next.label}
              <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2"><path d="M5 12h14M12 5l7 7-7 7" /></svg>
            </a>
          ) : (
            <span />
          )}
        </div>
      )}
    </div>
  );
}

export function Section({ title, id, children }: { title: string; id?: string; children: ReactNode }) {
  return (
    <section id={id}>
      <h2 className="text-2xl font-semibold text-zinc-900 dark:text-white mb-4">{title}</h2>
      <div className="space-y-4">{children}</div>
    </section>
  );
}

export function P({ children }: { children: ReactNode }) {
  return <p className="text-zinc-600 dark:text-zinc-400 leading-relaxed">{children}</p>;
}

export function C({ children }: { children: ReactNode }) {
  return (
    <code className="text-sm px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 font-mono">{children}</code>
  );
}

export function A({ href, children }: { href: string; children: ReactNode }) {
  const external = href.startsWith("http");
  return (
    <a
      href={href}
      className="text-blue-600 dark:text-blue-400 hover:underline"
      {...(external ? { target: "_blank", rel: "noopener noreferrer" } : {})}
    >
      {children}
    </a>
  );
}

export function CodeBlock({ file, children }: { file: string; children: string }) {
  return (
    <div className="bg-zinc-900 dark:bg-black rounded-xl border border-zinc-800 dark:border-white/10 overflow-hidden">
      <div className="px-4 py-2 border-b border-zinc-800 dark:border-white/10 bg-zinc-950 dark:bg-white/5">
        <span className="text-xs text-zinc-500 font-mono">{file}</span>
      </div>
      <pre className="p-4 font-mono text-sm text-zinc-300 overflow-x-auto">{children}</pre>
    </div>
  );
}

export function List({ items }: { items: ReactNode[] }) {
  return (
    <ul className="space-y-1 text-zinc-600 dark:text-zinc-400">
      {items.map((item, i) => (
        <li key={i} className="flex gap-2">
          <span className="mt-1 text-zinc-400">•</span>
          <span>{item}</span>
        </li>
      ))}
    </ul>
  );
}

export function Note({ kind = "info", title, children }: { kind?: "info" | "warning"; title?: string; children: ReactNode }) {
  const box =
    kind === "warning"
      ? "bg-amber-50 dark:bg-amber-500/10 border border-amber-200 dark:border-amber-500/30"
      : "bg-blue-50 dark:bg-blue-900/20 border border-blue-200 dark:border-blue-800/50";
  return (
    <div className={`${box} rounded-xl p-4 text-sm text-zinc-700 dark:text-zinc-300 leading-relaxed`}>
      {title && <p className="font-semibold text-zinc-900 dark:text-white mb-1">{title}</p>}
      <div className="space-y-2">{children}</div>
    </div>
  );
}

export function Table({ head, rows }: { head: string[]; rows: ReactNode[][] }) {
  return (
    <div className="overflow-x-auto rounded-xl border border-zinc-200 dark:border-white/[0.08]">
      <table className="w-full text-sm">
        <thead>
          <tr className="bg-zinc-100 dark:bg-[#0D0E13] border-b border-zinc-200 dark:border-white/[0.08]">
            {head.map((h) => (
              <th key={h} className="text-left px-4 py-2.5 text-zinc-950 dark:text-white font-semibold">
                {h}
              </th>
            ))}
          </tr>
        </thead>
        <tbody className="divide-y divide-zinc-200 dark:divide-white/[0.06]">
          {rows.map((row, i) => (
            <tr key={i} className="bg-white dark:bg-[#0A0B10]">
              {row.map((cell, j) => (
                <td key={j} className="px-4 py-2.5 align-top text-zinc-700 dark:text-zinc-300">
                  {cell}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
