# How to publish a blog post

1. Create a file in `platform/ui/content/blog/`. The file name becomes the
   address: `my-first-post.md` is served at `https://lelu-ai.com/blog/my-first-post`.
   Use lowercase letters, numbers and hyphens.
2. Start it with this block, then write the post in Markdown below it:

   ```markdown
   ---
   title: "Your title"
   description: "One or two sentences. Google and social media show this."
   date: 2027-01-15
   author: Your Name
   ---

   Your first paragraph.

   ## A heading

   More text.
   ```

   Start headings with `##`, because the title is already the main heading. Put
   images in `platform/ui/public/blog/` and show them with
   `![What the image shows](/blog/picture.png)`.
3. Open a pull request. Vercel adds a preview link to it, where you can read the
   post before anyone else can.
4. Merge it. The post goes live on its own, and is added to the blog page, the
   sitemap and the RSS feed.

On GitHub's website you can do all of this without installing anything: open the
`content/blog` folder, choose **Add file → Create new file**, paste the post, then
choose **Commit changes → Create a new branch and start a pull request**.

To change a published post, edit its file the same way. If the change matters to
readers, add `updated: 2027-02-01` to the block at the top. Don't rename the
file: links to the old address would stop working.

`npm run test:seo` checks every post, and runs on each pull request.
