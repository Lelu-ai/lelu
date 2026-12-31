import type { Metadata } from "next";
import type { ReactNode } from "react";

export const metadata: Metadata = {
  title: "Authorization Playground",
  description:
    "Send real authorization requests to Lelu with a sandbox key and see the decision. No account needed.",
};

export default function SandboxLayout({ children }: { children: ReactNode }) {
  return children;
}
