import fs from "node:fs";
import path from "node:path";

// Blog posts are Markdown files in content/blog. The file name is the address:
// content/blog/my-post.md is served at /blog/my-post. See content/README.md.

export interface Post {
  slug: string;
  title: string;
  description: string;
  /** YYYY-MM-DD */
  date: string;
  /** YYYY-MM-DD, when the post was changed in a way readers should know about. */
  updated?: string;
  author: string;
  body: string;
}

const DIR = path.join(process.cwd(), "content", "blog");
const DAY = /^\d{4}-\d{2}-\d{2}$/;

/** Reads one post, and throws with the file name when something is missing. */
export function parsePost(slug: string, source: string): Post {
  const fail = (problem: string): never => {
    throw new Error(`content/blog/${slug}.md: ${problem}`);
  };
  if (!/^[a-z0-9]+(-[a-z0-9]+)*$/.test(slug)) fail("use only lowercase letters, numbers and hyphens in the file name");
  const match = source.replace(/\r\n/g, "\n").match(/^---\n([\s\S]*?)\n---\n([\s\S]*)$/);
  if (!match) return fail("must start with a block between two --- lines");

  const fields: Record<string, string> = {};
  for (const line of match[1].split("\n").filter((l) => l.trim())) {
    const at = line.indexOf(":");
    if (at < 1) fail(`can't read the line "${line}"`);
    fields[line.slice(0, at).trim()] = line.slice(at + 1).trim().replace(/^"(.*)"$/, "$1");
  }
  for (const key of ["title", "description", "date", "author"]) if (!fields[key]) fail(`"${key}" is missing`);
  for (const key of ["date", "updated"]) {
    const value = fields[key];
    if (value && (!DAY.test(value) || Number.isNaN(Date.parse(value)))) fail(`"${key}" must look like 2027-01-15`);
  }
  const body = match[2].trim();
  if (!body) fail("has no text");
  if (/^# /m.test(body.replace(/^```[\s\S]*?^```/gm, ""))) fail('start headings with "##"; the title is already the page\'s "#" heading');
  const { title, description, date, updated, author } = fields;
  return { slug, title, description, date, updated, author, body };
}

/** All posts, newest first. */
export function getPosts(): Post[] {
  return fs
    .readdirSync(DIR)
    .filter((file) => file.endsWith(".md"))
    .map((file) => parsePost(file.slice(0, -3), fs.readFileSync(path.join(DIR, file), "utf8")))
    .sort((a, b) => b.date.localeCompare(a.date) || a.slug.localeCompare(b.slug));
}

export function formatDay(day: string): string {
  return new Date(`${day}T00:00:00Z`).toLocaleDateString("en-US", {
    year: "numeric",
    month: "long",
    day: "numeric",
    timeZone: "UTC",
  });
}
