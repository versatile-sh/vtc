package fingerprint_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/core/cache"
	"github.com/versatile-sh/shinsoku/fingerprint"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/split/gotest"
)

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func paths(files []cache.File) []string {
	var out []string
	for _, f := range files {
		out = append(out, f.Path)
	}
	return out
}

func TestFilesHashOnlyWhatTheGlobsSelect(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{"docs/a.md": "a", "docs/drafts/b.md": "b", "docs/c.txt": "c", "src/x.go": "x", ".gate/runs/r.json": "r", ".git/HEAD": "h"})
	tree := fingerprint.Tree{Root: root}
	globs := []string{"docs/**", "!docs/drafts/**", "**/*.go"}
	first, err := tree.Files(globs)
	if err != nil || !slices.Equal(paths(first), []string{"docs/a.md", "docs/c.txt", "src/x.go"}) {
		t.Fatalf("%v %v", paths(first), err)
	}
	write(t, root, map[string]string{"docs/drafts/b.md": "changed", "other/y.txt": "y", ".gate/runs/r.json": "changed"})
	if again, _ := tree.Files(globs); cache.Key(cache.Ingredients{Inputs: again}) != cache.Key(cache.Ingredients{Inputs: first}) {
		t.Fatal("an unrelated file changed the digests")
	}
	write(t, root, map[string]string{"docs/a.md": "changed"})
	if again, _ := tree.Files(globs); cache.Key(cache.Ingredients{Inputs: again}) == cache.Key(cache.Ingredients{Inputs: first}) {
		t.Fatal("a selected file changed and the digests did not")
	}
}

func TestFilesRefuseWhatLeavesTheProject(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	write(t, outside, map[string]string{"secret.txt": "s"})
	write(t, root, map[string]string{"in/a.txt": "a"})
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "in", "link.txt")); err != nil {
		t.Fatal(err)
	}
	tree := fingerprint.Tree{Root: root}
	if _, err := tree.Files([]string{"../x/**"}); !errors.Is(err, fingerprint.ErrUnhashable) || !strings.Contains(err.Error(), "outside the project") {
		t.Fatalf("parent pattern: %v", err)
	}
	if _, err := tree.Files([]string{"in/**"}); !errors.Is(err, fingerprint.ErrUnhashable) || !strings.Contains(err.Error(), "links outside the project") {
		t.Fatalf("symlink: %v", err)
	}
	if os.Getuid() == 0 {
		return
	}
	if runtime.GOOS == "windows" {
		t.Skip("chmod cannot revoke the owner's read access on Windows")
	}
	if err := os.Chmod(filepath.Join(root, "in", "a.txt"), 0o000); err != nil {
		t.Fatal(err)
	}
	if _, err := tree.Files([]string{"in/a.txt"}); !errors.Is(err, fingerprint.ErrUnhashable) {
		t.Fatalf("unreadable: %v", err)
	}
}

func TestAnIsolatedStepSeesOnlyTrackedFiles(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{"src/a.go": "a", "src/gen.go": "generated, ignored"})
	got, err := fingerprint.Tree{Root: root, Tracked: map[string]bool{"src/a.go": true}}.Files([]string{"src/**"})
	if err != nil || !slices.Equal(paths(got), []string{"src/a.go"}) {
		t.Fatalf("%v %v", paths(got), err)
	}
	pkgs := []gotest.Package{{ImportPath: "m/src", Dir: filepath.Join(root, "src"), Files: []string{"a.go", "gen.go"}, Module: &gotest.Module{Main: true}}}
	if _, _, err := (fingerprint.Tree{Root: root, Tracked: map[string]bool{"src/a.go": true}}).Go("", pkgs); !errors.Is(err, fingerprint.ErrUnhashable) {
		t.Fatalf("an untracked Go file of an isolated step: %v", err)
	}
}

func TestGoHashesLocalPackagesTestdataAndModuleFilesAndNamesVersionedModules(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"go.mod": "module m\n", "go.sum": "", "a/a.go": "package a", "a/a_test.go": "package a", "a/testdata/in.txt": "in",
		"b/b.go": "package b", "unrelated/u.go": "package u",
	})
	pkgs := []gotest.Package{
		{ImportPath: "fmt", Standard: true},
		{ImportPath: "m/a", Dir: filepath.Join(root, "a"), Files: []string{"a.go", "a_test.go"}, Module: &gotest.Module{Main: true, GoMod: filepath.Join(root, "go.mod")}},
		{ImportPath: "m/a.test", TestMain: true, Dir: filepath.Join(root, "a"), Files: []string{"/cache/_testmain.go"}},
		{ImportPath: "x/y", Dir: "/mod/x/y", Files: []string{"y.go"}, Module: &gotest.Module{Path: "x", Version: "v1.2.3"}},
	}
	files, modules, err := fingerprint.Tree{Root: root}.Go("a", pkgs)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a/a.go", "a/a_test.go", "a/testdata/in.txt", "go.mod", "go.sum"}; !slices.Equal(paths(files), want) || !slices.Equal(modules, []string{"x@v1.2.3"}) {
		t.Fatalf("files %v modules %v", paths(files), modules)
	}
	pkgs = append(pkgs, gotest.Package{ImportPath: "m/gone", Dir: filepath.Join(root, "gone"), Files: []string{"gone.go"}})
	if _, _, err := (fingerprint.Tree{Root: root}).Go("", pkgs); !errors.Is(err, fingerprint.ErrUnhashable) {
		t.Fatalf("a listed file that cannot be read: %v", err)
	}
}

func TestInheritedDropsWhatTheStepSetsTheVolatileAndTheIgnored(t *testing.T) {
	environ := []string{"PATH=/bin", "TERM=xterm", "TERM_PROGRAM=x", "SHLVL=2", "CI_RUN=42", "GOFLAGS=-tags=x", "STEP=outer", "INJECT_FAIL=1"}
	got := fingerprint.Inherited(environ, map[string]string{"STEP": "inner"}, []string{"CI_*"})
	if want := []string{"GOFLAGS=-tags=x", "INJECT_FAIL=1", "PATH=/bin"}; !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
}

func TestToolchainKeepsOnlyWhatTheGoCommandReads(t *testing.T) {
	environ := []string{"PATH=/bin", "GOFLAGS=-tags=x", "CGO_ENABLED=0", "CC=gcc", "GITHUB_RUN_ID=7", "TERM=xterm", "STEP=outer", "GOOS=linux"}
	got := fingerprint.Toolchain(environ, map[string]string{"GOOS": "plan9"}, nil)
	if want := []string{"CC=gcc", "CGO_ENABLED=0", "GOFLAGS=-tags=x", "PATH=/bin"}; !slices.Equal(got, want) {
		t.Fatalf("%v", got)
	}
}

func TestDefinitionChangesWithTheStepAndOnlyWithIt(t *testing.T) {
	a := port.Step{ID: "t", Run: []string{"go test ./..."}, Inputs: []string{"**/*.go"}}
	b := a
	b.Timeout = 5
	c := a
	c.Dir = "sub"
	same := a
	same.Run = []string{"go test ./..."}
	if fingerprint.Definition(a) != fingerprint.Definition(same) || fingerprint.Definition(a) == fingerprint.Definition(b) || fingerprint.Definition(a) == fingerprint.Definition(c) {
		t.Fatal("definition digests")
	}
}

func TestGoNamesFilesOfARootReachedThroughASymlink(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	write(t, real, map[string]string{"go.mod": "module m\n", "go.sum": "", "a/a.go": "package a"})
	pkgs := []gotest.Package{{ImportPath: "m/a", Dir: filepath.Join(real, "a"), Files: []string{"a.go"}, Module: &gotest.Module{Main: true}}}
	files, _, err := fingerprint.Tree{Root: link}.Go("a", pkgs)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a/a.go", "go.mod", "go.sum"}; !slices.Equal(paths(files), want) {
		t.Fatalf("files %v, want %v", paths(files), want)
	}
}
