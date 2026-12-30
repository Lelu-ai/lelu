package daemon

import (
	"strings"
)

// Some git commands that look read-only are not. A permission rule such as
// Bash(git diff:*) or Bash(git remote show:*) approves these too:
//
//   - --output=<file> makes diff, log, show and every other command that takes
//     diff options write a file.
//   - remote show, ls-remote, fetch, pull and clone contact the address they
//     are given, so data placed in a URL leaves the machine.

// gitCall is a git command split at its subcommand.
type gitCall struct {
	global []string // options before the subcommand
	sub    string
	args   []string // what follows the subcommand
	// unresolved marks the args whose value isn't known before the command
	// runs.
	unresolved []bool
	dir        string // where git runs, after any -C
}

func parseGit(call CommandCall) (gitCall, bool) {
	name, args := effectiveCommand(call)
	if name != "git" {
		return gitCall{}, false
	}
	offset := len(call.Args) - len(args)
	g := gitCall{dir: call.cwd}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			g.global, g.sub, g.args = args[:i], a, args[i+1:]
			for j, arg := range g.args {
				g.unresolved = append(g.unresolved, arg == "" || call.dynArg[offset+i+1+j])
			}
			return g, true
		}
		if containsString(valueFlags["git"], a) && i+1 < len(args) {
			i++
			if a == "-C" {
				g.dir = absPath(g.dir, args[i])
			}
		}
	}
	return gitCall{}, false
}

// outputs returns the files named by --output=<file> or --output <file>,
// made absolute. git opens every one given, not just the last, and accepts no
// shortened spelling of the option.
func (g gitCall) outputs() []string {
	var files []string
	for i, a := range g.args {
		if a == "--" {
			break // only paths follow
		}
		file, found := strings.CutPrefix(a, "--output=")
		if a == "--output" && i+1 < len(g.args) {
			file, found = g.args[i+1], true
		}
		if found {
			files = append(files, absPath(g.dir, file))
		}
	}
	return files
}

// fetchValues are the options of fetch and pull that take the next argument,
// so it isn't mistaken for the repository.
var fetchValues = []string{
	"-o", "--server-option", "--depth", "--deepen", "--shallow-since", "--shallow-exclude", "-j", "--jobs",
	"--refmap", "--negotiation-tip", "--filter", "--upload-pack", "-s", "--strategy", "-X", "--strategy-option",
}

// address returns the address this command contacts, if it names one itself
// rather than a remote set up earlier: a URL, a host:path, or an argument
// that can't be resolved, which could hold either.
func (g gitCall) address() (string, bool) {
	args, unresolved := g.args, g.unresolved
	refspecs := false
	switch g.sub {
	case "ls-remote", "clone":
	case "fetch", "pull":
		refspecs = true
	case "remote":
		show := -1
		for i, a := range args {
			if !strings.HasPrefix(a, "-") {
				show = i
				break
			}
		}
		if show < 0 || args[show] != "show" {
			return "", false
		}
		args, unresolved = args[show+1:], unresolved[show+1:]
		for _, a := range args {
			if a == "--" {
				break
			}
			if a == "-n" { // answer without contacting the remote
				return "", false
			}
		}
	default:
		return "", false
	}

	// `-c remote.x.url=https://…` and --bundle-uri=https://… name one too.
	for _, a := range append(append([]string(nil), g.global...), args...) {
		if strings.Contains(a, "://") {
			return a, true
		}
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && !unresolved[i] {
			if refspecs && containsString(fetchValues, a) {
				i++
			}
			continue
		}
		if unresolved[i] {
			return "an address only known when it runs", true
		}
		if strings.Contains(a, ":") { // a remote's name can't hold one
			return a, true
		}
		if refspecs {
			break // `main:main` after the repository is a refspec
		}
	}
	return "", false
}

// gitNotReadOnly asks about the forms of git's read-only commands that write
// a file or contact an address.
func gitNotReadOnly(call CommandCall) (Decision, bool) {
	g, ok := parseGit(call)
	if !ok {
		return Decision{}, false
	}
	// Writing a file is what `git archive --output` is for.
	if files := g.outputs(); len(files) > 0 && g.sub != "archive" {
		return Decision{Outcome: OutcomeAsk, Rule: "git-output-file",
			Reason: "`git " + g.sub + "` normally only reads, but --output makes it write a file (" + strings.Join(files, ", ") + ") — routed to human review"}, true
	}
	if g.sub == "remote" {
		if addr, ok := g.address(); ok {
			return Decision{Outcome: OutcomeAsk, Rule: "git-remote-show-url",
				Reason: "`git remote show` contacts the address it is given (" + addr + "), which can send data off this machine — routed to human review"}, true
		}
	}
	return Decision{}, false
}
