"use client";

import { usePathname } from "next/navigation";
import { AppShell } from "@/components/app/AppShell";
import { ConditionalFooter } from "@/components/ConditionalFooter";
import { isAppRoute, SiteNav } from "@/components/SiteNav";

/** The product pages get the app shell; everything else gets the site nav and footer. */
export function SiteChrome({ children }: { children: React.ReactNode }) {
  if (isAppRoute(usePathname())) return <AppShell>{children}</AppShell>;
  return (
    <>
      <SiteNav />
      <main className="flex-1">{children}</main>
      <ConditionalFooter />
    </>
  );
}
