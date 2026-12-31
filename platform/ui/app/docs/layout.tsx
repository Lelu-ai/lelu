import { DocsEnhancements } from "@/components/docs/DocsEnhancements";
import { DocsSidebar } from "@/components/docs/DocsSidebar";
import { OnThisPage } from "@/components/docs/OnThisPage";
import type { Metadata } from "next";
import type { ReactNode } from "react";

export const metadata: Metadata = {
  // An object, not a string: a plain string here would drop the "| Lelu" suffix
  // from every page under /docs.
  title: { default: "Documentation", template: "%s | Lelu" },
  description:
    "Set up Lelu, write policies for AI agents, add human approval, and connect Claude Code, MCP servers and agent frameworks.",
};

export default function DocsLayout({ children }: { children: ReactNode }) {
  return (
    <div className="min-h-screen bg-white dark:bg-[#0A0B10]">
      <div className="docs-page flex max-w-[1400px] mx-auto w-full">
        <DocsSidebar />

        {/* Main content */}
        <main className="flex-1 min-w-0 py-10 px-10 lg:px-14">
          <div className="max-w-[720px]">{children}</div>
        </main>

        <OnThisPage />
        <DocsEnhancements />
      </div>
    </div>
  );
}
