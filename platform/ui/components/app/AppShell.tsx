"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { usePathname, useRouter } from "next/navigation";
import Link from "next/link";
import { Dialog as RDialog, DropdownMenu, Popover } from "radix-ui";
import {
  Activity, Bell, ClipboardCheck, BookOpen, Bot, CornerDownLeft, FlaskConical, KeyRound, LayoutDashboard, LogOut,
  Menu, Plug, Search, ShieldAlert, ShieldCheck, SlidersHorizontal, Users, type LucideIcon,
} from "lucide-react";
import { LeluMark } from "@/components/ui/LeluMark";
import { ThemeToggle } from "@/components/ThemeToggle";
import { Drawer, iconBtn, Skeleton, ToastProvider, useApi } from "@/components/app/kit";
import { ReviewQueueContext, useReviewQueue } from "@/components/app/review-queue";
import type { ReviewQueueStatus } from "@/lib/review-status";
import type { Alert } from "@/lib/decision-explain";
import { DECISION_COLOR } from "@/lib/ui";
import { cn } from "@/lib/utils";

interface User { name: string; email: string; isAdmin?: boolean }
interface NavItem { name: string; href: string; icon: LucideIcon; keywords?: string; also?: string }

const NAV: { title: string; items: NavItem[] }[] = [
  {
    title: "Monitor",
    items: [
      { name: "Overview", href: "/dashboard", icon: LayoutDashboard, keywords: "home metrics" },
      { name: "Reviews", href: "/reviews", icon: ClipboardCheck, keywords: "approve deny human approval queue pending" },
      { name: "Activity", href: "/audit", icon: Activity, keywords: "audit log events decisions traces", also: "/traces" },
      { name: "Security", href: "/nhi", icon: ShieldAlert, keywords: "alerts injection risk identities nhi" },
    ],
  },
  {
    title: "Configure",
    items: [
      { name: "Connect", href: "/connect", icon: Plug, keywords: "mcp sdk install quickstart integrate" },
      { name: "Agents", href: "/agents", icon: Bot, keywords: "registry suspend" },
      { name: "Policies", href: "/policies", icon: ShieldCheck, keywords: "rules allow deny" },
      { name: "API keys", href: "/api-key", icon: KeyRound, keywords: "credentials secrets revoke" },
    ],
  },
];
const ADMIN: NavItem = { name: "Admin", href: "/admin", icon: Users };
const RESOURCES: NavItem[] = [
  { name: "Docs", href: "/docs", icon: BookOpen, keywords: "help documentation guide" },
  { name: "Sandbox", href: "/sandbox", icon: FlaskConical, keywords: "playground try" },
];
const COMMANDS: NavItem[] = [
  { name: "Create an API key", href: "/api-key?new=1", icon: KeyRound },
  { name: "Create a policy", href: "/policies?new=1", icon: ShieldCheck },
  { name: "Preview a policy change", href: "/policies/safety", icon: SlidersHorizontal, keywords: "simulate blast radius replay" },
  { name: "Create a reviewer key", href: "/reviews#reviewer-keys", icon: KeyRound, keywords: "approve from code" },
  { name: "Register an agent", href: "/agents?new=1", icon: Bot },
  { name: "Show denied calls", href: "/audit?decision=denied", icon: Activity, keywords: "blocked failed" },
  { name: "Show calls that need review", href: "/audit?decision=human_review", icon: Activity, keywords: "human approval" },
];

const isActive = (path: string, i: NavItem) =>
  [i.href, i.also].some((h) => h && (path === h || path.startsWith(`${h}/`)));

function NavLinks({ admin, onNavigate }: { admin: boolean; onNavigate?: () => void }) {
  const pathname = usePathname();
  const waiting = useReviewQueue()?.pending ?? 0;
  const row = (i: NavItem) => {
    const active = isActive(pathname, i);
    return (
      <Link
        key={i.href}
        href={i.href}
        onClick={onNavigate}
        aria-current={active ? "page" : undefined}
        className={cn(
          "flex h-9 items-center gap-2.5 rounded-lg px-2.5 text-[14px] transition-colors lg:h-8 lg:text-[13.5px]",
          active
            ? "bg-zinc-200/70 font-medium text-zinc-950 dark:bg-white/[0.08] dark:text-white"
            : "text-zinc-600 hover:bg-zinc-100 hover:text-zinc-950 dark:text-zinc-400 dark:hover:bg-white/[0.04] dark:hover:text-white",
        )}
      >
        <i.icon className="h-4 w-4 shrink-0" strokeWidth={1.75} aria-hidden />
        {i.name}
        {i.href === "/reviews" && waiting > 0 && <span aria-label={`${waiting} waiting`} className="ml-auto rounded-full px-1.5 text-[11.5px] font-medium tabular-nums leading-[18px] text-zinc-950" style={{ background: DECISION_COLOR.human_review }}>{waiting > 99 ? "99+" : waiting}</span>}
      </Link>
    );
  };
  return (
    <nav aria-label="Product" className="flex flex-1 flex-col gap-5 px-3 py-4">
      {NAV.map((g) => (
        <div key={g.title}>
          <p className="mb-1 px-2.5 text-[12px] text-zinc-500">{g.title}</p>
          <div className="space-y-0.5">{[...g.items, ...(admin && g.title === "Configure" ? [ADMIN] : [])].map(row)}</div>
        </div>
      ))}
      <div className="mt-auto space-y-0.5 border-t border-zinc-200 pt-3 dark:border-white/[0.06]">{RESOURCES.map(row)}</div>
    </nav>
  );
}

function CommandMenu({ open, onOpenChange, admin }: { open: boolean; onOpenChange: (o: boolean) => void; admin: boolean }) {
  const router = useRouter();
  const [q, setQ] = useState("");
  const [at, setAt] = useState(0);
  const list = useRef<HTMLDivElement>(null);
  useEffect(() => { if (open) { setQ(""); setAt(0); } }, [open]);

  const results = useMemo(() => {
    const term = q.trim().toLowerCase();
    const all = [...NAV.flatMap((g) => g.items), ...(admin ? [ADMIN] : []), ...COMMANDS, ...RESOURCES];
    const hits = term ? all.filter((i) => `${i.name} ${i.keywords ?? ""}`.toLowerCase().includes(term)) : all;
    // Anything typed can also be looked up in the activity log: a trace id, tool or agent.
    return term
      ? [...hits, { name: `Search activity for “${q.trim()}”`, href: `/audit?q=${encodeURIComponent(q.trim())}`, icon: Search } as NavItem]
      : hits;
  }, [q, admin]);
  useEffect(() => { list.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: "nearest" }); }, [at]);

  const go = (i?: NavItem) => { if (i) { onOpenChange(false); router.push(i.href); } };
  return (
    <RDialog.Root open={open} onOpenChange={onOpenChange}>
      <RDialog.Portal>
        <RDialog.Overlay className="fixed inset-0 z-[6000] bg-black/50 backdrop-blur-[2px]" />
        <RDialog.Content
          aria-describedby={undefined}
          className="fixed left-1/2 top-[14vh] z-[6001] w-[calc(100%-2rem)] max-w-[560px] -translate-x-1/2 overflow-hidden rounded-2xl border border-zinc-200 bg-white shadow-2xl outline-none dark:border-white/[0.1] dark:bg-[#0E0F14]"
        >
          <RDialog.Title className="sr-only">Search and commands</RDialog.Title>
          <div className="flex items-center gap-3 border-b border-zinc-200 px-4 dark:border-white/[0.06]">
            <Search className="h-4 w-4 shrink-0 text-zinc-500" aria-hidden />
            <input
              value={q}
              onChange={(e) => { setQ(e.target.value); setAt(0); }}
              onKeyDown={(e) => {
                if (e.key === "ArrowDown") { e.preventDefault(); setAt((n) => Math.min(n + 1, results.length - 1)); }
                else if (e.key === "ArrowUp") { e.preventDefault(); setAt((n) => Math.max(n - 1, 0)); }
                else if (e.key === "Enter") { e.preventDefault(); go(results[at]); }
              }}
              placeholder="Go to a page, or paste a trace ID"
              role="combobox"
              aria-expanded="true"
              aria-controls="command-results"
              aria-activedescendant={results[at] ? `command-${at}` : undefined}
              aria-label="Search"
              className="h-12 w-full bg-transparent text-[15px] text-zinc-950 outline-none placeholder:text-zinc-500 dark:text-white"
            />
          </div>
          <div ref={list} id="command-results" role="listbox" aria-label="Results" className="max-h-[46vh] overflow-y-auto p-2">
            {results.map((i, n) => (
              <div
                key={i.href + i.name}
                id={`command-${n}`}
                role="option"
                aria-selected={n === at}
                onMouseMove={() => setAt(n)}
                onClick={() => go(i)}
                className={cn(
                  "flex h-10 cursor-pointer items-center gap-3 rounded-lg px-3 text-[14px] text-zinc-700 dark:text-zinc-300",
                  n === at && "bg-zinc-100 text-zinc-950 dark:bg-white/[0.07] dark:text-white",
                )}
              >
                <i.icon className="h-4 w-4 shrink-0 text-zinc-500" strokeWidth={1.75} aria-hidden />
                <span className="truncate">{i.name}</span>
                {n === at && <CornerDownLeft className="ml-auto h-3.5 w-3.5 text-zinc-500" aria-hidden />}
              </div>
            ))}
          </div>
        </RDialog.Content>
      </RDialog.Portal>
    </RDialog.Root>
  );
}

export const ALERT_COLOR: Record<Alert["severity"], string> = {
  critical: DECISION_COLOR.deny,
  warning: DECISION_COLOR.human_review,
  info: "#8B8D98",
};

function AlertsMenu() {
  const { data, error } = useApi<{ alerts: Alert[] }>("/api/dashboard/alerts", 60_000);
  const [open, setOpen] = useState(false);
  const pathname = usePathname();
  useEffect(() => setOpen(false), [pathname]);
  const alerts = data?.alerts ?? [];
  const urgent = alerts.filter((a) => a.severity !== "info");
  return (
    <Popover.Root open={open} onOpenChange={setOpen}>
      <Popover.Trigger aria-label={alerts.length ? `Alerts, ${alerts.length}` : "Alerts"} className={cn(iconBtn, "relative")}>
        <Bell className="h-4 w-4" />
        {urgent.length > 0 && (
          <span aria-hidden className="absolute right-1 top-1 h-2 w-2 rounded-full ring-2 ring-[#FAFAFA] dark:ring-[#0A0B10]" style={{ background: ALERT_COLOR[urgent[0].severity] }} />
        )}
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Content align="end" sideOffset={8} collisionPadding={12} className="z-[6000] w-[min(380px,calc(100vw-1.5rem))] overflow-hidden rounded-xl border border-zinc-200 bg-white shadow-xl outline-none dark:border-white/[0.1] dark:bg-[#111218]">
          <p className="border-b border-zinc-200 px-4 py-3 text-[14px] font-semibold text-zinc-950 dark:border-white/[0.06] dark:text-white">Alerts</p>
          {alerts.length === 0 ? (
            <p className="px-4 py-8 text-center text-[13px] text-zinc-600 dark:text-zinc-400">{error || (data ? "Nothing needs your attention." : "Loading…")}</p>
          ) : (
            <ul className="max-h-[60vh] divide-y divide-zinc-200 overflow-y-auto dark:divide-white/[0.06]">
              {alerts.map((a) => (
                <li key={a.id}>
                  <Link href={a.href} onClick={() => setOpen(false)} className="flex gap-3 px-4 py-3 transition-colors hover:bg-zinc-50 dark:hover:bg-white/[0.03]">
                    <span aria-hidden className="mt-1.5 h-2 w-2 shrink-0 rounded-full" style={{ background: ALERT_COLOR[a.severity] }} />
                    <span>
                      <span className="block text-[13.5px] font-medium text-zinc-950 dark:text-white">{a.title}</span>
                      <span className="mt-0.5 block text-[12.5px] leading-relaxed text-zinc-600 dark:text-zinc-400">{a.body}</span>
                    </span>
                  </Link>
                </li>
              ))}
            </ul>
          )}
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  );
}

function AccountMenu({ user }: { user: User | null }) {
  const router = useRouter();
  async function logout() {
    const res = await fetch("/api/auth/logout", { method: "POST" }).catch(() => null);
    const data = (await res?.json().catch(() => ({}))) as { redirect?: string } | undefined;
    // SSO with IdP logout: the IdP ends its session and returns to /login.
    if (data?.redirect) return window.location.assign(data.redirect);
    router.push("/");
    router.refresh();
  }
  if (!user) return <Skeleton className="h-8 w-8 rounded-full" />;
  const initials = (user.name || user.email).split(/[\s@]/).filter(Boolean).map((w) => w[0]).slice(0, 2).join("").toUpperCase();
  const item = "flex h-9 cursor-pointer items-center gap-2.5 rounded-lg px-2.5 text-[14px] text-zinc-700 outline-none data-[highlighted]:bg-zinc-100 dark:text-zinc-300 dark:data-[highlighted]:bg-white/[0.06]";
  return (
    <DropdownMenu.Root>
      <DropdownMenu.Trigger aria-label="Account menu" className="flex h-8 w-8 items-center justify-center rounded-full bg-zinc-950 text-[11px] font-semibold text-white transition hover:opacity-85 dark:bg-white dark:text-zinc-950">
        {initials}
      </DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content align="end" sideOffset={8} className="z-[6000] w-60 rounded-xl border border-zinc-200 bg-white p-1.5 shadow-xl dark:border-white/[0.1] dark:bg-[#111218]">
          <div className="px-2.5 pb-2.5 pt-1.5">
            <p className="truncate text-[14px] font-medium text-zinc-950 dark:text-white">{user.name}</p>
            <p className="truncate text-[12.5px] text-zinc-500">{user.email}</p>
          </div>
          <DropdownMenu.Separator className="-mx-1.5 mb-1.5 h-px bg-zinc-200 dark:bg-white/[0.06]" />
          <DropdownMenu.Item asChild><Link href="/pricing" className={item}>Plans and pricing</Link></DropdownMenu.Item>
          <DropdownMenu.Item asChild><Link href="/" className={item}>Lelu home page</Link></DropdownMenu.Item>
          <DropdownMenu.Item onSelect={logout} className={item}><LogOut className="h-4 w-4" /> Sign out</DropdownMenu.Item>
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  );
}

function Brand() {
  return (
    <Link href="/dashboard" className="flex items-center gap-2.5" aria-label="Lelu overview">
      <LeluMark size={18} />
      <span className="text-[14px] font-bold uppercase tracking-[0.08em] text-zinc-950 dark:text-white">Lelu</span>
    </Link>
  );
}

export function AppShell({ children }: { children: React.ReactNode }) {
  const { data } = useApi<{ user: User }>("/api/auth/me");
  const queue = useApi<ReviewQueueStatus>("/api/dashboard/reviews", 30_000);
  const reviews = useMemo(() => ({
    // If the status can't be read, let the Reviews page load and report its own error.
    status: queue.data ?? (queue.error ? { enabled: true, pending: null } : null),
    reload: queue.reload,
  }), [queue.data, queue.error, queue.reload]);
  const user = data?.user ?? null;
  const admin = !!user?.isAdmin;
  const [menu, setMenu] = useState(false);
  const [search, setSearch] = useState(false);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") { e.preventDefault(); setSearch((o) => !o); }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  return (
    <ToastProvider>
    <ReviewQueueContext.Provider value={reviews}>
      <a href="#content" className="sr-only z-[8000] rounded-lg bg-zinc-950 px-4 py-2 text-[14px] text-white focus:not-sr-only focus:fixed focus:left-3 focus:top-3 dark:bg-white dark:text-zinc-950">
        Skip to content
      </a>
      <div className="flex min-h-screen w-full">
        <aside className="sticky top-0 hidden h-screen w-[228px] shrink-0 flex-col overflow-y-auto border-r border-zinc-200 bg-zinc-50 lg:flex dark:border-white/[0.06] dark:bg-[#08090D]">
          <div className="flex h-14 shrink-0 items-center px-5"><Brand /></div>
          <NavLinks admin={admin} />
        </aside>

        <div className="flex min-w-0 flex-1 flex-col">
          <header className="sticky top-0 z-[100] flex h-14 shrink-0 items-center gap-2 border-b border-zinc-200 bg-[#FAFAFA]/85 px-4 backdrop-blur-xl sm:px-6 dark:border-white/[0.06] dark:bg-[#0A0B10]/80">
            <button type="button" onClick={() => setMenu(true)} aria-label="Open menu" className={cn(iconBtn, "-ml-1.5 lg:hidden")}><Menu className="h-[18px] w-[18px]" /></button>
            <div className="lg:hidden"><Brand /></div>
            <button
              type="button"
              onClick={() => setSearch(true)}
              aria-label="Search"
              className="ml-auto flex h-8 items-center gap-2 rounded-lg px-2 text-[13px] text-zinc-500 transition-colors hover:text-zinc-950 sm:w-64 sm:border sm:border-zinc-200 sm:bg-white sm:px-2.5 lg:ml-0 dark:hover:text-white sm:dark:border-white/[0.08] sm:dark:bg-white/[0.03]"
            >
              <Search className="h-4 w-4 sm:h-3.5 sm:w-3.5" aria-hidden />
              <span className="hidden sm:inline">Search or jump to</span>
              <kbd className="ml-auto hidden font-mono text-[11px] sm:inline">Ctrl K</kbd>
            </button>
            <div className="flex items-center gap-1 lg:ml-auto">
              <AlertsMenu />
              <ThemeToggle />
              <span className="w-1" />
              <AccountMenu user={user} />
            </div>
          </header>
          <main id="content" tabIndex={-1} className="min-w-0 flex-1 outline-none">{children}</main>
        </div>
      </div>

      <Drawer open={menu} onClose={() => setMenu(false)} title="Menu" side="left">
        <div className="flex min-h-full flex-col"><NavLinks admin={admin} onNavigate={() => setMenu(false)} /></div>
      </Drawer>
      <CommandMenu open={search} onOpenChange={setSearch} admin={admin} />
    </ReviewQueueContext.Provider>
    </ToastProvider>
  );
}
