"use client";

import { useState, FormEvent } from "react";
import Link from "next/link";
import { LeluMark } from "@/components/ui/LeluMark";
import { ui } from "@/lib/ui";

const inputCls = `${ui.input} h-11`;

export default function ForgotPasswordPage() {
  const [email, setEmail] = useState("");
  const [error, setError] = useState("");
  const [sent, setSent] = useState(false);
  const [loading, setLoading] = useState(false);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError("");
    setLoading(true);
    try {
      const res = await fetch("/api/auth/forgot-password", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ email }),
      });
      const data = await res.json();
      if (!res.ok) {
        setError(data.error || "Something went wrong. Please try again.");
        return;
      }
      setSent(true);
    } catch {
      setError("Something went wrong. Please try again.");
    } finally {
      setLoading(false);
    }
  }

  return (
    <div className={`${ui.page} relative flex flex-col`}>
      {/* faint grid, like the homepage hero */}
      <div
        aria-hidden
        className="pointer-events-none absolute inset-0 text-zinc-900/[0.05] dark:text-white/[0.035]"
        style={{
          backgroundImage: "linear-gradient(to right, currentColor 1px, transparent 1px), linear-gradient(to bottom, currentColor 1px, transparent 1px)",
          backgroundSize: "56px 56px",
          maskImage: "radial-gradient(ellipse 80% 55% at 50% 0%, black 30%, transparent 75%)",
          WebkitMaskImage: "radial-gradient(ellipse 80% 55% at 50% 0%, black 30%, transparent 75%)",
        }}
      />

      <div className="relative flex flex-1 flex-col items-center justify-center px-5 py-12">
        <div className="mb-12 w-full max-w-[380px]">
          <Link href="/" className="flex w-fit items-center gap-2">
            <LeluMark size={20} />
            <span className="text-[15px] font-bold uppercase tracking-[0.08em] text-zinc-950 dark:text-white">Lelu</span>
          </Link>
        </div>

        <div className="w-full max-w-[380px]">
          <div className="mb-8">
            <h1 className="text-[34px] font-semibold leading-[1.05] tracking-[-0.04em] text-zinc-950 sm:text-[40px] dark:text-white">
              Reset your password
            </h1>
            <p className={`mt-3 ${ui.body}`}>
              Enter your email and we&apos;ll send you a reset link.
            </p>
          </div>

          <div className={`${ui.card} p-6 sm:p-7`}>
            {sent ? (
              <div className={`${ui.inset} flex items-start gap-2.5 px-3.5 py-3 text-[13px] leading-relaxed text-zinc-700 dark:text-zinc-300`}>
                <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" className="mt-0.5 shrink-0" aria-hidden="true">
                  <path d="M20 6 9 17l-5-5" />
                </svg>
                If an account exists for that email, a reset link is on its way. The link expires in 1 hour.
              </div>
            ) : (
              <form onSubmit={submit} className="space-y-4">
                {error && (
                  <div className="flex items-start gap-2.5 rounded-xl border border-red-200 bg-red-50 px-3.5 py-3 text-[13px] text-red-700 dark:border-red-500/20 dark:bg-red-500/[0.06] dark:text-red-400">
                    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" className="mt-0.5 shrink-0" aria-hidden="true">
                      <circle cx="12" cy="12" r="10" />
                      <line x1="12" y1="8" x2="12" y2="12" />
                      <line x1="12" y1="16" x2="12.01" y2="16" />
                    </svg>
                    {error}
                  </div>
                )}

                <div>
                  <label className={ui.label} htmlFor="email">
                    Email address
                  </label>
                  <input
                    id="email"
                    type="email"
                    autoComplete="email"
                    required
                    value={email}
                    onChange={(e) => setEmail(e.target.value)}
                    placeholder="you@example.com"
                    className={inputCls}
                  />
                </div>

                <button
                  type="submit"
                  disabled={loading}
                  className={`${ui.btnPrimary} mt-2 h-11 w-full disabled:cursor-not-allowed`}
                >
                  {loading ? "Sending…" : "Send reset link"}
                </button>
              </form>
            )}
          </div>

          <p className="mt-6 text-[13px] text-zinc-600 dark:text-zinc-400">
            Remembered it?{" "}
            <Link
              href="/login"
              className="font-medium text-zinc-950 underline-offset-2 hover:underline dark:text-white"
            >
              Back to sign in
            </Link>
          </p>
        </div>
      </div>
    </div>
  );
}
