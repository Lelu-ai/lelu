package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHandleInfoFlags(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string // "" means not handled
	}{
		{[]string{"--version"}, "lelu-hook " + versionString()},
		{[]string{"-v"}, "lelu-hook " + versionString()},
		{[]string{"hook", "--version"}, "lelu-hook " + versionString()},
		{[]string{"--help"}, "the usage"},
		{[]string{"-h"}, "the usage"},
		{nil, ""},
		{[]string{"--codex"}, ""},
	} {
		var out strings.Builder
		handled := HandleInfoFlags(&out, tc.args, "lelu-hook", "the usage")
		if handled != (tc.want != "") || strings.TrimSpace(out.String()) != tc.want {
			t.Errorf("%q: handled %v, printed %q, want %q", tc.args, handled, out.String(), tc.want)
		}
	}
}

// The launcher downloads the release named by LELU_PLUGIN_VERSION, so
// --version must print the same number.
func TestVersion_MatchesTheLauncher(t *testing.T) {
	launcher, err := os.ReadFile(filepath.Join("..", "..", "plugin-claude-code", "hooks", "lelu-hook.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if want := `LELU_PLUGIN_VERSION="` + Version + `"`; !strings.Contains(string(launcher), want) {
		t.Errorf("lelu-hook.sh does not contain %s: bump Version in version.go together with it", want)
	}
}
