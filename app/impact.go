package app

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/versatile-sh/shinsoku/golist"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
	"github.com/versatile-sh/shinsoku/split/gotest/impact"
)

func impactPath(dir, gate, step string) string {
	return filepath.Join(dir, stateDir, "impact", url.PathEscape(gate)+"-"+url.PathEscape(step)+".json")
}

func (env Env) goRunner(step port.Step) golist.Runner {
	r := env.Registry.Commands
	if e, ok := r.(envRunner); ok && len(step.Env) > 0 {
		r = e.WithEnv(step.Env)
	}
	return r
}

func impactOf(ctx context.Context, env Env, step port.Step, rec schema.Pass, changed, affected []string) (string, map[string][]string) {
	m, ok, err := impact.Load(impactPath(env.Dir, rec.Gate, rec.Step))
	switch {
	case err != nil:
		return "the impact map cannot be read, so its tests run whole", nil
	case !ok:
		return "", nil
	}
	version, err := goVersion(ctx, env, step)
	if err != nil || !m.Valid(version, rec.Key) || !maps.Equal(m.Files, rec.Files) {
		return "impact map is not the one learned for this pass, so its tests run whole", nil
	}
	return picksNote(ctx, env, step, m.Select(env.Dir, changed, affected))
}

func goVersion(ctx context.Context, env Env, step port.Step) (string, error) {
	vals, err := golist.Env(ctx, env.goRunner(step), filepath.Join(env.Dir, step.Dir), "GOVERSION")
	if err != nil {
		return "", err
	}
	if len(vals) != 1 || vals[0] == "" {
		return "", fmt.Errorf("empty go version")
	}
	return vals[0], nil
}

func picksNote(ctx context.Context, env Env, step port.Step, picks map[string]impact.Pick) (string, map[string][]string) {
	tests := map[string][]string{}
	for pkg, p := range picks {
		if p.All {
			continue
		}
		tests[pkg] = append([]string{}, p.Tests...)
	}
	if len(tests) == 0 {
		return "", nil
	}
	counts := testCounts(ctx, env, step, slices.Sorted(maps.Keys(tests)))
	var parts []string
	for _, pkg := range slices.Sorted(maps.Keys(tests)) {
		n := len(tests[pkg])
		if m, ok := counts[pkg]; ok {
			parts = append(parts, fmt.Sprintf("%d of %d tests in %s", n, m, pkg))
			continue
		}
		parts = append(parts, fmt.Sprintf("%d tests in %s", n, pkg))
	}
	return strings.Join(parts, "; "), tests
}

func testCounts(ctx context.Context, env Env, step port.Step, pkgs []string) map[string]int {
	listed, err := golist.List(ctx, env.goRunner(step), filepath.Join(env.Dir, step.Dir), pkgs...)
	if err != nil {
		return nil
	}
	out := map[string]int{}
	for _, p := range listed {
		if p.ForTest != "" || p.ImportPath == "" {
			continue
		}
		n, err := countTests(p.Dir, append(append([]string{}, p.TestGoFiles...), p.XTestGoFiles...))
		if err != nil {
			continue
		}
		out[p.ImportPath] = n
	}
	return out
}

func countTests(dir string, files []string) (int, error) {
	n := 0
	for _, name := range files {
		src, err := os.ReadFile(filepath.Clean(filepath.Join(dir, name)))
		if err != nil {
			return 0, err
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
		if err != nil {
			return 0, err
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if ok && listedTest(fn) {
				n++
			}
		}
	}
	return n, nil
}

func listedTest(fn *ast.FuncDecl) bool {
	if fn == nil || fn.Name == nil || fn.Recv != nil || fn.Name.Name == "TestMain" {
		return false
	}
	return testWord(fn.Name.Name, "Test") || testWord(fn.Name.Name, "Fuzz") || testWord(fn.Name.Name, "Example")
}

func testWord(name, prefix string) bool {
	if !strings.HasPrefix(name, prefix) {
		return false
	}
	if len(name) == len(prefix) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(name[len(prefix):])
	return !unicode.IsLower(r)
}
