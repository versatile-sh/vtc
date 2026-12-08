package ci

import (
	"fmt"
	"go/ast"
	"go/doc"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"unicode"
	"unicode/utf8"
)

// TestFiles is one package as go list -json reports it: its import path, directory and test files.
type TestFiles struct {
	ImportPath   string
	Dir          string
	TestGoFiles  []string
	XTestGoFiles []string
}

// Declared is what a package's test files declare: the top-level tests go test runs, whether it has a TestMain,
// and the total size of its test files in bytes.
type Declared struct {
	Tests    []string
	TestMain bool
	Bytes    int64
}

// Scan parses the test files of every package in parallel, without building anything.
func Scan(pkgs []TestFiles) (map[string]Declared, error) {
	out := make(map[string]Declared, len(pkgs))
	var mu sync.Mutex
	var first error
	work := make(chan TestFiles)
	var wg sync.WaitGroup
	for range max(1, min(runtime.GOMAXPROCS(0), len(pkgs))) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for p := range work {
				d, err := scanPackage(p)
				mu.Lock()
				if err != nil && first == nil {
					first = err
				}
				out[p.ImportPath] = d
				mu.Unlock()
			}
		}()
	}
	for _, p := range pkgs {
		work <- p
	}
	close(work)
	wg.Wait()
	if first != nil {
		return nil, first
	}
	return out, nil
}

func scanPackage(p TestFiles) (Declared, error) {
	var d Declared
	var tests, fuzz, examples []string
	fset := token.NewFileSet()
	for _, name := range append(slices.Clone(p.TestGoFiles), p.XTestGoFiles...) {
		path := filepath.Join(p.Dir, name)
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return Declared{}, fmt.Errorf("parse %s: %w", path, err)
		}
		if tf := fset.File(f.Pos()); tf != nil {
			d.Bytes += int64(tf.Size())
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil {
				continue
			}
			switch n := fn.Name.Name; {
			case n == "TestMain" && takesM(fn):
				d.TestMain = true
			case testName(n, "Test"):
				tests = append(tests, n)
			case testName(n, "Fuzz"):
				fuzz = append(fuzz, n)
			}
		}
		for _, e := range doc.Examples(f) {
			if e.Output != "" || e.EmptyOutput {
				examples = append(examples, "Example"+e.Name)
			}
		}
	}
	all := append(append(tests, fuzz...), examples...)
	slices.Sort(all)
	d.Tests = slices.Compact(all)
	return d, nil
}

func takesM(fn *ast.FuncDecl) bool {
	params := fn.Type.Params
	if params == nil || len(params.List) != 1 || len(params.List[0].Names) > 1 {
		return false
	}
	star, ok := params.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	switch x := star.X.(type) {
	case *ast.SelectorExpr:
		return x.Sel.Name == "M"
	case *ast.Ident:
		return x.Name == "M"
	}
	return false
}

func testName(name, prefix string) bool {
	if len(name) < len(prefix) || name[:len(prefix)] != prefix {
		return false
	}
	if len(name) == len(prefix) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(name[len(prefix):])
	return !unicode.IsLower(r)
}
