import type { Metadata } from "next";
import type { ReactNode } from "react";

export const metadata: Metadata = {
  title: "Installation",
  description:
    "Install the Lelu SDK, point it at an engine with its API key, and start authorizing AI agent actions.",
};

export default function InstallationLayout({ children }: { children: ReactNode }) {
  return children;
}
