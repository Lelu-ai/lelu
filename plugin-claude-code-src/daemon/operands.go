package daemon

import (
	"net"
	"net/url"
	"strings"
)

// This file tells arguments that name files or send data from ones that only
// look like they do. Every helper errs towards the stricter reading: an
// option it doesn't know leaves the argument counted.

// textCommands print their arguments, so none of them is a file.
var textCommands = map[string]bool{"echo": true, "printf": true}

// scriptOption describes a command whose first operand is a pattern or a
// filter, not a file: `grep PATTERN file`, `jq FILTER file`. sed and awk are
// not listed: their scripts can open files (`r FILE`, `getline < FILE`).
type scriptOption struct {
	// given lists short options that supply the script another way (-e, -f).
	// If one may be present, no operand is taken for the script.
	given string
	// long lists long options with the same effect.
	long []string
	// values lists short options that take the next argument.
	values string
}

var scriptFirst = map[string]scriptOption{
	"grep":  {given: "ef", long: []string{"--regexp", "--file"}, values: "ABCmdD"},
	"egrep": {given: "ef", long: []string{"--regexp", "--file"}, values: "ABCmdD"},
	"fgrep": {given: "ef", long: []string{"--regexp", "--file"}, values: "ABCmdD"},
	"rg":    {given: "ef", long: []string{"--regexp", "--file", "--files", "--type-list"}, values: "ABCmtTgjMrEd"},
	"jq":    {given: "f", long: []string{"--from-file", "--arg", "--argjson", "--slurpfile", "--rawfile", "--args", "--jsonargs"}},
}

// notPaths returns the arguments of a call that are text, a pattern or a
// filter rather than files, as a set of values. passesOn says that the line
// may use printed text as a file name or as code (see passesNamesOn).
func notPaths(call CommandCall, passesOn bool) map[string]bool {
	name, args := effectiveCommand(call)
	offset := len(call.Args) - len(args)
	if textCommands[name] {
		if passesOn {
			return nil
		}
		out := map[string]bool{}
		for i, a := range args {
			// `echo "$(<file)"` does read the file.
			if !call.dynArg[offset+i] {
				out[a] = true
			}
		}
		return out
	}
	opt, ok := scriptFirst[name]
	if !ok {
		return nil
	}
	script := -1
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			if script < 0 && i+1 < len(args) {
				script = i + 1
			}
			break
		}
		if strings.HasPrefix(a, "--") {
			long, _, _ := strings.Cut(a, "=")
			if containsString(opt.long, long) {
				return nil
			}
			continue
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			if strings.ContainsAny(a[1:], opt.given) {
				return nil
			}
			if strings.IndexByte(opt.values, a[len(a)-1]) >= 0 {
				i++
			}
			continue
		}
		if script < 0 {
			script = i
		}
	}
	if script < 0 || args[script] == "" || call.dynArg[offset+script] {
		return nil
	}
	// The same text given again is a file: `grep .env .env`.
	for i, a := range args {
		if i != script && a == args[script] {
			return nil
		}
	}
	return map[string]bool{args[script]: true}
}

// namesOnly are commands that show or change file names and attributes, not
// contents, so naming a secret file in one doesn't read the secret.
var namesOnly = map[string]bool{
	"ls": true, "stat": true, "test": true, "[": true, "du": true, "mkdir": true, "touch": true,
	"rm": true, "rmdir": true, "chmod": true, "chown": true, "basename": true, "dirname": true,
}

// readsNoContents reports whether a call only handles the names of the
// files it is given. A find that runs a command or writes a file does not
// count.
func readsNoContents(call CommandCall) bool {
	name, args := effectiveCommand(call)
	if name != "find" {
		return namesOnly[name]
	}
	for _, a := range args {
		if strings.HasPrefix(a, "-exec") || strings.HasPrefix(a, "-ok") || strings.HasPrefix(a, "-f") {
			return false
		}
	}
	return true
}

// passesNamesOn reports whether a line may hand text from one command to
// another as file names or code (`find … | xargs cat`, `cat $(ls …)`,
// `echo 'cat .env' | sh`), in which case printing a name can lead to a read
// this analysis doesn't see.
func passesNamesOn(a Analysis) bool {
	if a.Dynamic || a.Opaque != "" || a.ParseErr {
		return true
	}
	for _, call := range a.Calls {
		name, _ := effectiveCommand(call)
		if shells[name] || strings.HasPrefix(name, "python") {
			return true
		}
		switch name {
		case "xargs", "parallel", "read", "mapfile", "readarray", "cpio", "tar", "rsync",
			"fish", "perl", "ruby", "node", "php", "ssh", "tee", "source", ".":
			return true
		}
	}
	return false
}

// ghReads lists gh subcommands that only fetch from GitHub.
var ghReads = map[string]string{
	"pr": "view list diff checks status checkout", "issue": "view list status", "run": "view list watch download",
	"release": "view list download", "repo": "view list clone", "workflow": "view list", "label": "list",
	"secret": "list", "variable": "list get", "auth": "status", "cache": "list", "search": "code commits issues prs repos",
	"ruleset": "view list check", "gist": "view list clone",
}

// ghOnlyReads reports whether a gh call only fetches, and from github.com.
// `gh pr view $n` counts whatever n holds, since that subcommand can't write.
// `gh api` can, so one with a part that can't be resolved does not count.
func ghOnlyReads(call CommandCall, args []string) bool {
	if hasFlag(args, "--hostname") {
		return false
	}
	for i, a := range args {
		// -R and URLs can name another host: -R HOST/OWNER/REPO.
		repo := strings.TrimPrefix(a, "--repo=")
		if i > 0 && (args[i-1] == "-R" || args[i-1] == "--repo") || repo != a {
			if strings.Count(repo, "/") > 1 && !strings.HasPrefix(strings.TrimPrefix(repo, "https://"), "github.com/") {
				return false
			}
		} else if strings.HasPrefix(a, "http") && strings.Contains(a, "://") && urlHost(a) != "github.com" {
			return false
		}
	}
	pos := subcommands(argv{"gh", args})
	if len(pos) == 0 {
		return hasFlag(args, "--version") || hasFlag(args, "--help")
	}
	if pos[0] == "api" {
		// Fields make gh api send a POST, and graphql can hold a mutation.
		if call.Dynamic || len(pos) < 2 || pos[1] == "graphql" || strings.Contains(pos[1], "://") {
			return false
		}
		for i, a := range args {
			switch {
			case a == "-X" || a == "--method":
				if i+1 >= len(args) || !strings.EqualFold(args[i+1], "GET") {
					return false
				}
			case strings.HasPrefix(a, "-X") || strings.HasPrefix(a, "--method="):
				if !strings.EqualFold(strings.TrimPrefix(strings.TrimPrefix(a, "--method="), "-X"), "GET") {
					return false
				}
			case strings.HasPrefix(a, "-f") || strings.HasPrefix(a, "-F"),
				strings.HasPrefix(a, "--field"), strings.HasPrefix(a, "--raw-field"), strings.HasPrefix(a, "--input"):
				return false
			}
		}
		return true
	}
	return len(pos) > 1 && containsString(strings.Fields(ghReads[pos[0]]), pos[1])
}

// curlValues are curl options whose next argument is a value that can't
// change where the request goes.
var curlValues = []string{
	"-H", "--header", "-d", "--data", "--data-raw", "--data-binary", "--data-urlencode", "--json", "-F", "--form",
	"-o", "--output", "-X", "--request", "-m", "--max-time", "--connect-timeout", "-w", "--write-out", "-u", "--user",
	"-A", "--user-agent", "-b", "--cookie", "-c", "--cookie-jar", "-T", "--upload-file", "--retry", "--retry-delay",
	"-D", "--dump-header", "-e", "--referer", "--cacert", "--cert", "--key", "--max-redirs",
}

// curlPlain are the short curl options without a value. Any other letter in
// a cluster makes the call count as leaving the machine; -L and -x are left
// out on purpose, since a redirect or a proxy can.
const curlPlain = "sSfkviIgGN#046"

var curlPlainLong = []string{
	"--silent", "--show-error", "--fail", "--fail-with-body", "--insecure", "--verbose", "--include", "--head",
	"--globoff", "--get", "--no-buffer", "--compressed", "--http1.1", "--http2", "--no-progress-meter",
}

// curlStaysLocal reports whether every request in a curl command goes to
// this machine. An option it doesn't recognize means no.
func curlStaysLocal(args []string) bool {
	targets := 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case !strings.HasPrefix(a, "-"):
			if a == "" {
				continue
			}
			if !isLoopback(urlHost(a)) {
				return false
			}
			targets++
		case containsString(curlValues, a):
			i++
		case strings.HasPrefix(a, "--"):
			long, _, hasValue := strings.Cut(a, "=")
			if !containsString(curlPlainLong, a) && !(hasValue && containsString(curlValues, long)) {
				return false
			}
		default:
			for j := 1; j < len(a); j++ {
				if containsString(curlValues, "-"+string(a[j])) {
					if j == len(a)-1 {
						i++
					}
					break // the rest is its value
				}
				if strings.IndexByte(curlPlain, a[j]) < 0 {
					return false
				}
			}
		}
	}
	return targets > 0
}

// urlHost returns the host of a URL, which may have no scheme
// ("localhost:3000/x"), or "".
func urlHost(s string) string {
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

func isLoopback(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || host == "0.0.0.0" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
