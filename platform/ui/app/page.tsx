import { connection } from "next/server";
import { hostedReviewQueueEnabled } from "@/lib/hosted-review-queue";
import HomeView from "./home-view";

// Server wrapper: whether the hosted review queue is live is read per request
// (#427), so the page never claims a queue that isn't configured.
export default async function HomePage() {
  await connection();
  return <HomeView hostedReviews={hostedReviewQueueEnabled()} />;
}
