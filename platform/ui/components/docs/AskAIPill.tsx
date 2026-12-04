"use client";

export function AskAIPill() {
  return (
    <div className="fixed bottom-6 right-6 z-50">
      <button className="flex items-center gap-2 px-4 py-2.5 bg-white dark:bg-[#0D0E13] border border-zinc-200 dark:border-white/[0.08] rounded-full shadow-md hover:shadow-lg transition-shadow text-sm font-medium text-zinc-950 dark:text-white">
        <svg
          width="14"
          height="14"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
        >
          <path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z" />
        </svg>
        Ask AI
        <kbd className="flex items-center px-1.5 py-0.5 text-[10px] font-medium text-zinc-600 dark:text-zinc-400 bg-zinc-100 dark:bg-[#20222B] border border-zinc-200 dark:border-white/[0.08] rounded">
          ⌘I
        </kbd>
      </button>
    </div>
  );
}
