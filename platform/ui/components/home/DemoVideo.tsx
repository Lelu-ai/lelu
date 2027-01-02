"use client";

import { useRef, useState } from "react";
import { DECISION_COLOR } from "@/lib/ui";

/* The narrated product explainer (brand/video/product-explainer). Chapter
   times come from the lines in lelu-product-explainer.srt. */
const CHAPTERS: { t: number; label: string; color?: string }[] = [
  { t: 0, label: "The problem" },
  { t: 24, label: "How Lelu works" },
  { t: 62, label: "Claude Code over MCP" },
  { t: 94.4, label: "Allow", color: DECISION_COLOR.allow },
  { t: 97.2, label: "Human review", color: DECISION_COLOR.human_review },
  { t: 116.6, label: "Deny", color: DECISION_COLOR.deny },
  { t: 121.4, label: "Redirect", color: DECISION_COLOR.compute },
  { t: 127, label: "Dashboard" },
  { t: 150, label: "Guard your coding agent" },
  { t: 160, label: "Get started" },
];

function stamp(t: number) {
  const s = Math.floor(t);
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

export default function DemoVideo() {
  const ref = useRef<HTMLVideoElement>(null);
  const [now, setNow] = useState(-1);

  const active = now < 0 ? -1 : CHAPTERS.reduce((acc, c, i) => (now >= c.t ? i : acc), 0);

  function seek(t: number) {
    const v = ref.current;
    if (!v) return;
    v.currentTime = t;
    void v.play();
  }

  return (
    <div>
      <div className="overflow-hidden rounded-2xl border border-zinc-200 bg-[#09090B] shadow-[0_30px_80px_-30px_rgba(0,0,0,0.35)] dark:border-white/[0.08] dark:shadow-[0_30px_100px_-30px_rgba(0,0,0,0.9)]">
        <video
          ref={ref}
          src="/lelu-product-explainer.mp4"
          poster="/lelu-product-explainer-poster.jpg"
          controls
          playsInline
          preload="none"
          width={1920}
          height={1080}
          onTimeUpdate={(e) => setNow(e.currentTarget.currentTime)}
          aria-label="Lelu product explainer, 3 minutes, narrated, with captions"
          className="block h-auto w-full"
        />
      </div>

      <div className="mt-5 flex flex-wrap justify-center gap-2" role="list" aria-label="Video chapters">
        {CHAPTERS.map((c, i) => (
          <button
            key={c.label}
            role="listitem"
            onClick={() => seek(c.t)}
            className={`inline-flex items-center gap-2 rounded-full border px-3 py-1.5 text-[13px] transition-colors ${
              active === i
                ? "border-zinc-950 bg-zinc-950 text-white dark:border-white dark:bg-white dark:text-zinc-950"
                : "border-zinc-200 text-zinc-600 hover:border-zinc-400 hover:text-zinc-950 dark:border-white/[0.1] dark:text-zinc-400 dark:hover:border-white/30 dark:hover:text-white"
            }`}
          >
            {c.color && <span className="h-1.5 w-1.5 rounded-full" style={{ background: c.color }} />}
            {c.label}
            <span className="font-mono text-[12px] opacity-50">{stamp(c.t)}</span>
          </button>
        ))}
      </div>
    </div>
  );
}
