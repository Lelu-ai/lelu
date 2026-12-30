package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The policies on docs/INCIDENTS.md are published as working examples, so each
// one is run, as printed there, against cases taken from its incident. The site
// shows the same incidents from its own file, which must hold the same policies,
// verdicts and sources.
func TestIncidentPolicies(t *testing.T) {
	read := func(path string) string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(data), "\r\n", "\n")
	}
	site := read("../../../platform/ui/data/incidents.ts")
	policyRE := regexp.MustCompile("(?s)```yaml\n(.*?)```")
	verdictRE := regexp.MustCompile(`\*\*Would Lelu have stopped it\? (.+?)\.\*\*`)
	sourceRE := regexp.MustCompile(`\]\((https://[^)]+)\)`)
	idRE := regexp.MustCompile(`(?m)^    id: "([a-z0-9-]+)",$`)

	var ids []string
	for _, m := range idRE.FindAllStringSubmatch(site, -1) {
		ids = append(ids, m[1])
	}
	var sections []string
	for _, s := range strings.Split(read("../../../docs/INCIDENTS.md"), "\n## ")[1:] {
		if policyRE.MatchString(s) {
			sections = append(sections, s)
		}
	}
	if len(ids) < 5 || len(ids) != len(sections) {
		t.Fatalf("%d incidents on the site and %d in the docs, want the same number, at least 5", len(ids), len(sections))
	}

	for i, id := range ids {
		t.Run(id, func(t *testing.T) {
			section := sections[i]
			_, entry, _ := strings.Cut(site, `id: "`+id+`"`)
			entry, _, _ = strings.Cut(entry, "\n  },\n")

			title, _, _ := strings.Cut(section, "\n")
			policy := policyRE.FindStringSubmatch(section)[1]
			verdict := verdictRE.FindStringSubmatch(section)
			sources := sourceRE.FindAllStringSubmatch(section[strings.LastIndex(section, "\nSources: "):], -1)
			if verdict == nil || len(sources) == 0 {
				t.Fatal("the docs section needs a verdict and a source")
			}
			want := []string{`title: "` + title + `"`, `verdict: "` + verdict[1] + `"`, "`" + policy + "`"}
			for _, s := range sources {
				want = append(want, `href: "`+s[1]+`"`)
			}
			for _, w := range want {
				if !strings.Contains(entry, w) {
					t.Errorf("platform/ui/data/incidents.ts differs from docs/INCIDENTS.md; missing there:\n%s", w)
				}
			}

			path := filepath.Join(t.TempDir(), "policy.yaml")
			if err := os.WriteFile(path, []byte(policy), 0o600); err != nil {
				t.Fatal(err)
			}
			code, out, errs := runPT(t, "--policy", path, "--cases", filepath.Join("testdata", "incidents", id+".yaml"))
			if code != policyTestOK {
				t.Fatalf("exit %d, want 0\n%s%s", code, out, errs)
			}
		})
	}
}
