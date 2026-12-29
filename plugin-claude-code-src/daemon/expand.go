// Package daemon implements the Lelu Claude Code plugin's local decision engine.
package daemon

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

// ErrDynamicContent marks a command segment that cannot be safely resolved
// without executing arbitrary code (command substitution, process substitution,
// arithmetic with side effects). Analysis must never execute these — a command
// containing one is classified Dynamic instead of being expanded.
var errDynamicContent = fmt.Errorf("dynamic content: refused to evaluate")

const (
	// maxUnwrapDepth bounds how many `bash -c` / `eval` layers are opened.
	// Deeper nesting is reported as Opaque rather than followed.
	maxUnwrapDepth = 4
	// maxVariants bounds how many value combinations of the line's own
	// variables one command is resolved against. Past it the command is
	// treated as Dynamic.
	maxVariants = 32
	// maxCalls bounds the total work for one line, nesting included, so a
	// crafted command cannot make the daemon spin.
	maxCalls = 512
)

// CommandCall is one simple command extracted from a (possibly compound,
// piped, or chained) shell line, with its arguments resolved as far as
// static analysis safely allows.
type CommandCall struct {
	Name          string   // resolved argv[0], e.g. "rm"
	Args          []string // resolved argv[1:], with ~, $VARS, globs expanded
	RawArgs       []string // pre-expansion source text, for display/audit
	Dynamic       bool     // true if any arg contains unresolvable dynamic content
	ResolvedPaths []string // Args that look like filesystem paths, made absolute against cwd
	RedirectPaths []string // redirection targets (> >> <), made absolute against cwd
	WritePaths    []string // the RedirectPaths that are written to (not <)
	// SplitArgs holds the source of each word whose unquoted expansion was
	// split into several arguments, as `rm -rf $H` does when H contains a
	// space. The command then acts on paths nobody wrote.
	SplitArgs []string

	// Stdin is the text of a here-document or here-string, unexpanded.
	Stdin string

	// Emptied lists the folders a wildcard argument (`*`, `~/*`) names the
	// whole contents of, made absolute.
	Emptied []string

	cwd string // where the call runs
	// cwdUnknown is set after a `cd` whose target could not be resolved. cwd
	// is then the line's own starting directory, as a stand-in.
	cwdUnknown bool
	// dynArg marks the indexes of Args that hold unexpanded source text
	// because their word could not be resolved.
	dynArg map[int]bool
}

// Analysis is the result of expansion-aware analysis of a full command line,
// which may contain multiple simple commands (pipes, &&, ;, subshells).
//
// Commands run through `bash -c`, `sh -c`, `eval` or `wsl.exe --` are parsed
// and their calls are listed here too. A command that uses a variable the
// line itself assigns is listed once for each value the variable may hold at
// that point, so policy sees every target it might delete.
type Analysis struct {
	Raw      string
	Cwd      string // the directory the line starts in
	Calls    []CommandCall
	Dynamic  bool // true if ANY call in the line has unresolvable dynamic content
	ParseErr bool // true if the shell syntax itself failed to parse
	// Opaque, when set, says why part of the line runs code the analysis
	// could not read: a `bash -c` or `eval` script built at run time, or
	// nesting past maxUnwrapDepth. Evaluate routes such a line to review.
	Opaque string
}

// AnalyzeCommand parses a bash command line and resolves tilde expansion,
// parameter (environment variable) expansion, and filesystem globs against
// env and cwd, WITHOUT executing anything — including command substitutions,
// which are refused and marked Dynamic rather than run.
func AnalyzeCommand(command string, cwd string, env map[string]string) (result Analysis) {
	result = Analysis{Raw: command, Cwd: cwd}

	// The shell library panics on constructs it doesn't expect a caller to
	// leave unhandled. A command we can't analyze is a command we can't vouch
	// for, so treat a panic like a parse failure: Evaluate fails it closed to
	// "ask" instead of the daemon crashing and the hook letting it through.
	defer func() {
		if r := recover(); r != nil {
			result = Analysis{Raw: command, ParseErr: true}
		}
	}()

	base := make(map[string]string, len(env)+1)
	for k, v := range env {
		base[k] = v
	}
	if _, ok := base["HOME"]; !ok {
		if home, err := os.UserHomeDir(); err == nil {
			base["HOME"] = home
		}
	}

	a := &analyzer{cwd: cwd, out: &result, budget: maxCalls}
	a.run(command, newScope(base, []candidate{{value: cwd}}), true, 0)

	for _, c := range result.Calls {
		if c.Dynamic {
			result.Dynamic = true
			break
		}
	}
	return result
}

// candidate is one value a shell variable may hold at a point in the line.
type candidate struct {
	value   string
	unset   bool // not set
	dynamic bool // set by code the analysis will not run, e.g. $(mktemp -d)
}

// scope is one shell's variables: the environment it inherited, and what
// the line has assigned so far. `eval` shares its caller's scope; `bash -c`
// gets a fresh one built from the caller's environment.
type scope struct {
	env     map[string]string
	tracked map[string][]candidate

	// dirs are the directories the shell may be in now (see cwd.go), oldDirs
	// what `cd -` returns to, and stack what `popd` returns to.
	dirs    []candidate
	oldDirs []candidate
	stack   [][]candidate
	// loopDirs are where `break` and `continue` left the current loop's body.
	loopDirs []candidate
}

func newScope(env map[string]string, dirs []candidate) *scope {
	return &scope{env: env, tracked: map[string][]candidate{}, dirs: dirs}
}

// current returns the values name may hold now.
func (s *scope) current(name string) []candidate {
	if c, ok := s.tracked[name]; ok {
		return append([]candidate(nil), c...)
	}
	if v, ok := s.env[name]; ok {
		return []candidate{{value: v}}
	}
	return []candidate{{unset: true}}
}

// set records an assignment. A definite one (a top-level statement, which
// runs whatever came before it) replaces the old values. Any other one
// (after && or ||, inside if, a loop, a subshell or a function) may not
// run, so the old values stay possible.
func (s *scope) set(name string, vals []candidate, definite bool) {
	if !definite {
		vals = append(s.current(name), vals...)
	}
	var out []candidate
	seen := map[candidate]bool{}
	for _, v := range vals {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	s.tracked[name] = out
}

// taintAll marks every variable the line has assigned as possibly changed
// by code the analysis cannot read, such as a sourced file.
func (s *scope) taintAll() {
	for name := range s.tracked {
		s.set(name, []candidate{{dynamic: true}}, false)
	}
}

// variant is one combination of values for the tracked variables a command
// uses, and of the directory it runs in.
type variant struct {
	env     map[string]string
	dynamic bool

	dir        string
	dirUnknown bool
}

// at returns the variant's directory in the form scope.dirs holds.
func (v variant) at() []candidate {
	if v.dirUnknown {
		return []candidate{{dynamic: true}}
	}
	return []candidate{{value: v.dir}}
}

// variants returns the ways to resolve words here: every combination of the
// variables they use with every directory the shell may be in.
func (a *analyzer) variants(s *scope, words []*syntax.Word) []variant {
	moved := len(s.dirs) != 1 || s.dirs[0] != candidate{value: a.cwd}
	var out []variant
	for _, v := range s.variants(words) {
		for _, d := range s.dirs {
			w := v
			w.dir, w.dirUnknown = d.value, d.dynamic
			if d.dynamic {
				w.dir = a.cwd
			}
			if moved {
				// The inherited PWD and OLDPWD are out of date.
				w.env = copyEnv(v.env)
				if _, ok := s.tracked["PWD"]; !ok {
					delete(w.env, "PWD")
					if !d.dynamic {
						w.env["PWD"] = d.value
					}
				}
				if _, ok := s.tracked["OLDPWD"]; !ok {
					delete(w.env, "OLDPWD")
					if len(s.oldDirs) == 1 && !s.oldDirs[0].dynamic {
						w.env["OLDPWD"] = s.oldDirs[0].value
					}
				}
			}
			out = append(out, w)
		}
	}
	return out
}

// variants returns the environments to resolve words in: one per
// combination of values of the tracked variables the words refer to.
func (s *scope) variants(words []*syntax.Word) []variant {
	var names []string
	for name := range referencedNames(words) {
		if _, ok := s.tracked[name]; ok {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	total := 1
	for _, n := range names {
		total *= len(s.tracked[n])
		if total > maxVariants {
			env := copyEnv(s.env)
			for _, n := range names {
				delete(env, n)
			}
			return []variant{{env: env, dynamic: true}}
		}
	}

	out := []variant{{env: copyEnv(s.env)}}
	for _, n := range names {
		var next []variant
		for _, v := range out {
			for _, c := range s.tracked[n] {
				env := copyEnv(v.env)
				dyn := v.dynamic || c.dynamic
				if c.unset || c.dynamic {
					delete(env, n)
				} else {
					env[n] = c.value
				}
				next = append(next, variant{env: env, dynamic: dyn})
			}
		}
		out = next
	}
	return out
}

// referencedNames lists the parameters words expand. A tilde counts as a
// use of HOME.
func referencedNames(words []*syntax.Word) map[string]bool {
	names := map[string]bool{}
	for _, w := range words {
		if w == nil {
			continue
		}
		syntax.Walk(w, func(node syntax.Node) bool {
			switch n := node.(type) {
			case *syntax.ParamExp:
				if n.Param != nil {
					names[n.Param.Value] = true
				}
			case *syntax.Lit:
				if strings.Contains(n.Value, "~") {
					names["HOME"] = true
				}
			}
			return true
		})
	}
	return names
}

func copyEnv(env map[string]string) map[string]string {
	out := make(map[string]string, len(env))
	for k, v := range env {
		out[k] = v
	}
	return out
}

type analyzer struct {
	cwd    string
	out    *Analysis
	budget int
}

func (a *analyzer) opaque(reason string) {
	if a.out.Opaque == "" {
		a.out.Opaque = reason
	}
}

// run analyzes one shell program in scope s. definite says whether the
// program as a whole is sure to run (false for an `eval` behind && and the
// like), which decides whether its top-level assignments replace old values.
func (a *analyzer) run(command string, s *scope, definite bool, depth int) flow {
	parser := syntax.NewParser(syntax.Variant(syntax.LangBash))
	file, err := parser.Parse(strings.NewReader(command), "")
	if err != nil {
		a.out.ParseErr = true
		return flow{ok: s.dirs, fail: s.dirs}
	}
	return a.stmts(s, file.Stmts, definite, depth)
}

// assign records `name=value`, `export name=value` and the like.
func (a *analyzer) assign(s *scope, as *syntax.Assign, definite bool) {
	if as.Name == nil {
		return
	}
	var vals []candidate
	switch {
	case as.Append, as.Index != nil, as.Array != nil:
		vals = []candidate{{dynamic: true}}
	case as.Value == nil:
		vals = []candidate{{}}
	default:
		for _, v := range a.variants(s, []*syntax.Word{as.Value}) {
			if v.dynamic {
				vals = append(vals, candidate{dynamic: true})
				continue
			}
			lit, err := expand.Literal(buildExpandConfig(v.dir, v.env), as.Value)
			if err != nil {
				vals = append(vals, candidate{dynamic: true})
				continue
			}
			vals = append(vals, candidate{value: lit})
		}
	}
	s.set(as.Name.Value, vals, definite)
}

// loopVar records the values `for name in items` gives name in the loop's
// body. The loop may not run, so the caller adds the old values back after.
func (a *analyzer) loopVar(s *scope, wi *syntax.WordIter) {
	var vals []candidate
	if len(wi.Items) == 0 {
		vals = []candidate{{dynamic: true}} // iterates "$@"
	}
	for _, v := range a.variants(s, wi.Items) {
		fields, err := expandFields(buildExpandConfig(v.dir, v.env), wi.Items...)
		if err != nil || v.dynamic {
			vals = append(vals, candidate{dynamic: true})
			continue
		}
		for _, f := range fields {
			vals = append(vals, candidate{value: f})
		}
	}
	if len(vals) == 0 {
		vals = []candidate{{dynamic: true}}
	}
	s.set(wi.Name.Value, vals, true)
}

// addRedirects resolves a call's redirections: the files they name, and the
// text of a here-document or here-string.
func (cc *CommandCall) addRedirects(cfg *expand.Config, dir string, redirs []*syntax.Redirect) {
	for _, r := range redirs {
		if r.Hdoc != nil {
			cc.Stdin += wordSource(r.Hdoc)
		}
		if r.Word == nil {
			continue
		}
		if r.Op == syntax.WordHdoc {
			if lit, err := expand.Literal(cfg, r.Word); err == nil {
				cc.Stdin += lit
			} else {
				cc.Stdin += wordSource(r.Word)
			}
		}
		fields, err := expandFields(cfg, r.Word)
		if err != nil {
			cc.Dynamic = true
			continue
		}
		for _, f := range fields {
			if looksLikePath(f) {
				cc.RedirectPaths = append(cc.RedirectPaths, absPath(dir, f))
				switch r.Op {
				case syntax.RdrIn, syntax.DplIn, syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc:
				default:
					cc.WritePaths = append(cc.WritePaths, absPath(dir, f))
				}
			}
		}
	}
}

// groupRedirects records the redirections of a statement that is not a simple
// command, such as `{ …; } > f`, `(…) > f`, `while …; done < f` or a bare
// `> f`, as a call with no name. Otherwise the files they name are never
// checked.
func (a *analyzer) groupRedirects(s *scope, redirs []*syntax.Redirect) {
	var words []*syntax.Word
	for _, r := range redirs {
		if r.Word != nil {
			words = append(words, r.Word)
		}
	}
	for _, v := range a.variants(s, words) {
		if a.budget <= 0 {
			a.opaque("this command is too large to check")
			return
		}
		a.budget--
		cc := CommandCall{cwd: v.dir, cwdUnknown: v.dirUnknown, Dynamic: v.dynamic}
		cc.addRedirects(buildExpandConfig(v.dir, v.env), v.dir, redirs)
		a.out.Calls = append(a.out.Calls, cc)
	}
}

// call resolves one simple command once per variant, records it, and opens
// any script it hands to another shell. It returns where the call leaves the
// shell; s.dirs itself is the caller's to move.
func (a *analyzer) call(s *scope, c *syntax.CallExpr, redirs []*syntax.Redirect, definite bool, depth int) flow {
	words := append([]*syntax.Word(nil), c.Args...)
	for _, r := range redirs {
		if r.Word != nil {
			words = append(words, r.Word)
		}
	}
	for _, as := range c.Assigns {
		if as.Value != nil {
			words = append(words, as.Value)
		}
	}

	in, old, stack := s.dirs, s.oldDirs, s.stack
	var after flow
	moved, pushed := false, false
	vs := a.variants(s, words)
	for _, v := range vs {
		if a.budget <= 0 {
			a.opaque("this command is too large to check")
			return flow{ok: in, fail: in}
		}
		a.budget--

		cfg := buildExpandConfig(v.dir, v.env)
		noSplit := copyEnv(v.env)
		noSplit["IFS"] = ""
		cc := resolveCall(cfg, buildExpandConfig(v.dir, noSplit), v.dir, c)
		cc.cwdUnknown = v.dirUnknown
		if v.dynamic {
			cc.Dynamic = true
		}
		cc.addRedirects(cfg, v.dir, redirs)
		a.out.Calls = append(a.out.Calls, cc)
		// An eval runs in this shell, so its `cd` stays.
		s.dirs = v.at()
		left := a.unwrap(s, c, cc, cfg, v, definite && len(vs) == 1, depth)
		s.dirs = in
		a.started(cc, v, depth)

		if stopsHere(cc) {
			left = flow{}
		} else if to, ok := a.changeDir(s, cc, v); ok {
			moved = true
			pushed = pushed || cc.Name == "pushd"
			left.ok = to
			if a.isDir(to) {
				left.fail = nil
			}
		}
		after.ok = unionDirs(after.ok, left.ok)
		after.fail = unionDirs(after.fail, left.fail)
	}
	if lit := c.Args[0].Lit(); lit == "break" || lit == "continue" {
		s.loopDirs = unionDirs(s.loopDirs, in)
	}
	if moved {
		s.oldDirs = unionDirs(in, old)
		if definite || old == nil {
			s.oldDirs = in
		}
		if pushed {
			s.stack = append(stack[:len(stack):len(stack)], in)
		} else if c.Args[0].Lit() == "popd" && len(stack) > 0 {
			s.stack = stack[:len(stack)-1]
		}
	}

	// `unset name` and `source file` change the shell's variables.
	if lit := c.Args[0].Lit(); lit == "unset" {
		for _, w := range c.Args[1:] {
			if name := w.Lit(); name != "" && !strings.HasPrefix(name, "-") {
				s.set(name, []candidate{{unset: true}}, definite)
			}
		}
	} else if lit == "source" || lit == "." {
		s.taintAll()
	}
	return after
}

// isDir reports that a `cd` to the one place dirs names will succeed.
func (a *analyzer) isDir(dirs []candidate) bool {
	if len(dirs) != 1 || dirs[0].dynamic || !filepath.IsAbs(dirs[0].value) {
		return false
	}
	fi, err := os.Stat(dirs[0].value)
	return err == nil && fi.IsDir()
}

// unwrap analyzes the script cc hands to another shell, if any, and returns
// where that leaves the calling shell.
func (a *analyzer) unwrap(s *scope, c *syntax.CallExpr, cc CommandCall, cfg *expand.Config, v variant, definite bool, depth int) flow {
	stay := flow{ok: v.at(), fail: v.at()}
	in, ok := innerCommand(cc)
	if !ok {
		return stay
	}
	if in.dynamic {
		a.opaque("this command runs a shell script (" + in.via + ") that is built at run time, so Lelu can't read what it will do")
		return stay
	}
	if depth+1 > maxUnwrapDepth {
		a.opaque("this command nests " + in.via + " too deeply for Lelu to read what it will do")
		return stay
	}

	if in.sameShell {
		// eval runs in the calling shell: its assignments stay.
		return a.run(in.text, s, definite, depth+1)
	}
	if in.alt != "" {
		a.run(in.alt, newScope(copyEnv(v.env), v.at()), true, depth+1)
	}

	env := copyEnv(v.env)
	// `X=v bash -c '…'` puts X in the inner shell's environment.
	for _, as := range c.Assigns {
		if as.Name == nil {
			continue
		}
		if as.Value == nil {
			env[as.Name.Value] = ""
			continue
		}
		if lit, err := expand.Literal(cfg, as.Value); err == nil && !v.dynamic {
			env[as.Name.Value] = lit
		} else {
			delete(env, as.Name.Value)
		}
	}
	if in.positional {
		for i, p := range in.args {
			if !p.dynamic {
				env[strconv.Itoa(i)] = p.value
			}
		}
	}
	a.run(in.text, newScope(env, v.at()), true, depth+1)
	return stay
}

// started analyzes the commands that `find -exec` and `xargs` run. `{}` is
// read as the folder find starts from, or as something inside it when find
// filters by name. What xargs appends from its input isn't known, so only
// the arguments written in the line are checked.
func (a *analyzer) started(cc CommandCall, v variant, depth int) {
	name, args := effectiveCommand(cc)
	var lines []string
	offset := len(cc.Args) - len(args)
	quote := func(from, to int, braces string) {
		var out []string
		for i := from; i < to; i++ {
			w := strings.ReplaceAll(args[i], "{}", braces)
			// An unresolved word stays as written, so it is unresolved again.
			if !cc.dynArg[offset+i] {
				if q, err := syntax.Quote(w, syntax.LangBash); err == nil {
					w = q
				}
			}
			out = append(out, w)
		}
		if len(out) > 0 {
			lines = append(lines, strings.Join(out, " "))
		}
	}
	switch name {
	case "find":
		for i := 0; i < len(args); i++ {
			switch args[i] {
			case "-exec", "-execdir", "-ok", "-okdir":
			default:
				continue
			}
			end := i + 1
			for end < len(args) && args[end] != ";" && args[end] != "+" {
				end++
			}
			for _, root := range findRoots(args) {
				if findIsFiltered(args) {
					root = strings.TrimSuffix(root, "/") + "/_found_"
				}
				quote(i+1, end, root)
			}
			i = end
		}
	case "xargs":
		i := 0
		for i < len(args) && strings.HasPrefix(args[i], "-") {
			if len(args[i]) == 2 && strings.ContainsRune("IndPLsEa", rune(args[i][1])) {
				i++
			}
			i++
		}
		if i < len(args) {
			quote(i, len(args), "_input_")
		}
	}
	if len(lines) > 0 && depth+1 > maxUnwrapDepth {
		a.opaque("this command nests " + name + " too deeply for Lelu to read what it will do")
		return
	}
	for _, l := range lines {
		first := len(a.out.Calls)
		a.run(l, newScope(copyEnv(v.env), v.at()), true, depth+1)
		// The wildcards were expanded by this shell, so they are quoted in l.
		for i := first; i < len(a.out.Calls); i++ {
			a.out.Calls[i].Emptied = append(a.out.Calls[i].Emptied, cc.Emptied...)
		}
	}
}

type innerArg struct {
	value   string
	dynamic bool
}

// inner describes a script one command hands to a shell.
type inner struct {
	text       string
	alt        string     // a second reading of the same command line, also checked
	dynamic    bool       // the script could not be resolved
	via        string     // how it is run, for messages: "bash -c", "eval"
	sameShell  bool       // eval: runs in the calling shell
	positional bool       // sh -c: args become $0, $1, …
	args       []innerArg // $0, $1, … for sh -c
}

var shells = map[string]bool{"bash": true, "sh": true, "zsh": true, "dash": true, "ksh": true, "mksh": true, "ash": true}

// innerCommand recognizes `bash -c script [$0 $1 …]`, `eval args…` and
// `wsl.exe [options] -- command…`, after any sudo/env/nohup-style prefix.
func innerCommand(cc CommandCall) (inner, bool) {
	start := commandStart(cc.Args)
	if start >= len(cc.Args) {
		return inner{}, false
	}
	name := baseName(cc.Args[start])
	args := cc.Args[start+1:]
	dyn := func(i int) bool { return cc.dynArg[start+1+i] }

	switch {
	case shells[name]:
		i, hasC := 0, false
	opts:
		for i < len(args) {
			a := args[i]
			switch {
			case a == "--" || a == "-":
				i++
				break opts
			case strings.HasPrefix(a, "--"):
				if a == "--rcfile" || a == "--init-file" {
					i++
				}
				i++
			case len(a) > 1 && (a[0] == '-' || a[0] == '+'):
				takesValue := false
				for _, ch := range a[1:] {
					if ch == 'c' && a[0] == '-' {
						hasC = true
					}
					if ch == 'o' || ch == 'O' {
						takesValue = true
					}
				}
				i++
				if takesValue {
					i++
				}
			default:
				break opts
			}
		}
		if !hasC || i >= len(args) {
			return inner{}, false
		}
		in := inner{text: args[i], dynamic: dyn(i), via: name + " -c", positional: true}
		for j := i + 1; j < len(args); j++ {
			in.args = append(in.args, innerArg{value: args[j], dynamic: dyn(j)})
		}
		return in, true

	case name == "eval":
		if len(args) == 0 {
			return inner{}, false
		}
		in := inner{text: strings.Join(args, " "), via: "eval", sameShell: true}
		for i := range args {
			in.dynamic = in.dynamic || dyn(i)
		}
		return in, true

	case name == "wsl" || name == "wsl.exe":
		withValue := map[string]bool{"-d": true, "--distribution": true, "-u": true, "--user": true, "--cd": true, "--shell-type": true}
		i := 0
		for i < len(args) {
			a := args[i]
			switch {
			case a == "--":
				// The rest is a command line for the distribution's shell.
				return wslLine(args[i+1:], i+1, dyn, "wsl.exe --")
			case a == "-e" || a == "--exec":
				// The rest is an argv, run without a shell.
				return argvLine(args[i+1:], i+1, dyn, "wsl.exe --exec")
			case withValue[a]:
				i += 2
			case a == "--system":
				i++
			case strings.HasPrefix(a, "-"):
				// A management option (--shutdown, --install, …), not a
				// command line.
				return inner{}, false
			default:
				return wslLine(args[i:], i, dyn, "wsl.exe")
			}
		}
	}
	return inner{}, false
}

// wslLine reads the command wsl.exe runs both ways it can arrive: as an
// argv (when the caller quoted each argument) and as the arguments joined
// into one line for the Linux shell. Both are checked.
func wslLine(args []string, off int, dyn func(int) bool, via string) (inner, bool) {
	in, ok := argvLine(args, off, dyn, via)
	if !ok {
		return in, false
	}
	in.alt = strings.Join(args, " ")
	return in, true
}

func argvLine(args []string, off int, dyn func(int) bool, via string) (inner, bool) {
	if len(args) == 0 {
		return inner{}, false
	}
	in := inner{via: via}
	quoted := make([]string, 0, len(args))
	for i, a := range args {
		q, err := syntax.Quote(a, syntax.LangBash)
		if err != nil || dyn(off+i) {
			in.dynamic = true
			q = a
		}
		quoted = append(quoted, q)
	}
	in.text = strings.Join(quoted, " ")
	return in, true
}

// commandStart returns the index in args of the command that actually runs
// once prefix commands such as `sudo -u www-data`, `env X=1`, `nohup` and
// `timeout 5` are skipped. It returns len(args) if there is none.
func commandStart(args []string) int {
	i := 0
	for i < len(args) {
		switch baseName(args[i]) {
		case "sudo", "doas":
			i++
			for i < len(args) && strings.HasPrefix(args[i], "-") {
				a := args[i]
				i++
				if a == "--" {
					break
				}
				if len(a) == 2 && strings.ContainsRune("ugCDhprRtTU", rune(a[1])) {
					i++
				} else if strings.HasPrefix(a, "--") && !strings.Contains(a, "=") {
					switch a {
					case "--user", "--group", "--close-from", "--chdir", "--host", "--prompt", "--chroot", "--role", "--type", "--command-timeout", "--other-user":
						i++
					}
				}
			}
		case "env":
			i++
			for i < len(args) {
				a := args[i]
				if a == "-u" || a == "--unset" || a == "-C" || a == "--chdir" {
					i += 2
					continue
				}
				if strings.HasPrefix(a, "-") || (strings.Contains(a, "=") && !strings.HasPrefix(a, "=")) {
					i++
					continue
				}
				break
			}
		case "nohup", "command", "builtin", "exec":
			i++
			for i < len(args) && strings.HasPrefix(args[i], "-") {
				if args[i] == "-a" {
					i++
				}
				i++
			}
		case "nice":
			i++
			for i < len(args) && strings.HasPrefix(args[i], "-") {
				if args[i] == "-n" {
					i++
				}
				i++
			}
		case "timeout":
			i++
			for i < len(args) && strings.HasPrefix(args[i], "-") {
				if args[i] == "-s" || args[i] == "-k" || args[i] == "--signal" || args[i] == "--kill-after" {
					i++
				}
				i++
			}
			i++ // the duration
		default:
			return i
		}
	}
	return len(args)
}

func buildExpandConfig(cwd string, env map[string]string) *expand.Config {
	pairs := make([]string, 0, len(env))
	for k, v := range env {
		pairs = append(pairs, k+"="+v)
	}

	return &expand.Config{
		Env:      expand.ListEnviron(pairs...),
		GlobStar: true,
		// An unset variable is unknown, not empty: `rm -rf "$DIR"/*` with
		// DIR unset would delete /*. Failing the expansion marks the call
		// Dynamic, which a destructive rule routes to review.
		NoUnset: true,
		ReadDir2: func(path string) ([]fs.DirEntry, error) {
			if !filepath.IsAbs(path) && cwd != "" {
				path = filepath.Join(cwd, path)
			}
			return os.ReadDir(path)
		},
		CmdSubst: func(w io.Writer, cs *syntax.CmdSubst) error {
			return errDynamicContent
		},
		// expand calls ProcSubst without a nil check, so leaving it unset made
		// `diff <(a) <(b)` panic and take the whole daemon down with it.
		ProcSubst: func(ps *syntax.ProcSubst) (string, error) {
			return "", errDynamicContent
		},
	}
}

// withoutGlobs returns cfg with wildcards left as written.
func withoutGlobs(cfg *expand.Config) *expand.Config {
	return &expand.Config{Env: cfg.Env, NoUnset: cfg.NoUnset, CmdSubst: cfg.CmdSubst, ProcSubst: cfg.ProcSubst}
}

// expandFields is expand.Fields, except that a wildcard in a folder that
// doesn't exist stays as written, as it does in the shell. The folder may
// also be one an earlier command in the line creates.
func expandFields(cfg *expand.Config, words ...*syntax.Word) ([]string, error) {
	fields, err := expand.Fields(cfg, words...)
	if errors.Is(err, fs.ErrNotExist) {
		return expand.Fields(withoutGlobs(cfg), words...)
	}
	return fields, err
}

// resolveCall expands a call's words with cfg. noSplit is the same
// configuration with field splitting turned off; a word that gives fewer
// fields under it was split.
func resolveCall(cfg, noSplit *expand.Config, cwd string, call *syntax.CallExpr) CommandCall {
	cc := CommandCall{cwd: cwd}

	// Without ReadDir2 a wildcard stays as written once variables expand.
	noGlob := withoutGlobs(cfg)

	for _, word := range call.Args {
		raw := wordSource(word)
		if hasUnquotedGlob(word) {
			patterns, _ := expand.Fields(noGlob, word)
			for _, p := range patterns {
				if dir, ok := emptiedDir(p); ok {
					cc.Emptied = append(cc.Emptied, absPath(cwd, dir))
				}
			}
		}
		cc.RawArgs = append(cc.RawArgs, raw)

		fields, err := expandFields(cfg, word)
		if err != nil {
			cc.Dynamic = true
			if cc.dynArg == nil {
				cc.dynArg = map[int]bool{}
			}
			cc.dynArg[len(cc.Args)] = true
			cc.Args = append(cc.Args, raw)
			continue
		}
		if len(fields) == 0 {
			cc.Args = append(cc.Args, "")
			continue
		}
		if len(fields) > 1 && hasUnquotedExpansion(word) {
			if whole, err := expand.Fields(noSplit, word); err == nil && len(whole) < len(fields) {
				cc.SplitArgs = append(cc.SplitArgs, raw)
			}
		}
		cc.Args = append(cc.Args, fields...)
	}

	if len(cc.Args) > 0 {
		cc.Name = filepath.Base(cc.Args[0])
	}

	for _, a := range cc.Args[minInt(1, len(cc.Args)):] {
		if looksLikePath(a) {
			cc.ResolvedPaths = append(cc.ResolvedPaths, absPath(cwd, a))
		}
	}

	return cc
}

// hasUnquotedExpansion reports whether a word has a parameter expansion
// outside double quotes, the only kind the shell splits on spaces.
func hasUnquotedExpansion(w *syntax.Word) bool {
	for _, p := range w.Parts {
		switch p.(type) {
		case *syntax.ParamExp, *syntax.CmdSubst, *syntax.ArithmExp:
			return true
		}
	}
	return false
}

// wordSource reconstructs the original source text of a word for display,
// since expansion may fail and we still want to show the user what we saw.
func wordSource(w *syntax.Word) string {
	printer := syntax.NewPrinter()
	var sb strings.Builder
	_ = printer.Print(&sb, w)
	return sb.String()
}

func looksLikePath(arg string) bool {
	if arg == "" || strings.HasPrefix(arg, "-") {
		return false
	}
	return true
}

func absPath(cwd, p string) string {
	if p == "" {
		return p
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	if cwd == "" {
		return p
	}
	return filepath.Clean(filepath.Join(cwd, p))
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
