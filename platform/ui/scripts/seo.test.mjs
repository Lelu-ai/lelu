// Checks that every page is either in the sitemap or deliberately left out,
// that public pages have their own title, that every blog post can be read, and
// that robots.txt covers what middleware.ts protects.
// Run: node scripts/seo.test.mjs   (or: npm run test:seo)
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import ts from "typescript";

const root = fileURLToPath(new URL("..", import.meta.url));
const read = (file) => fs.readFileSync(path.join(root, file), "utf8");
const load = (file) => {
  const { outputText } = ts.transpileModule(read(file), {
    compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 },
  });
  return import(`data:text/javascript;base64,${Buffer.from(outputText).toString("base64")}`);
};
process.chdir(root); // lib/blog.ts finds the posts from the working directory
const { PUBLIC_PAGES, UNLISTED_PAGES, PRIVATE_PREFIXES } = await load("lib/public-pages.ts");
const { getPosts, parsePost } = await load("lib/blog.ts");

const routes = fs
  .readdirSync(path.join(root, "app"), { recursive: true })
  .map((file) => file.split(path.sep).join("/"))
  .filter((file) => file === "page.tsx" || file.endsWith("/page.tsx"))
  .map((file) => `/${file.replace(/\/?page\.tsx$/, "")}`)
  .filter((route) => route !== "/blog/[slug]"); // one page per post, checked below
const isPrivate = (route) => PRIVATE_PREFIXES.some((prefix) => route.startsWith(prefix));

assert.equal(new Set(PUBLIC_PAGES).size, PUBLIC_PAGES.length, "PUBLIC_PAGES has a duplicate");
for (const route of routes) {
  const places = [PUBLIC_PAGES.includes(route), UNLISTED_PAGES.includes(route), isPrivate(route)];
  assert.equal(
    places.filter(Boolean).length,
    1,
    `${route} must be in exactly one of PUBLIC_PAGES, UNLISTED_PAGES or PRIVATE_PREFIXES (lib/public-pages.ts)`,
  );
}
for (const route of [...PUBLIC_PAGES, ...UNLISTED_PAGES]) {
  assert.ok(routes.includes(route), `${route} is listed in lib/public-pages.ts but has no page`);
}

const guarded = read("middleware.ts").match(/const PROTECTED = \[(.*?)\]/s)[1].match(/"[^"]+"/g);
for (const prefix of guarded.map((quoted) => JSON.parse(quoted))) {
  assert.ok(isPrivate(prefix), `middleware.ts protects ${prefix} but robots.txt does not skip it`);
}

// The home page uses the site-wide default title from app/layout.tsx. Any other
// page sets its own, in page.tsx or (for client components) the layout beside it.
const titles = new Map();
for (const route of [...PUBLIC_PAGES, ...UNLISTED_PAGES].filter((r) => r !== "/")) {
  const source = ["page.tsx", "layout.tsx"]
    .map((file) => `app${route}/${file}`)
    .filter((file) => fs.existsSync(path.join(root, file)))
    .map(read)
    .find((text) => text.includes("export const metadata"));
  const title = source?.match(/export const metadata[^]*?\btitle:\s*(?:\{\s*default:\s*)?("[^"]+")/)?.[1];
  assert.ok(title, `${route} has no title: export metadata from its page.tsx or layout.tsx`);
  assert.ok(!titles.has(title), `${route} and ${titles.get(title)} share the title ${title}`);
  titles.set(title, route);
}

// getPosts() throws on a post it can't read.
const posts = getPosts();
for (const { slug, title } of posts) {
  const key = JSON.stringify(title);
  assert.ok(!titles.has(key), `/blog/${slug} and ${titles.get(key)} share the title ${key}`);
  titles.set(key, `/blog/${slug}`);
}
const head = "---\ntitle: T: with a colon\ndescription: D\ndate: 2027-01-15\nauthor: A\n---\n";
assert.equal(parsePost("ok", `${head}Text\n\n\`\`\`bash\n# a comment\n\`\`\``).title, "T: with a colon");
assert.throws(() => parsePost("ok", `${head}# Second title`), /start headings with/);
assert.throws(() => parsePost("ok", `${head.replace("2027-01-15", "15 January")}Text`), /"date" must look like/);
assert.throws(() => parsePost("ok", `${head.replace("author: A\n", "")}Text`), /"author" is missing/);
assert.throws(() => parsePost("Not OK", `${head}Text`), /file name/);

console.log(`seo: ${routes.length} pages and ${posts.length} posts checked, ${PUBLIC_PAGES.length + posts.length} in the sitemap`);
