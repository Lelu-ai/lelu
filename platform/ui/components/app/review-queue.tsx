"use client";

import { createContext, useContext } from "react";
import type { ReviewQueueStatus } from "@/lib/review-status";

/** Queue status, loaded once by the app shell. Null until it is known. */
export const ReviewQueueContext = createContext<{ status: ReviewQueueStatus | null; reload: () => void }>({ status: null, reload: () => {} });
export const useReviewQueue = () => useContext(ReviewQueueContext).status;
