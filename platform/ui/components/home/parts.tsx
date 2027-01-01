import type { ReactNode } from "react";
import { Reveal } from "@/components/home/Reveal";
import { ui } from "@/lib/ui";

/* Homepage building blocks. Same system as lib/ui.ts: monochrome, with colour
   reserved for the four decisions. Everything sits on the nav's grid
   (ui.containerHome), so left edges line up down the page. Text sizes stay on
   the lib/ui.ts scale: 12, 13, 14, 15, 17, 18 and 22, plus the headings. */

export const container = ui.containerHome;
export const section = "py-16 sm:py-24";
export const card = "rounded-2xl border border-zinc-200 bg-white dark:border-white/[0.08] dark:bg-white/[0.02]";
export const inset = "rounded-xl border border-zinc-200 bg-zinc-50 dark:border-white/[0.06] dark:bg-black/30";
export const muted = "text-zinc-600 dark:text-zinc-400";

const focus =
  "focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-zinc-950 dark:focus-visible:outline-white";
const btn = `inline-flex h-12 items-center justify-center gap-2 rounded-lg px-5 text-[15px] font-medium transition active:translate-y-px ${focus}`;
export const primaryBtn = `${btn} group bg-zinc-950 text-white hover:bg-zinc-800 dark:bg-white dark:text-zinc-950 dark:hover:bg-zinc-200`;
export const secondaryBtn = `${btn} group border border-zinc-300 text-zinc-950 hover:border-zinc-400 hover:bg-zinc-100 dark:border-white/[0.16] dark:text-white dark:hover:border-white/30 dark:hover:bg-white/[0.06]`;
export const textLink = `group inline-flex items-center gap-1.5 rounded text-[15px] font-medium text-zinc-950 underline-offset-4 hover:underline dark:text-white ${focus}`;

export function Arrow() {
  return (
    <svg
      width="14"
      height="14"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      aria-hidden="true"
      className="shrink-0 transition-transform group-hover:translate-x-0.5"
    >
      <path d="M5 12h14M12 5l7 7-7 7" />
    </svg>
  );
}

export function GridBackdrop({ size, mask }: { size: number; mask: string }) {
  return (
    <div
      aria-hidden="true"
      className="pointer-events-none absolute inset-0 text-zinc-900/[0.05] dark:text-white/[0.04]"
      style={{
        backgroundImage:
          "linear-gradient(to right, currentColor 1px, transparent 1px), linear-gradient(to bottom, currentColor 1px, transparent 1px)",
        backgroundSize: `${size}px ${size}px`,
        maskImage: mask,
        WebkitMaskImage: mask,
      }}
    />
  );
}

export function SectionHead({ title, sub, center = false }: { title: ReactNode; sub?: ReactNode; center?: boolean }) {
  return (
    <Reveal className={center ? "mx-auto max-w-3xl text-center" : "max-w-3xl"}>
      <h2 className="text-balance text-[32px] font-semibold leading-[1.1] tracking-[-0.03em] text-zinc-950 sm:text-[44px] dark:text-white">
        {title}
      </h2>
      {sub && <p className={`mt-4 max-w-2xl text-pretty text-[17px] leading-relaxed ${center ? "mx-auto" : ""} ${muted}`}>{sub}</p>}
    </Reveal>
  );
}
