package evaluator

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// TestIncidentsDocPoliciesParse ensures every YAML policy snippet in
// docs/INCIDENTS.md parses and validates cleanly with Lelu's real policy
// evaluator (including CEL when: expressions and session_rules).
func TestIncidentsDocPoliciesParse(t *testing.T) {
	docPath := filepath.Join("..", "..", "..", "docs", "INCIDENTS.md")
	raw, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("read docs/INCIDENTS.md: %v", err)
	}

	re := regexp.MustCompile("(?s)```yaml\\r?\\n(.*?)\\r?\\n```")
	matches := re.FindAllSubmatch(raw, -1)
	if len(matches) < 4 {
		t.Fatalf("expected at least 4 yaml policy snippets in docs/INCIDENTS.md, found %d", len(matches))
	}

	for i, m := range matches {
		ev := New()
		if err := ev.LoadPolicyBytes(m[1]); err != nil {
			t.Errorf("docs/INCIDENTS.md yaml snippet #%d failed to parse: %v", i+1, err)
		}
	}
}
