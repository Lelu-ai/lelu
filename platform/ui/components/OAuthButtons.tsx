"use client";

import { useEffect, useState } from "react";
import { FaGoogle, FaGithub, FaKey } from "react-icons/fa6";
import { ui } from "@/lib/ui";

const buttonCls = `${ui.btnSecondary} h-11 w-full bg-white dark:bg-white/[0.02]`;

// Full-page redirects (plain <a>, no client JS) into /api/auth/{provider} —
// the OAuth and OpenID Connect handshakes live entirely server-side in those
// routes. The SSO button appears only when the server has SSO configured.
export function OAuthButtons({ next }: { next?: string }) {
  const suffix = next ? `?next=${encodeURIComponent(next)}` : "";
  const [sso, setSso] = useState<{ enabled: boolean; label: string | null } | null>(null);

  useEffect(() => {
    let cancelled = false;
    fetch("/api/auth/sso/status")
      .then((r) => (r.ok ? r.json() : null))
      .then((d) => { if (!cancelled && d) setSso(d); })
      .catch(() => {});
    return () => { cancelled = true; };
  }, []);

  return (
    <div className="space-y-2.5">
      {sso?.enabled && (
        <a href={`/api/auth/sso${suffix}`} className={buttonCls}>
          <FaKey className="h-4 w-4" />
          {sso.label ?? "Continue with SSO"}
        </a>
      )}
      <a href={`/api/auth/google${suffix}`} className={buttonCls}>
        <FaGoogle className="h-4 w-4" />
        Continue with Google
      </a>
      <a href={`/api/auth/github${suffix}`} className={buttonCls}>
        <FaGithub className="h-4 w-4" />
        Continue with GitHub
      </a>

      <div className="flex items-center gap-3 py-4">
        <div className="h-px flex-1 bg-zinc-200 dark:bg-white/[0.08]" />
        <span className="font-mono text-[11px] uppercase tracking-[0.14em] text-zinc-500">or</span>
        <div className="h-px flex-1 bg-zinc-200 dark:bg-white/[0.08]" />
      </div>
    </div>
  );
}
