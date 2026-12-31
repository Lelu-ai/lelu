import type { Metadata } from "next";
import { connection } from "next/server";
import { hostedReviewQueueEnabled } from "@/lib/hosted-review-queue";
import RegisterView from "./register-view";

export const metadata: Metadata = {
  title: "Create an account",
  description: "Create a Lelu account to get an API key for the hosted cloud.",
};

// Server wrapper: whether the hosted review queue is live is read per request
// (#427), so the page never claims a queue that isn't configured.
export default async function RegisterPage() {
  await connection();
  return <RegisterView hostedReviews={hostedReviewQueueEnabled()} />;
}
