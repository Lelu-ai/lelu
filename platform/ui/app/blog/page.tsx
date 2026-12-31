import type { Metadata } from "next";
import Link from "next/link";
import { formatDay, getPosts } from "@/lib/blog";
import { SITE_URL } from "@/lib/public-pages";
import { ui } from "@/lib/ui";

export const metadata: Metadata = {
  title: "Blog",
  description: "Tests, incidents and how-tos about what AI agents can do with your tools, and how to stay in control of them.",
  alternates: { canonical: `${SITE_URL}/blog`, types: { "application/rss+xml": `${SITE_URL}/blog/rss.xml` } },
};

export default function BlogPage() {
  return (
    <div className={ui.page}>
      <section className="mx-auto w-full max-w-3xl px-5 pb-24 pt-20 sm:pt-28">
        <h1 className={ui.h1}>Blog</h1>
        <p className={`mt-6 text-pretty ${ui.lead}`}>
          What AI agents can do with your tools, what goes wrong, and how to stay in control of them.
        </p>
        <ul className={`mt-14 divide-y border-t ${ui.border} ${ui.divide}`}>
          {getPosts().map((post) => (
            <li key={post.slug} className="py-8">
              <time dateTime={post.date} className={`text-[14px] ${ui.faint}`}>
                {formatDay(post.date)}
              </time>
              <h2 className="mt-2 text-balance text-[22px] font-semibold leading-snug tracking-tight">
                <Link href={`/blog/${encodeURIComponent(post.slug)}`} className="underline-offset-4 hover:underline">
                  {post.title}
                </Link>
              </h2>
              <p className={`mt-3 text-pretty ${ui.body}`}>{post.description}</p>
            </li>
          ))}
        </ul>
        <p className={`mt-10 text-[14px] ${ui.faint}`}>
          <a href="/blog/rss.xml" className="underline underline-offset-4">
            RSS feed
          </a>
        </p>
      </section>
    </div>
  );
}
