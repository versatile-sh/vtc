package gotest

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/build"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

type goTool struct {
	env []string
}

func (g goTool) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), g.env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, stderr.String())
	}
	return out, nil
}

type indexedView struct {
	Name, Dir string
	Files     []string
}

type graphView struct {
	Indexed map[string]indexedView
	Roots   map[string][]string
}

func graphOf(t *testing.T, root string, pkgs []listedPackage) graphView {
	t.Helper()
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	v := graphView{Indexed: map[string]indexedView{}, Roots: map[string][]string{}}
	for _, p := range pkgs {
		if p.Standard || p.Dir == "" || p.ForTest != "" || strings.Contains(p.ImportPath, " ") || (p.Name == "main" && strings.HasSuffix(p.ImportPath, ".test")) {
			continue
		}
		dir, ok := relative(realRoot, p.Dir)
		if !ok {
			continue
		}
		files := slices.Concat(p.GoFiles, p.CgoFiles, p.CFiles, p.CXXFiles, p.MFiles, p.HFiles, p.FFiles, p.SFiles, p.SwigFiles,
			p.SwigCXXFiles, p.SysoFiles, p.EmbedFiles, p.TestEmbedFiles, p.XTestEmbedFiles)
		files = append(files, prefixed("test:", p.TestGoFiles)...)
		files = append(files, prefixed("xtest:", p.XTestGoFiles)...)
		slices.Sort(files)
		v.Indexed[p.ImportPath] = indexedView{Name: p.Name, Dir: dir, Files: files}
	}
	reach := map[string]map[string]bool{}
	for _, p := range pkgs {
		if p.Standard || p.DepOnly {
			continue
		}
		r := rootOf(p)
		if reach[r] == nil {
			reach[r] = map[string]bool{}
		}
		for _, d := range append([]string{p.ImportPath}, p.Deps...) {
			if _, ok := v.Indexed[bare(d)]; ok {
				reach[r][bare(d)] = true
			}
		}
	}
	for r, set := range reach {
		v.Roots[r] = slices.Sorted(func(yield func(string) bool) {
			for d := range set {
				if !yield(d) {
					return
				}
			}
		})
	}
	return v
}

func prefixed(prefix string, names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = prefix + n
	}
	return out
}

func goList(t *testing.T, r Runner, dir string, patterns []string) []listedPackage {
	t.Helper()
	out, err := r.Run(t.Context(), dir, "go", append([]string{"list", "-deps", "-test", AffectedJSON}, orAll(patterns)...)...)
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	pkgs, err := decodeList(out)
	if err != nil {
		t.Fatal(err)
	}
	return pkgs
}

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

var oracleModule = map[string]string{
	"go.mod":                           "module example.com/m\n\ngo 1.22\n",
	"m.go":                             "package m\n\nimport \"example.com/m/a\"\n\nvar X = a.A\n",
	"a/a.go":                           "// Package a is a leaf.\npackage a\n\nimport \"strings\"\n\nvar A = strings.ToUpper(\"a\")\n",
	"a/a_test.go":                      "package a\n\nimport (\n\t\"testing\"\n\n\t\"example.com/m/internal/testutil\"\n)\n\nfunc TestA(t *testing.T) { testutil.Check(t) }\n",
	"a/a_windows.go":                   "package a\n\nimport \"example.com/m/win\"\n\nvar W = win.W\n",
	"a/a_linux_amd64.go":               "package a\n\nimport \"example.com/m/lin\"\n\nvar L = lin.L\n",
	"a/a_darwin_test.go":               "package a\n\nimport \"example.com/m/mac\"\n\nvar M = mac.M\n",
	"a/notunix.go":                     "//go:build !unix\n\npackage a\n\nimport \"example.com/m/win\"\n\nvar N = win.W\n",
	"a/new.go":                         "//go:build go1.99\n\npackage a\n\nimport \"example.com/m/never\"\n\nvar F = never.N\n",
	"a/old.go":                         "//go:build go1.1 && !go1.2000\n\npackage a\n\nvar O = 1\n",
	"a/cgo.go":                         "//go:build cgo\n\npackage a\n\nimport \"example.com/m/withcgo\"\n\nvar C = withcgo.C\n",
	"a/plus.go":                        "// +build ignore\n\npackage a\n\nimport \"example.com/m/never\"\n\nvar P = never.N\n",
	"a/gen.go":                         "//go:build ignore\n\npackage main\n\nfunc main() {}\n",
	"a/doc.go":                         "package documentation\n",
	"a/data.txt":                       "data\n",
	"win/win.go":                       "package win\n\nvar W = 1\n",
	"lin/lin.go":                       "package lin\n\nvar L = 1\n",
	"mac/mac.go":                       "package mac\n\nvar M = 1\n",
	"never/never.go":                   "package never\n\nvar N = 1\n",
	"withcgo/c.go":                     "package withcgo\n\nvar C = 1\n",
	"b/b.go":                           "package b\n\nimport \"example.com/m/a\"\n\nvar B = a.A\n",
	"b/b_test.go":                      "package b_test\n\nimport (\n\t\"testing\"\n\n\t\"example.com/m/b\"\n\t\"example.com/m/c\"\n)\n\nfunc TestB(t *testing.T) { _ = b.B + c.C }\n",
	"b/testdata/x.go":                  "package x\n",
	"b/testdata/deep/y.txt":            "y\n",
	"c/c.go":                           "package c\n\nvar C = \"c\"\n",
	"internal/testutil/testutil.go":    "package testutil\n\nimport \"testing\"\n\nfunc Check(t *testing.T) { t.Helper() }\n",
	"onlytests/x_test.go":              "package onlytests\n\nimport (\n\t\"testing\"\n\n\t\"example.com/m/c\"\n)\n\nfunc TestX(t *testing.T) { _ = c.C }\n",
	"cmd/tool/main.go":                 "package main\n\nimport \"example.com/m/b\"\n\nfunc main() { _ = b.B }\n",
	"cmd/tool/main_test.go":            "package main\n\nimport \"testing\"\n\nfunc TestMain_(t *testing.T) {}\n",
	"_skip/s.go":                       "package skip\n",
	".hidden/h.go":                     "package hidden\n",
	"sub/go.mod":                       "module example.com/m/sub\n\ngo 1.22\n",
	"sub/s.go":                         "package sub\n",
	"tagged/t.go":                      "//go:build special\n\npackage tagged\n\nimport \"example.com/m/c\"\n\nvar T = c.C\n",
	"tagged/a.go":                      "//go:build a\n\npackage tagged\n\nimport \"example.com/m/never\"\n\nvar A = never.N\n",
	"tagged/c.go":                      "//go:build c\n\npackage tagged\n\nimport \"example.com/m/win\"\n\nvar CC = win.W\n",
	"tagged/u.go":                      "package tagged\n",
	"onlywindows/w_windows.go":         "package onlywindows\n",
	"nogo/readme.md":                   "no go here\n",
	"deep/er/pkg/p.go":                 "package pkg\n\nimport _ \"example.com/m/c\"\n",
	"deep/er/pkg/p_test.go":            "package pkg\n",
	"a/a_test_helper_linux_test.go":    "package a\n",
	"a/zz_freebsd_arm64.go":            "package a\n\nimport \"example.com/m/never\"\n\nvar Z = never.N\n",
	"onlytests/notes/n.go":             "/* a block comment\n//go:build ignore\n*/\n\npackage notes\n",
	"plusonly/p.go":                    "// +build linux darwin\n\n// Package plusonly keeps the old form.\npackage plusonly\n",
	"plusonly/q.go":                    "// Package doc first.\n// +build windows\n\npackage plusonly\n\nimport \"example.com/m/win\"\n\nvar Q = win.W\n",
	"blank/b.go":                       "\n\n//go:build !linux\n\npackage blank\n",
	"blank/c.go":                       "package blank\n",
	"deep/er/pkg/internal/x/x.go":      "package x\n",
	"deep/er/pkg/internal/x/x_test.go": "package x_test\n\nimport (\n\t\"testing\"\n\n\t_ \"example.com/m/deep/er/pkg/internal/x\"\n)\n\nfunc TestX(t *testing.T) {}\n",
}

type oracleCase struct {
	name     string
	env      []string
	flags    []string
	patterns []string
	dir      string
}

func (c oracleCase) crossWithCgo() bool {
	env := map[string]string{}
	for _, kv := range c.env {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	return env["CGO_ENABLED"] == "1" && (env["GOOS"] != runtime.GOOS || env["GOARCH"] != runtime.GOARCH)
}

func oracleCases() []oracleCase {
	var cases []oracleCase
	for _, target := range [][2]string{{"linux", "amd64"}, {"windows", "amd64"}, {"darwin", "arm64"}, {"freebsd", "arm64"}, {"android", "arm64"}} {
		for _, cgo := range []string{"0", "1"} {
			cases = append(cases, oracleCase{
				name: target[0] + "/" + target[1] + "/cgo" + cgo,
				env:  []string{"GOOS=" + target[0], "GOARCH=" + target[1], "CGO_ENABLED=" + cgo, "GOFLAGS=", "GOWORK=off"},
			})
		}
	}
	cases = append(cases,
		oracleCase{name: "tags", env: []string{"GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0", "GOFLAGS=", "GOWORK=off"}, flags: []string{"-tags=special,other"}},
		oracleCase{name: "race", env: []string{"GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=1", "GOFLAGS=", "GOWORK=off"}, flags: []string{"-race"}},
		oracleCase{name: "goflags tags", env: []string{"GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0", "GOFLAGS=-tags=special", "GOWORK=off"}},
		oracleCase{name: "flags tags replace goflags tags", env: []string{"GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0", "GOFLAGS=-tags=special", "GOWORK=off"}, flags: []string{"-tags=other"}},
		oracleCase{name: "flags tags replace goflags other tags", env: []string{"GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0", "GOFLAGS=-tags=other", "GOWORK=off"}, flags: []string{"-tags=special"}},
		oracleCase{name: "a repeated tags flag", env: []string{"GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0", "GOFLAGS=", "GOWORK=off"}, flags: []string{"-tags=special", "-tags=other"}},
		oracleCase{name: "a repeated goflags tags", env: []string{"GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0", "GOFLAGS=-tags=other -tags=special", "GOWORK=off"}},
		oracleCase{name: "tags cgo with cgo off", env: []string{"GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0", "GOFLAGS=", "GOWORK=off"}, flags: []string{"-tags=cgo"}},
		oracleCase{name: "tags unix on windows", env: []string{"GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0", "GOFLAGS=", "GOWORK=off"}, flags: []string{"-tags=unix"}},
		oracleCase{name: "tags unix on linux", env: []string{"GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0", "GOFLAGS=", "GOWORK=off"}, flags: []string{"-tags=unix"}},
		oracleCase{name: "tags with a space and a comma", env: []string{"GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0", "GOFLAGS=", "GOWORK=off"}, flags: []string{"-tags=a b,c"}},
		oracleCase{name: "tags with a comma and a space", env: []string{"GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0", "GOFLAGS=", "GOWORK=off"}, flags: []string{"-tags=a, b"}},
		oracleCase{name: "tags quoted", env: []string{"GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0", "GOFLAGS=", "GOWORK=off"}, flags: []string{"-tags='a' \"c\""}},
		oracleCase{name: "a sub pattern", env: []string{"GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0", "GOFLAGS=", "GOWORK=off"}, patterns: []string{"./b/...", "./c"}},
		oracleCase{name: "from a sub folder", env: []string{"GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0", "GOFLAGS=", "GOWORK=off"}, dir: "deep", patterns: []string{"./..."}},
	)
	return cases
}

func TestNativeListAnswersAffectedAsGoListDoes(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go list")
	}
	root := t.TempDir()
	writeTree(t, root, oracleModule)
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(root, "c"), filepath.Join(root, "linked")); err != nil {
			t.Fatal(err)
		}
	}
	cases := oracleCases()
	if os.Getenv("CC") == "" && os.Getenv("CC_FOR_TARGET") == "" {
		cases = append(cases, oracleCase{name: "a cross target with cgo unset", env: []string{"GOOS=freebsd", "GOARCH=arm64", "CGO_ENABLED=", "GOFLAGS=", "GOWORK=off"}})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			compareOracle(t, root, c)
		})
	}
}

func compareOracle(t *testing.T, root string, c oracleCase) {
	t.Helper()
	tool := goTool{env: c.env}
	dir := filepath.Join(root, filepath.FromSlash(c.dir))
	g := &Go{run: WithBuildFlags(tool, c.flags)}
	native, why := g.nativeList(t.Context(), dir, c.patterns)
	if c.crossWithCgo() {
		if !strings.Contains(why, "cross target") {
			t.Fatalf("a cross target with cgo on fell back because %q, want the cross target", why)
		}
		return
	}
	if why != "" {
		t.Fatalf("native listing fell back: %s", why)
	}
	listed := goList(t, WithBuildFlags(tool, c.flags), dir, c.patterns)
	comparePackages(t, dir, c)
	want, got := graphOf(t, root, listed), graphOf(t, root, native)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("native graph differs from go list:\n%s", graphDiff(got, want))
	}
	for _, f := range changesOf(t, root) {
		for _, strict := range []bool{false, true} {
			a, b := affectedBy(root, native, []string{f}, strict), affectedBy(root, listed, []string{f}, strict)
			if !reflect.DeepEqual(a, b) {
				t.Fatalf("change %s strict %v: native %+v, go list %+v", f, strict, a, b)
			}
		}
	}
}

func comparePackages(t *testing.T, dir string, c oracleCase) {
	t.Helper()
	tool := goTool{env: c.env}
	got, _, why := NativePackages(t.Context(), tool, dir, c.flags, c.patterns)
	if why != "" {
		t.Fatalf("the plain listing fell back: %s", why)
	}
	g := &Go{run: WithBuildFlags(tool, c.flags)}
	want, err := g.ListPackages(t.Context(), dir, c.patterns)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("listed %q, go list %q", got, want)
	}
}

func TestNativePackagesAnswersAnEmbedOnlyWhenGoListWould(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go list")
	}
	const head = "package a\n\nimport \"embed\"\n\n"
	cases := map[string]struct {
		source string
		files  map[string]string
		native bool
	}{
		"a file":                  {head + "//go:embed x.txt\nvar X embed.FS\n", map[string]string{"x.txt": "1"}, true},
		"a glob":                  {head + "//go:embed d/*.txt x.txt\nvar X embed.FS\n", map[string]string{"x.txt": "1", "d/y.txt": "1"}, true},
		"a folder":                {head + "//go:embed d\nvar X embed.FS\n", map[string]string{"d/e/y.txt": "1"}, true},
		"a hidden folder":         {head + "//go:embed all:_d\nvar X embed.FS\n", map[string]string{"_d/.y": "1"}, true},
		"an import and no use":    {head + "var X embed.FS\n", nil, true},
		"no such file":            {head + "//go:embed x.txt\nvar X embed.FS\n", nil, false},
		"a folder of hidden ones": {head + "//go:embed d\nvar X embed.FS\n", map[string]string{"d/.y": "1"}, false},
		"another module":          {head + "//go:embed d/y.txt\nvar X embed.FS\n", map[string]string{"d/y.txt": "1", "d/go.mod": "module d\n"}, false},
		"a bad pattern":           {head + "//go:embed ../x\nvar X embed.FS\n", nil, false},
		"a quoted pattern":        {head + "//go:embed \"x.txt\"\nvar X embed.FS\n", map[string]string{"x.txt": "1"}, false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeTree(t, root, map[string]string{"go.mod": "module example.com/m\n\ngo 1.22\n", "a/a.go": c.source, "b/b.go": "package b\n", "a-b/c.go": "package c\n", "a/z/z.go": "package z\n"})
			for file, body := range c.files {
				writeTree(t, root, map[string]string{"a/" + file: body})
			}
			tool := goTool{env: []string{"GOFLAGS=", "GOWORK=off"}}
			got, _, why := NativePackages(t.Context(), tool, root, nil, nil)
			if (why == "") != c.native {
				t.Fatalf("answered %q, fell back because %q, want an answer: %v", got, why, c.native)
			}
			g := &Go{run: tool}
			want, err := g.ListPackages(t.Context(), root, nil)
			if c.native && (err != nil || !slices.Equal(got, want)) {
				t.Fatalf("listed %q, go list %q, %v", got, want, err)
			}
		})
	}
}

func writeProxy(t *testing.T, proxy string) {
	t.Helper()
	dir := filepath.Join(proxy, "example.org", "dep", "@v")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const mod = "module example.org/dep\n\ngo 1.22\n"
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string]string{"go.mod": mod, "dep.go": "package dep\n\nvar D = 1\n"} {
		w, err := zw.Create("example.org/dep@v1.0.0/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string][]byte{
		"v1.0.0.info": []byte(`{"Version":"v1.0.0","Time":"2020-01-01T00:00:00Z"}`),
		"v1.0.0.mod":  []byte(mod),
		"v1.0.0.zip":  buf.Bytes(),
		"list":        []byte("v1.0.0\n"),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNativeListReadsRequiredExternalImportsAsGoListDoes(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go list")
	}
	root, proxy, cache := t.TempDir(), t.TempDir(), t.TempDir()
	writeProxy(t, proxy)
	writeTree(t, root, map[string]string{
		"go.mod":    "module example.com/e\n\ngo 1.22\n\nrequire example.org/dep v1.0.0\n",
		"e.go":      "package e\n\nimport (\n\t\"strings\"\n\n\t\"example.org/dep\"\n)\n\nvar E = strings.ToUpper(\"e\") + string(rune(dep.D))\n",
		"e_test.go": "package e\n\nimport (\n\t\"testing\"\n\n\t\"example.org/dep\"\n)\n\nfunc TestE(t *testing.T) { _ = dep.D }\n",
		"f/f.go":    "package f\n\nimport \"example.com/e\"\n\nvar F = e.E\n",
		"g/g.go":    "package g\n\nvar G = 1\n",
	})
	p := filepath.ToSlash(proxy)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	proxyURL := (&url.URL{Scheme: "file", Path: p}).String()
	env := []string{"GOOS=" + runtime.GOOS, "GOARCH=" + runtime.GOARCH, "CGO_ENABLED=0", "GOFLAGS=-mod=mod", "GOWORK=off", "GOPROXY=" + proxyURL, "GOSUMDB=off", "GOMODCACHE=" + cache, "GOTOOLCHAIN=local"}
	t.Cleanup(func() { _, _ = goTool{env: env}.Run(context.Background(), root, "go", "clean", "-modcache") })
	compareOracle(t, root, oracleCase{name: "external", env: env})
	if _, external, _ := NativePackages(t.Context(), goTool{env: env}, root, nil, nil); !slices.Equal(external, []string{"example.org/dep"}) {
		t.Fatalf("named the packages of other modules %q, want example.org/dep: only go can say go.sum covers them", external)
	}
}

func changesOf(t *testing.T, root string) []string {
	t.Helper()
	files := []string{"gone/x.go", "a/gone.go", "nogo/x.go"}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, p)
		files = append(files, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func graphDiff(got, want graphView) string {
	var b strings.Builder
	for _, k := range slices.Sorted(keysOf(want.Indexed, got.Indexed)) {
		if g, w := got.Indexed[k], want.Indexed[k]; !reflect.DeepEqual(g, w) {
			fmt.Fprintf(&b, "package %s: native %+v, go list %+v\n", k, g, w)
		}
	}
	for _, k := range slices.Sorted(keysOf(want.Roots, got.Roots)) {
		if g, w := got.Roots[k], want.Roots[k]; !slices.Equal(g, w) {
			fmt.Fprintf(&b, "root %s: native %v, go list %v\n", k, g, w)
		}
	}
	return b.String()
}

func keysOf[V any](a, b map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		seen := map[string]bool{}
		for _, m := range []map[string]V{a, b} {
			for k := range m {
				if !seen[k] {
					seen[k] = true
					if !yield(k) {
						return
					}
				}
			}
		}
	}
}

type envRunner struct {
	env map[string]string
}

func (e envRunner) Run(_ context.Context, _, _ string, args ...string) ([]byte, error) {
	if len(args) > 0 && args[0] == "env" {
		return json.Marshal(e.env)
	}
	return nil, fmt.Errorf("unexpected go %v", args)
}

func TestNativeListLeavesToGoListWhatItCannotAnswerExactly(t *testing.T) {
	base := map[string]string{"GOOS": "linux", "GOARCH": "amd64", "CGO_ENABLED": "1", "GOVERSION": "go1.27.3", "GOFLAGS": "", "GOWORK": "", "GOROOT": build.Default.GOROOT, "GOHOSTOS": "linux", "GOHOSTARCH": "amd64"}
	cases := []struct {
		name  string
		files map[string]string
		env   map[string]string
		flags []string
		why   string
	}{
		{"embed", map[string]string{"a/a.go": "package a\n\nimport _ \"embed\"\n"}, nil, nil, "may embed files"},
		{"cgo", map[string]string{"a/a.go": "package a\n\nimport \"C\"\n"}, nil, nil, "uses cgo"},
		{"assembly", map[string]string{"a/a.go": "package a\n", "a/a_amd64.s": "\n"}, nil, nil, "non-Go sources"},
		{"an experiment tag", map[string]string{"a/a.go": "//go:build goexperiment.foo\n\npackage a\n"}, nil, nil, "uncertain build tag"},
		{"an arch level tag", map[string]string{"a/a.go": "//go:build amd64.v3\n\npackage a\n"}, nil, nil, "uncertain build tag"},
		{"a workspace", nil, map[string]string{"GOWORK": "/w/go.work"}, nil, "workspace"},
		{"a modfile flag", nil, nil, []string{"-modfile=x.mod"}, "-modfile"},
		{"vendored builds", nil, map[string]string{"GOFLAGS": "-mod=vendor"}, nil, "vendored"},
		{"a local replace", map[string]string{"go.mod": "module example.com/m\n\nreplace example.com/x => ../x\n"}, nil, nil, "by a folder"},
		{"an ignore directive", map[string]string{"go.mod": "module example.com/m\n\nignore ./a\n"}, nil, nil, "ignore directive"},
		{"a vendor folder", map[string]string{"vendor/modules.txt": "\n"}, nil, nil, "vendor folder"},
		{"a dependency that requires the main module", map[string]string{"go.sum": "example.com/m v1.0.0/go.mod h1:x=\n"}, nil, nil, "requires the main module"},
		{"two packages in a folder", map[string]string{"a/a.go": "package a\n", "a/b.go": "package b\n"}, nil, nil, "two packages"},
		{"an import cycle", map[string]string{"a/a.go": "package a\n\nimport _ \"example.com/m/b\"\n", "b/b.go": "package b\n\nimport _ \"example.com/m/a\"\n"}, nil, nil, "import cycle"},
		{"a missing package", map[string]string{"a/a.go": "package a\n\nimport _ \"example.com/m/nope\"\n"}, nil, nil, "no package"},
		{"another internal package", map[string]string{"a/a.go": "package a\n\nimport _ \"example.com/m/b/internal/x\"\n", "b/internal/x/x.go": "package x\n"}, nil, nil, "not allowed"},
		{"an imported program", map[string]string{"a/a.go": "package a\n\nimport _ \"example.com/m/cmd\"\n", "cmd/main.go": "package main\n"}, nil, nil, "imports the program"},
		{"a test import cycle", map[string]string{"a/a.go": "package a\n", "a/a_test.go": "package a\n\nimport _ \"example.com/m/b\"\n", "b/b.go": "package b\n\nimport _ \"example.com/m/a\"\n"}, nil, nil, "imports it"},
		{"two go:build lines", map[string]string{"a/a.go": "//go:build linux\n//go:build amd64\n\npackage a\n"}, nil, nil, "more than one"},
		{"a header syntax error", map[string]string{"a/a.go": "package a\n\nimport (\n"}, nil, nil, "syntax error"},
		{"an unrequired external import", map[string]string{"a/a.go": "package a\n\nimport _ \"example.org/dep\"\n"}, nil, nil, "not required by go.mod"},
		{"a nested module that go.mod does not require", map[string]string{"sub/go.mod": "module example.com/m/sub\n", "sub/s.go": "package sub\n", "a/a.go": "package a\n\nimport _ \"example.com/m/sub\"\n"}, nil, nil, "does not require"},
		{"an internal package of an external module", map[string]string{"go.mod": "module example.com/m\n\ngo 1.22\n\nrequire example.org/dep v1.0.0\n", "a/a.go": "package a\n\nimport _ \"example.org/dep/internal/x\"\n"}, nil, nil, "not allowed"},
		{"an internal package of the standard library", map[string]string{"a/a.go": "package a\n\nimport _ \"internal/abi\"\n"}, nil, nil, "not allowed"},
		{"an import outside the standard library", map[string]string{"a/a.go": "package a\n\nimport _ \"nostd/pkg\"\n"}, nil, nil, "not in the standard library"},
		{"cgo on for a cross target", nil, map[string]string{"GOOS": "js", "GOARCH": "wasm"}, nil, "cross target"},
		{"a devel toolchain", nil, map[string]string{"GOVERSION": "devel go1.28-abc"}, nil, "not a release"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			files := map[string]string{"go.mod": "module example.com/m\n\ngo 1.22\n", "a/a.go": "package a\n"}
			for k, v := range c.files {
				files[k] = v
			}
			writeTree(t, root, files)
			env := map[string]string{"GOMOD": filepath.Join(root, "go.mod")}
			for k, v := range base {
				env[k] = v
			}
			for k, v := range c.env {
				env[k] = v
			}
			g := &Go{run: WithBuildFlags(envRunner{env: env}, c.flags)}
			_, why := g.nativeList(t.Context(), root, nil)
			if !strings.Contains(why, c.why) {
				t.Fatalf("fell back because %q, want %q", why, c.why)
			}
			if _, _, why := NativePackages(t.Context(), envRunner{env: env}, root, c.flags, nil); c.name != "embed" && c.name != "a local replace" && !strings.Contains(why, c.why) {
				t.Fatalf("the plain listing fell back because %q, want %q", why, c.why)
			}
		})
	}
}

func TestAPatternThatEndsInsideANameIsLeftToGoList(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"go.mod": "module example.com/m\n\ngo 1.22\n", "foo/a.go": "package foo\n", "foobar/a.go": "package foobar\n"})
	env := map[string]string{"GOOS": "linux", "GOARCH": "amd64", "CGO_ENABLED": "0", "GOVERSION": "go1.27.3", "GOWORK": "off", "GOROOT": build.Default.GOROOT, "GOMOD": filepath.Join(root, "go.mod")}
	g := &Go{run: envRunner{env: env}}
	if pkgs, why := g.nativeList(t.Context(), root, []string{"./foo..."}); !strings.Contains(why, "not a folder pattern") {
		t.Fatalf("answered %d packages, %q; go list ./foo... names foobar too", len(pkgs), why)
	}
}

type countingRunner struct {
	inner Runner
	lists *int
}

func (c countingRunner) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	if len(args) > 0 && args[0] == "list" {
		*c.lists++
	}
	return c.inner.Run(ctx, dir, name, args...)
}

func TestAffectedReadsTheMainModuleWithoutGoList(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go env")
	}
	root := t.TempDir()
	writeTree(t, root, oracleModule)
	lists := 0
	g := &Go{run: countingRunner{inner: goTool{env: []string{"GOFLAGS=", "GOWORK=off"}}, lists: &lists}}
	got := g.Affected(t.Context(), root, root, nil, []string{"c/c.go"}, false)
	if got.All || !slices.Contains(got.Packages, "example.com/m/c") || lists != 0 {
		t.Fatalf("got %+v after %d go list runs, want c reached and none", got, lists)
	}
}

func TestAffectedFallsBackToGoListOnAnImportGoRejects(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go env")
	}
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.22\n",
		"a/a.go": "package a\n\nimport _ \"example.org/missing\"\n",
		"c/c.go": "package c\n",
	})
	lists := 0
	g := &Go{run: countingRunner{inner: goTool{env: []string{"GOFLAGS=", "GOWORK=off"}}, lists: &lists}}
	got := g.Affected(t.Context(), root, root, nil, []string{"c/c.go"}, false)
	if !got.All || lists != 1 {
		t.Fatalf("got %+v after %d go list runs, want all after one", got, lists)
	}
}
