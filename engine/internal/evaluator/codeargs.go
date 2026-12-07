package evaluator

import (
	"regexp"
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
//	                              cmd, script, shell, code, exec). Each is
//	                              normalized: SQL comments removed and
//	                              whitespace collapsed to one space.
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

func isCodeKey(key string) bool {
	k := strings.ToLower(key)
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

// codeArgs returns the normalized code_args strings and code_args_size.
func codeArgs(codeTool bool, args map[string]interface{}) ([]string, int64) {
	out := []string{}
	var size int64
	var walk func(v interface{}, underCodeKey bool)
	walk = func(v interface{}, underCodeKey bool) {
		switch t := v.(type) {
		case string:
			if codeTool || underCodeKey {
				n := normalizeCode(t)
				if n != "" {
					out = append(out, n)
					size += int64(len(n))
				}
			}
		case map[string]interface{}:
			for k, vv := range t {
				walk(vv, underCodeKey || isCodeKey(k))
			}
		case []interface{}:
			for _, vv := range t {
				walk(vv, underCodeKey)
			}
		}
	}
	for k, v := range args {
		walk(v, isCodeKey(k))
	}
	return out, size
}
