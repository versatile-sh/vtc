package app

import (
	"bytes"
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"

	"github.com/versatile-sh/vtc/internal/insight"
	gotestlist "github.com/versatile-sh/vtc/internal/split/gotest"
	"github.com/versatile-sh/vtc/schema"
)

const (
	defaultRerun = 3
	topNodes     = "-nodecount=40"
)

func collectProfiles(ctx context.Context, env Env, cur schema.Report, r *insight.Report, out string, rerun int) {
	if rerun <= 0 || len(r.Packages) == 0 {
		return
	}
	dirs := map[string]string{}
	for _, s := range cur.Steps {
		dirs[s.ID] = filepath.Join(env.Dir, s.Dir)
	}
	var profiles []insight.PackageProfile
	var found []insight.Finding
	goroot := ""
	for _, p := range r.Packages[:min(rerun, len(r.Packages))] {
		dir := dirs[p.Step]
		if dir == "" {
			dir = env.Dir
		}
		if goroot == "" {
			if b, err := env.Registry.Commands.Run(ctx, dir, "go", "env", "GOROOT"); err == nil {
				goroot = strings.TrimSpace(string(b))
			}
		}
		prof, c := rerunPackage(ctx, env, dir, out, p.Name)
		c.GOROOT = goroot
		profiles = append(profiles, prof)
		found = append(found, insight.Detect(c)...)
	}
	r.AddProfiles(profiles, found)
}

func rerunPackage(ctx context.Context, env Env, dir, out, pkg string) (insight.PackageProfile, insight.Collected) {
	base := strings.NewReplacer("/", "_", "\\", "_", ":", "_", ".", "_").Replace(pkg)
	cpu, mem, bin, top := base+".cpu.pprof", base+".mem.pprof", filepath.Join(out, base+".test"), base+".top.txt"
	prof := insight.PackageProfile{Package: pkg}
	c := insight.Collected{Package: pkg, Tests: map[string]int64{}}
	start := env.Now()
	stream, runErr := env.Registry.Commands.Run(ctx, dir, "go", "test", "-count=1", "-json",
		"-cpuprofile", filepath.Join(out, cpu), "-memprofile", filepath.Join(out, mem), "-o", bin, pkg)
	prof.WallMS = env.Now().Sub(start).Milliseconds()
	c.WallMS = prof.WallMS
	defer os.Remove(bin)
	if runErr != nil {
		prof.Error = "the rerun failed; its profiles may be partial"
	}
	if times, err := gotestlist.ReadTimes(bytes.NewReader(stream)); err == nil {
		for name, d := range times.Tests[pkg] {
			c.Tests[name] = d.Milliseconds()
		}
		if d, ok := times.Packages[pkg]; ok && d > 0 {
			c.WallMS = d.Milliseconds()
		}
	}
	if data, err := os.ReadFile(filepath.Clean(filepath.Join(out, cpu))); err == nil {
		prof.CPU = cpu
		if p, err := insight.ParseProfile(data); err == nil {
			c.CPU = p
			if total, _, ok := p.Total("cpu"); ok {
				prof.CPUMS = total / 1e6
			}
		}
		if text, err := env.Registry.Commands.Run(ctx, dir, "go", "tool", "pprof", "-top", topNodes, bin, filepath.Join(out, cpu)); err == nil {
			if os.WriteFile(filepath.Join(out, top), text, 0o600) == nil {
				prof.Top = top
			}
		}
	}
	if data, err := os.ReadFile(filepath.Clean(filepath.Join(out, mem))); err == nil {
		prof.Mem = mem
		if p, err := insight.ParseProfile(data); err == nil {
			c.Mem = p
		}
	}
	if b, err := env.Registry.Commands.Run(ctx, dir, "go", "list", "-f", "{{.Dir}}", pkg); err == nil {
		c.Source = scanTests(env.Dir, strings.TrimSpace(string(b)))
	}
	return prof, c
}

func scanTests(root, dir string) insight.Source {
	var src insight.Source
	files, _ := filepath.Glob(filepath.Join(dir, "*_test.go"))
	fset := token.NewFileSet()
	for _, path := range files {
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		shown := path
		if rel, err := filepath.Rel(root, path); err == nil && !strings.HasPrefix(rel, "..") {
			shown = filepath.ToSlash(rel)
		}
		site := func(pos token.Pos) insight.Site {
			return insight.Site{File: shown, Line: int64(fset.Position(pos).Line)}
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			short := false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				switch selector(call.Fun) {
				case "testing.Short":
					short = true
				case "time.Sleep":
					src.Sleeps = append(src.Sleeps, site(call.Pos()))
				}
				return true
			})
			if fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "Test") && fn.Name.Name != "TestMain" {
				src.Tests = append(src.Tests, insight.SourceTest{Name: fn.Name.Name, Site: site(fn.Pos()), Short: short})
			}
		}
	}
	return src
}

func selector(e ast.Expr) string {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return ""
	}
	return id.Name + "." + sel.Sel.Name
}
