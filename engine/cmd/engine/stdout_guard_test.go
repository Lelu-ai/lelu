package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// The engine writes its signed audit events to standard output, one JSON
// object per line, and docs/AUDIT_RECEIPTS.md tells operators that stdout
// holds nothing else. A stray fmt.Print in engine code puts a non-audit line
// into that stream (issue #245). Diagnostics belong on the logger, which
// writes to stderr.
//
// This test fails if code compiled into the engine calls fmt.Print, fmt.Printf
// or fmt.Println. The exceptions are listed below with the reason for each.
func TestEngineCodeDoesNotPrintToStdout(t *testing.T) {
	// Paths are relative to engine/.
	allowed := map[string]string{
		// Prints the version and exits before the audit writer exists.
		"cmd/engine/main.go": "lelu-engine %s\\n",
		// Sample code that nothing in the engine calls.
		"internal/observability/example_integration.go": "",
	}
	skipDirs := map[string]bool{
		// A separate demo program (package main), not part of the engine binary.
		"internal/observability/test": true,
	}

	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	for _, dir := range []string{"cmd/engine", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel := filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator)))
			if d.IsDir() {
				if skipDirs[rel] {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
				return nil
			}
			only, listed := allowed[rel]
			if listed && only == "" {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				pkg, ok := sel.X.(*ast.Ident)
				if !ok || pkg.Name != "fmt" {
					return true
				}
				switch sel.Sel.Name {
				case "Print", "Printf", "Println":
				default:
					return true
				}
				if listed && len(call.Args) > 0 {
					if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Value == `"`+only+`"` {
						return true
					}
				}
				t.Errorf("%s: fmt.%s writes to stdout, which carries the audit log; use the log package instead",
					fset.Position(call.Pos()), sel.Sel.Name)
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("walking %s: %v", dir, err)
		}
	}
}
