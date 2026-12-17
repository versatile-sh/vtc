//go:build linux || darwin

package app

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/gotest"
	gotestsplit "github.com/versatile-sh/vtc/internal/splitter/gotest"
)

const listingGoSource = `package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

func goVersion() string {
	if v := os.Getenv("FAKE_RELEASE"); v != "" {
		return v
	}
	return "devel"
}

func main() {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		os.Exit(2)
	}
	root := filepath.Dir(filepath.Dir(exe))
	counter, err := os.ReadFile(filepath.Join(root, "counter"))
	if err != nil {
		os.Exit(2)
	}
	f, err := os.OpenFile(strings.TrimSpace(string(counter)), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		os.Exit(2)
	}
	_, err = f.WriteString(os.Args[1] + "\n")
	if cerr := f.Close(); err != nil || cerr != nil {
		os.Exit(2)
	}
	wd, err := os.Getwd()
	if err != nil {
		os.Exit(2)
	}
	switch os.Args[1] {
	case "env":
		out, _ := json.Marshal(map[string]string{"GOVERSION": goVersion(), "GOOS": "linux", "GOARCH": "amd64", "CGO_ENABLED": "0", "GOROOT": root, "GOMOD": filepath.Join(wd, "go.mod"), "GOWORK": os.Getenv("GOWORK"), "GOFLAGS": os.Getenv("GOFLAGS"), "GOMODCACHE": os.Getenv("GOMODCACHE")})
		os.Stdout.Write(append(out, '\n'))
	case "list":
		entries, _ := os.ReadDir(wd)
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && !strings.HasPrefix(e.Name(), "_") {
				os.Stdout.WriteString("m/" + e.Name() + "\n")
			}
		}
	}
}
`

type listFixture struct {
	t       *testing.T
	counter string
	dir     string
	root    string
	modules string
	cli     goCLI
}

func newListFixture(t *testing.T, settled bool) *listFixture {
	t.Helper()
	counter := filepath.Join(t.TempDir(), "runs")
	root := fakeToolchainOf(t, "go1.27.3", counter, listingGoSource)
	env := shimEnv(t, filepath.Join(root, "bin"))
	f := &listFixture{t: t, counter: counter, dir: env.Dir, root: root, modules: t.TempDir()}
	f.write("go.mod", "module m\n")
	f.write("a/a.go", "package a\n")
	now := time.Now
	if settled {
		now = func() time.Time { return time.Now().Add(time.Minute) }
	}
	f.cli = goCLI{cli: gotestsplit.CLI{Environ: append(env.Environ, "GOMODCACHE="+f.modules)}, cache: env.Cache, now: now}
	return f
}

func (f *listFixture) write(rel, content string) {
	f.t.Helper()
	path := filepath.Join(f.dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *listFixture) writeRoot(rel, content string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.root, rel), []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *listFixture) list(args ...string) string {
	f.t.Helper()
	out, err := f.cli.Run(f.t.Context(), f.dir, "go", append([]string{"list"}, args...)...)
	if err != nil {
		f.t.Fatalf("go list %v: %v", args, err)
	}
	return string(out)
}

func (f *listFixture) lists() int {
	f.t.Helper()
	data, err := os.ReadFile(f.counter)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return strings.Count(string(data), "list\n")
}

func TestAnUnchangedTreeIsListedByGoOnce(t *testing.T) {
	f := newListFixture(t, true)
	first := f.list("./...")
	if got := f.list("./..."); got != first || first != "m/a\n" {
		t.Fatalf("second listing %q, first %q, want m/a twice", got, first)
	}
	if n := f.lists(); n != 1 {
		t.Fatalf("go list ran %d times on an unchanged tree, want 1", n)
	}
	f.list("-tags=x", "./...")
	if n := f.lists(); n != 2 {
		t.Fatalf("other build flags must ask go again: go list ran %d times, want 2", n)
	}
}

func TestEveryChangeGoListCouldSeeAsksGoAgain(t *testing.T) {
	changes := map[string]func(f *listFixture){
		"an import added":          func(f *listFixture) { f.write("a/a.go", "package a\n\nimport _ \"fmt\"\n") },
		"a build line added":       func(f *listFixture) { f.write("a/a.go", "//go:build ignore\n\npackage a\n") },
		"a package renamed":        func(f *listFixture) { f.write("a/a.go", "package b\n") },
		"a header broken":          func(f *listFixture) { f.write("a/a.go", "package a\n\nimport (\n") },
		"a C file added":           func(f *listFixture) { f.write("a/x.c", "int x;\n") },
		"a package added":          func(f *listFixture) { f.write("b/b.go", "package b\n") },
		"a folder without go file": func(f *listFixture) { f.write("c/README", "c\n") },
		"go.mod edited":            func(f *listFixture) { f.write("go.mod", "module m\n\ngo 1.27\n") },
		"go.sum added":             func(f *listFixture) { f.write("go.sum", "") },
		"a nested go.mod added":    func(f *listFixture) { f.write("a/go.mod", "module n\n") },
		"a .go file removed": func(f *listFixture) {
			if err := os.Remove(filepath.Join(f.dir, "a", "a.go")); err != nil {
				f.t.Fatal(err)
			}
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			f := newListFixture(t, true)
			f.list("./...")
			change(f)
			f.list("./...")
			if n := f.lists(); n != 2 {
				t.Fatalf("go list ran %d times, want 2: the change must ask go again", n)
			}
		})
	}
}

func TestEveryCaseThatMustMissAsksGoAgainAfterAWarmCache(t *testing.T) {
	const source = "//go:build linux || !linux\n\npackage a\n\nimport _ \"fmt\"\n\nvar X = 1\n"
	const embed = "package e\n\nimport \"embed\"\n\n//go:embed data/*.txt\nvar X embed.FS\n"
	rename := func(f *listFixture, from, to string) {
		if err := os.Rename(filepath.Join(f.dir, from), filepath.Join(f.dir, to)); err != nil {
			f.t.Fatal(err)
		}
	}
	cases := map[string]func(f *listFixture){
		"a file added":                   func(f *listFixture) { f.write("a/b.go", "package a\n") },
		"a file removed":                 func(f *listFixture) { rename(f, "a/b_test.go", "../gone") },
		"a file renamed":                 func(f *listFixture) { rename(f, "a/b_test.go", "a/c_test.go") },
		"a file renamed out of go's eye": func(f *listFixture) { rename(f, "a/b_test.go", "a/_b_test.go") },
		"a folder renamed":               func(f *listFixture) { rename(f, "a", "z") },
		"an import changed":              func(f *listFixture) { f.write("a/a.go", strings.Replace(source, "fmt", "log", 1)) },
		"a build line changed":           func(f *listFixture) { f.write("a/a.go", strings.Replace(source, "!linux", "plan9", 1)) },
		"a package clause changed":       func(f *listFixture) { f.write("a/a.go", strings.Replace(source, "package a", "package b", 1)) },
		"an embed pattern changed":       func(f *listFixture) { f.write("e/e.go", strings.Replace(embed, "*.txt", "*.md", 1)) },
		"a new file an embed matches":    func(f *listFixture) { f.write("e/data/2.txt", "2") },
		"an embedded file removed":       func(f *listFixture) { rename(f, "e/data/1.txt", "../gone") },
		"go.mod":                         func(f *listFixture) { f.write("go.mod", "module m\n\ngo 1.27\n") },
		"go.sum":                         func(f *listFixture) { f.write("go.sum", "x v1.0.0 h1:x\n") },
		"go.work":                        func(f *listFixture) { f.write("go.work", "go 1.27\n\nuse .\n") },
		"vendor/modules.txt":             func(f *listFixture) { f.write("vendor/modules.txt", "# x v1.0.0\n") },
		"GOFLAGS":                        func(f *listFixture) { f.setEnv("GOFLAGS=-mod=mod") },
		"tags in GOFLAGS":                func(f *listFixture) { f.setEnv("GOFLAGS=-tags=x") },
		"GOOS":                           func(f *listFixture) { f.setEnv("GOOS=plan9") },
		"a file with its old size and old time": func(f *listFixture) {
			path := filepath.Join(f.dir, "a", "a.go")
			before, err := os.Stat(path)
			if err != nil {
				f.t.Fatal(err)
			}
			f.write("a/a.go", strings.Replace(source, "fmt", "log", 1))
			if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
				f.t.Fatal(err)
			}
			after, err := os.Stat(path)
			if err != nil || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
				f.t.Fatalf("the edit shows in size or time: %v", err)
			}
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			f := newListFixture(t, true)
			f.write("a/a.go", source)
			f.write("a/b_test.go", "package a\n")
			f.write("e/e.go", embed)
			f.write("e/data/1.txt", "1")
			f.list("./...")
			f.list("./...")
			if n := f.lists(); n != 1 {
				t.Fatalf("go list ran %d times before the change, want 1", n)
			}
			change(f)
			f.list("./...")
			if n := f.lists(); n != 2 {
				t.Fatalf("go list ran %d times, want 2: the change must ask go again", n)
			}
		})
	}
}

func TestAFolderReachedThroughASymlinkIsWalkedWhereItLeads(t *testing.T) {
	f := newListFixture(t, true)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(f.dir, link); err != nil {
		t.Fatal(err)
	}
	run := func() {
		if _, err := f.cli.Run(t.Context(), link, "go", "list", "./..."); err != nil {
			t.Fatal(err)
		}
	}
	run()
	run()
	f.write("b/b.go", "package b\n")
	run()
	if n := f.lists(); n != 2 {
		t.Fatalf("go list ran %d times, want 2: once to fill, once after a package was added behind the link", n)
	}
}

func TestAPatternInsideAFolderGoSkipsWalksIt(t *testing.T) {
	for _, pattern := range []string{"./testdata/...", "./_x/...", "./testdata/a"} {
		t.Run(pattern, func(t *testing.T) {
			f := newListFixture(t, true)
			f.write("testdata/a/a.go", "package a\n")
			f.write("_x/a/a.go", "package a\n")
			f.list(pattern)
			f.list(pattern)
			if n := f.lists(); n != 1 {
				t.Fatalf("go list ran %d times on an unchanged tree, want 1", n)
			}
			f.write("testdata/a/b.go", "package a\n")
			f.write("_x/b/b.go", "package b\n")
			f.list(pattern)
			if n := f.lists(); n != 2 {
				t.Fatalf("go list ran %d times, want 2: a file was added where the pattern looks", n)
			}
		})
	}
}

func TestAModuleReplacedByAFolderIsPartOfTheWalk(t *testing.T) {
	for _, target := range []string{"../dep", "./dep", "./_third/dep", "./testdata/dep", `"../dep"`} {
		t.Run(target, func(t *testing.T) {
			f := newListFixture(t, true)
			folder := strings.Trim(target, `"`)
			f.write(folder+"/go.mod", "module d\n")
			f.write(folder+"/d.go", "package d\n\nvar D = 1\n")
			f.write("go.mod", "module m\n\nrequire d v1.0.0\n\nreplace d => "+target+"\n")
			f.list("./...")
			f.write(folder+"/d.go", "package d\n\nvar D = 2\n")
			f.list("./...")
			if n := f.lists(); n != 1 {
				t.Fatalf("go list ran %d times, want 1: only a body of the replaced module changed", n)
			}
			f.write(folder+"/d.go", "package d\n\nimport _ \"fmt\"\n")
			f.list("./...")
			f.write(folder+"/e.go", "package d\n")
			f.list("./...")
			if n := f.lists(); n != 3 {
				t.Fatalf("go list ran %d times, want 3: an import, then a file, changed in the replaced module", n)
			}
		})
	}
	t.Run("a folder that is not there", func(t *testing.T) {
		f := newListFixture(t, true)
		f.write("go.mod", "module m\n\nrequire d v1.0.0\n\nreplace d => ../gone\n")
		f.list("./...")
		f.list("./...")
		if n := f.lists(); n != 2 {
			t.Fatalf("go list ran %d times, want 2", n)
		}
	})
	f := newListFixture(t, true)
	f.write("go.mod", "module m\n\nrequire d v1.0.0\n\nreplace d => e.com/d v1.0.1\n")
	f.list("./...")
	f.list("./...")
	if n := f.lists(); n != 1 {
		t.Fatalf("a module replaced by another module version is cached: go list ran %d times, want 1", n)
	}
}

func TestAListingGoCannotBeCachedRunsGoEveryTime(t *testing.T) {
	cases := map[string][]string{
		"a format flag":      {"-json", "./..."},
		"an overlay":         {"-overlay=o.json", "./..."},
		"an import path":     {"m/..."},
		"a parent folder":    {"../..."},
		"-deps":              {"-deps", "./..."},
		"a modfile":          {"-modfile=other.mod", "./..."},
		"a template":         {"-f", "{{.Dir}}", "./..."},
		"an absolute folder": {"/abs/..."},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			f := newListFixture(t, true)
			for range 2 {
				if _, err := f.cli.Run(t.Context(), f.dir, "go", append([]string{"list"}, args...)...); err != nil {
					t.Fatal(err)
				}
			}
			if n := f.lists(); n != 2 {
				t.Fatalf("go list ran %d times, want 2", n)
			}
		})
	}
}

func TestTheTestFilesOfACutPackageAreListedOnceUntilAFileComesOrGoes(t *testing.T) {
	f := newListFixture(t, true)
	f.write("a/a_test.go", "package a\n")
	for _, args := range [][]string{{gotest.TestFilesJSON, "m/a", "m"}, {gotest.PackageTestFilesJSON, "m/a"}} {
		f.list(args...)
		before := f.lists()
		f.write("a/a_test.go", "package a\n\nfunc helper() {}\n")
		f.list(args...)
		if n := f.lists(); n != before {
			t.Fatalf("%v: a body edit listed the test files again", args)
		}
		f.write("a/b_test.go", "package a\n")
		f.list(args...)
		if n := f.lists(); n != before+1 {
			t.Fatalf("%v: go list ran %d times more, want 1: a test file was added", args, n-before)
		}
		if err := os.Remove(filepath.Join(f.dir, "a", "b_test.go")); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{gotest.PackageTestFilesJSON, "other.org/x"}, {gotest.PackageTestFilesJSON, "mm/a"}, {gotest.PackageTestFilesJSON, "m/..."}, {gotest.PackageTestFilesJSON, "m/a@v1"}, {gotest.PackageTestFilesJSON, "m/testdata/a"}} {
		before := f.lists()
		f.list(args...)
		f.list(args...)
		if n := f.lists(); n != before+2 {
			t.Fatalf("%v: go list ran %d times, want 2: the files are not all in the walked tree", args, n-before)
		}
	}
}

func TestATreeChangedInTheLastTwoSecondsIsCachedAndCheckedByContent(t *testing.T) {
	f := newListFixture(t, false)
	f.list("./...")
	f.list("./...")
	if n := f.lists(); n != 1 {
		t.Fatalf("go list ran %d times, want 1: a tree changed just now is cached, its recent files checked by content", n)
	}
}

func TestARecentChangeTheStampCannotSeeAsksGoAgain(t *testing.T) {
	f := newListFixture(t, false)
	f.cli.stamp = func(string) (string, time.Time, bool) { return "one tick", time.Now(), true }
	steps := []struct {
		name   string
		change func()
		want   int
	}{
		{"first listing", func() {}, 1},
		{"nothing changed", func() {}, 1},
		{"a file rewritten in the same tick", func() { f.write("a/a.go", "package b\n") }, 2},
		{"a file added to a folder in the same tick", func() { f.write("a/b.s", "") }, 3},
		{"the module cache changed in the same tick", func() {
			if err := os.Mkdir(filepath.Join(f.modules, "e.com"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, 4},
		{"nothing changed again", func() {}, 4},
	}
	for _, s := range steps {
		s.change()
		f.list("./...")
		if n := f.lists(); n != s.want {
			t.Fatalf("%s: go list ran %d times, want %d: a stamp that did not move cannot vouch for a file changed within two seconds", s.name, n, s.want)
		}
	}
}

func TestAStepEnvKeepsTheCachingGoRunner(t *testing.T) {
	now := func() time.Time { return time.Time{} }
	with, ok := goCLI{cache: "c", now: now}.WithEnv(map[string]string{"GOFLAGS": "-mod=mod"}).(goCLI)
	if !ok || with.cache != "c" || with.now == nil || len(with.cli.Environ) != 1 || with.cli.Environ[0] != "GOFLAGS=-mod=mod" {
		t.Fatalf("WithEnv kept %#v", with)
	}
}

func (f *listFixture) setEnv(kv ...string) {
	f.cli.cli.Environ = append(slices.Clone(f.cli.cli.Environ), kv...)
}

func (f *listFixture) link(target, rel string) {
	f.t.Helper()
	path := filepath.Join(f.dir, rel)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		f.t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		f.t.Fatal(err)
	}
}

func outside(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "x.go")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestEveryInputOfTheKeyAsksGoAgainWhenItAloneChanges(t *testing.T) {
	cases := map[string]struct{ setup, change func(f *listFixture) }{
		"vendor/modules.txt added": {change: func(f *listFixture) { f.write("vendor/modules.txt", "# a\n") }},
		"vendor/modules.txt edited": {
			setup:  func(f *listFixture) { f.write("vendor/modules.txt", "# a\n") },
			change: func(f *listFixture) { f.write("vendor/modules.txt", "# b\n") },
		},
		"GOOS set":              {change: func(f *listFixture) { f.setEnv("GOOS=plan9") }},
		"CGO_ENABLED set":       {change: func(f *listFixture) { f.setEnv("CGO_ENABLED=0") }},
		"GOFLAGS=-tags=x set":   {change: func(f *listFixture) { f.setEnv("GOFLAGS=-tags=x") }},
		"an ancestor go.mod":    {change: func(f *listFixture) { f.write("../go.mod", "module up\n") }},
		"an ancestor go.work":   {change: func(f *listFixture) { f.write("../go.work", "go 1.27\n") }},
		"the toolchain changed": {change: func(f *listFixture) { f.writeRoot("VERSION", "go1.27.4\n") }},
		"a module added to the module cache": {change: func(f *listFixture) {
			if err := os.MkdirAll(filepath.Join(f.modules, "e.com", "d@v1.0.1"), 0o755); err != nil {
				f.t.Fatal(err)
			}
		}},
		"the module cache replaced by an empty one": {change: func(f *listFixture) {
			if err := os.RemoveAll(f.modules); err != nil {
				f.t.Fatal(err)
			}
			if err := os.Mkdir(f.modules, 0o755); err != nil {
				f.t.Fatal(err)
			}
		}},
		"a symlinked .go file retargeted": {
			setup:  func(f *listFixture) { f.link(outside(f.t, "package a\n"), "a/l.go") },
			change: func(f *listFixture) { f.link(outside(f.t, "package a\n\nimport _ \"fmt\"\n"), "a/l.go") },
		},
		"the target of a symlinked .go file edited": {
			setup: func(f *listFixture) { f.link(outside(f.t, "package a\n"), "a/l.go") },
			change: func(f *listFixture) {
				target, err := os.Readlink(filepath.Join(f.dir, "a", "l.go"))
				if err != nil {
					f.t.Fatal(err)
				}
				if err := os.WriteFile(target, []byte("package a\n\nimport _ \"fmt\"\n"), 0o644); err != nil {
					f.t.Fatal(err)
				}
			},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newListFixture(t, true)
			if c.setup != nil {
				c.setup(f)
			}
			f.list("./...")
			f.list("./...")
			if n := f.lists(); n != 1 {
				t.Fatalf("go list ran %d times before the change, want 1: the unchanged input must be cached", n)
			}
			c.change(f)
			f.list("./...")
			if n := f.lists(); n != 2 {
				t.Fatalf("go list ran %d times, want 2: the change alone must ask go again", n)
			}
		})
	}
}

func TestAnUnreadableWorkspaceOrAnUnsafeGOFLAGSAlwaysAsksGo(t *testing.T) {
	cases := map[string]func(f *listFixture){
		"a workspace that is not there": func(f *listFixture) { f.setEnv("GOWORK=" + filepath.Join(f.dir, "go.work")) },
		"a workspace that replaces a module": func(f *listFixture) {
			f.write("go.work", "go 1.27\n\nuse .\n\nreplace e.com/d => ./d\n")
			f.setEnv("GOWORK=" + filepath.Join(f.dir, "go.work"))
		},
		"GOFLAGS=-json": func(f *listFixture) { f.setEnv("GOFLAGS=-json") },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := newListFixture(t, true)
			setup(f)
			f.list("./...")
			f.list("./...")
			if n := f.lists(); n != 2 {
				t.Fatalf("go list ran %d times, want 2: this listing must never be answered from the cache", n)
			}
		})
	}
}

func TestAGoEmbedNamedOnlyInACommentStillAnswersFromTheCache(t *testing.T) {
	f := newListFixture(t, true)
	f.write("a/doc.go", "package a\n\n// Serve takes an fs.FS, for example one that `//go:embed assets` fills.\nfunc Serve() {}\n")
	f.list("./...")
	f.list("./...")
	if n := f.lists(); n != 1 {
		t.Fatalf("go list ran %d times, want 1: go reads //go:embed only in a file that imports embed", n)
	}
}

func TestAnEditGoListCannotSeeIsAnsweredFromTheCache(t *testing.T) {
	const head = "// Package a is one.\npackage a\n\nimport (\n\t\"fmt\"\n)\n\n"
	changes := map[string]func(f *listFixture){
		"a body edited":              func(f *listFixture) { f.write("a/a.go", head+"func F() { fmt.Println(2) }\n") },
		"the first comment edited":   func(f *listFixture) { f.write("a/a.go", head+"// F prints.\nfunc F() { fmt.Println(1) }\n") },
		"a function added":           func(f *listFixture) { f.write("a/a.go", head+"func F() { fmt.Println(1) }\n\nfunc G() {}\n") },
		"a body broken":              func(f *listFixture) { f.write("a/a.go", head+"func F() { fmt.Println(1 }\n") },
		"a file go does not list":    func(f *listFixture) { f.write("cover.out", "mode: set\n") },
		"a file tests made and left": func(f *listFixture) { f.write("a/tmp.txt", "x") },
		"a file made and removed": func(f *listFixture) {
			f.write("tmp.txt", "x")
			if err := os.Remove(filepath.Join(f.dir, "tmp.txt")); err != nil {
				f.t.Fatal(err)
			}
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			f := newListFixture(t, true)
			f.write("a/a.go", head+"func F() { fmt.Println(1) }\n")
			first := f.list("./...")
			change(f)
			for range 2 {
				if got := f.list("./..."); got != first {
					t.Fatalf("listed %q, first %q", got, first)
				}
			}
			if n := f.lists(); n != 1 {
				t.Fatalf("go list ran %d times, want 1: go list reads no further than the imports", n)
			}
		})
	}
}

func TestAnEmbedIsCachedUntilItsFilesChange(t *testing.T) {
	embeds := map[string]string{
		"a testdata file":                    "import _ \"embed\"\n\n//go:embed testdata/x.txt\nvar X string\n",
		"an underscore folder":               "import \"embed\"\n\n//go:embed _x\nvar X embed.FS\n",
		"a grouped and renamed import":       "import (\n\tfs \"embed\"\n)\n\n//go:embed _x\nvar X fs.FS\n",
		"a raw string import":                "import _ `embed`\n\n//go:embed _x/*\nvar X string\n",
		"a quoted pattern":                   "import _ \"embed\"\n\n//go:embed \"testdata/x.txt\"\nvar X string\n",
		"a pattern that starts with a glob":  "import _ \"embed\"\n\n//go:embed *\nvar X string\n",
		"two patterns and a hidden one, all": "import \"embed\"\n\n//go:embed testdata all:_x\nvar X embed.FS\n",
	}
	for name, source := range embeds {
		t.Run(name, func(t *testing.T) {
			f := newListFixture(t, true)
			f.write("a/testdata/x.txt", "1")
			f.write("a/_x/y.txt", "1")
			f.write("a/e.go", "package a\n\n"+source)
			f.list("./...")
			f.list("./...")
			if n := f.lists(); n != 1 {
				t.Fatalf("go list ran %d times on an unchanged tree, want 1", n)
			}
			for _, dir := range []string{"a/testdata", "a/_x"} {
				if err := os.RemoveAll(filepath.Join(f.dir, dir)); err != nil {
					t.Fatal(err)
				}
			}
			f.list("./...")
			if n := f.lists(); n != 2 {
				t.Fatalf("go list ran %d times, want 2: the embedded files are gone", n)
			}
			f.write("a/e.go", "package a\n\n"+source+"\n//go:embed b/c.txt\nvar Y string\n")
			f.list("./...")
			f.write("a/b/c.txt", "1")
			f.list("./...")
			if n := f.lists(); n != 4 {
				t.Fatalf("go list ran %d times, want 4: an embed was added, then its file", n)
			}
		})
	}
}

func TestATreeChangedWhileGoListRunsIsNotCached(t *testing.T) {
	f := newListFixture(t, true)
	calls := 0
	f.cli.stamp = func(path string) (string, time.Time, bool) {
		if filepath.Base(path) == "go.mod" {
			calls++
		}
		if (calls == 3 || calls == 4) && filepath.Base(path) == "a" {
			return "another time", time.Time{}, true
		}
		return "one", time.Time{}, true
	}
	f.list("./...")
	f.list("./...")
	if n := f.lists(); n != 2 {
		t.Fatalf("go list ran %d times, want 2: a folder that moved while go list ran can hide a file that came and went", n)
	}
}

func TestAListingGoConfirmedOnceIsReadFromTheFilesAfterAnEdit(t *testing.T) {
	f := newListFixture(t, true)
	f.setEnv("FAKE_RELEASE=go1.27.3", "GOFLAGS=")
	f.write("go.mod", "module m\n\nrequire (\n\te.com/d v1.0.0\n\te.com/x v1.0.0\n)\n")
	f.write("a/a.go", "package a\n\nimport _ \"e.com/d\"\n")
	steps := []struct {
		name   string
		change func()
		want   string
		lists  int
	}{
		{"the first listing", func() {}, "m/a\n", 1},
		{"a package added", func() { f.write("b/b.go", "package b\n\nimport _ \"m/a\"\n") }, "m/a\nm/b\n", 1},
		{"a test added", func() { f.write("c/c_test.go", "package c_test\n") }, "m/a\nm/b\nm/c\n", 1},
		{"a known package of another module imported", func() { f.write("b/b.go", "package b\n\nimport _ \"e.com/d\"\n") }, "m/a\nm/b\nm/c\n", 1},
		{"a new package of another module imported", func() { f.write("b/b.go", "package b\n\nimport _ \"e.com/x\"\n") }, "m/a\nm/b\nm/c\n", 2},
		{"an import of a package that is not there", func() { f.write("b/b.go", "package b\n\nimport _ \"m/gone\"\n") }, "m/a\nm/b\nm/c\n", 3},
		{"and mended", func() { f.write("b/b.go", "package b\n") }, "m/a\nm/b\nm/c\n", 4},
		{"go.sum changed with an import", func() {
			f.write("go.sum", "e.com/d v1.0.0 h1:x=\n")
			f.write("b/b.go", "package b\n\nimport _ \"m/a\"\n")
		}, "m/a\nm/b\nm/c\n", 5},
	}
	for _, s := range steps {
		s.change()
		if got := f.list("./..."); got != s.want || f.lists() != s.lists {
			t.Fatalf("%s: listed %q after %d go list runs, want %q after %d", s.name, got, f.lists(), s.want, s.lists)
		}
	}
}

func TestAChangeInAReplacedFolderIsGosToConfirm(t *testing.T) {
	f := newListFixture(t, true)
	f.setEnv("FAKE_RELEASE=go1.27.3", "GOFLAGS=")
	f.write("go.mod", "module m\n\nrequire e.com/d v1.0.0\n\nreplace e.com/d => ./_third/d\n")
	f.write("_third/d/go.mod", "module e.com/d\n")
	f.write("_third/d/d.go", "package d\n\nvar D = 1\n")
	f.write("a/a.go", "package a\n\nimport _ \"e.com/d\"\n")
	steps := []struct {
		name, file, source string
		lists              int
	}{
		{"the first listing", "a/a.go", "package a\n\nimport _ \"e.com/d\"\n", 1},
		{"a package of the main module added", "b/b.go", "package b\n\nimport _ \"e.com/d\"\n", 1},
		{"a body of the replaced module edited", "_third/d/d.go", "package d\n\nvar D = 2\n", 1},
		{"its import changed", "_third/d/d.go", "package d\n\nimport _ \"e.com/gone\"\n", 2},
		{"the main module edited after that", "b/b.go", "package b\n", 2},
		{"a file added to the replaced module", "_third/d/e.go", "package d\n", 3},
		{"its go.mod changed", "_third/d/go.mod", "module e.com/d\n\ngo 1.27\n", 4},
	}
	for _, s := range steps {
		f.write(s.file, s.source)
		f.list("./...")
		if n := f.lists(); n != s.lists {
			t.Fatalf("%s: go list ran %d times, want %d", s.name, n, s.lists)
		}
	}
}

func TestFilesThatReadOtherwiseThanGoListAreNeverTrusted(t *testing.T) {
	f := newListFixture(t, true)
	f.setEnv("FAKE_RELEASE=go1.27.3", "GOFLAGS=")
	f.write("a/deep/d.go", "package deep\n")
	for i, name := range []string{"b", "c", "d"} {
		f.write(name+"/x.go", "package "+name+"\n")
		f.list("./...")
		if n := f.lists(); n != i+1 {
			t.Fatalf("go list ran %d times, want %d: its answer lacks m/a/deep, so the files do not read as go does", n, i+1)
		}
	}
}

func TestAListingReadWhileTheTreeMovedAsksGo(t *testing.T) {
	f := newListFixture(t, true)
	f.setEnv("FAKE_RELEASE=go1.27.3", "GOFLAGS=")
	f.list("./...")
	f.write("b/b.go", "package b\n")
	scans := 0
	f.cli.stamp = func(path string) (string, time.Time, bool) {
		if filepath.Base(path) == "go.mod" {
			scans++
		}
		return "scan " + strconv.Itoa(scans), time.Time{}, true
	}
	f.list("./...")
	if n := f.lists(); n != 2 {
		t.Fatalf("go list ran %d times, want 2: files that moved while they were read prove nothing", n)
	}
}

func TestAWorkspaceIsListedOnceUntilAnythingOfItChanges(t *testing.T) {
	cases := map[string]func(f *listFixture){
		"go.work edited":                       func(f *listFixture) { f.write("go.work", "go 1.27\n\nuse (\n\t.\n\t./lib/one\n)\n") },
		"go.work.sum added":                    func(f *listFixture) { f.write("go.work.sum", "e.com/d v1.0.0 h1:x=\n") },
		"go.mod of a used module edited":       func(f *listFixture) { f.write("lib/one/go.mod", "module one\n\ngo 1.26\n") },
		"go.sum of a used module added":        func(f *listFixture) { f.write("lib/one/go.sum", "e.com/d v1.0.0 h1:x=\n") },
		"an import in a used module":           func(f *listFixture) { f.write("lib/one/one.go", "package one\n\nimport _ \"fmt\"\n") },
		"a file in a used module outside":      func(f *listFixture) { f.write("../beside/new.go", "package beside\n") },
		"a package in the module of the step":  func(f *listFixture) { f.write("b/b.go", "package b\n") },
		"a vendor folder beside the workspace": func(f *listFixture) { f.write("vendor/modules.txt", "# a\n") },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			f := newListFixture(t, true)
			f.write("lib/one/go.mod", "module one\n")
			f.write("lib/one/one.go", "package one\n")
			f.write("../beside/go.mod", "module beside\n")
			f.write("../beside/beside.go", "package beside\n")
			f.write("go.work", "go 1.27\n\nuse (\n\t. // the step\n\t./lib/one\n\t../beside\n)\n")
			f.setEnv("GOWORK=" + filepath.Join(f.dir, "go.work"))
			first := f.list("./...")
			if again := f.list("./..."); again != first || f.lists() != 1 {
				t.Fatalf("go list ran %d times on an unchanged workspace, want 1; %q then %q", f.lists(), first, again)
			}
			f.write("lib/one/one.go", "package one\n\nfunc body() {}\n")
			if f.list("./..."); f.lists() != 1 {
				t.Fatalf("go list ran %d times after an edit it cannot see, want 1", f.lists())
			}
			change(f)
			if f.list("./..."); f.lists() != 2 {
				t.Fatalf("go list ran %d times, want 2: the change must ask go again", f.lists())
			}
		})
	}
}
