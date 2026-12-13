package gitrepo_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/gitrepo"
)

func TestAHeadBeforeTheFirstCommitHasNoCommitButStillHasATree(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	write(t, dir, map[string]string{"a.go": "package a\n"})
	git(t, dir, "init", "-q", "-b", "main")
	g, ok := gitrepo.Repo{}.Head(t.Context(), dir)
	if !ok || g.Head != "" || g.Tree == "" || g.TreeError != "" || !g.Dirty {
		t.Fatalf("Head = %+v, %v: an unborn branch has no commit, a hashable tree and uncommitted files", g, ok)
	}
}

func TestADirectoryOutsideGitIsNotARepository(t *testing.T) {
	if _, ok := (gitrepo.Repo{}).Head(t.Context(), t.TempDir()); ok {
		t.Fatal("a plain directory reported as a repository")
	}
}

func TestAHeadSpawnsAtMostFourGitProcesses(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the in-process read is Linux only")
	}
	dir := committed(t, map[string]string{"a.go": "package a\n", "sub/b.go": "package b\n"})
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin, count := t.TempDir(), filepath.Join(t.TempDir(), "count")
	shim := "#!/bin/sh\necho x >> " + count + "\nexec " + real + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	g, ok := gitrepo.Repo{}.Head(t.Context(), dir)
	if !ok || g.Tree == "" || g.Head == "" {
		t.Fatalf("Head = %+v, %v", g, ok)
	}
	data, err := os.ReadFile(count)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), "x"); n > 4 {
		t.Fatalf("a Head read spawned %d git processes, want at most 4", n)
	}
}
