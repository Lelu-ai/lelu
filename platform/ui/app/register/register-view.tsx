"use client";

import { useState, FormEvent } from "react";
import { useRouter } from "next/navigation";
import Link from "next/link";
import { LeluMark } from "@/components/ui/LeluMark";
import { OAuthButtons } from "@/components/OAuthButtons";
import { reviewClaims } from "@/lib/review-claims";
import { ui } from "@/lib/ui";

export default function RegisterView({ hostedReviews }: { hostedReviews: boolean }) {
  const router = useRouter();
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [showPw, setShowPw] = useState(false);

  const strength = (() => {
    if (password.length === 0) return 0;
    let s = 0;
    if (password.length >= 8) s++;
    if (/[A-Z]/.test(password)) s++;
    if (/[0-9]/.test(password)) s++;
    if (/[^A-Za-z0-9]/.test(password)) s++;
    return s;
  })();

  const strengthLabel = ["", "Weak", "Fair", "Good", "Strong"][strength];
  const strengthColor = [
    "",
    "bg-zinc-400 dark:bg-zinc-600",
    "bg-zinc-500 dark:bg-zinc-400",
    "bg-zinc-700 dark:bg-zinc-200",
    "bg-zinc-950 dark:bg-white",
  ][strength];

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError("");
    if (password.length < 8) {
      setError("Password must be at least 8 characters");
      return;
    }
    if (password !== confirm) {
      setError("Passwords don't match.");
      return;
    }
    setLoading(true);
    try {
      const res = await fetch("/api/auth/register", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name, email, password }),
      });
      const data = await res.json();
      if (!res.ok) {
        setError(data.error || "Registration failed");
        return;
      }
      router.push(
        !data.requiresVerification
          ? "/login?registered=1"
          : data.emailSent === false
          ? "/login?registered=1&verify=1&email_failed=1"
          : "/login?registered=1&verify=1",
      );
    } catch {
      setError("Something went wrong. Please try again.");
    } finally {
      setLoading(false);
    }
  }

  const inputCls = `${ui.input} h-11`;

  return (
    <div className={`${ui.page} relative grid lg:grid-cols-[1fr_1fr]`}>
      {/* faint grid, like the homepage hero */}
      <div
        aria-hidden
        className="pointer-events-none absolute inset-0 text-zinc-900/[0.05] dark:text-white/[0.035]"
        style={{
          backgroundImage: "linear-gradient(to right, currentColor 1px, transparent 1px), linear-gradient(to bottom, currentColor 1px, transparent 1px)",
          backgroundSize: "56px 56px",
          maskImage: "radial-gradient(ellipse 70% 50% at 25% 0%, black 30%, transparent 75%)",
          WebkitMaskImage: "radial-gradient(ellipse 70% 50% at 25% 0%, black 30%, transparent 75%)",
        }}
      />

      <div className="relative flex min-h-screen flex-col px-5 py-8 sm:px-10">
        <Link href="/" className="flex w-fit items-center gap-2">
          <LeluMark size={20} />
          <span className="text-[15px] font-bold uppercase tracking-[0.08em] text-zinc-950 dark:text-white">Lelu</span>
        </Link>

        <div className="flex flex-1 items-center justify-center py-12">
          <div className="w-full max-w-[380px]">
            <h1 className="text-[34px] font-semibold leading-[1.05] tracking-[-0.04em] text-zinc-950 sm:text-[40px] dark:text-white">
              Create your account
            </h1>
            <p className={`mt-3 mb-8 ${ui.body}`}>Start authorizing agent actions in minutes.</p>

            <OAuthButtons />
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
                <label className={ui.label} htmlFor="name">
                  Full name
                </label>
                <input
                  id="name"
                  type="text"
                  autoComplete="name"
                  required
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder="Ada Lovelace"
                  className={inputCls}
                />
              </div>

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

              <div>
                <label className={ui.label} htmlFor="password">
                  Password
                </label>
                <div className="relative">
                  <input
                    id="password"
                    type={showPw ? "text" : "password"}
                    autoComplete="new-password"
                    required
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    placeholder="Min. 8 characters"
                    className={`${inputCls} pr-11`}
                  />
                  <button
                    type="button"
                    onClick={() => setShowPw((v) => !v)}
                    className="absolute right-3 top-1/2 -translate-y-1/2 text-zinc-400 transition-colors hover:text-zinc-950 dark:text-zinc-500 dark:hover:text-white"
                    tabIndex={-1}
                    aria-label={showPw ? "Hide password" : "Show password"}
                  >
                    {showPw ? (
                      <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true">
                        <path d="M17.94 17.94A10.07 10.07 0 0 1 12 20c-7 0-11-8-11-8a18.45 18.45 0 0 1 5.06-5.94" />
                        <path d="M9.9 4.24A9.12 9.12 0 0 1 12 4c7 0 11 8 11 8a18.5 18.5 0 0 1-2.16 3.19" />
                        <line x1="1" y1="1" x2="23" y2="23" />
                      </svg>
                    ) : (
                      <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true">
                        <path d="M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8z" />
                        <circle cx="12" cy="12" r="3" />
                      </svg>
                    )}
                  </button>
                </div>

                {password.length > 0 && (
                  <div className="flex items-center gap-3 pt-2.5">
                    <div className="flex flex-1 gap-1">
                      {[1, 2, 3, 4].map((i) => (
                        <div
                          key={i}
                          className={`h-1 flex-1 rounded-full transition-all duration-300 ${
                            i <= strength ? strengthColor : "bg-zinc-200 dark:bg-white/[0.08]"
                          }`}
                        />
                      ))}
                    </div>
                    <p className="w-12 text-right text-[12px] text-zinc-500">{strengthLabel}</p>
                  </div>
                )}
              </div>

              <div>
                <label className={ui.label} htmlFor="confirm">
                  Confirm password
                </label>
                <input
                  id="confirm"
                  type={showPw ? "text" : "password"}
                  autoComplete="new-password"
                  required
                  minLength={8}
                  value={confirm}
                  onChange={(e) => setConfirm(e.target.value)}
                  placeholder="Re-enter your password"
                  className={inputCls}
                />
                {confirm.length > 0 && password !== confirm && (
                  <p className="mt-1.5 text-[12px] text-red-600 dark:text-red-400">Passwords don&apos;t match</p>
                )}
              </div>

              <button type="submit" disabled={loading} className={`${ui.btnPrimary} mt-2 h-11 w-full disabled:cursor-not-allowed`}>
                {loading ? (
                  <>
                    <svg className="animate-spin" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" aria-hidden="true">
                      <path d="M21 12a9 9 0 1 1-6.219-8.56" />
                    </svg>
                    Creating account…
                  </>
                ) : (
                  "Create account"
                )}
              </button>
            </form>

            <p className="mt-8 text-[13px] text-zinc-600 dark:text-zinc-400">
              Already have an account?{" "}
              <Link href="/login" className="font-medium text-zinc-950 underline-offset-2 hover:underline dark:text-white">
                Sign in
              </Link>
            </p>
          </div>
        </div>

        <p className="text-[12px] text-zinc-500">
          By creating an account, you agree to our{" "}
          <a href="/terms" className="underline underline-offset-2 transition-colors hover:text-zinc-950 dark:hover:text-white">
            Terms
          </a>{" "}
          and{" "}
          <a href="/privacy" className="underline underline-offset-2 transition-colors hover:text-zinc-950 dark:hover:text-white">
            Privacy Policy
          </a>
          .
        </p>
      </div>

      <BrandPanel hostedReviews={hostedReviews} />
    </div>
  );
}

const BENEFITS: { title: string; body: string }[] = [
  { title: "Free to start", body: "Run the engine locally with npx lelu-mcp start." },
  { title: "Humans in the loop", body: "" },
  { title: "A reason for everything", body: "Every decision is logged with a rule, reason and trace id." },
];

function BrandPanel({ hostedReviews }: { hostedReviews: boolean }) {
  // The human-review copy depends on whether the hosted queue is live (#427).
  const benefits = BENEFITS.map((b) => (b.title === "Humans in the loop" ? { ...b, body: reviewClaims(hostedReviews).registerBenefit } : b));
  return (
    <aside className="relative hidden overflow-hidden border-l border-zinc-200 bg-white lg:flex lg:flex-col lg:justify-center dark:border-white/[0.06] dark:bg-white/[0.015]">
      <div className="mx-auto w-full max-w-[440px] px-10">
        <LeluMark size={36} />
        <p className="mt-8 text-[30px] font-semibold leading-[1.1] tracking-[-0.035em] text-zinc-950 dark:text-white">
          Authorization for AI agents, in one call.
        </p>
        <ul className={`mt-10 divide-y ${ui.divide} border-y ${ui.border}`}>
          {benefits.map((b) => (
            <li key={b.title} className="flex gap-3.5 py-4">
              <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" className="mt-[3px] shrink-0 text-zinc-950 dark:text-white" aria-hidden="true">
                <path d="M20 6 9 17l-5-5" />
              </svg>
              <div>
                <p className="text-[14px] font-medium text-zinc-950 dark:text-white">{b.title}</p>
                <p className="mt-0.5 text-[13px] leading-relaxed text-zinc-600 dark:text-zinc-400">{b.body}</p>
              </div>
            </li>
          ))}
        </ul>
      </div>
    </aside>
  );
}
