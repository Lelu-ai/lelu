import type { Metadata } from "next";
import type { ReactNode } from "react";

export const metadata: Metadata = {
  title: "Request Flow",
  description:
    "See how an AI agent's action moves through Lelu, from request to decision to audit log.",
};

export default function DemoLayout({ children }: { children: ReactNode }) {
  return children;
}
