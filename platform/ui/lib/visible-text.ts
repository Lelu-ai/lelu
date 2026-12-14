// ── Showing agent-controlled text ───────────────────────────────────────────
//
// React escapes markup, but not characters a reader can't see. As in the
// engine's chat formatters (engine/internal/incident/render.go), zero-width
// characters, bidi controls, Unicode tag characters and other format or
// control characters are written out as [U+XXXX], so "pat@example.com" with a
// zero-width space after it doesn't look like the plain address.

const HIDDEN = /[\p{Cf}\p{Cc}\u{E0000}-\u{E007F}]/gu;

export function visibleText(s: string): string {
  return s.replace(HIDDEN, (ch) => {
    if (ch === "\n" || ch === "\t") return ch;
    const cp = ch.codePointAt(0) ?? 0;
    return `[U+${cp.toString(16).toUpperCase().padStart(4, "0")}]`;
  });
}

/** Whether s contains characters visibleText would write out. */
export function hasHiddenChars(s: string): boolean {
  return visibleText(s) !== s;
}
