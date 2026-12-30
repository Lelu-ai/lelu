package daemon

import "strings"

// This file finds the files a shell command writes, so a protected path that
// can't be changed with an edit tool can't be changed quietly from the shell
// either. It lists commands known to write rather than treating every unknown
// command as a write: `.git` is named by many commands that only read or skip
// it (`git --git-dir=.git`, `find . -path ./.git -prune`, `cp -r .git /tmp`).

// protectedWriteIn reports a protected path this call writes to. "Exact"
// rules ($HOME and /) guard against deleting a whole folder, so they are left
// out here, as they are for the edit tools.
func (ps *PolicySet) protectedWriteIn(call CommandCall, home string) (string, bool) {
	for _, p := range writtenPaths(call) {
		for _, rule := range ps.ProtectedPaths {
			if rule.Exact == "" && rule.matches(p, home) {
				return p, true
			}
		}
	}
	return "", false
}

// writtenPaths returns the files and folders a call creates, changes or
// removes, made absolute: its output redirects, and the operands its command
// writes to.
func writtenPaths(call CommandCall) []string {
	out := append([]string(nil), call.WritePaths...)
	name, args := effectiveCommand(call)
	for _, p := range writtenOperands(baseName(name), args) {
		if p != "" {
			out = append(out, absPath(call.cwd, p))
		}
	}
	if g, ok := parseGit(call); ok {
		out = append(out, g.outputs()...)
	}
	return out
}

func writtenOperands(name string, args []string) []string {
	switch name {
	case "tee", "touch", "truncate", "chmod", "chown", "chgrp", "rm", "unlink", "shred", "ed", "ex":
		return parseOperands(args, optionSpec{}).operands
	case "mv":
		// Moving a file away removes it, so the sources count too.
		p := parseOperands(args, copyOptions[name])
		return append(p.operands, p.target...)
	case "cp", "install", "ln", "rsync", "scp":
		p := parseOperands(args, copyOptions[name])
		if len(p.target) > 0 {
			return p.target
		}
		if len(p.operands) < 2 {
			return nil
		}
		return p.operands[len(p.operands)-1:]
	case "sed", "perl":
		if !hasFlag(args, "-i") && !hasFlag(args, "--in-place") {
			return nil
		}
		p := parseOperands(args, inPlaceOptions[name])
		files := p.operands
		if len(files) > 0 && files[0] == "" {
			files = files[1:] // BSD sed: -i '' SCRIPT FILE
		}
		if !p.script && len(files) > 0 {
			files = files[1:] // the script itself
		}
		return files
	case "dd":
		for _, a := range args {
			if f, ok := strings.CutPrefix(a, "of="); ok {
				return []string{f}
			}
		}
	case "curl":
		return parseOperands(args, optionSpec{target: "o", longTarget: []string{"--output"}}).target
	case "wget":
		return parseOperands(args, optionSpec{target: "O", longTarget: []string{"--output-document"}}).target
	case "sort":
		return parseOperands(args, optionSpec{target: "o", longTarget: []string{"--output"}}).target
	case "find":
		if !containsString(args, "-delete") {
			return nil
		}
		for i, a := range args {
			if strings.HasPrefix(a, "-") || a == "(" || a == "!" {
				return args[:i]
			}
		}
	}
	return nil
}

// optionSpec lists the options of a command that take a value, so the value
// isn't mistaken for a file.
type optionSpec struct {
	values     string   // short options that take the next argument
	longValues []string // long options that take the next argument
	target     string   // short options whose value is a file written to
	longTarget []string
	script     string // short options that supply the script (sed -e)
	attached   string // short options whose value is only ever attached (-i.bak)
}

var copyOptions = map[string]optionSpec{
	"cp":      {values: "S", target: "t", longTarget: []string{"--target-directory"}},
	"mv":      {values: "S", target: "t", longTarget: []string{"--target-directory"}},
	"ln":      {values: "S", target: "t", longTarget: []string{"--target-directory"}},
	"install": {values: "Smog", target: "t", longTarget: []string{"--target-directory"}},
	"scp":     {values: "cDFiJloPSX"},
	"rsync": {values: "efTBM@", longValues: []string{"--exclude", "--include", "--exclude-from", "--include-from",
		"--files-from", "--filter", "--rsh", "--rsync-path", "--backup-dir", "--temp-dir", "--compare-dest", "--copy-dest",
		"--link-dest", "--log-file", "--password-file", "--port", "--chmod", "--chown", "--max-size", "--min-size", "--bwlimit"}},
}

var inPlaceOptions = map[string]optionSpec{
	"sed":  {values: "l", script: "ef", attached: "i", longValues: []string{"--line-length"}},
	"perl": {script: "eE", attached: "iMmIlCDFx0"},
}

type parsedArgs struct {
	operands []string
	target   []string // values of the spec's target options
	script   bool     // an option supplied the script
}

func parseOperands(args []string, spec optionSpec) parsedArgs {
	var out parsedArgs
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			out.operands = append(out.operands, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "--") {
			long, val, given := strings.Cut(a, "=")
			isTarget := containsString(spec.longTarget, long)
			isScript := spec.script != "" && (long == "--expression" || long == "--file")
			if !given && (isTarget || isScript || containsString(spec.longValues, long)) {
				i++
				if i < len(args) {
					val = args[i]
				}
			}
			if isTarget {
				out.target = append(out.target, val)
			}
			out.script = out.script || isScript
			continue
		}
		if len(a) < 2 || a[0] != '-' {
			out.operands = append(out.operands, a)
			continue
		}
		// A cluster such as -rt DIR: the first option that takes a value
		// ends it, with the rest of the word or the next argument.
		for j := 1; j < len(a); j++ {
			c := a[j]
			if strings.IndexByte(spec.attached, c) >= 0 {
				break
			}
			isTarget := strings.IndexByte(spec.target, c) >= 0
			isScript := strings.IndexByte(spec.script, c) >= 0
			if !isTarget && !isScript && strings.IndexByte(spec.values, c) < 0 {
				continue
			}
			val := a[j+1:]
			if val == "" {
				i++
				if i < len(args) {
					val = args[i]
				}
			}
			if isTarget {
				out.target = append(out.target, val)
			}
			out.script = out.script || isScript
			break
		}
	}
	return out
}
