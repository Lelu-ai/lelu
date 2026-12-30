package daemon

import (
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// IrreversiblePolicy routes actions nobody can undo to human review: lost
// git work, deleted databases, volumes and cloud resources, published
// packages, overwritten disks. Most are plain data (Rules). The ones flags
// and subcommands can't describe (SQL text, `find -delete`, `dd of=`,
// `git checkout -- .`) are checked in this file when Enabled is set.
type IrreversiblePolicy struct {
	Enabled bool               `json:"enabled"`
	Rules   []irreversibleRule `json:"rules"`
}

// irreversibleRule matches one family of commands. Every part given must
// match. To cover a new tool, add an entry to policies/defaults.json and a
// case to irreversible_test.go.
type irreversibleRule struct {
	// Name is the rule's id, shown in the ledger.
	Name string `json:"name"`
	// What completes "this ...", e.g. "deletes a GitHub repository".
	What string `json:"what"`
	// Commands are command names; path.Match wildcards work ("mkfs.*").
	Commands []string `json:"commands"`
	// Args are subcommands, any one of which must match the start of the
	// arguments once options are removed: "volume rm|prune" matches `docker
	// volume rm x`. Each word may use wildcards. Empty matches any.
	Args []string `json:"args,omitempty"`
	// Flags: at least one must be present. "-f" is a short option, also
	// found in a cluster (-xfd); "--force" a long one; "-destroy" (one dash,
	// several letters) an exact option.
	Flags []string `json:"flags,omitempty"`
	// Unless: any of these flags cancels the match, e.g. "--dry-run".
	Unless []string `json:"unless,omitempty"`
	// ExceptNext cancels the match when the argument after Args matches,
	// e.g. "pod" for `kubectl delete pod x`, which its controller recreates.
	ExceptNext []string `json:"except_next,omitempty"`
}

// valueFlags lists options that take the next argument as their value, so
// `git -C dir reset` is read as `git reset`. Only options that can come
// before a subcommand matter here.
var valueFlags = map[string][]string{
	"git":            {"-C", "-c", "--git-dir", "--work-tree", "--namespace", "--exec-path", "--config-env", "--attr-source", "--super-prefix"},
	"kubectl":        {"-n", "--namespace", "--context", "--kubeconfig", "--cluster", "--user", "-s", "--server", "--as", "--token"},
	"oc":             {"-n", "--namespace", "--context", "--kubeconfig", "--cluster", "--user", "-s", "--server"},
	"helm":           {"-n", "--namespace", "--kube-context", "--kubeconfig"},
	"aws":            {"--profile", "--region", "--output", "--endpoint-url", "--query"},
	"gcloud":         {"--project", "--account", "--region", "--zone", "--format", "--configuration"},
	"az":             {"--subscription", "-o", "--output", "--query"},
	"docker":         {"-H", "--host", "-c", "--context", "-l", "--log-level", "--config", "-f", "--file", "-p", "--project-name", "--profile", "--env-file"},
	"podman":         {"-H", "--url", "-c", "--connection", "-f", "--file", "-p", "--project-name"},
	"docker-compose": {"-H", "--host", "-c", "--context", "-f", "--file", "-p", "--project-name", "--profile", "--env-file"},
	"gh":             {"-R", "--repo", "--hostname"},
	"npm":            {"--prefix", "-w", "--workspace", "--registry", "--tag", "--otp"},
	"pnpm":           {"-C", "--dir", "--filter", "-F", "--registry", "--tag", "--otp"},
	"yarn":           {"--cwd"},
	"cargo":          {"--manifest-path", "--config", "-Z", "--color"},
	"terragrunt":     {"--working-dir", "--terragrunt-working-dir"},
	"pulumi":         {"-C", "--cwd", "-s", "--stack"},
	"redis-cli":      {"-h", "-p", "-a", "-n", "-u", "-s", "--user", "--pass"},
	"fly":            {"-a", "--app", "-t", "--access-token"},
	"flyctl":         {"-a", "--app", "-t", "--access-token"},
	"heroku":         {"-a", "--app", "-r", "--remote"},
	"php":            {"-c", "-d"},
	"python":         {"-W", "-X"},
	"python3":        {"-W", "-X"},
}

// argv is one command as it runs, without wrappers.
type argv struct {
	name string
	args []string
}

// irreversibleIn returns the first irreversible action a call performs.
func (ps *PolicySet) irreversibleIn(call CommandCall, home, cwd string) (Decision, bool) {
	if !ps.Irreversible.Enabled {
		return Decision{}, false
	}
	ask := func(rule, what string) (Decision, bool) {
		return Decision{Outcome: OutcomeAsk, Rule: "irreversible-" + rule,
			Reason: "this " + what + ", which is hard or impossible to undo — routed to human review"}, true
	}

	name, args := effectiveCommand(call)
	for _, cmd := range commandViews(name, args) {
		for _, r := range ps.Irreversible.Rules {
			if r.matches(cmd) {
				return ask(r.Name, r.What)
			}
		}
		if cmd.name == "git" {
			if what := gitDiscard(cmd.args); what != "" {
				return ask("git-discard", what)
			}
		}
		if cmd.name == "dd" {
			for _, a := range cmd.args {
				if v, ok := strings.CutPrefix(a, "of="); ok && isBlockDevice(v) {
					return ask("disk-write", "overwrites a disk ("+v+")")
				}
			}
		}
		if cmd.name == "shred" {
			for _, a := range cmd.args {
				if isBlockDevice(a) {
					return ask("disk-write", "overwrites a disk ("+a+")")
				}
			}
		}
		if sqlClients[cmd.name] {
			for _, a := range cmd.args {
				if what := destructiveSQL(optionValue(a)); what != "" {
					return ask("sql", what)
				}
			}
			if what := destructiveSQL(call.Stdin); what != "" {
				return ask("sql", what)
			}
		}
		if cmd.name == "curl" && httpDelete(cmd.args) && !curlStaysLocal(cmd.args) {
			return ask("http-delete", "sends an HTTP DELETE to another machine")
		}
		if (cmd.name == "gh" || cmd.name == "glab") && httpDelete(cmd.args) {
			if pos := subcommands(cmd); len(pos) > 0 && pos[0] == "api" {
				return ask("http-delete", "sends an HTTP DELETE through "+cmd.name+" api")
			}
		}
	}

	switch name {
	case "find":
		if d, ok := ps.findDelete(call, args, home, cwd); ok {
			return d, true
		}
	case "chmod", "chown", "chgrp":
		if hasFlag(args, "-R") || hasFlag(args, "--recursive") {
			for _, p := range call.ResolvedPaths {
				if isSystemRoot(p, home) {
					return ask("recursive-permissions", "changes permissions or ownership on everything under "+p)
				}
			}
		}
	}
	for _, p := range call.RedirectPaths {
		if isBlockDevice(p) {
			return ask("disk-write", "writes straight to a disk ("+p+")")
		}
	}
	return Decision{}, false
}

// sqlPipedToClient reports destructive SQL that another command in the same
// line prints for a database client to run, as in `echo "DROP …" | psql`.
// It doesn't check that the two are joined by a pipe.
func (ps *PolicySet) sqlPipedToClient(a Analysis) (string, bool) {
	if !ps.Irreversible.Enabled {
		return "", false
	}
	client, what := false, ""
	for _, call := range a.Calls {
		name, args := effectiveCommand(call)
		for _, cmd := range commandViews(name, args) {
			client = client || sqlClients[cmd.name]
		}
		text := call.Stdin
		if textCommands[name] {
			text += " " + strings.Join(args, " ")
		} else if name != "cat" {
			continue
		}
		if what == "" {
			what = destructiveSQL(text)
		}
	}
	return what, client && what != ""
}

// optionValue drops the option from "--command=DROP …" and "-cDROP …", so
// the dashes aren't read as an SQL comment.
func optionValue(a string) string {
	switch {
	case strings.HasPrefix(a, "--"):
		_, v, _ := strings.Cut(a, "=")
		return v
	case strings.HasPrefix(a, "-") && len(a) > 2:
		return a[2:]
	}
	return a
}

func (r irreversibleRule) matches(cmd argv) bool {
	ok := false
	for _, c := range r.Commands {
		if m, _ := path.Match(c, cmd.name); m {
			ok = true
			break
		}
	}
	if !ok || hasFlag(cmd.args, "--help") {
		return false
	}
	if len(r.Flags) > 0 && !hasAnyFlag(cmd.args, r.Flags) {
		return false
	}
	if hasAnyFlag(cmd.args, r.Unless) {
		return false
	}
	if len(r.Args) == 0 {
		return true
	}
	pos := subcommands(cmd)
	for _, want := range r.Args {
		n, ok := argsMatch(strings.Fields(want), pos)
		if !ok {
			continue
		}
		if len(pos) > n && matchesAny(r.ExceptNext, pos[n]) {
			continue
		}
		return true
	}
	return false
}

// argsMatch reports whether pos starts with want, and how long want is.
func argsMatch(want, pos []string) (int, bool) {
	if len(want) > len(pos) {
		return 0, false
	}
	for i, w := range want {
		got := pos[i]
		if i == 0 {
			got = baseName(got) // ./manage.py, bin/rails
		}
		if !matchesAny(strings.Split(w, "|"), got) {
			return 0, false
		}
	}
	return len(want), true
}

func matchesAny(patterns []string, s string) bool {
	for _, p := range patterns {
		if ok, _ := path.Match(p, s); ok {
			return true
		}
	}
	return false
}

// subcommands returns the arguments that are not options or option values.
func subcommands(cmd argv) []string {
	takesValue := valueFlags[cmd.name]
	var out []string
	for i := 0; i < len(cmd.args); i++ {
		a := cmd.args[i]
		if strings.HasPrefix(a, "-") {
			if containsString(takesValue, a) {
				i++
			}
			continue
		}
		out = append(out, a)
	}
	return out
}

// hasFlag reports whether args include flag; see irreversibleRule.Flags for
// its forms. `--dry-run=false` and `--dry-run=none` don't count as --dry-run.
func hasFlag(args []string, flag string) bool {
	short := len(flag) == 2 && flag[0] == '-' && flag[1] != '-'
	for _, a := range args {
		if short {
			if len(a) > 1 && a[0] == '-' && a[1] != '-' && strings.IndexByte(a[1:], flag[1]) >= 0 {
				return true
			}
			continue
		}
		name, val, _ := strings.Cut(a, "=")
		if name == flag && val != "false" && val != "none" && val != "0" {
			return true
		}
	}
	return false
}

func hasAnyFlag(args, flags []string) bool {
	for _, f := range flags {
		if hasFlag(args, f) {
			return true
		}
	}
	return false
}

// commandViews returns the command, and the command it starts when it is a
// package runner (`npx prisma …`, `poetry run alembic …`) or a container
// exec (`docker exec db psql …`).
func commandViews(name string, args []string) []argv {
	views := []argv{{name, args}}
	for depth := 0; depth < 3; depth++ {
		next, ok := startedBy(views[len(views)-1])
		if !ok {
			break
		}
		views = append(views, next)
	}
	return views
}

func startedBy(cmd argv) (argv, bool) {
	at := func(i int) (argv, bool) {
		for i < len(cmd.args) && strings.HasPrefix(cmd.args[i], "-") {
			if a := cmd.args[i]; a == "-p" || a == "--package" || a == "--with" || a == "--from" {
				i++
			}
			i++
		}
		if i >= len(cmd.args) {
			return argv{}, false
		}
		n := baseName(cmd.args[i])
		if v := strings.LastIndexByte(n, '@'); v > 0 {
			n = n[:v] // prisma@5
		}
		return argv{n, cmd.args[i+1:]}, true
	}
	first := func(words ...string) (int, bool) {
		for i, a := range cmd.args {
			if strings.HasPrefix(a, "-") {
				continue
			}
			return i, containsString(words, a)
		}
		return 0, false
	}
	switch cmd.name {
	case "npx", "bunx", "pnpx", "uvx":
		return at(0)
	case "npm", "pnpm", "yarn", "bun":
		if i, ok := first("exec", "dlx", "x"); ok {
			return at(i + 1)
		}
		if cmd.name != "npm" { // `yarn prisma …` runs the local binary
			return at(0)
		}
	case "uv", "poetry", "pipenv", "pipx", "rye", "pdm", "hatch":
		if i, ok := first("run"); ok {
			return at(i + 1)
		}
	case "bundle":
		if i, ok := first("exec"); ok {
			return at(i + 1)
		}
	case "docker", "podman", "docker-compose", "kubectl", "oc":
		inner := false
		for i, a := range cmd.args {
			if a == "exec" || a == "run" {
				inner = true
				continue
			}
			n := baseName(a)
			if inner && (sqlClients[n] || containsString(containerCommands, n)) {
				return argv{n, cmd.args[i+1:]}, true
			}
		}
	}
	return argv{}, false
}

// containerCommands are the commands, besides database clients, looked for
// after `docker exec` and the like. The container's options and name come
// first and can't be told apart from the command without knowing every
// option, so only names worth finding are listed.
var containerCommands = []string{
	"redis-cli", "mongosh", "mongo", "dropdb", "mysqladmin", "prisma", "npx",
	"rails", "rake", "bundle", "php", "python", "python3", "manage.py", "alembic",
}

// gitDiscard names what a git command throws away when plain subcommand and
// flag matching can't tell, or returns "".
func gitDiscard(args []string) string {
	pos := subcommands(argv{"git", args})
	if len(pos) == 0 {
		return ""
	}
	switch pos[0] {
	case "checkout":
		// `git checkout -- file`, `git checkout HEAD -- .` and `git checkout .`
		// overwrite uncommitted changes. `git checkout name` is left alone:
		// it is a branch far more often than a file.
		for i, a := range args {
			if a == "--" && i+1 < len(args) {
				return "overwrites uncommitted changes to files"
			}
		}
		for _, p := range pos[1:] {
			if p == "." || p == ":/" || strings.HasPrefix(p, "./") {
				return "overwrites uncommitted changes to files"
			}
		}
		if hasFlag(args, "-f") || hasFlag(args, "--force") {
			return "throws away uncommitted changes"
		}
	case "restore":
		// --staged alone only unstages.
		staged := hasFlag(args, "--staged") || hasFlag(args, "-S")
		if !staged || hasFlag(args, "--worktree") || hasFlag(args, "-W") {
			return "overwrites uncommitted changes to files"
		}
	case "push":
		if hasFlag(args, "--dry-run") || hasFlag(args, "-n") {
			return ""
		}
		for _, p := range pos[1:] {
			if strings.HasPrefix(p, "+") && len(p) > 1 {
				return "force-pushes over a remote branch"
			}
			if strings.HasPrefix(p, ":") && len(p) > 1 {
				return "deletes a remote branch or tag"
			}
		}
	}
	return ""
}

// findFilters are the `find` tests that narrow a search to particular files.
var findFilters = map[string]bool{
	"-name": true, "-iname": true, "-path": true, "-ipath": true, "-wholename": true,
	"-regex": true, "-iregex": true, "-inum": true, "-samefile": true,
	"-empty": true, "-size": true, "-mtime": true, "-mmin": true, "-atime": true, "-amin": true, "-ctime": true,
	"-cmin": true, "-newer": true, "-user": true, "-group": true, "-perm": true, "-links": true,
}

// findRoots returns the folders a find command starts from.
func findRoots(args []string) []string {
	var roots []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if len(roots) == 0 && (a == "-H" || a == "-L" || a == "-P" || strings.HasPrefix(a, "-O")) {
			continue
		}
		if len(roots) == 0 && a == "-D" {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") || a == "(" || a == "!" {
			break
		}
		roots = append(roots, a)
	}
	if len(roots) == 0 {
		roots = []string{"."}
	}
	return roots
}

// findIsFiltered reports whether a find names what it is after. A negated
// test (`! -name keep`) selects nearly everything, so it doesn't count.
func findIsFiltered(args []string) bool {
	for i, a := range args {
		if findFilters[a] && (i == 0 || (args[i-1] != "!" && args[i-1] != "-not")) {
			return true
		}
	}
	return false
}

// findDeletes reports a find that deletes what it finds.
func findDeletes(args []string) bool {
	for i, a := range args {
		switch a {
		case "-delete":
			return true
		case "-exec", "-execdir", "-ok", "-okdir":
			rest := args[i+1:]
			if n := commandStart(rest); n < len(rest) {
				switch baseName(rest[n]) {
				case "rm", "unlink", "shred":
					return true
				}
			}
		}
	}
	return false
}

// findDelete judges `find … -delete` by the same rule as `rm -rf`: it is
// denied when it would empty a protected folder, the working directory or a
// folder above it. With a filter it deletes only some files, so
// `find . -name '*.pyc' -delete` is fine, but across a whole home or system
// folder it still asks. `-exec rm` counts too: without -r it empties a tree
// file by file. cwd is where the line started, call.cwd where find runs.
func (ps *PolicySet) findDelete(call CommandCall, args []string, home, cwd string) (Decision, bool) {
	if !findDeletes(args) {
		return Decision{}, false
	}
	for _, r := range findRoots(args) {
		p := absPath(call.cwd, r)
		if call.cwdUnknown && !strings.HasPrefix(r, "/") {
			if findIsFiltered(args) {
				continue
			}
			return Decision{Outcome: OutcomeAsk, Rule: "irreversible-find-delete",
				Reason: "this find deletes files, and the folder it runs in is only known when the earlier `cd` runs — routed to human review"}, true
		}
		if !findIsFiltered(args) {
			_, above := cwdOrAbove([]string{p}, cwd)
			_, protected := ps.anyPathProtected([]string{p}, home)
			if above || protected {
				return Decision{Outcome: OutcomeDeny, Rule: "irreversible-find-delete",
					Reason: "this find has no filter, so it would delete everything under " + p}, true
			}
		}
		if isSystemRoot(p, home) {
			return Decision{Outcome: OutcomeAsk, Rule: "irreversible-find-delete",
				Reason: "this deletes files across all of " + p + ", which is hard or impossible to undo — routed to human review"}, true
		}
	}
	return Decision{}, false
}

var systemRoots = map[string]bool{
	"/": true, "/etc": true, "/usr": true, "/var": true, "/bin": true, "/sbin": true, "/lib": true, "/lib64": true,
	"/boot": true, "/opt": true, "/home": true, "/root": true, "/srv": true, "/dev": true, "/sys": true, "/proc": true,
	"/Users": true, "/System": true, "/Library": true, "/Applications": true, "/private": true,
}

// isSystemRoot reports a top-level system folder or the home directory.
func isSystemRoot(p, home string) bool {
	p = filepath.Clean(p)
	return systemRoots[p] || (home != "" && p == filepath.Clean(home))
}

var blockDevice = regexp.MustCompile(`^/dev/(r?disk\d|[shv]d[a-z]|xvd[a-z]|nvme\d|mmcblk\d|md\d|dm-\d|mapper/|disk/)`)

func isBlockDevice(p string) bool { return blockDevice.MatchString(p) }

var sqlClients = map[string]bool{
	"psql": true, "mysql": true, "mariadb": true, "sqlite3": true, "sqlite": true, "sqlcmd": true, "duckdb": true,
	"cockroach": true, "clickhouse-client": true, "clickhouse": true, "bq": true, "snowsql": true, "cqlsh": true,
	"pgcli": true, "mycli": true, "usql": true, "turso": true,
}

var (
	// Quoted strings and comments are removed first, so text that only
	// mentions a statement doesn't count.
	sqlNoise    = regexp.MustCompile(`(?s)'(?:[^']|'')*'|/\*.*?\*/|--[^\n]*`)
	sqlDrop     = regexp.MustCompile(`(?i)\bDROP\s+(DATABASE|SCHEMA|TABLE|KEYSPACE|TABLESPACE)\b`)
	sqlDropCol  = regexp.MustCompile(`(?is)\bALTER\s+TABLE\b.*\bDROP\s+COLUMN\b`)
	sqlTruncate = regexp.MustCompile(`(?i)(^|\s)TRUNCATE\s+(TABLE\s+)?["\w` + "`" + `]`)
	sqlDelete   = regexp.MustCompile(`(?i)\bDELETE\s+FROM\b`)
	sqlUpdate   = regexp.MustCompile(`(?is)\bUPDATE\b.+\bSET\b`)
	sqlWhere    = regexp.MustCompile(`(?i)\bWHERE\b`)
)

// destructiveSQL names the data-destroying statement in s, or returns "".
func destructiveSQL(s string) string {
	if s == "" {
		return ""
	}
	for _, st := range strings.Split(sqlNoise.ReplaceAllString(s, " "), ";") {
		switch {
		case sqlDrop.MatchString(st):
			return "drops a " + strings.ToLower(sqlDrop.FindStringSubmatch(st)[1])
		case sqlDropCol.MatchString(st):
			return "drops a table column"
		case sqlTruncate.MatchString(st):
			return "empties a table (TRUNCATE)"
		case sqlDelete.MatchString(st) && !sqlWhere.MatchString(st):
			return "deletes every row in a table (DELETE without WHERE)"
		case sqlUpdate.MatchString(st) && !sqlWhere.MatchString(st):
			return "changes every row in a table (UPDATE without WHERE)"
		}
	}
	return ""
}

// httpDelete reports `-X DELETE` or its other spellings, in curl or gh api.
func httpDelete(args []string) bool {
	for i, a := range args {
		method, next := "", false
		switch {
		case a == "--request" || a == "--method":
			next = true
		case strings.HasPrefix(a, "--request=") || strings.HasPrefix(a, "--method="):
			_, method, _ = strings.Cut(a, "=")
		case strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--"):
			// -X DELETE, -XDELETE, or in a cluster: -sX DELETE.
			var found bool
			_, method, found = strings.Cut(a, "X")
			next = found && method == ""
		}
		if next && i+1 < len(args) {
			method = args[i+1]
		}
		if strings.EqualFold(method, "DELETE") {
			return true
		}
	}
	return false
}
