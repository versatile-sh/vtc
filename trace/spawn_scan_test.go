package trace_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

var runMethods = map[string]bool{"Run": true, "Output": true, "CombinedOutput": true, "Start": true}

var startFuncs = map[string]bool{"os.StartProcess": true, "syscall.ForkExec": true, "syscall.StartProcess": true}

func TestEveryChildProcessIsStartedThroughTheTrace(t *testing.T) {
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var found []string
	scanned := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "testdata", ".git", "node_modules", "trace":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		scanned++
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || begins(fn.Body) {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if pkg, ok := sel.X.(*ast.Ident); ok && startFuncs[pkg.Name+"."+sel.Sel.Name] {
					found = append(found, fset.Position(call.Pos()).String())
				}
				if len(call.Args) == 0 && runMethods[sel.Sel.Name] {
					found = append(found, fset.Position(call.Pos()).String())
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if scanned < 50 {
		t.Fatalf("scanned %d files under %s: the walk did not reach the module", scanned, root)
	}
	if len(found) > 0 {
		t.Fatalf("child processes started outside the trace (use trace.Run, trace.Output, trace.CombinedOutput, or trace.Begin then Done in the same function):\n%s", strings.Join(found, "\n"))
	}
}

func begins(body *ast.BlockStmt) bool {
	seen := false
	ast.Inspect(body, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Begin" {
			if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "trace" {
				seen = true
			}
		}
		return !seen
	})
	return seen
}
