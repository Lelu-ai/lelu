package evaluator

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Rule conditions that look for destructive SQL or shell in a call's
// arguments used to name the arguments they checked (args.query, args.cmd,
// ...). That missed the same statement under another key (q, sql_text,
// script), nested in a map or a list, or split by a SQL comment (#246). The
// engine now gathers those strings itself and hands them to conditions as:
//
//	code_tool       bool          the tool's name looks like it runs SQL or
//	                              shell (sql_query, run, exec_script, ...)
//	code_args       list(string)  every string argument, at any depth, that
//	                              may hold SQL or shell: all of them for a
//	                              code tool, otherwise those under a key that
//	                              names code (query, sql, statement, command,
//	                              cmd, script, shell, code, exec), and those
//	                              of the resource under such a key. A string
//	                              can appear in several forms (codeForms):
//	                              with SQL comments removed and whitespace
//	                              collapsed, and as sent, with its newlines.
//	                              A list is also joined into the one command
//	                              it runs (["rm", "-rf", "/"]).
//	code_args_size  int           total bytes of code_args, so a rule can send
//	                              input too large to check to review first

// codeToolTokens are name tokens (after NormalizeName) that mark a tool as
// one that runs SQL or shell.
var codeToolTokens = map[string]bool{
	"sql": true, "query": true, "queries": true, "exec": true, "execute": true,
	"run": true, "script": true, "shell": true, "sh": true, "bash": true,
	"cmd": true, "command": true, "commands": true, "statement": true,
	"db": true, "database": true, "psql": true, "mysql": true, "sqlite": true,
	"postgres": true, "eval": true, "terminal": true,
}

// codeKeyParts mark an argument key whose value may be SQL or shell. A key
// matches when it contains one of them, so sql_text and raw_query count.
var codeKeyParts = []string{"query", "sql", "statement", "stmt", "command", "cmd", "script", "shell", "code", "exec"}

// isCodeTool reports whether the action name looks like it runs SQL or shell.
func isCodeTool(action string) bool {
	for _, tok := range strings.Split(NormalizeName(action), "_") {
		if codeToolTokens[tok] {
			return true
		}
	}
	return false
}

// notCodeWords are ordinary words that contain a code key part: "description"
// contains "script", so prose in it was checked as if it were code. They are
// cut from the key first, so description_sql is still a code key.
var notCodeWords = strings.NewReplacer(
	"description", "", "subscription", "", "transcript", "", "prescription", "",
	"barcode", "", "qrcode", "", "postcode", "", "zipcode", "",
)

func isCodeKey(key string) bool {
	k := notCodeWords.Replace(strings.ToLower(key))
	for _, p := range codeKeyParts {
		if strings.Contains(k, p) {
			return true
		}
	}
	return false
}

var (
	// MySQL runs the body of /*!50000 ... */, so its opener is dropped and the
	// body kept, rather than the whole comment removed.
	reSQLExecComment = regexp.MustCompile(`/\*!\d*`)
	reSQLComment     = regexp.MustCompile(`(?s)/\*.*?\*/`)
	reSQLCommentEnd  = regexp.MustCompile(`\*/`)
	// A "--" comment is removed only when a newline ends it, so shell long
	// options on one line (rm --recursive --force) are kept.
	reSQLLineComment = regexp.MustCompile(`--[^\n]*\n`)
	reSpace          = regexp.MustCompile(`\s+`)
)

// normalizeCode removes SQL comments and collapses whitespace, so
// "DROP/**/TABLE" and "DROP\n\tTABLE" both read "DROP TABLE".
func normalizeCode(s string) string {
	s = reSQLExecComment.ReplaceAllString(s, " ")
	s = reSQLComment.ReplaceAllString(s, " ")
	s = reSQLCommentEnd.ReplaceAllString(s, " ")
	s = reSQLLineComment.ReplaceAllString(s, " ")
	s = reSpace.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

// stripQuotedAware removes SQL comments that are outside quotes, as a database
// does, and collapses whitespace. backslash says whether \' inside a string is
// an escaped quote (MySQL) or a backslash that ends it (standard SQL).
func stripQuotedAware(s string, backslash bool) string {
	var b strings.Builder
	b.Grow(len(s))
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		rest := s[i:]
		if quote != 0 {
			b.WriteByte(c)
			if c == '\\' && backslash && i+1 < len(s) {
				i++
				b.WriteByte(s[i])
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch {
		case c == '\'' || c == '"' || c == '`':
			quote = c
			b.WriteByte(c)
		case strings.HasPrefix(rest, "/*!"):
			// MySQL runs the body: drop only the opener.
			i += len(reSQLExecComment.FindString(rest)) - 1
			b.WriteByte(' ')
		case strings.HasPrefix(rest, "/*"):
			if end := strings.Index(rest[2:], "*/"); end >= 0 {
				i += end + 3
				b.WriteByte(' ')
			} else {
				b.WriteByte(c)
			}
		case strings.HasPrefix(rest, "*/"):
			i++
			b.WriteByte(' ')
		case strings.HasPrefix(rest, "--"):
			if end := strings.IndexByte(rest, '\n'); end >= 0 {
				i += end
				b.WriteByte(' ')
			} else {
				b.WriteByte(c)
			}
		default:
			b.WriteByte(c)
		}
	}
	return strings.TrimSpace(reSpace.ReplaceAllString(b.String(), " "))
}

var (
	reLineBreak = regexp.MustCompile(`\s*\n\s*`)
	reBlank     = regexp.MustCompile(`[^\S\n]+`)
)

// codeForms returns the forms of s that conditions check, without repeats.
// The engine cannot tell SQL from shell, or one SQL dialect from another, and
// no single form is safe for all of them: in shell, "/*" is a glob, "--"
// starts an option and a newline ends the command, and in SQL a comment marker
// inside a string is only text. Removing "comments" alone therefore hid
// commands that ran. Every form is checked, so a rule matches what any reader
// of the text would run.
func codeForms(s string) []string {
	asSent := strings.TrimSpace(reBlank.ReplaceAllString(reLineBreak.ReplaceAllString(s, "\n"), " "))
	forms := make([]string, 0, 4)
	for _, f := range []string{normalizeCode(s), asSent, stripQuotedAware(s, false), stripQuotedAware(s, true)} {
		if f != "" && !slices.Contains(forms, f) {
			forms = append(forms, f)
		}
	}
	return forms
}

// programKeys and programArgKeys name a command split over two arguments:
// {"program": "rm", "args": ["-rf", "/"]}.
var (
	programKeys    = map[string]bool{"command": true, "cmd": true, "program": true, "bin": true, "binary": true, "executable": true, "exe": true}
	programArgKeys = map[string]bool{"args": true, "argv": true, "arguments": true}
)

// joinWords joins a list of scalars into one command line. ok is false when v
// is not such a list.
func joinWords(v interface{}) (string, bool) {
	list, ok := v.([]interface{})
	if !ok || len(list) == 0 {
		return "", false
	}
	words := make([]string, 0, len(list))
	for _, e := range list {
		switch e.(type) {
		case map[string]interface{}, []interface{}, nil:
			return "", false
		}
		words = append(words, fmt.Sprint(e))
	}
	return strings.Join(words, " "), true
}

// codeArgs returns the code_args strings and code_args_size.
func codeArgs(codeTool bool, args map[string]interface{}, resource map[string]string) ([]string, int64) {
	out := []string{}
	var size int64
	add := func(s string) {
		for _, f := range codeForms(s) {
			out = append(out, f)
			size += int64(len(f))
		}
	}
	var walk func(v interface{}, underCodeKey bool)
	walkMap := func(m map[string]interface{}, underCodeKey bool) {
		var programs, programArgs []string
		for k, v := range m {
			isCode := underCodeKey || isCodeKey(k)
			walk(v, isCode)
			key := strings.ToLower(k)
			if s, ok := v.(string); ok && programKeys[key] && (codeTool || isCode) {
				programs = append(programs, s)
			}
			if programArgKeys[key] {
				if s, ok := v.(string); ok {
					programArgs = append(programArgs, s)
				} else if s, ok := joinWords(v); ok {
					programArgs = append(programArgs, s)
					// argv holds the whole command; args may be SQL parameters.
					if codeTool && key == "argv" {
						add(s)
					}
				}
			}
		}
		for _, p := range programs {
			for _, a := range programArgs {
				add(p + " " + a)
			}
		}
	}
	walk = func(v interface{}, underCodeKey bool) {
		switch t := v.(type) {
		case string:
			if codeTool || underCodeKey {
				add(t)
			}
		case map[string]interface{}:
			walkMap(t, underCodeKey)
		case []interface{}:
			for _, vv := range t {
				walk(vv, underCodeKey)
			}
			if len(t) > 1 && underCodeKey {
				if s, ok := joinWords(t); ok {
					add(s)
				}
			}
		}
	}
	walkMap(args, false)
	for k, v := range resource {
		if isCodeKey(k) {
			add(v)
		}
	}
	return out, size
}
