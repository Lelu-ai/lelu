import type { MetadataRoute } from "next";
import { getPosts } from "@/lib/blog";
import { PUBLIC_PAGES, SITE_URL } from "@/lib/public-pages";

// Only blog posts have a lastModified: we don't track it for other pages, and a
// made-up date is worse than none.
export default function sitemap(): MetadataRoute.Sitemap {
  return [
    ...PUBLIC_PAGES.map((path) => ({ url: `${SITE_URL}${path}` })),
    ...getPosts().map(({ slug, date, updated }) => ({ url: `${SITE_URL}/blog/${slug}`, lastModified: updated ?? date })),
  ];
}
