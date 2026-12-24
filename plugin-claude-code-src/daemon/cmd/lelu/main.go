// Command lelu is the hook adapter and the daemon in one binary, so the
// plugin downloads a single file. It runs as whichever it is called:
//
//	lelu-hook (a link to this binary), or "lelu hook"     → PreToolUse adapter
//	                                     add --codex      → Codex CLI's hook format
//	lelu-daemon (a link to this binary), or "lelu daemon" → decision engine
//
// hooks/lelu-hook.sh creates the two links next to the binary. lelu-hook
// starts the daemon through the lelu-daemon link, so the daemon process is
// named lelu-daemon, as with separate binaries.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/lelu-ai/lelu/plugin-claude-code-src/daemon"
	"github.com/lelu-ai/lelu/plugin-claude-code-src/daemon/internal/daemonmain"
	"github.com/lelu-ai/lelu/plugin-claude-code-src/daemon/internal/hook"
)

func main() {
	switch role(os.Args) {
	case "hook":
		hook.Main()
	case "daemon":
		daemonmain.Main()
	case "version":
		fmt.Println("lelu", daemon.Version)
	case "help":
		fmt.Fprintln(os.Stderr, "usage: lelu hook [--codex] | lelu daemon | lelu --version | lelu --help (or run as lelu-hook / lelu-daemon)")
	default:
		fmt.Fprintln(os.Stderr, "usage: lelu hook [--codex] | lelu daemon | lelu --version | lelu --help (or run as lelu-hook / lelu-daemon)")
		os.Exit(2)
	}
}

// role picks hook or daemon from the name the binary was run as, then from
// the first argument.
func role(args []string) string {
	switch filepath.Base(args[0]) {
	case "lelu-hook":
		return "hook"
	case "lelu-daemon":
		return "daemon"
	}
	if len(args) > 1 {
		switch args[1] {
		case "hook", "daemon":
			return args[1]
		case "--version", "-v":
			return "version"
		case "--help", "-h":
			return "help"
		}
	}
	return ""
}
