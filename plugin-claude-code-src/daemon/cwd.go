package daemon

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// This file follows the working directory through a line, so that
// `cd ~ && rm -rf *` is judged by the folder the delete really runs in.

// maxDirs bounds how many working directories are followed at one point in
// a line. Past it the directory counts as unknown as well.
const maxDirs = 8

// flow is where a statement can leave the shell: the directories it may be
// in if the statement succeeded, and if it failed. Neither means control
// does not come back, as after `exit`.
type flow struct{ ok, fail []candidate }

func (f flow) any() []candidate { return unionDirs(f.ok, f.fail) }

func unionDirs(lists ...[]candidate) []candidate {
	var out []candidate
	seen := map[candidate]bool{}
	for _, l := range lists {
		for _, c := range l {
			if seen[c] {
				continue
			}
			if len(out) == maxDirs && !c.dynamic {
				c = candidate{dynamic: true}
				if seen[c] {
					continue
				}
			}
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}

// stmts analyzes statements that run one after another in one shell. top
// says they are the program's own statements, each sure to be reached.
func (a *analyzer) stmts(s *scope, list []*syntax.Stmt, top bool, depth int) flow {
	f := flow{ok: s.dirs, fail: s.dirs}
	for _, st := range list {
		f = a.stmt(s, st, top, depth)
		// What follows an `exit` is checked too, as if it could run.
		if next := f.any(); len(next) > 0 {
			s.dirs = next
		}
	}
	return f
}

// subshell analyzes statements whose `cd` does not reach the caller.
func (a *analyzer) subshell(s *scope, list []*syntax.Stmt, depth int) flow {
	dirs, old, stack := s.dirs, s.oldDirs, s.stack
	a.stmts(s, list, false, depth)
	s.dirs, s.oldDirs, s.stack = dirs, old, stack
	return flow{ok: dirs, fail: dirs}
}

// stmt analyzes one statement. It starts in s.dirs; the caller moves s.dirs
// on, because where the next statement runs depends on what joins the two.
func (a *analyzer) stmt(s *scope, st *syntax.Stmt, top bool, depth int) flow {
	in := s.dirs
	if st.Background || st.Coprocess || st.Disown {
		fg := *st
		fg.Background, fg.Coprocess, fg.Disown = false, false, false
		return a.subshell(s, []*syntax.Stmt{&fg}, depth)
	}
	// The shell opens these files before the body runs, so they are resolved
	// from where the statement starts.
	if c, ok := st.Cmd.(*syntax.CallExpr); len(st.Redirs) > 0 && (!ok || len(c.Args) == 0) {
		a.groupRedirects(s, st.Redirs)
		s.dirs = in
	}
	f := a.command(s, st, top, depth)
	s.dirs = in
	for _, r := range st.Redirs {
		a.nested(s, r, depth)
	}
	if st.Negated {
		f.ok, f.fail = f.fail, f.ok
	}
	return f
}

func (a *analyzer) command(s *scope, st *syntax.Stmt, top bool, depth int) flow {
	in := s.dirs
	stay := flow{ok: in, fail: in}
	// from runs statements starting in dirs. A block that can't be reached
	// (after `exit ||`) is still checked, from where the statement began.
	from := func(dirs []candidate, list ...*syntax.Stmt) flow {
		if len(dirs) == 0 {
			dirs = in
		}
		s.dirs = dirs
		return a.stmts(s, list, false, depth)
	}

	switch c := st.Cmd.(type) {
	case nil:
		return stay

	case *syntax.CallExpr:
		f := stay
		if len(c.Args) == 0 {
			for _, as := range c.Assigns {
				a.assign(s, as, top)
			}
		} else {
			// Redirections hang off the statement, not the call, so the call
			// is resolved together with them. Otherwise `echo x >>
			// ~/.aws/credentials` never shows the credentials path.
			f = a.call(s, c, st.Redirs, top, depth)
		}
		s.dirs = in
		a.nested(s, c, depth)
		return f

	case *syntax.DeclClause:
		for _, as := range c.Args {
			if !as.Naked {
				a.assign(s, as, top)
			}
		}
		a.nested(s, c, depth)
		return stay

	case *syntax.BinaryCmd:
		switch c.Op {
		case syntax.AndStmt:
			x := from(in, c.X)
			y := from(x.ok, c.Y)
			return flow{ok: y.ok, fail: unionDirs(x.fail, y.fail)}
		case syntax.OrStmt:
			x := from(in, c.X)
			y := from(x.fail, c.Y)
			return flow{ok: unionDirs(x.ok, y.ok), fail: y.fail}
		}
		// Each side of a pipe runs in its own subshell.
		a.subshell(s, []*syntax.Stmt{c.X}, depth)
		a.subshell(s, []*syntax.Stmt{c.Y}, depth)
		return stay

	case *syntax.Subshell:
		return a.subshell(s, c.Stmts, depth)

	case *syntax.Block:
		return a.stmts(s, c.Stmts, false, depth)

	case *syntax.TimeClause:
		if c.Stmt == nil {
			return stay
		}
		return from(in, c.Stmt)

	case *syntax.IfClause:
		return a.ifClause(s, c, depth)

	case *syntax.WhileClause:
		cond := from(in, c.Cond...)
		enter, leave := cond.ok, cond.fail
		if c.Until {
			enter, leave = leave, enter
		}
		s.dirs = in
		out := unionDirs(in, leave, a.loop(s, enter, c.Do, depth))
		return flow{ok: out, fail: out}

	case *syntax.ForClause:
		if wi, ok := c.Loop.(*syntax.WordIter); ok && wi.Name != nil {
			before := s.current(wi.Name.Value)
			a.loopVar(s, wi)
			defer func() { s.set(wi.Name.Value, before, false) }()
		}
		if c.Loop != nil {
			a.nested(s, c.Loop, depth)
		}
		out := unionDirs(in, a.loop(s, in, c.Do, depth))
		return flow{ok: out, fail: out}

	case *syntax.CaseClause:
		if c.Word != nil {
			a.nested(s, c.Word, depth)
		}
		out := in
		for _, item := range c.Items {
			for _, p := range item.Patterns {
				a.nested(s, p, depth)
			}
			out = unionDirs(out, from(in, item.Stmts...).any())
		}
		return flow{ok: out, fail: out}

	case *syntax.FuncDecl:
		// The body runs when the function is called, which isn't followed, so
		// from here on its `cd` may have happened.
		if c.Body == nil {
			return stay
		}
		out := unionDirs(in, from(in, c.Body).any())
		return flow{ok: out, fail: out}

	default:
		a.nested(s, c, depth)
		return stay
	}
}

func (a *analyzer) ifClause(s *scope, c *syntax.IfClause, depth int) flow {
	in := s.dirs
	run := func(dirs []candidate, list []*syntax.Stmt) flow {
		if len(dirs) == 0 {
			dirs = in
		}
		s.dirs = dirs
		return a.stmts(s, list, false, depth)
	}
	if len(c.Cond) == 0 { // a plain else
		return run(in, c.Then)
	}
	cond := run(in, c.Cond)
	then := run(cond.ok, c.Then)
	if c.Else == nil {
		return flow{ok: unionDirs(then.ok, cond.fail), fail: then.fail}
	}
	s.dirs = cond.fail
	if len(s.dirs) == 0 {
		s.dirs = in
	}
	other := a.ifClause(s, c.Else, depth)
	return flow{ok: unionDirs(then.ok, other.ok), fail: unionDirs(then.fail, other.fail)}
}

// nested analyzes the commands inside a node's words: `$(…)`, `<(…)` and
// anything else that holds statements. They run in subshells.
func (a *analyzer) nested(s *scope, node syntax.Node, depth int) {
	syntax.Walk(node, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.CmdSubst:
			a.subshell(s, n.Stmts, depth)
			return false
		case *syntax.ProcSubst:
			a.subshell(s, n.Stmts, depth)
			return false
		case *syntax.Stmt:
			a.subshell(s, []*syntax.Stmt{n}, depth)
			return false
		}
		return true
	})
}

// stopsHere reports a call that what follows in its list doesn't come after.
func stopsHere(cc CommandCall) bool {
	switch cc.Name {
	case "exit", "return", "break", "continue":
		return true
	}
	return false
}

// loop analyzes a loop body that starts in dirs, and returns every place the
// loop may leave the shell. The body is read once, however often it runs.
func (a *analyzer) loop(s *scope, dirs []candidate, body []*syntax.Stmt, depth int) []candidate {
	outer := s.loopDirs
	s.loopDirs = nil
	if len(dirs) > 0 {
		s.dirs = dirs
	}
	out := unionDirs(a.stmts(s, body, false, depth).any(), s.loopDirs)
	s.loopDirs = outer
	return out
}

// changeDir works out where a call leaves the shell when it is a `cd`,
// `pushd` or `popd`.
func (a *analyzer) changeDir(s *scope, cc CommandCall, v variant) (dirs []candidate, isCd bool) {
	args := cc.Args
	for len(args) > 1 && (args[0] == "command" || args[0] == "builtin") {
		args = args[1:]
	}
	if len(args) == 0 {
		return nil, false
	}
	unknown := []candidate{{dynamic: true}}
	name, rest := args[0], args[1:]
	switch name {
	case "popd":
		if len(rest) > 0 || len(s.stack) == 0 {
			return unknown, true
		}
		return s.stack[len(s.stack)-1], true
	case "cd", "chdir", "pushd":
	default:
		return nil, false
	}

	for len(rest) > 0 && len(rest[0]) > 1 && rest[0][0] == '-' {
		done := rest[0] == "--"
		rest = rest[1:]
		if done {
			break
		}
	}
	switch {
	case cc.Dynamic || len(rest) > 1:
		return unknown, true
	case len(rest) == 0:
		if name == "pushd" {
			return unknown, true
		}
		if home, ok := v.env["HOME"]; ok && home != "" {
			return []candidate{{value: absPath(v.dir, home)}}, true
		}
		return unknown, true
	case rest[0] == "-":
		if s.oldDirs == nil {
			return unknown, true
		}
		return s.oldDirs, true
	case name == "pushd" && strings.HasPrefix(rest[0], "+"):
		return unknown, true
	case v.dirUnknown && !strings.HasPrefix(rest[0], "/"):
		return unknown, true
	}
	return []candidate{{value: absPath(v.dir, rest[0])}}, true
}

// allGlobs are the last path components that name everything in a folder.
var allGlobs = map[string]bool{
	"*": true, "**": true, "?*": true, "*?": true, "*.*": true, ".*": true, ".?*": true, ".[!.]*": true, ".[^.]*": true, "..?*": true,
}

// emptiedDir returns the folder a wildcard such as `*`, `./*` or `~/*`
// would empty, or false when the pattern picks out only some of it.
func emptiedDir(pattern string) (string, bool) {
	found := false
	for {
		p := strings.TrimRight(pattern, "/")
		i := strings.LastIndexByte(p, '/')
		if !allGlobs[p[i+1:]] {
			return pattern, found
		}
		found = true
		switch i {
		case -1:
			return ".", true
		case 0:
			return "/", true
		}
		pattern = p[:i]
	}
}

// hasUnquotedGlob reports whether a word has a `*` the shell may expand.
func hasUnquotedGlob(w *syntax.Word) bool {
	for _, p := range w.Parts {
		if l, ok := p.(*syntax.Lit); ok && strings.Contains(l.Value, "*") {
			return true
		}
	}
	return false
}
