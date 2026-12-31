import { getPosts } from "@/lib/blog";
import { SITE_URL } from "@/lib/public-pages";

export const dynamic = "force-static";

const ENTITIES: Record<string, string> = { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" };
const xml = (text: string) => text.replace(/[&<>"]/g, (char) => ENTITIES[char]);

export function GET() {
  const items = getPosts()
    .map(({ slug, title, description, date }) => {
      const url = `${SITE_URL}/blog/${slug}`;
      return `<item><title>${xml(title)}</title><link>${url}</link><guid>${url}</guid><pubDate>${new Date(date).toUTCString()}</pubDate><description>${xml(description)}</description></item>`;
    })
    .join("\n");
  const feed = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:atom="http://www.w3.org/2005/Atom"><channel>
<title>Lelu Blog</title><link>${SITE_URL}/blog</link><description>What AI agents can do with your tools, and how to stay in control of them.</description><language>en</language>
<atom:link href="${SITE_URL}/blog/rss.xml" rel="self" type="application/rss+xml"/>
${items}
</channel></rss>
`;
  return new Response(feed, { headers: { "Content-Type": "application/rss+xml; charset=utf-8" } });
}
