import { Marked } from "marked";

const marked = new Marked({
  renderer: {
    heading({ tokens, depth, text }) {
      const id = text.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "");
      return `<h${depth} id="${id}">${this.parser.parseInline(tokens)}</h${depth}>\n`;
    },
  },
});

/** Posts come from this repository and are reviewed like code, so their HTML is trusted. */
export function PostBody({ markdown }: { markdown: string }) {
  return (
    <div
      className="prose prose-zinc max-w-none dark:prose-invert prose-headings:scroll-mt-24 prose-headings:tracking-tight prose-a:underline-offset-4 prose-code:rounded prose-code:bg-zinc-100 prose-code:px-1.5 prose-code:py-0.5 prose-code:font-mono prose-code:font-normal prose-code:[overflow-wrap:anywhere] prose-code:before:content-none prose-code:after:content-none prose-pre:rounded-xl prose-pre:border prose-pre:border-zinc-800 prose-pre:bg-zinc-900 prose-table:block prose-table:overflow-x-auto prose-img:rounded-xl prose-blockquote:font-normal prose-blockquote:not-italic [&_blockquote_p]:before:content-none [&_blockquote_p]:after:content-none dark:prose-code:bg-white/[0.08] dark:prose-pre:border-white/[0.08] dark:prose-pre:bg-black/40 [&_pre_code]:!bg-transparent [&_pre_code]:!p-0 [&_pre_code]:[overflow-wrap:normal]"
      // biome-ignore lint/security/noDangerouslySetInnerHtml: see above
      dangerouslySetInnerHTML={{ __html: marked.parse(markdown, { async: false }) }}
    />
  );
}
