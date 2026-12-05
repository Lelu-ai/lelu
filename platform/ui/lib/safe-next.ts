// Where to send the user after sign-in. Only a path on this site is allowed:
// absolute URLs ("https://evil.example"), protocol-relative ("//evil.example")
// and the backslash forms browsers read the same way ("/\evil.example") all
// fall back to the dashboard, so `?next=` can't be used as an open redirect.
//
// No imports, so both server routes and client components can use it, and
// scripts/safe-next.test.mjs can load it directly.
export const DEFAULT_NEXT_PATH = "/dashboard";

export function safeNextPath(value: string | null | undefined): string {
  if (!value || typeof value !== "string") return DEFAULT_NEXT_PATH;
  if (!value.startsWith("/")) return DEFAULT_NEXT_PATH;
  // Browsers treat "\" like "/" in URLs, so "/\host" is "//host".
  if (value.startsWith("//") || value.includes("\\")) return DEFAULT_NEXT_PATH;
  // Tabs and newlines are stripped by URL parsers ("/\t/host" becomes "//host");
  // no legitimate path contains control characters.
  for (let i = 0; i < value.length; i++) {
    const c = value.charCodeAt(i);
    if (c < 0x20 || c === 0x7f) return DEFAULT_NEXT_PATH;
  }
  return value;
}
