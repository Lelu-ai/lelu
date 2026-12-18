"use client";

import { useEffect, useRef, useState } from "react";
import { usePathname, useRouter } from "next/navigation";
import Link from "next/link";
import { LeluMark } from "@/components/ui/LeluMark";
import { ThemeToggle } from "@/components/ThemeToggle";

interface User {
  name: string;
  email: string;
  isAdmin?: boolean;
}

const GITHUB = "https://github.com/lelu-ai/lelu";

/* Public site links: always in the top bar. */
const SITE_LINKS = [
  { name: "Docs", href: "/docs" },
  { name: "Pricing", href: "/pricing" },
  { name: "Sandbox", href: "/sandbox" },
  { name: "About", href: "/about" },
];

/* Product (signed-in) pages: shown as a tab row under the top bar. */
const APP_LINKS = [
  { name: "Overview", href: "/dashboard" },
  { name: "Agents", href: "/agents" },
  { name: "Policies", href: "/policies" },
  { name: "Reviews", href: "/reviews" },
  { name: "Audit Log", href: "/audit" },
  { name: "API Keys", href: "/api-key" },
  { name: "Security", href: "/nhi" },
];

const APP_PREFIXES = ["/dashboard", "/agents", "/policies", "/audit", "/api-key", "/nhi", "/admin", "/traces", "/reviews"];
const HIDDEN_ON = ["/demo", "/login", "/register", "/forgot-password", "/reset-password"];

export function isAppRoute(pathname: string) {
  return APP_PREFIXES.some((p) => pathname === p || pathname.startsWith(`${p}/`));
}

function isActive(pathname: string, href: string) {
  return pathname === href || pathname.startsWith(`${href}/`);
}

export function SiteNav() {
  const pathname = usePathname();
  const router = useRouter();

  const [user, setUser] = useState<User | null | "loading">("loading");
  const [mobileOpen, setMobileOpen] = useState(false);
  const [menuOpen, setMenuOpen] = useState(false);
  const menuRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    fetch("/api/auth/me")
      .then((r) => (r.ok ? r.json() : null))
      .then((d) => setUser(d?.user ?? null))
      .catch(() => setUser(null));
  }, [pathname]);

  useEffect(() => {
    function handler(e: MouseEvent) {
      if (menuRef.current && !menuRef.current.contains(e.target as Node)) setMenuOpen(false);
    }
    document.addEventListener("mousedown", handler);
    return () => document.removeEventListener("mousedown", handler);
  }, []);

  useEffect(() => {
    setMobileOpen(false);
    setMenuOpen(false);
  }, [pathname]);

  async function logout() {
    const res = await fetch("/api/auth/logout", { method: "POST" });
    const data = (await res.json().catch(() => ({}))) as { redirect?: string };
    setUser(null);
    setMenuOpen(false);
    // SSO with IdP logout: the IdP ends its session and returns to /login.
    if (data.redirect) {
      window.location.assign(data.redirect);
      return;
    }
    router.push("/");
    router.refresh();
  }

  if (HIDDEN_ON.includes(pathname)) return null;

  const signedIn = user !== null && user !== "loading";
  const showAppTabs = signedIn && isAppRoute(pathname);
  const appLinks = signedIn && user.isAdmin ? [...APP_LINKS, { name: "Admin", href: "/admin" }] : APP_LINKS;
  const initials = signedIn
    ? (user.name || user.email).split(/[\s@]/).filter(Boolean).map((w) => w[0]).slice(0, 2).join("").toUpperCase()
    : "";

  const linkCls = (active: boolean) =>
    `rounded-md px-3 py-1.5 text-[14px] transition-colors ${
      active ? "text-zinc-950 dark:text-white" : "text-zinc-600 hover:text-zinc-950 dark:text-zinc-400 dark:hover:text-white"
    }`;

  return (
    <header className="sticky top-0 z-[5000] border-b border-zinc-200/80 bg-[#FAFAFA]/80 backdrop-blur-xl dark:border-white/[0.06] dark:bg-[#0A0B10]/75">
      <nav className="relative mx-auto flex h-16 max-w-6xl items-center justify-between px-5">
        <Link href="/" className="flex items-center gap-2.5" aria-label="Lelu home">
          <LeluMark size={20} />
          <span className="text-[15px] font-bold uppercase tracking-[0.08em] text-zinc-950 dark:text-white">Lelu</span>
        </Link>

        <div className="absolute left-1/2 hidden -translate-x-1/2 items-center gap-1 md:flex">
          {SITE_LINKS.map((l) => (
            <Link key={l.href} href={l.href} className={linkCls(isActive(pathname, l.href))}>
              {l.name}
            </Link>
          ))}
          <a href={GITHUB} target="_blank" rel="noreferrer" className={linkCls(false)}>
            GitHub
          </a>
        </div>

        <div className="flex items-center gap-2">
          <ThemeToggle />

          {user === "loading" && <div className="h-8 w-8 animate-pulse rounded-full bg-zinc-200 dark:bg-white/[0.06]" />}

          {user === null && (
            <>
              <Link href="/login" className={`hidden md:block ${linkCls(false)}`}>
                Sign in
              </Link>
              <Link
                href="/docs/quickstart"
                className="hidden h-9 items-center rounded-lg bg-zinc-950 px-4 text-[14px] font-medium text-white transition hover:bg-zinc-800 sm:inline-flex dark:bg-white dark:text-zinc-950 dark:hover:bg-zinc-200"
              >
                Get started
              </Link>
            </>
          )}

          {signedIn && (
            <>
              {!isAppRoute(pathname) && (
                <Link
                  href="/dashboard"
                  className="hidden h-9 items-center rounded-lg border border-zinc-300 px-3.5 text-[14px] font-medium text-zinc-950 transition hover:bg-zinc-100 sm:inline-flex dark:border-white/[0.14] dark:text-white dark:hover:bg-white/[0.06]"
                >
                  Dashboard
                </Link>
              )}
              <div className="relative" ref={menuRef}>
                <button
                  onClick={() => setMenuOpen((v) => !v)}
                  className="flex h-8 w-8 items-center justify-center rounded-full bg-zinc-950 text-[11px] font-semibold text-white ring-offset-2 ring-offset-[#FAFAFA] transition hover:ring-2 hover:ring-zinc-300 dark:bg-white dark:text-zinc-950 dark:ring-offset-[#0A0B10] dark:hover:ring-white/20"
                  aria-label="Account menu"
                  aria-expanded={menuOpen}
                >
                  {initials}
                </button>
                {menuOpen && (
                  <div className="absolute right-0 top-full z-50 mt-2 w-60 overflow-hidden rounded-xl border border-zinc-200 bg-white shadow-xl dark:border-white/[0.08] dark:bg-[#111218]">
                    <div className="border-b border-zinc-200 px-4 py-3 dark:border-white/[0.06]">
                      <p className="truncate text-[14px] font-medium text-zinc-950 dark:text-white">{user.name}</p>
                      <p className="truncate text-[13px] text-zinc-500">{user.email}</p>
                    </div>
                    <div className="py-1">
                      {appLinks.map((item) => (
                        <Link
                          key={item.href}
                          href={item.href}
                          className="block px-4 py-2 text-[14px] text-zinc-700 transition-colors hover:bg-zinc-100 dark:text-zinc-300 dark:hover:bg-white/[0.05]"
                        >
                          {item.name === "Overview" ? "Dashboard" : item.name}
                        </Link>
                      ))}
                    </div>
                    <div className="border-t border-zinc-200 py-1 dark:border-white/[0.06]">
                      <button
                        onClick={logout}
                        className="w-full px-4 py-2 text-left text-[14px] text-red-600 transition-colors hover:bg-zinc-100 dark:text-red-400 dark:hover:bg-white/[0.05]"
                      >
                        Sign out
                      </button>
                    </div>
                  </div>
                )}
              </div>
            </>
          )}

          <button
            onClick={() => setMobileOpen((v) => !v)}
            className="flex h-9 w-9 items-center justify-center text-zinc-600 md:hidden dark:text-zinc-400"
            aria-label={mobileOpen ? "Close menu" : "Open menu"}
            aria-expanded={mobileOpen}
          >
            <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
              {mobileOpen ? (
                <>
                  <line x1="18" y1="6" x2="6" y2="18" />
                  <line x1="6" y1="6" x2="18" y2="18" />
                </>
              ) : (
                <>
                  <line x1="3" y1="7" x2="21" y2="7" />
                  <line x1="3" y1="17" x2="21" y2="17" />
                </>
              )}
            </svg>
          </button>
        </div>

        {mobileOpen && (
          <div className="absolute inset-x-0 top-full border-b border-zinc-200 bg-[#FAFAFA] shadow-lg md:hidden dark:border-white/[0.06] dark:bg-[#0A0B10]">
            <div className="flex flex-col gap-0.5 px-5 py-3">
              {[...SITE_LINKS, { name: "GitHub", href: GITHUB }, ...(user === null ? [{ name: "Sign in", href: "/login" }] : [])].map((l) => (
                <Link
                  key={l.name}
                  href={l.href}
                  className="rounded-md px-3 py-2.5 text-[15px] text-zinc-700 hover:bg-zinc-100 dark:text-zinc-300 dark:hover:bg-white/[0.05]"
                >
                  {l.name}
                </Link>
              ))}
              {user === null && (
                <Link
                  href="/docs/quickstart"
                  className="mt-2 inline-flex h-11 items-center justify-center rounded-lg bg-zinc-950 text-[15px] font-medium text-white dark:bg-white dark:text-zinc-950"
                >
                  Get started
                </Link>
              )}
            </div>
          </div>
        )}
      </nav>

      {showAppTabs && (
        <div className="mx-auto max-w-6xl px-5">
          <div className="no-scrollbar -mb-px flex gap-1 overflow-x-auto">
            {appLinks.map((l) => {
              const active = isActive(pathname, l.href) || (l.href === "/audit" && pathname.startsWith("/traces"));
              return (
                <Link
                  key={l.href}
                  href={l.href}
                  className={`relative whitespace-nowrap px-3 pb-3 pt-1 text-[14px] transition-colors ${
                    active ? "text-zinc-950 dark:text-white" : "text-zinc-500 hover:text-zinc-950 dark:hover:text-white"
                  }`}
                >
                  {l.name}
                  {active && <span className="absolute inset-x-3 bottom-0 h-0.5 rounded-full bg-zinc-950 dark:bg-white" />}
                </Link>
              );
            })}
          </div>
        </div>
      )}
    </header>
  );
}
