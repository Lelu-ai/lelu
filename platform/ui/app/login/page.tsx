"use client";

import { useState, FormEvent, Suspense } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import Link from "next/link";
import { LeluMark } from "@/components/ui/LeluMark";
import { OAuthButtons } from "@/components/OAuthButtons";
import { DecisionPill } from "@/components/home/DecisionConsole";
import { safeNextPath } from "@/lib/safe-next";
import { DECISION_COLOR, ui } from "@/lib/ui";

const inputCls = `${ui.input} h-11`;

function LoginForm() {
  const router = useRouter();
  const params = useSearchParams();
  // Only a path on this site: ?next=https://evil.example falls back to the dashboard.
  const next = safeNextPath(params.get("next"));

  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [showPw, setShowPw] = useState(false);
  const [notVerified, setNotVerified] = useState(false);
  const [resendState, setResendState] = useState<"idle" | "sending" | "sent">("idle");

  const verified = params.get("verified") === "1";
  const registered = params.get("registered") === "1";
  const verifyPending = params.get("verify") === "1";
  const reset = params.get("reset") === "1";
  const queryError = params.get("error");
  const queryErrorMsg =
    queryError === "token_expired"
      ? "Verification link has expired. Enter your email below and resend it."
      : queryError === "invalid_token"
      ? "Invalid verification link."
      : queryError === "verification_failed"
      ? "Email verification failed. Please try again."
      : queryError === "oauth_email_unverified"
      ? "Your Google or GitHub email address isn't verified. Verify it with them first, or sign in with your password."
      : queryError === "oauth_expired" || queryError === "oauth_invalid_state" || queryError === "oauth_missing_params"
      ? "Sign-in took too long or was interrupted. Please try again."
      : queryError === "oauth_failed"
      ? "Sign-in with Google or GitHub failed. Please try again."
      : queryError === "sso_required"
      ? "Your organization requires single sign-on. Use the SSO button to sign in."
      : queryError === "sso_expired" || queryError === "sso_invalid_state" || queryError === "sso_missing_params"
      ? "Single sign-on took too long or was interrupted. Please try again."
      : queryError === "sso_denied"
      ? "Single sign-on was cancelled or refused by your identity provider."
      : queryError === "sso_domain_not_allowed"
      ? "Your email domain can't sign in with this identity provider."
      : queryError === "sso_no_role"
      ? "Your account isn't in a group that has access to Lelu. Ask your administrator."
      : queryError === "sso_not_provisioned"
      ? "You don't have a Lelu account yet. Ask your administrator to create one."
      : queryError === "sso_email_untrusted"
      ? "Your identity provider didn't confirm your email address, so it can't be linked to a Lelu account."
      : queryError === "sso_no_email"
      ? "Your identity provider didn't send an email address. Ask your administrator to include the email claim."
      : queryError === "sso_unavailable" || queryError === "sso_invalid_token" || queryError === "sso_failed"
      ? "Single sign-on failed. Please try again, or contact your administrator."
      : null;

  const emailFailed = params.get("email_failed") === "1";
  // Right after sign-up the link may not have arrived (or, with email_failed,
  // could not be sent), so offer to send it again.
  const showResend = notVerified || queryError === "token_expired" || (registered && verifyPending);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setError("");
    setLoading(true);
    try {
      const res = await fetch("/api/auth/login", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ email, password }),
      });
      const data = await res.json();
      if (!res.ok) {
        setError(data.error || "Login failed");
        if (data.code === "EMAIL_NOT_VERIFIED") {
          setNotVerified(true);
          setResendState("idle");
        }
        return;
      }
      router.push(next);
      router.refresh();
    } catch {
      setError("Something went wrong. Please try again.");
    } finally {
      setLoading(false);
    }
  }

  async function resendVerification() {
    if (!email.trim() || resendState === "sending") return;
    setResendState("sending");
    try {
      await fetch("/api/auth/resend-verification", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ email }),
      });
      setResendState("sent");
    } catch {
      setResendState("idle");
    }
  }

  return (
    <>
      <OAuthButtons next={next} />
      <form onSubmit={submit} className="space-y-4">
        {(verified || registered || reset) && (
          <div className={`${ui.inset} flex items-start gap-2.5 px-3.5 py-3 text-[13px] text-zinc-700 dark:text-zinc-300`}>
            <CheckIcon />
            {reset
              ? "Password updated! Sign in with your new password."
              : registered && verifyPending && emailFailed
              ? "Account created, but we couldn't send the verification email. Enter your email below and resend the link."
              : registered && verifyPending
              ? "Account created! Check your inbox for a verification link before signing in."
              : registered
              ? "Account created! Sign in to continue."
              : "Email verified! You can now sign in."}
          </div>
        )}
        {(error || queryErrorMsg) && (
          <div className="flex items-start gap-2.5 rounded-xl border border-red-200 bg-red-50 px-3.5 py-3 text-[13px] text-red-700 dark:border-red-500/20 dark:bg-red-500/[0.06] dark:text-red-400">
            <AlertIcon />
            {error || queryErrorMsg}
          </div>
        )}
        {showResend && (
          <div className={`${ui.inset} px-3.5 py-3 text-[13px] text-zinc-700 dark:text-zinc-300`}>
            {resendState === "sent" ? (
              "Verification email sent — check your inbox."
            ) : (
              <>
                Didn&apos;t get the email?{" "}
                <button
                  type="button"
                  onClick={resendVerification}
                  disabled={!email.trim() || resendState === "sending"}
                  className="font-medium text-zinc-950 underline underline-offset-2 disabled:cursor-not-allowed disabled:opacity-50 dark:text-white"
                >
                  {resendState === "sending" ? "Sending…" : "Resend verification link"}
                </button>
                {!email.trim() && " (enter your email above first)"}
              </>
            )}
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

        <div>
          <div className="flex items-center justify-between">
            <label className={ui.label} htmlFor="password">
              Password
            </label>
            <Link href="/forgot-password" className="mb-1.5 text-[12px] text-zinc-500 transition-colors hover:text-zinc-950 dark:hover:text-white">
              Forgot password?
            </Link>
          </div>
          <div className="relative">
            <input
              id="password"
              type={showPw ? "text" : "password"}
              autoComplete="current-password"
              required
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              placeholder="••••••••"
              className={`${inputCls} pr-11`}
            />
            <button
              type="button"
              onClick={() => setShowPw((v) => !v)}
              className="absolute right-3 top-1/2 -translate-y-1/2 text-zinc-400 transition-colors hover:text-zinc-950 dark:text-zinc-500 dark:hover:text-white"
              tabIndex={-1}
              aria-label={showPw ? "Hide password" : "Show password"}
            >
              <EyeIcon open={!showPw} />
            </button>
          </div>
        </div>

        <button type="submit" disabled={loading} className={`${ui.btnPrimary} mt-2 h-11 w-full disabled:cursor-not-allowed`}>
          {loading ? (
            <>
              <svg className="animate-spin" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.5" aria-hidden="true">
                <path d="M21 12a9 9 0 1 1-6.219-8.56" />
              </svg>
              Signing in…
            </>
          ) : (
            "Sign in"
          )}
        </button>
      </form>
    </>
  );
}

function CheckIcon() {
  return (
    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" className="mt-0.5 shrink-0" aria-hidden="true">
      <path d="M20 6 9 17l-5-5" />
    </svg>
  );
}

function AlertIcon() {
  return (
    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" className="mt-0.5 shrink-0" aria-hidden="true">
      <circle cx="12" cy="12" r="10" />
      <line x1="12" y1="8" x2="12" y2="12" />
      <line x1="12" y1="16" x2="12.01" y2="16" />
    </svg>
  );
}

function EyeIcon({ open }: { open: boolean }) {
  return open ? (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true">
      <path d="M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8z" />
      <circle cx="12" cy="12" r="3" />
    </svg>
  ) : (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" aria-hidden="true">
      <path d="M17.94 17.94A10.07 10.07 0 0 1 12 20c-7 0-11-8-11-8a18.45 18.45 0 0 1 5.06-5.94" />
      <path d="M9.9 4.24A9.12 9.12 0 0 1 12 4c7 0 11 8 11 8a18.5 18.5 0 0 1-2.16 3.19" />
      <line x1="1" y1="1" x2="23" y2="23" />
    </svg>
  );
}

/* Static sample of what the product does — the same shape as the homepage
   decision console's audit log. Colour appears only on decisions. */
const SAMPLE_LOG: { action: string; decision: keyof typeof DECISION_COLOR; reason: string }[] = [
  { action: "read_invoices", decision: "allow", reason: "Allowed by role refunds_agent" },
  { action: "approve_refunds", decision: "human_review", reason: "Low confidence, sent for review" },
  { action: "delete_invoices", decision: "deny", reason: "Denied by policy" },
  { action: "deploy_app", decision: "compute", reason: "Redirected to staging" },
];

function BrandPanel() {
  return (
    <aside className="relative hidden overflow-hidden border-l border-zinc-200 bg-white lg:flex lg:flex-col lg:justify-center dark:border-white/[0.06] dark:bg-white/[0.015]">
      <div className="mx-auto w-full max-w-[440px] px-10">
        <LeluMark size={36} />
        <p className="mt-8 text-[30px] font-semibold leading-[1.1] tracking-[-0.035em] text-zinc-950 dark:text-white">
          Every agent action, checked before it runs.
        </p>
        <p className={`mt-4 ${ui.body}`}>
          Allow, deny, send to a person, or redirect — with a reason and a trace for every call.
        </p>

        <div className={`mt-10 ${ui.inset} p-4`}>
          <p className="mb-3 text-[11px] font-medium uppercase tracking-[0.12em] text-zinc-400 dark:text-zinc-500">Audit log</p>
          <ul className="space-y-3">
            {SAMPLE_LOG.map((row) => (
              <li key={row.action} className="flex items-start justify-between gap-3">
                <div className="min-w-0">
                  <p className="truncate font-mono text-[12.5px] text-zinc-800 dark:text-zinc-200">{row.action}</p>
                  <p className="truncate text-[12px] text-zinc-500">{row.reason}</p>
                </div>
                <DecisionPill decision={row.decision} size="sm" />
              </li>
            ))}
          </ul>
        </div>
      </div>
    </aside>
  );
}

export default function LoginPage() {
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
              Welcome back
            </h1>
            <p className={`mt-3 mb-8 ${ui.body}`}>Sign in to your Lelu account.</p>

            <Suspense>
              <LoginForm />
            </Suspense>

            <p className="mt-8 text-[13px] text-zinc-600 dark:text-zinc-400">
              Don&apos;t have an account?{" "}
              <Link href="/register" className="font-medium text-zinc-950 underline-offset-2 hover:underline dark:text-white">
                Create one
              </Link>
            </p>
          </div>
        </div>

        <p className="text-[12px] text-zinc-500">
          By signing in, you agree to our{" "}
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

      <BrandPanel />
    </div>
  );
}
