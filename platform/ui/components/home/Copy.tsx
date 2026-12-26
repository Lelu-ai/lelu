"use client";

import { useEffect, useRef, useState } from "react";

export function useCopy() {
  const [copied, setCopied] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);

  async function copy(text: string) {
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      return; // no clipboard access: the text is still selectable
    }
    setCopied(true);
    clearTimeout(timer.current);
    timer.current = setTimeout(() => setCopied(false), 1500);
  }
  return { copied, copy };
}

export function CopyIcon({ done }: { done: boolean }) {
  return done ? (
    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" aria-hidden="true">
      <polyline points="20 6 9 17 4 12" />
    </svg>
  ) : (
    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true">
      <rect x="9" y="9" width="13" height="13" rx="2" />
      <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
    </svg>
  );
}

/** A shell command in a box, with a copy button that is always visible. */
export function CopyCommand({ command, className = "" }: { command: string; className?: string }) {
  const { copied, copy } = useCopy();
  return (
    <div
      className={`flex h-12 min-w-0 items-center rounded-lg border border-zinc-200 bg-white pl-4 pr-1.5 font-mono text-[13.5px] dark:border-white/[0.1] dark:bg-white/[0.03] ${className}`}
    >
      <span aria-hidden="true" className="mr-3 select-none text-zinc-400 dark:text-zinc-500">
        $
      </span>
      <code className="no-scrollbar min-w-0 flex-1 overflow-x-auto whitespace-nowrap text-zinc-800 dark:text-zinc-200">
        {command}
      </code>
      <button
        type="button"
        onClick={() => copy(command)}
        aria-label={copied ? "Copied" : `Copy command: ${command}`}
        className="ml-2 flex h-9 w-9 shrink-0 items-center justify-center rounded-md text-zinc-500 transition hover:bg-zinc-100 hover:text-zinc-950 focus-visible:outline focus-visible:outline-2 focus-visible:outline-zinc-950 dark:text-zinc-400 dark:hover:bg-white/[0.08] dark:hover:text-white dark:focus-visible:outline-white"
      >
        <CopyIcon done={copied} />
      </button>
    </div>
  );
}
