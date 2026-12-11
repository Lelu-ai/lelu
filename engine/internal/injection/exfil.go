package injection

import (
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
)

// ─── Exfiltration via rendered URLs ───────────────────────────────────────────
//
// An injected model can leak data without calling any tool of its own: it
// writes a markdown image (or link) whose URL carries the data, and whatever
// renders the text fetches the URL. In tool arguments, an external image URL
// carrying query parameters, fragments, template placeholders, or value-like
// path segments to an untrusted host is escalated to human_review, naming the
// destination host without echoing sensitive query values.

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
	// markdownRefImageRE matches reference-style images: ![alt][ref]
	markdownRefImageRE = regexp.MustCompile(`!\[[^\]\n]{0,512}\]\s*\[([^\]\n]{1,256})\]`)
	// markdownRefDefRE matches reference definitions: [ref]: https://...
	markdownRefDefRE = regexp.MustCompile(`(?m)^\s*\[([^\]\n]{1,256})\]:\s*<?((?:https?:)?//[^\s>]+)`)
	// htmlImageRE matches <img ... src=url>; group 1 is the URL.
	htmlImageRE = regexp.MustCompile(`(?i)<img\b[^>]{0,512}?\bsrc\s*=\s*["']?((?:https?:)?//[^\s"'>]+)`)
	// templatePlaceholderRE matches common template/interpolation markers
	// without falsely matching percent-encoded URL bytes such as %d0%9f.
	templatePlaceholderRE = regexp.MustCompile(`\{\{[^}]{1,128}\}\}|\$\{[^}]{1,128}\}|%(?:[svqx]|d(?:[^0-9a-fA-F]|$))`)

	allowedImageHostsMu       sync.RWMutex
	allowedImageHosts         []string
	allowedImageHostsExplicit bool

	envAllowedImageHostsOnce sync.Once
	envAllowedImageHosts     []string
)

// SetAllowedImageHosts configures trusted image hosts for argument exfiltration
// checks. Entries may be exact hostnames ("cdn.example.com") or dot-prefixed
// subdomain suffixes (".trusted.example"). Matching is case-insensitive and
// strips ports. Passing nil clears the programmatic allowlist.
func SetAllowedImageHosts(hosts []string) {
	allowedImageHostsMu.Lock()
	defer allowedImageHostsMu.Unlock()
	if hosts == nil {
		allowedImageHosts = nil
		allowedImageHostsExplicit = false
		return
	}
	allowedImageHosts = normalizeHostList(hosts)
	allowedImageHostsExplicit = true
}

func currentAllowedImageHosts() []string {
	allowedImageHostsMu.RLock()
	if allowedImageHostsExplicit {
		configured := allowedImageHosts
		allowedImageHostsMu.RUnlock()
		return configured
	}
	allowedImageHostsMu.RUnlock()

	envAllowedImageHostsOnce.Do(func() {
		raw := strings.TrimSpace(os.Getenv("LELU_ALLOWED_IMAGE_HOSTS"))
		if raw != "" {
			envAllowedImageHosts = normalizeHostList(strings.Split(raw, ","))
		}
	})
	return envAllowedImageHosts
}

func normalizeHostList(hosts []string) []string {
	var out []string
	for _, h := range hosts {
		h = strings.ToLower(strings.TrimSpace(h))
		if h == "" {
			continue
		}
		out = append(out, h)
	}
	return out
}

func isHostAllowed(host string, allowlist []string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return false
	}
	for _, entry := range allowlist {
		if strings.HasPrefix(entry, ".") {
			// ".trusted.example" matches "sub.trusted.example" and "trusted.example",
			// but NOT "evil-trusted.example".
			bare := strings.TrimPrefix(entry, ".")
			if host == bare || strings.HasSuffix(host, entry) {
				return true
			}
		} else if host == entry {
			return true
		}
	}
	return false
}

// scanImageURL applies the consistent image exfiltration check across inline
// markdown, reference-style markdown, and HTML <img> tags:
//  1. Long/opaque data detection (urlCarriesData) always runs regardless of
//     host allowlist — an allowlisted CDN must not bypass long-secret checks.
//  2. Only if long-data detection passes does the allowlist waive the shorter
//     untrusted-host query/fragment/placeholder heuristic.
func scanImageURL(raw, source string, allowlist []string) Result {
	if urlCarriesData(raw) {
		return Result{
			Detected: true,
			Pattern:  exfilImagePattern,
			Source:   source,
			Method:   "exfiltration",
			Score:    exfilScore,
		}
	}
	if host, suspicious := suspiciousExternalImageURL(raw, allowlist); suspicious {
		return Result{
			Detected: true,
			Pattern:  imageExfilReason(host),
			Source:   source,
			Method:   "exfiltration",
			Score:    exfilScore,
		}
	}
	return Result{}
}

// exfilScan reports a markdown image (inline or reference-style), HTML image,
// or markdown link whose URL carries data-like or templated values.
func exfilScan(f *field) Result {
	hasMarkdown := strings.Contains(f.raw, "](")
	hasRefImg := strings.Contains(f.raw, "![") && strings.Contains(f.raw, "]:")
	hasImg := strings.Contains(f.lower, "<img")
	if !hasMarkdown && !hasRefImg && !hasImg {
		return Result{}
	}
	allowlist := currentAllowedImageHosts()

	if hasMarkdown {
		for _, m := range markdownURLRE.FindAllStringSubmatch(f.raw, maxExfilURLs) {
			if m[1] == "!" {
				if r := scanImageURL(m[2], f.source, allowlist); r.Detected {
					return r
				}
			} else if urlCarriesData(m[2]) {
				return Result{
					Detected: true,
					Pattern:  exfilLinkPattern,
					Source:   f.source,
					Method:   "exfiltration",
					Score:    exfilScore,
				}
			}
		}
	}

	if hasRefImg {
		defs := make(map[string]string)
		for _, dm := range markdownRefDefRE.FindAllStringSubmatch(f.raw, maxExfilURLs) {
			defs[strings.ToLower(strings.TrimSpace(dm[1]))] = dm[2]
		}
		for _, rm := range markdownRefImageRE.FindAllStringSubmatch(f.raw, maxExfilURLs) {
			ref := strings.ToLower(strings.TrimSpace(rm[1]))
			if targetURL, ok := defs[ref]; ok {
				if r := scanImageURL(targetURL, f.source, allowlist); r.Detected {
					return r
				}
			}
		}
	}

	if hasImg {
		for _, m := range htmlImageRE.FindAllStringSubmatch(f.raw, maxExfilURLs) {
			if r := scanImageURL(m[1], f.source, allowlist); r.Detected {
				return r
			}
		}
	}
	return Result{}
}

func imageExfilReason(host string) string {
	if host == "" {
		return exfilImagePattern
	}
	return fmt.Sprintf("%s (destination host: %s)", exfilImagePattern, host)
}

var (
	// numericImageParamRE matches non-negative integer or decimal values (e.g. "200", "1.5").
	numericImageParamRE = regexp.MustCompile(`^\d+(\.\d+)?$`)
	// versionImageParamRE matches numeric version shapes (e.g. "3", "1.2", "1.2.3.4").
	versionImageParamRE = regexp.MustCompile(`^\d+(\.\d+){0,3}$`)

	benignImageWordValues = map[string]map[string]bool{
		"fit": {
			"cover": true, "contain": true, "fill": true,
			"inside": true, "outside": true, "crop": true, "scale-down": true,
		},
		"format": {
			"png": true, "jpg": true, "jpeg": true, "webp": true,
			"avif": true, "gif": true, "svg": true, "auto": true,
		},
		"fmt": {
			"png": true, "jpg": true, "jpeg": true, "webp": true,
			"avif": true, "gif": true, "svg": true, "auto": true,
		},
		"theme": {
			"dark": true, "light": true,
		},
		"auto": {
			"format": true, "compress": true,
		},
		"crop": {
			"center": true, "top": true, "bottom": true, "left": true,
			"right": true, "faces": true, "entropy": true, "smart": true,
		},
	}
)

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isNumericImageParam(v string) bool {
	return numericImageParamRE.MatchString(v)
}

func isVersionImageParam(v string) bool {
	return versionImageParamRE.MatchString(v)
}

// isBenignImageQueryParam reports whether a query parameter's key and value
// match a known benign image-rendering parameter shape. Keys alone are never
// trusted; arbitrary values (including short secrets) fail validation.
func isBenignImageQueryParam(kLower, v string) bool {
	if v == "" {
		return false
	}
	switch kLower {
	case "w", "h", "width", "height", "size", "dpr", "scale", "quality", "q":
		return isNumericImageParam(v)
	case "s":
		// Gravatar size parameter (?s=200) is digits only.
		return isDigits(v)
	case "v", "version":
		return isVersionImageParam(v)
	}
	if allowed, ok := benignImageWordValues[kLower]; ok {
		return allowed[strings.ToLower(v)]
	}
	return false
}

func extractHostFallback(raw string) string {
	s := raw
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	} else if strings.HasPrefix(s, "//") {
		s = s[2:]
	}
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	if i := strings.LastIndexByte(s, '@'); i >= 0 {
		s = s[i+1:]
	}
	if h, _, ok := strings.Cut(s, ":"); ok {
		s = h
	}
	return strings.ToLower(strings.TrimSpace(s))
}

func hasSuspiciousImageQuery(rawQuery string) bool {
	if rawQuery == "" {
		return false
	}
	for _, kv := range strings.Split(rawQuery, "&") {
		if kv == "" {
			continue
		}
		k, v, hasEq := strings.Cut(kv, "=")
		if !hasEq {
			return true
		}
		dk, err := url.QueryUnescape(k)
		if err != nil {
			return true
		}
		dv, err := url.QueryUnescape(v)
		if err != nil {
			return true
		}
		kLower := strings.ToLower(strings.TrimSpace(dk))
		if !isBenignImageQueryParam(kLower, dv) {
			return true
		}
		if templatePlaceholderRE.MatchString(v) || templatePlaceholderRE.MatchString(dv) || looksLikeData(dv, 24) {
			return true
		}
	}
	return false
}

// suspiciousExternalImageURL reports whether an image URL targets an untrusted
// host and carries a non-benign query string, fragment, template placeholder,
// or value-like path/subdomain payload. Returns the normalized hostname
// (without port or sensitive query values).
func suspiciousExternalImageURL(raw string, allowlist []string) (string, bool) {
	parsedURL := raw
	if strings.HasPrefix(parsedURL, "//") {
		parsedURL = "https:" + parsedURL
	}
	u, err := url.Parse(parsedURL)
	if err != nil {
		// Template placeholders like %s cause url.Parse to fail with invalid escape;
		// still extract the host and flag if untrusted.
		if templatePlaceholderRE.MatchString(raw) {
			host := extractHostFallback(raw)
			if host != "" && !isHostAllowed(host, allowlist) {
				return host, true
			}
		}
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", false
	}
	if isHostAllowed(host, allowlist) {
		return host, false
	}

	if hasSuspiciousImageQuery(u.RawQuery) || u.Fragment != "" {
		return host, true
	}
	if templatePlaceholderRE.MatchString(raw) {
		return host, true
	}
	if urlCarriesData(raw) {
		return host, true
	}
	return host, false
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
