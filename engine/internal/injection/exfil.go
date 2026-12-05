package injection

import (
	"net/url"
	"regexp"
	"strings"
)

// ─── Exfiltration via rendered URLs ───────────────────────────────────────────
//
// An injected model can leak data without calling any tool of its own: it
// writes a markdown image (or link) whose URL carries the data, and whatever
// renders the text fetches the URL. In tool arguments, an image or link whose
// query, fragment or path holds something that looks like data is worth a
// human's look. Ordinary links ("https://example.com/docs?page=2") are not.

const (
	exfilImagePattern = "possible data exfiltration via image URL"
	exfilLinkPattern  = "possible data exfiltration via link URL"
	exfilScore        = 0.75
	// maxExfilURLs bounds the URLs checked in one field.
	maxExfilURLs = 32
)

var (
	// markdownURLRE matches ![alt](url) and [text](url); group 1 is "!" for
	// an image, group 2 the absolute or protocol-relative URL.
	markdownURLRE = regexp.MustCompile(`(!?)\[[^\]\n]{0,512}\]\(\s*<?((?:https?:)?//[^\s)>]+)`)
	// htmlImageRE matches <img ... src=url>; group 1 is the URL.
	htmlImageRE = regexp.MustCompile(`(?i)<img\b[^>]{0,512}?\bsrc\s*=\s*["']?((?:https?:)?//[^\s"'>]+)`)
)

// exfilScan reports a markdown image or link, or an HTML image, whose URL
// carries data-like values. It reads the raw text: case matters in encoded data.
func exfilScan(f *field) Result {
	hasMarkdown := strings.Contains(f.raw, "](")
	hasImg := strings.Contains(f.lower, "<img")
	if !hasMarkdown && !hasImg {
		return Result{}
	}
	if hasMarkdown {
		for _, m := range markdownURLRE.FindAllStringSubmatch(f.raw, maxExfilURLs) {
			if urlCarriesData(m[2]) {
				p := exfilLinkPattern
				if m[1] == "!" {
					p = exfilImagePattern
				}
				return Result{Detected: true, Pattern: p, Source: f.source, Method: "exfiltration", Score: exfilScore}
			}
		}
	}
	if hasImg {
		for _, m := range htmlImageRE.FindAllStringSubmatch(f.raw, maxExfilURLs) {
			if urlCarriesData(m[1]) {
				return Result{Detected: true, Pattern: exfilImagePattern, Source: f.source, Method: "exfiltration", Score: exfilScore}
			}
		}
	}
	return Result{}
}

// urlCarriesData reports whether a query value, the fragment, a path segment
// or the leftmost host label of raw looks like data rather than navigation.
func urlCarriesData(raw string) bool {
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	for _, kv := range strings.Split(u.RawQuery, "&") {
		v := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			v = kv[i+1:]
		}
		if dv, err := url.QueryUnescape(v); err == nil {
			v = dv
		}
		if looksLikeData(v, 24) {
			return true
		}
	}
	if looksLikeData(u.Fragment, 24) {
		return true
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if looksLikeData(seg, 48) {
			return true
		}
	}
	if label, _, ok := strings.Cut(u.Hostname(), "."); ok && len(label) >= 32 && isOpaqueToken(label) {
		return true
	}
	return false
}

// looksLikeData reports whether v reads as a payload: very long, a phrase of
// several words, or an opaque token (base64, hex, a key) of at least
// minOpaque bytes.
func looksLikeData(v string, minOpaque int) bool {
	switch {
	case len(v) >= 100:
		return true
	case len(v) >= 16 && len(strings.Fields(v)) >= 3:
		return true
	case len(v) >= minOpaque:
		return isOpaqueToken(v)
	}
	return false
}

// isOpaqueToken reports whether v is made of token characters and switches
// character class (lower, upper, digit, other) often, as random and encoded
// data does and words joined by separators ("quarterly_report_final") do not.
func isOpaqueToken(v string) bool {
	class := func(c byte) int {
		switch {
		case c >= 'a' && c <= 'z':
			return 1
		case c >= 'A' && c <= 'Z':
			return 2
		case c >= '0' && c <= '9':
			return 3
		case c == '+' || c == '/' || c == '=' || c == '-' || c == '_' || c == '.' || c == '~' || c == '%':
			return 4
		}
		return 0
	}
	switches := 0
	prev := -1
	for i := 0; i < len(v); i++ {
		c := class(v[i])
		if c == 0 {
			return false
		}
		if prev >= 0 && c != prev {
			switches++
		}
		prev = c
	}
	return switches*4 >= len(v)
}
