import type { Metadata } from "next";
import type { ReactNode } from "react";

export const metadata: Metadata = {
  title: "Terms of Service",
  description: "The terms that govern your use of Lelu's website, APIs, SDKs and hosted services.",
};

export default function TermsLayout({ children }: { children: ReactNode }) {
  return children;
}
