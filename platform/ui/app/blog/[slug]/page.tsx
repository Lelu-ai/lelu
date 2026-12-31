import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";
import { PostBody } from "@/components/blog/PostBody";
import { formatDay, getPosts } from "@/lib/blog";
import { SITE_URL } from "@/lib/public-pages";
import { ui } from "@/lib/ui";

type Props = { params: Promise<{ slug: string }> };

// Every post is built ahead of time; any other address is a 404.
export const dynamicParams = false;
export function generateStaticParams() {
  return getPosts().map(({ slug }) => ({ slug }));
}

async function findPost({ params }: Props) {
  const { slug } = await params;
  return getPosts().find((post) => post.slug === slug) ?? notFound();
}

export async function generateMetadata(props: Props): Promise<Metadata> {
  const { slug, title, description, date, updated, author } = await findPost(props);
  const url = `${SITE_URL}/blog/${slug}`;
  const images = [`${SITE_URL}/Lelu-logo-1080x1080.png`];
  return {
    title,
    description,
    authors: [{ name: author }],
    alternates: { canonical: url },
    openGraph: { type: "article", siteName: "Lelu", url, title, description, images, publishedTime: date, modifiedTime: updated ?? date, authors: [author] },
    twitter: { card: "summary", title, description, images },
  };
}

export default async function PostPage(props: Props) {
  const post = await findPost(props);
  const structured = {
    "@context": "https://schema.org",
    "@type": "BlogPosting",
    headline: post.title,
    description: post.description,
    datePublished: post.date,
    dateModified: post.updated ?? post.date,
    author: { "@type": "Person", name: post.author, url: `${SITE_URL}/about` },
    publisher: { "@type": "Organization", name: "Lelu", url: SITE_URL },
    mainEntityOfPage: `${SITE_URL}/blog/${post.slug}`,
  };
  return (
    <div className={ui.page}>
      <script
        type="application/ld+json"
        // biome-ignore lint/security/noDangerouslySetInnerHtml: our own data, with "<" escaped
        dangerouslySetInnerHTML={{ __html: JSON.stringify(structured).replace(/</g, "\\u003c") }}
      />
      <article className="mx-auto w-full max-w-3xl px-5 pb-24 pt-16 sm:pt-20">
        <Link href="/blog" className={`text-[14px] underline-offset-4 hover:underline ${ui.muted}`}>
          ← Blog
        </Link>
        <h1 className="mt-8 text-balance text-[32px] font-semibold leading-[1.12] tracking-[-0.03em] sm:text-[44px]">{post.title}</h1>
        <p className={`mt-6 text-[14px] ${ui.faint}`}>
          {post.author} · <time dateTime={post.date}>{formatDay(post.date)}</time>
          {post.updated && (
            <>
              {" "}· Updated <time dateTime={post.updated}>{formatDay(post.updated)}</time>
            </>
          )}
        </p>
        <div className="mt-10">
          <PostBody markdown={post.body} />
        </div>
      </article>
    </div>
  );
}
