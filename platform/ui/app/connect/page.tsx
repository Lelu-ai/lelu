import type { Metadata } from "next";
import { ConnectView } from "@/components/app/ConnectView";

export const metadata: Metadata = { title: "Connect" };

export default function ConnectPage() {
  return <ConnectView />;
}
