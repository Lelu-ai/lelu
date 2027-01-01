"use client";
import { usePathname } from "next/navigation";
import { SiteFooter } from "@/components/site/SiteFooter";
import { isAppRoute } from "@/components/SiteNav";

const HIDE_ON = ["/demo", "/login", "/register", "/forgot-password", "/reset-password"];

export function ConditionalFooter() {
  const pathname = usePathname();
  // Product pages are an app, not a marketing page: no site footer there.
  if (HIDE_ON.includes(pathname) || isAppRoute(pathname)) return null;
  return <SiteFooter home={pathname === "/"} />;
}
