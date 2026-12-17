package ci

import (
	"fmt"
	"go/ast"
	"go/doc"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"
)

// TestFiles is one package as go list -json reports it: its import path, directory, test files and the patterns it matched.
type TestFiles struct {
	ImportPath   string
	Dir          string
	TestGoFiles  []string
	XTestGoFiles []string
	Match        []string
}

// Declared is what a package's test files declare: the top-level tests go test runs, whether it has a TestMain,
// and the total size of its test files in bytes.
type Declared struct {
	Tests    []string
	TestMain bool
	Bytes    int64
}

type fileScan struct {
	tests, fuzz, examples []string
	testMain              bool
	bytes                 int64
	err                   error
}

type fileJob struct {
	pkg  int
	slot int
	path string
}

// Scan parses the test files of every package in parallel, one file per worker task, without building anything.
func Scan(pkgs []TestFiles) (map[string]Declared, error) {
	results := make([][]fileScan, len(pkgs))
	var jobs []fileJob
	for i, p := range pkgs {
		names := slices.Concat(p.TestGoFiles, p.XTestGoFiles)
		results[i] = make([]fileScan, len(names))
		for j, name := range names {
			jobs = append(jobs, fileJob{pkg: i, slot: j, path: filepath.Join(p.Dir, name)})
		}
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for range max(1, min(runtime.GOMAXPROCS(0), len(jobs))) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= len(jobs) {
					return
				}
				j := jobs[i]
				results[j.pkg][j.slot] = scanFile(j.path)
			}
		}()
	}
	wg.Wait()
	out := make(map[string]Declared, len(pkgs))
	for i, p := range pkgs {
		var d Declared
		var all []string
		var examples []string
		for _, r := range results[i] {
			if r.err != nil {
				return nil, r.err
			}
			d.TestMain = d.TestMain || r.testMain
			d.Bytes += r.bytes
			all = append(append(all, r.tests...), r.fuzz...)
			examples = append(examples, r.examples...)
		}
		all = append(all, examples...)
		slices.Sort(all)
		d.Tests = slices.Compact(all)
		out[p.ImportPath] = d
	}
	return out, nil
}

func scanFile(path string) fileScan {
	var r fileScan
	src, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		r.err = fmt.Errorf("parse %s: %w", path, err)
		return r
	}
	mode := parser.SkipObjectResolution
	if mentionsOutput(src) {
		mode |= parser.ParseComments
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, mode)
	if err != nil {
		r.err = fmt.Errorf("parse %s: %w", path, err)
		return r
	}
	r.bytes = int64(len(src))
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil {
			continue
		}
		switch n := fn.Name.Name; {
		case n == "TestMain" && takesM(fn):
			r.testMain = true
		case testName(n, "Test"):
			r.tests = append(r.tests, n)
		case testName(n, "Fuzz"):
			r.fuzz = append(r.fuzz, n)
		}
	}
	for _, e := range doc.Examples(f) {
		if e.Output != "" || e.EmptyOutput {
			r.examples = append(r.examples, "Example"+e.Name)
		}
	}
	return r
}

func mentionsOutput(src []byte) bool {
	const word = "output:"
	for i := 0; i+len(word) <= len(src); i++ {
		if src[i]|0x20 != 'o' {
			continue
		}
		j := 1
		for j < len(word) && src[i+j]|0x20 == word[j] {
			j++
		}
		if j == len(word) {
			return true
		}
	}
	return false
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
