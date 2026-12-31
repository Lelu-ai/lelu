import type { Metadata } from "next";
import type { ReactNode } from "react";

export const metadata: Metadata = {
  title: "CLI and MCP Server",
  description:
    "Use the Lelu CLI for local development, policies and audit logs, and run the MCP server for assistants such as Cursor and Claude.",
};

export default function CliLayout({ children }: { children: ReactNode }) {
  return children;
}
