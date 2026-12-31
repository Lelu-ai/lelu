package daemon

import (
	"fmt"
	"io"
	"runtime/debug"
)

// Version is the plugin release this code belongs to. Bump it together with
// LELU_PLUGIN_VERSION in hooks/lelu-hook.sh; a test compares the two.
const Version = "0.5.1"

// versionString is Version and, when Go recorded one, the commit the binary
// was built from. The hook and the daemon must come from the same release, and
// the commit also tells a source build apart from a release.
func versionString() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return Version
	}
	commit, modified := "", ""
	for _, s := range info.Settings {
		switch {
		case s.Key == "vcs.revision" && len(s.Value) >= 12:
			commit = s.Value[:12]
		case s.Key == "vcs.modified" && s.Value == "true":
			modified = ", modified"
		}
	}
	if commit == "" {
		return Version
	}
	return Version + " (commit " + commit + modified + ")"
}

// HandleInfoFlags answers --version and --help (or -v and -h) for one of the
// plugin's commands. It reports whether args held one of them, in which case
// the caller must exit without doing anything else.
func HandleInfoFlags(w io.Writer, args []string, name, usage string) bool {
	for _, a := range args {
		switch a {
		case "--version", "-v":
			fmt.Fprintln(w, name, versionString())
			return true
		case "--help", "-h":
			fmt.Fprintln(w, usage)
			return true
		}
	}
	return false
}
