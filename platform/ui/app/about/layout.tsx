import type { Metadata } from "next";
import type { ReactNode } from "react";

export const metadata: Metadata = {
  title: "About",
  description:
    "Lelu builds authorization for autonomous AI agents: the layer that decides what an agent may do before it acts.",
};

export default function AboutLayout({ children }: { children: ReactNode }) {
  return children;
}
