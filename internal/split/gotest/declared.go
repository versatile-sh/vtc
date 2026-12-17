package gotest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/doc"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// TestFilesJSON and PackageTestFilesJSON are the -json flags of the go list calls that name the test files of packages to cut: of
// several at once, and of one.
const (
	TestFilesJSON        = "-json=ImportPath,Dir,TestGoFiles,XTestGoFiles,Match"
	PackageTestFilesJSON = "-json=Dir,TestGoFiles,XTestGoFiles"
)

type testFiles struct {
	ImportPath   string
	Dir          string
	TestGoFiles  []string
	XTestGoFiles []string
}

func (g *Go) testFilesOf(ctx context.Context, dir string, pkgs []string) map[string]testFiles {
	if len(pkgs) < 2 {
		return nil
	}
	out, err := g.run.Run(ctx, dir, "go", append([]string{"list", TestFilesJSON}, pkgs...)...)
	if err != nil {
		return nil
	}
	return readTestFiles(out)
}

func readTestFiles(out []byte) map[string]testFiles {
	known := map[string]testFiles{}
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var f testFiles
		err := dec.Decode(&f)
		if errors.Is(err, io.EOF) {
			return known
		}
		if err != nil {
			return nil
		}
		known[f.ImportPath] = f
	}
}

// DeclaredTests returns what ListTests does for each of pkgs, without a package of which a test file changed after since.
func (g *Go) DeclaredTests(ctx context.Context, dir string, pkgs []string, since time.Time) (map[string][]string, error) {
	out, err := g.run.Run(ctx, dir, "go", append([]string{"list", TestFilesJSON}, pkgs...)...)
	if err != nil {
		return nil, fmt.Errorf("go list the test files: %w", err)
	}
	known := readTestFiles(out)
	tests := make(map[string][]string, len(pkgs))
	for _, p := range pkgs {
		f, ok := known[p]
		if !ok {
			return nil, fmt.Errorf("go list names no test files of %s", p)
		}
		if f.changedAfter(since) {
			continue
		}
		if tests[p], err = g.declared(ctx, dir, p, known); err != nil {
			return nil, err
		}
	}
	return tests, nil
}

func (f testFiles) changedAfter(since time.Time) bool {
	for _, name := range slices.Concat(f.TestGoFiles, f.XTestGoFiles) {
		if info, err := os.Stat(filepath.Join(f.Dir, name)); err != nil || info.ModTime().After(since) {
			return true
		}
	}
	return false
}

func (g *Go) declared(ctx context.Context, dir, pkg string, known map[string]testFiles) ([]string, error) {
	files, ok := known[pkg]
	if !ok {
		out, err := g.run.Run(ctx, dir, "go", "list", PackageTestFilesJSON, pkg)
		if err != nil {
			return nil, fmt.Errorf("go list the test files of %s: %w", pkg, err)
		}
		if err := json.Unmarshal(out, &files); err != nil {
			return nil, fmt.Errorf("go list the test files of %s: %w", pkg, err)
		}
	}
	replace, err := g.replaced(dir)
	if err != nil {
		return nil, err
	}
	var tests, fuzz, examples []string
	fset := token.NewFileSet()
	for _, name := range append(files.TestGoFiles, files.XTestGoFiles...) {
		path := filepath.Join(files.Dir, name)
		var src any
		if to, ok := replace[canonical(path)]; ok {
			if to == "" {
				continue
			}
			data, err := os.ReadFile(filepath.Clean(to))
			if err != nil {
				return nil, fmt.Errorf("read the overlay of %s: %w", name, err)
			}
			src = data
		}
		f, err := parser.ParseFile(fset, path, src, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", name, err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || mainFunc(fn) {
				continue
			}
			switch n := fn.Name.Name; {
			case isTest(n, "Test"):
				tests = append(tests, n)
			case isTest(n, "Fuzz"):
				fuzz = append(fuzz, n)
			}
		}
		for _, e := range doc.Examples(f) {
			if e.Output != "" || e.EmptyOutput {
				examples = append(examples, "Example"+e.Name)
			}
		}
	}
	return dedupe(tests, fuzz, examples), nil
}

type overlayFile struct {
	Replace map[string]string
}

func (g *Go) replaced(dir string) (map[string]string, error) {
	if g.overlay == "" {
		return nil, nil
	}
	data, err := os.ReadFile(within(dir, g.overlay))
	if err != nil {
		return nil, fmt.Errorf("read the -overlay file: %w", err)
	}
	var ov overlayFile
	if err := json.Unmarshal(data, &ov); err != nil {
		return nil, fmt.Errorf("parse the -overlay file %s: %w", g.overlay, err)
	}
	out := make(map[string]string, len(ov.Replace))
	for from, to := range ov.Replace {
		if to != "" {
			to = within(dir, to)
		}
		out[canonical(within(dir, from))] = to
	}
	return out, nil
}

func canonical(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	if real, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
		return filepath.Join(real, filepath.Base(path))
	}
	return path
}

func within(dir, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(dir, path)
}

func dedupe(lists ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, list := range lists {
		for _, n := range list {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out
}

func isTest(name, prefix string) bool {
	if !strings.HasPrefix(name, prefix) {
		return false
	}
	if len(name) == len(prefix) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(name[len(prefix):])
	return !unicode.IsLower(r)
}

func mainFunc(fn *ast.FuncDecl) bool {
	if fn.Name.Name != "TestMain" || fn.Type.Params == nil || len(fn.Type.Params.List) != 1 {
		return false
	}
	star, ok := fn.Type.Params.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "M"
}
