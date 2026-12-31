"use client";

import { usePathname } from "next/navigation";
import { AppShell } from "@/components/app/AppShell";
import { ConditionalFooter } from "@/components/ConditionalFooter";
import { isAppRoute, SiteNav } from "@/components/SiteNav";

/* The docs size their sidebars to the viewport, and the demo and sign-in pages
   fill the screen, so those keep their own size on large displays. */
const UNSCALED = ["/docs", "/demo", "/login", "/register", "/forgot-password", "/reset-password"];

/** The product pages get the app shell; everything else gets the site nav and footer. */
export function SiteChrome({ children }: { children: React.ReactNode }) {
  const pathname = usePathname();
  if (isAppRoute(pathname)) return <AppShell>{children}</AppShell>;
  const scaled = !UNSCALED.some((p) => pathname === p || pathname.startsWith(`${p}/`));
  return (
    <div className={`flex flex-1 flex-col ${scaled ? "site-scale" : ""}`}>
      <SiteNav />
      <main className="flex-1">{children}</main>
      <ConditionalFooter />
    </div>
  );
}
