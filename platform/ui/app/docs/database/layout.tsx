import type { Metadata } from "next";
import type { ReactNode } from "react";

export const metadata: Metadata = {
  title: "Database Configuration",
  description:
    "Configure and manage PostgreSQL for Lelu's platform service, including the schema, migrations and production practices.",
};

export default function DatabaseLayout({ children }: { children: ReactNode }) {
  return children;
}
