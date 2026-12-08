package gitrepo_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/versatile-sh/shinsoku/gitrepo"
)

func treeOf(t *testing.T, dir string) string {
	t.Helper()
	g, ok := gitrepo.Repo{}.Head(t.Context(), dir)
	if !ok {
		t.Fatalf("%s is not a repository", dir)
	}
	return g.Tree
}

func committed(t *testing.T, files map[string]string, config ...string) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	write(t, dir, files)
	git(t, dir, "init", "-q", "-b", "main")
	for i := 0; i+1 < len(config); i += 2 {
		git(t, dir, "config", config[i], config[i+1])
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "base")
	return dir
}

func TestTheTreeHashesTheBytesOnDiskWhateverGitWouldFilter(t *testing.T) {
	cases := map[string]struct {
		files  map[string]string
		config []string
		edit   string
	}{
		"an eol attribute":    {map[string]string{".gitattributes": "data text eol=lf\n", "data": "line\n"}, nil, "line\r\n"},
		"core.autocrlf":       {map[string]string{"data": "line\n"}, []string{"core.autocrlf", "true"}, "line\r\n"},
		"an ident attribute":  {map[string]string{".gitattributes": "data ident\n", "data": "$Id$\n"}, nil, "$Id: 0123456789abcdef0123456789abcdef01234567 $\n"},
		"a clean filter":      {map[string]string{".gitattributes": "data filter=strip\n", "data": "line\n"}, []string{"filter.strip.clean", "tr -d X"}, "liXne\n"},
		"info/attributes eol": {map[string]string{"data": "line\n"}, nil, "line\r\n"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			dir := committed(t, c.files, c.config...)
			if name == "info/attributes eol" {
				write(t, dir, map[string]string{".git/info/attributes": "* text eol=lf\n"})
			}
			before := treeOf(t, dir)
			write(t, dir, map[string]string{"data": c.edit})
			after := treeOf(t, dir)
			if before == "" || before == after {
				t.Fatalf("tree %q then %q: other bytes on disk must give another tree", before, after)
			}
			write(t, dir, map[string]string{"data": c.files["data"]})
			if again := treeOf(t, dir); again != before {
				t.Fatalf("tree %q then %q: the same bytes must give the same tree", before, again)
			}
		})
	}
}

func TestALyingFsmonitorHookCannotHideAnEdit(t *testing.T) {
	dir := committed(t, map[string]string{"data": "line one\n"})
	hook := filepath.Join(t.TempDir(), "fsmonitor")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nprintf 'token\\0'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "config", "core.fsmonitor", hook)
	git(t, dir, "config", "core.untrackedCache", "true")
	git(t, dir, "status", "--porcelain")
	before := treeOf(t, dir)
	write(t, dir, map[string]string{"data": "line two\n"})
	if after := treeOf(t, dir); before == "" || before == after {
		t.Fatalf("tree %q then %q: an fsmonitor hook that reports nothing changed must not hide an edit", before, after)
	}
}

func TestTheExecutableBitAndSymlinksCount(t *testing.T) {
	dir := committed(t, map[string]string{"run.sh": "echo\n", "target": "t\n"})
	before := treeOf(t, dir)
	if err := os.Chmod(filepath.Join(dir, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	exec := treeOf(t, dir)
	if err := os.Symlink("target", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	link := treeOf(t, dir)
	if before == exec || exec == link {
		t.Fatalf("trees %q, %q, %q: a mode change and a new symlink must each change the tree", before, exec, link)
	}
}

func TestACleanTreeHashesToItsCommittedTree(t *testing.T) {
	dir := committed(t, map[string]string{"a.txt": "a\n", "sub/b.txt": "b\n", ".gitignore": "ignored\n", "ignored": "x\n"})
	if got, want := treeOf(t, dir), git(t, dir, "rev-parse", "HEAD^{tree}"); got != want {
		t.Fatalf("tree %s, want the committed tree %s", got, want)
	}
}

func TestASparseCheckoutStaysUnproven(t *testing.T) {
	dir := committed(t, map[string]string{"a/a.txt": "a\n", "b/b.txt": "b\n"})
	git(t, dir, "sparse-checkout", "set", "a")
	if got := treeOf(t, dir); got != "" {
		t.Fatalf("tree %q: a sparse checkout lacks files on disk, so its tree is unproven", got)
	}
}
