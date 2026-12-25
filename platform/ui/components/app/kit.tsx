"use client";

/* Building blocks for the signed-in product pages. Same monochrome system as
   lib/ui.ts, at a denser scale: these pages are read all day, not once. */

import { createContext, useCallback, useContext, useEffect, useId, useRef, useState } from "react";
import { Dialog as RDialog, Switch as RSwitch } from "radix-ui";
import { AlertCircle, Check, CheckCircle2, Copy, RefreshCw, X } from "lucide-react";
import { DECISION_COLOR, ui } from "@/lib/ui";
import { cn } from "@/lib/utils";

/* ── layout ───────────────────────────────────────────────────────── */

export function Page({ children }: { children: React.ReactNode }) {
  return <div className="mx-auto w-full max-w-[1240px] px-4 pb-16 pt-6 sm:px-6 sm:pt-8">{children}</div>;
}

export function PageHeader({ title, sub, children }: { title: React.ReactNode; sub?: React.ReactNode; children?: React.ReactNode }) {
  return (
    <header className="mb-6 flex flex-col justify-between gap-4 sm:flex-row sm:items-start">
      <div className="min-w-0">
        <h1 className="text-[22px] font-semibold tracking-[-0.02em] text-zinc-950 dark:text-white">{title}</h1>
        {sub && <p className="mt-1 max-w-[68ch] text-[14px] leading-relaxed text-zinc-600 dark:text-zinc-400">{sub}</p>}
      </div>
      {children && <div className="flex shrink-0 flex-wrap items-center gap-2">{children}</div>}
    </header>
  );
}

export const cardCls = "rounded-xl border border-zinc-200 bg-white dark:border-white/[0.08] dark:bg-[#0D0E13]";

export function Panel({
  title,
  sub,
  right,
  children,
  className,
  flush = false,
}: {
  title?: React.ReactNode;
  sub?: React.ReactNode;
  right?: React.ReactNode;
  children: React.ReactNode;
  className?: string;
  /** Children run edge to edge (tables, lists). */
  flush?: boolean;
}) {
  return (
    <section className={cn(cardCls, "min-w-0", flush && "overflow-hidden", className)}>
      {title && (
        <div className={cn("flex min-h-[49px] items-center justify-between gap-3 px-4 py-2.5 sm:px-5", flush && "border-b border-zinc-200 dark:border-white/[0.06]")}>
          <div className="min-w-0">
            <h2 className="text-[14px] font-semibold text-zinc-950 dark:text-white">{title}</h2>
            {sub && <p className="mt-0.5 text-[12px] text-zinc-500">{sub}</p>}
          </div>
          {right && <div className="shrink-0">{right}</div>}
        </div>
      )}
      {flush ? children : <div className={cn("px-4 pb-4 sm:px-5 sm:pb-5", !title && "pt-4 sm:pt-5")}>{children}</div>}
    </section>
  );
}

export const linkCls =
  "text-[13px] text-zinc-600 underline-offset-4 transition-colors hover:text-zinc-950 hover:underline dark:text-zinc-400 dark:hover:text-white";
export const btnDanger =
  "inline-flex h-10 items-center justify-center gap-2 rounded-lg bg-red-600 px-4 text-[14px] font-medium text-white transition hover:bg-red-700 disabled:cursor-not-allowed disabled:opacity-50";
export const btnSm = "h-8 px-3 text-[13px]";
export const iconBtn =
  "inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-md text-zinc-500 transition-colors hover:bg-zinc-100 hover:text-zinc-950 disabled:opacity-30 dark:hover:bg-white/[0.07] dark:hover:text-white";

/* ── states ───────────────────────────────────────────────────────── */

export function Skeleton({ className }: { className?: string }) {
  return <div aria-hidden className={cn("animate-pulse rounded-md bg-zinc-200/70 motion-reduce:animate-none dark:bg-white/[0.06]", className)} />;
}

export function SkeletonRows({ rows = 6 }: { rows?: number }) {
  return (
    <div role="status" aria-label="Loading" className={cn("divide-y", ui.divide)}>
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} className="flex items-center gap-4 px-5 py-3.5">
          <Skeleton className="h-3.5 w-28" />
          <Skeleton className="h-3.5 flex-1" />
          <Skeleton className="h-3.5 w-16" />
        </div>
      ))}
    </div>
  );
}

export function EmptyState({ title, body, children }: { title: string; body?: React.ReactNode; children?: React.ReactNode }) {
  return (
    <div className="px-6 py-14 text-center">
      <p className="text-[15px] font-medium text-zinc-950 dark:text-white">{title}</p>
      {body && <p className="mx-auto mt-1 max-w-[46ch] text-[14px] leading-relaxed text-zinc-600 dark:text-zinc-400">{body}</p>}
      {children && <div className="mt-5 flex flex-wrap justify-center gap-2">{children}</div>}
    </div>
  );
}

export function ErrorState({ message, onRetry }: { message: string; onRetry?: () => void }) {
  return (
    <div role="alert" className="px-6 py-14 text-center">
      <AlertCircle className="mx-auto mb-3 h-5 w-5" style={{ color: DECISION_COLOR.deny }} aria-hidden />
      <p className="text-[15px] font-medium text-zinc-950 dark:text-white">{message}</p>
      {onRetry && (
        <button type="button" onClick={onRetry} className={cn(ui.btnSecondary, btnSm, "mt-4")}>
          <RefreshCw className="h-3.5 w-3.5" /> Try again
        </button>
      )}
    </div>
  );
}

export function FormError({ children }: { children: React.ReactNode }) {
  return (
    <p role="alert" className="rounded-lg border border-red-200 bg-red-50 px-3.5 py-2.5 text-[13px] text-red-700 dark:border-red-500/20 dark:bg-red-500/10 dark:text-red-300">
      {children}
    </p>
  );
}

/* ── small pieces ─────────────────────────────────────────────────── */

export function CopyButton({ text, label = "Copy", className }: { text: string; label?: string; className?: string }) {
  const [done, setDone] = useState(false);
  const toast = useToast();
  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      setDone(true);
      setTimeout(() => setDone(false), 1500);
    } catch {
      toast("Couldn't copy. Select the text and copy it yourself.", "error");
    }
  }
  return (
    <button type="button" onClick={copy} aria-label={done ? "Copied" : label} title={label} className={cn(iconBtn, "h-7 w-7", className)}>
      {done ? <Check className="h-3.5 w-3.5" style={{ color: DECISION_COLOR.allow }} /> : <Copy className="h-3.5 w-3.5" />}
    </button>
  );
}

export function CodeBlock({ code, title }: { code: string; title?: string }) {
  return (
    <div className="overflow-hidden rounded-xl border border-zinc-200 bg-zinc-50 dark:border-white/[0.08] dark:bg-black/30">
      <div className="flex items-center justify-between border-b border-zinc-200 py-1 pl-4 pr-2 dark:border-white/[0.06]">
        <span className="font-mono text-[12px] text-zinc-500">{title}</span>
        <CopyButton text={code} label="Copy code" />
      </div>
      <pre tabIndex={0} className="overflow-x-auto p-4 font-mono text-[12.5px] leading-[1.7] text-zinc-800 dark:text-zinc-300">{code}</pre>
    </div>
  );
}

export function Segmented<T extends string>({
  value,
  options,
  onChange,
  label,
}: {
  value: T;
  options: readonly { value: T; label: string }[];
  onChange: (v: T) => void;
  label: string;
}) {
  return (
    <div role="group" aria-label={label} className="inline-flex rounded-lg border border-zinc-200 bg-white p-0.5 dark:border-white/[0.08] dark:bg-white/[0.02]">
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          aria-pressed={value === o.value}
          onClick={() => onChange(o.value)}
          className={cn(
            "h-7 whitespace-nowrap rounded-md px-2.5 text-[13px] transition-colors",
            value === o.value
              ? "bg-zinc-950 font-medium text-white dark:bg-white/[0.12]"
              : "text-zinc-600 hover:text-zinc-950 dark:text-zinc-400 dark:hover:text-white",
          )}
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}

export function Switch({ checked, onChange, label, disabled }: { checked: boolean; onChange: (v: boolean) => void; label: string; disabled?: boolean }) {
  return (
    <RSwitch.Root
      checked={checked}
      onCheckedChange={onChange}
      disabled={disabled}
      aria-label={label}
      title={label}
      className="relative h-5 w-9 shrink-0 rounded-full bg-zinc-300 transition-colors data-[state=checked]:bg-[#30A46C] disabled:opacity-50 dark:bg-white/[0.16] dark:data-[state=checked]:bg-[#30A46C]"
    >
      <RSwitch.Thumb className="block h-4 w-4 translate-x-0.5 rounded-full bg-white shadow transition-transform data-[state=checked]:translate-x-[18px]" />
    </RSwitch.Root>
  );
}

export function Field({ label, hint, error, children }: { label: string; hint?: React.ReactNode; error?: string | null; children: (p: { id: string; "aria-describedby"?: string; "aria-invalid"?: boolean }) => React.ReactNode }) {
  const id = useId();
  const note = error || hint;
  return (
    <div>
      <label htmlFor={id} className={ui.label}>{label}</label>
      {children({ id, "aria-describedby": note ? `${id}-note` : undefined, "aria-invalid": error ? true : undefined })}
      {note && (
        <p id={`${id}-note`} className={cn("mt-1.5 text-[12px]", error ? "text-red-600 dark:text-red-400" : "text-zinc-500")}>{note}</p>
      )}
    </div>
  );
}

export function timeAgo(iso: string | null | undefined): string {
  if (!iso) return "Never";
  const s = Math.max(0, Math.floor((Date.now() - new Date(iso).getTime()) / 1000));
  if (s < 60) return `${s}s ago`;
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`;
  return `${Math.floor(s / 86400)}d ago`;
}

export function TimeAgo({ at, className }: { at: string | null | undefined; className?: string }) {
  return at ? (
    <time dateTime={at} title={new Date(at).toLocaleString()} className={cn("whitespace-nowrap tabular-nums", className)}>{timeAgo(at)}</time>
  ) : (
    <span className={className}>Never</span>
  );
}

/* ── dialogs ──────────────────────────────────────────────────────── */

const overlayCls = "fixed inset-0 z-[6000] bg-black/50 backdrop-blur-[2px] data-[state=open]:animate-in data-[state=open]:fade-in-0 motion-reduce:animate-none";

export function Modal({
  open,
  onClose,
  title,
  description,
  children,
  footer,
  size = "md",
  dismissable = true,
}: {
  open: boolean;
  onClose: () => void;
  title: string;
  description?: React.ReactNode;
  children?: React.ReactNode;
  footer?: React.ReactNode;
  size?: "sm" | "md" | "lg";
  /** False when closing by accident would lose something, like a key shown once. */
  dismissable?: boolean;
}) {
  const keep = (e: Event) => !dismissable && e.preventDefault();
  return (
    <RDialog.Root open={open} onOpenChange={(o) => !o && onClose()}>
      <RDialog.Portal>
        <RDialog.Overlay className={overlayCls} />
        <RDialog.Content
          onPointerDownOutside={keep}
          onEscapeKeyDown={keep}
          {...(description ? {} : { "aria-describedby": undefined })}
          className={cn(
            "fixed inset-x-0 bottom-0 z-[6001] flex max-h-[92dvh] flex-col rounded-t-2xl border border-zinc-200 bg-white shadow-2xl outline-none sm:inset-x-auto sm:bottom-auto sm:left-1/2 sm:top-1/2 sm:w-full sm:-translate-x-1/2 sm:-translate-y-1/2 sm:rounded-2xl dark:border-white/[0.1] dark:bg-[#0E0F14]",
            "data-[state=open]:animate-in data-[state=open]:fade-in-0 motion-reduce:animate-none",
            size === "sm" ? "sm:max-w-[420px]" : size === "md" ? "sm:max-w-[520px]" : "sm:max-w-[760px]",
          )}
        >
          <div className="flex items-start justify-between gap-4 px-5 pt-5 sm:px-6">
            <div>
              <RDialog.Title className="text-[17px] font-semibold tracking-tight text-zinc-950 dark:text-white">{title}</RDialog.Title>
              {description && (
                <RDialog.Description className="mt-1 text-[14px] leading-relaxed text-zinc-600 dark:text-zinc-400">{description}</RDialog.Description>
              )}
            </div>
            {dismissable && (
              <RDialog.Close aria-label="Close" className={cn(iconBtn, "-mr-1.5 -mt-1")}>
                <X className="h-4 w-4" />
              </RDialog.Close>
            )}
          </div>
          <div className="min-h-0 flex-1 overflow-y-auto px-5 py-5 sm:px-6">{children}</div>
          {footer && <div className="flex justify-end gap-2 border-t border-zinc-200 px-5 py-4 sm:px-6 dark:border-white/[0.06]">{footer}</div>}
        </RDialog.Content>
      </RDialog.Portal>
    </RDialog.Root>
  );
}

/** Side panel: details of one item, with the list still visible behind it. */
export function Drawer({ open, onClose, title, children, side = "right" }: { open: boolean; onClose: () => void; title: string; children: React.ReactNode; side?: "left" | "right" }) {
  return (
    <RDialog.Root open={open} onOpenChange={(o) => !o && onClose()}>
      <RDialog.Portal>
        <RDialog.Overlay className={overlayCls} />
        <RDialog.Content
          aria-describedby={undefined}
          className={cn(
            "fixed inset-y-0 z-[6001] flex w-full flex-col bg-white shadow-2xl outline-none motion-reduce:animate-none dark:bg-[#0D0E13]",
            "data-[state=open]:animate-in data-[state=open]:duration-200",
            side === "right"
              ? "right-0 max-w-[520px] border-l border-zinc-200 data-[state=open]:slide-in-from-right dark:border-white/[0.08]"
              : "left-0 max-w-[280px] border-r border-zinc-200 data-[state=open]:slide-in-from-left dark:border-white/[0.08]",
          )}
        >
          <div className="flex h-14 shrink-0 items-center justify-between border-b border-zinc-200 pl-5 pr-3 dark:border-white/[0.06]">
            <RDialog.Title className="text-[15px] font-semibold text-zinc-950 dark:text-white">{title}</RDialog.Title>
            <RDialog.Close aria-label="Close" className={iconBtn}><X className="h-4 w-4" /></RDialog.Close>
          </div>
          <div className="min-h-0 flex-1 overflow-y-auto">{children}</div>
        </RDialog.Content>
      </RDialog.Portal>
    </RDialog.Root>
  );
}

/** Asks before a destructive action. Stays open, with the error, if it fails. */
export function ConfirmDialog({
  open,
  onClose,
  title,
  body,
  confirm,
  onConfirm,
  danger = true,
}: {
  open: boolean;
  onClose: () => void;
  title: string;
  body: React.ReactNode;
  confirm: string;
  onConfirm: () => Promise<void>;
  danger?: boolean;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => { if (open) setError(""); }, [open]);
  async function run() {
    setBusy(true);
    setError("");
    try {
      await onConfirm();
      onClose();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={title}
      description={body}
      size="sm"
      footer={
        <>
          <button type="button" onClick={onClose} className={ui.btnSecondary}>Cancel</button>
          <button type="button" onClick={run} disabled={busy} className={danger ? btnDanger : ui.btnPrimary}>{busy ? "Working…" : confirm}</button>
        </>
      }
    >
      {error && <FormError>{error}</FormError>}
    </Modal>
  );
}

/* ── toasts ───────────────────────────────────────────────────────── */

type Tone = "success" | "error";
const ToastContext = createContext<(message: string, tone?: Tone) => void>(() => {});
export const useToast = () => useContext(ToastContext);

export function ToastProvider({ children }: { children: React.ReactNode }) {
  const [toasts, setToasts] = useState<{ id: number; message: string; tone: Tone }[]>([]);
  const next = useRef(0);
  const dismiss = useCallback((id: number) => setToasts((t) => t.filter((x) => x.id !== id)), []);
  const show = useCallback((message: string, tone: Tone = "success") => {
    const id = next.current++;
    setToasts((t) => [...t.slice(-2), { id, message, tone }]);
    setTimeout(() => dismiss(id), tone === "error" ? 8000 : 4000);
  }, [dismiss]);
  return (
    <ToastContext.Provider value={show}>
      {children}
      <div aria-live="polite" className="pointer-events-none fixed inset-x-4 bottom-4 z-[7000] flex flex-col items-end gap-2">
        {toasts.map((t) => (
          <div
            key={t.id}
            role={t.tone === "error" ? "alert" : "status"}
            className="pointer-events-auto flex max-w-[380px] items-center gap-2.5 rounded-xl border border-zinc-200 bg-white py-2 pl-3.5 pr-2 text-[13px] text-zinc-800 shadow-xl animate-in fade-in-0 slide-in-from-bottom-2 motion-reduce:animate-none dark:border-white/[0.1] dark:bg-[#16171D] dark:text-zinc-200"
          >
            {t.tone === "error"
              ? <AlertCircle className="h-4 w-4 shrink-0" style={{ color: DECISION_COLOR.deny }} />
              : <CheckCircle2 className="h-4 w-4 shrink-0" style={{ color: DECISION_COLOR.allow }} />}
            <span className="flex-1">{t.message}</span>
            <button type="button" onClick={() => dismiss(t.id)} aria-label="Dismiss" className={cn(iconBtn, "h-7 w-7")}><X className="h-3.5 w-3.5" /></button>
          </div>
        ))}
      </div>
    </ToastContext.Provider>
  );
}

/* ── data ─────────────────────────────────────────────────────────── */

export const errorMessage = (err: unknown) => (err instanceof Error && err.message ? err.message : "Something went wrong. Please try again.");

/**
 * fetch for the dashboard's JSON routes: throws the server's own message on a
 * failure, and sends an ended session to sign-in and back.
 */
export async function api<T>(url: string, init?: { method?: string; body?: unknown }): Promise<T> {
  let res: Response;
  try {
    res = await fetch(url, {
      method: init?.method,
      ...(init?.body !== undefined ? { headers: { "Content-Type": "application/json" }, body: JSON.stringify(init.body) } : {}),
    });
  } catch {
    throw new Error("Can't reach Lelu. Check your connection and try again.");
  }
  if (res.status === 401) {
    window.location.assign(`/login?next=${encodeURIComponent(window.location.pathname + window.location.search)}`);
    return new Promise<T>(() => {}); // the page is leaving
  }
  const data = (await res.json().catch(() => null)) as (T & { error?: string }) | null;
  if (!res.ok || data === null) throw new Error(data?.error || `Request failed (${res.status}).`);
  return data;
}

/**
 * Loads a URL and optionally keeps it fresh while the tab is visible. A failed
 * refresh keeps the last data on screen and reports `error` beside it.
 */
export function useApi<T>(url: string | null, refreshMs = 0) {
  const [state, setState] = useState<{ url: string | null; data: T | null; error: string }>({ url: null, data: null, error: "" });
  const seq = useRef(0);
  const load = useCallback(async () => {
    if (!url) return;
    const mine = ++seq.current;
    try {
      const data = await api<T>(url);
      if (mine === seq.current) setState({ url, data, error: "" });
    } catch (err) {
      if (mine === seq.current) setState((s) => ({ url, data: s.url === url ? s.data : null, error: errorMessage(err) }));
    }
  }, [url]);
  useEffect(() => {
    load();
    if (!refreshMs) return;
    const t = setInterval(() => { if (!document.hidden) load(); }, refreshMs);
    return () => clearInterval(t);
  }, [load, refreshMs]);
  const setData = useCallback((fn: (d: T) => T) => setState((s) => (s.data ? { ...s, data: fn(s.data) } : s)), []);
  const current = state.url === url;
  return {
    data: state.data,
    /** Still the previous URL's data, while the new one loads. */
    stale: !current && state.data !== null,
    loading: !!url && state.data === null && !(current && state.error),
    error: current ? state.error : "",
    reload: load,
    setData,
  };
}
