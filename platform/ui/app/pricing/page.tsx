import type { Metadata } from "next";
import { connection } from "next/server";
import { hostedReviewQueueEnabled } from "@/lib/hosted-review-queue";
import PricingView from "./pricing-view";

export const metadata: Metadata = {
  title: "Pricing",
  description:
    "Plans for Lelu's hosted cloud. The engine, SDKs, MCP server and dashboard are open source under the MIT license, and free to host yourself.",
};

// Server wrapper: whether the hosted review queue is live is read per request
// (#427), so the page never claims a queue that isn't configured.
export default async function PricingPage() {
  await connection();
  return <PricingView hostedReviews={hostedReviewQueueEnabled()} />;
}
