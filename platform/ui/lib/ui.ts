/* Lelu design system — shared class strings.

   Monochrome, like the Lelu mark. The only accent colours are the four
   decision colours below, so colour always carries meaning.

   text    strong zinc-950 / white · muted zinc-600 / zinc-400 · faint zinc-500
   border  zinc-200 / white 8%
   surface white / white 2% (cards) · zinc-50 / black 30% (insets, code)
   page bg #FAFAFA / #0A0B10                                                   */

export const DECISION_COLOR = {
  allow: "#30A46C",
  deny: "#E5484D",
  human_review: "#F5A623",
  compute: "#8E7CF0",
} as const;

/** The name people see for a decision. "compute" is only the API's value for a redirect. */
export const decisionName = (decision: keyof typeof DECISION_COLOR) => (decision === "compute" ? "redirect" : decision);

export const ui = {
  page: "min-h-screen bg-[#FAFAFA] text-zinc-950 antialiased dark:bg-[#0A0B10] dark:text-white",
  container: "mx-auto w-full max-w-6xl px-5",
  /* The homepage's column: a wider gutter between phone and desktop widths, and
     the same edges as container elsewhere. The nav and footer match it there. */
  containerHome: "mx-auto w-full max-w-6xl px-5 sm:px-8 xl:px-5",

  eyebrow: "font-mono text-[12px] font-medium uppercase tracking-[0.14em] text-zinc-500",
  h1: "text-[36px] font-semibold leading-[1.05] tracking-[-0.04em] text-zinc-950 sm:text-[52px] dark:text-white",
  h2: "text-[28px] font-semibold leading-[1.1] tracking-[-0.03em] text-zinc-950 sm:text-[36px] dark:text-white",
  h3: "text-[18px] font-semibold tracking-tight text-zinc-950 dark:text-white",
  lead: "text-[17px] leading-relaxed text-zinc-600 dark:text-zinc-400",
  body: "text-[15px] leading-relaxed text-zinc-600 dark:text-zinc-400",
  muted: "text-zinc-600 dark:text-zinc-400",
  faint: "text-zinc-500",
  strong: "text-zinc-950 dark:text-white",

  border: "border-zinc-200 dark:border-white/[0.08]",
  divide: "divide-zinc-200 dark:divide-white/[0.06]",
  card: "rounded-2xl border border-zinc-200 bg-white dark:border-white/[0.08] dark:bg-white/[0.02]",
  inset: "rounded-xl border border-zinc-200 bg-zinc-50 dark:border-white/[0.06] dark:bg-black/30",
  code: "rounded-xl border border-zinc-200 bg-zinc-50 p-4 font-mono text-[13px] leading-[1.7] text-zinc-800 dark:border-white/[0.06] dark:bg-black/30 dark:text-zinc-300",

  btnPrimary:
    "inline-flex h-10 items-center justify-center gap-2 rounded-lg bg-zinc-950 px-4 text-[14px] font-medium text-white transition hover:bg-zinc-800 disabled:opacity-50 dark:bg-white dark:text-zinc-950 dark:hover:bg-zinc-200",
  btnSecondary:
    "inline-flex h-10 items-center justify-center gap-2 rounded-lg border border-zinc-300 px-4 text-[14px] font-medium text-zinc-950 transition hover:bg-zinc-100 disabled:opacity-50 dark:border-white/[0.14] dark:text-white dark:hover:bg-white/[0.06]",
  btnGhost:
    "inline-flex h-9 items-center justify-center gap-2 rounded-lg px-3 text-[14px] text-zinc-600 transition hover:bg-zinc-100 hover:text-zinc-950 dark:text-zinc-400 dark:hover:bg-white/[0.06] dark:hover:text-white",

  input:
    "h-10 w-full rounded-lg border border-zinc-300 bg-white px-3 text-[14px] text-zinc-950 outline-none transition placeholder:text-zinc-400 focus:border-zinc-950 focus:ring-2 focus:ring-zinc-950/10 dark:border-white/[0.12] dark:bg-white/[0.03] dark:text-white dark:placeholder:text-zinc-600 dark:focus:border-white/40 dark:focus:ring-white/10",
  label: "mb-1.5 block text-[13px] font-medium text-zinc-700 dark:text-zinc-300",

  badge:
    "inline-flex items-center gap-1.5 rounded-full border border-zinc-200 px-2.5 py-0.5 text-[12px] text-zinc-600 dark:border-white/[0.1] dark:text-zinc-400",
} as const;
