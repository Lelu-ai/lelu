import type { Metadata } from "next";
import "./globals.css";
import { ThemeProvider } from "@/components/ThemeProvider";
import { SiteNav } from "@/components/SiteNav";
import { ConditionalFooter } from "@/components/ConditionalFooter";
import { Inter, JetBrains_Mono } from "next/font/google";
import { cn } from "@/lib/utils";

const inter = Inter({ subsets: ["latin"], variable: "--font-sans" });
const mono = JetBrains_Mono({ subsets: ["latin"], variable: "--font-mono" });

export const metadata: Metadata = {
  title: {
    default: "Lelu - Guardrails for Claude Code, Codex and AI Agents",
    template: "%s | Lelu",
  },
  description:
    "Stop Claude Code before it runs rm -rf ~. Lelu is an open-source authorization engine that checks what AI agents do before they do it, with human approval and an audit log.",
  applicationName: "Lelu",
  icons: {
    icon: [
      { url: "/lelu-mark.svg", type: "image/svg+xml" },
      { url: "/favicon.png", type: "image/png" },
    ],
    shortcut: "/favicon.png",
    apple: "/favicon.png",
  },
};

export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="en" suppressHydrationWarning className={cn("font-sans", inter.variable, mono.variable)}>
      <body className="bg-[#FAFAFA] dark:bg-[#0A0B10] text-zinc-950 dark:text-zinc-100 font-sans min-h-screen selection:bg-black/10 dark:selection:bg-white/20 flex flex-col transition-colors duration-300">
        <ThemeProvider
          attribute="class"
          defaultTheme="dark"
          enableSystem={false}
          disableTransitionOnChange
        >
          <SiteNav />
          <main className="flex-1">{children}</main>
          <ConditionalFooter />
        </ThemeProvider>
      </body>
    </html>
  );
}
