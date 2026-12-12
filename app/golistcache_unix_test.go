//go:build linux || darwin

package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	gotestsplit "github.com/versatile-sh/shinsoku/splitter/gotest"
)

const listingGoSource = `package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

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
		out, _ := json.Marshal(map[string]string{"GOVERSION": "go1.27.3", "GOMOD": filepath.Join(wd, "go.mod"), "GOWORK": os.Getenv("GOWORK"), "GOFLAGS": os.Getenv("GOFLAGS"), "GOMODCACHE": os.Getenv("GOMODCACHE")})
		os.Stdout.Write(append(out, '\n'))
	case "list":
		entries, _ := os.ReadDir(wd)
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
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
		"a .go file edited":        func(f *listFixture) { f.write("a/a.go", "package a\n\nvar X = 1\n") },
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

func TestAModuleReplacedByAFolderAlwaysAsksGo(t *testing.T) {
	for _, target := range []string{"../dep", "./dep", "/abs/dep"} {
		t.Run(target, func(t *testing.T) {
			f := newListFixture(t, true)
			f.write("go.mod", "module m\n\nrequire d v1.0.0\n\nreplace d => "+target+"\n")
			f.list("./...")
			f.list("./...")
			if n := f.lists(); n != 2 {
				t.Fatalf("go list ran %d times, want 2: a folder outside the walk can break the listing", n)
			}
		})
	}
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
			change: func(f *listFixture) { f.link(outside(f.t, "package a\n"), "a/l.go") },
		},
		"the target of a symlinked .go file edited": {
			setup: func(f *listFixture) { f.link(outside(f.t, "package a\n"), "a/l.go") },
			change: func(f *listFixture) {
				target, err := os.Readlink(filepath.Join(f.dir, "a", "l.go"))
				if err != nil {
					f.t.Fatal(err)
				}
				if err := os.WriteFile(target, []byte("package a\n\nvar Y = 2\n"), 0o644); err != nil {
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

func TestAWorkspaceAnUnsafeGOFLAGSOrAnEmbedAlwaysAsksGo(t *testing.T) {
	cases := map[string]func(f *listFixture){
		"a workspace":   func(f *listFixture) { f.setEnv("GOWORK=" + filepath.Join(f.dir, "go.work")) },
		"GOFLAGS=-json": func(f *listFixture) { f.setEnv("GOFLAGS=-json") },
		"an embed of a testdata file": func(f *listFixture) {
			f.write("a/e.go", "package a\n\nimport _ \"embed\"\n\n//go:embed testdata/x.txt\nvar X string\n")
		},
		"an embed of an underscore dir": func(f *listFixture) {
			f.write("a/e.go", "package a\n\nimport \"embed\"\n\n//go:embed _x\nvar X embed.FS\n")
		},
		"an embed through a grouped, renamed import": func(f *listFixture) {
			f.write("a/e.go", "package a\n\nimport (\n\tfs \"embed\"\n)\n\n//go:embed _x\nvar X fs.FS\n")
		},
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

func TestAJSONListOfSourceFieldsIsCachedAndAnyOtherFieldAsksGoEveryTime(t *testing.T) {
	f := newListFixture(t, true)
	source := "-json=ImportPath,Dir,TestGoFiles,XTestGoFiles"
	f.list(source, "./...")
	f.list(source, "./...")
	if n := f.lists(); n != 1 {
		t.Fatalf("go list %s ran %d times on an unchanged tree, want 1", source, n)
	}
	for _, flag := range []string{"-json", "-json=Stale", "-json=ImportPath,StaleReason", "-json="} {
		f.list(flag, "./...")
		f.list(flag, "./...")
	}
	if n := f.lists(); n != 9 {
		t.Fatalf("go list ran %d times, want 9: a field that reads build state must never come from the cache", n)
	}
}
