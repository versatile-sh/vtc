package gitrepo_test

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/gitrepo"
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
	if runtime.GOOS != "windows" && before == exec {
		t.Fatalf("trees %q, %q, %q: a mode change must change the tree where the file mode records an executable bit", before, exec, link)
	}
	if exec == link {
		t.Fatalf("trees %q, %q: a new symlink must change the tree", exec, link)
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

func TestAnUntrackedPathEndingInCRIsHashedByItsOwnName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows file names cannot contain a carriage return")
	}
	dir := committed(t, map[string]string{"data": "same\n"})
	write(t, dir, map[string]string{"data\r": "ok\n"})
	before := treeOf(t, dir)
	write(t, dir, map[string]string{"data\r": "bad\n"})
	if after := treeOf(t, dir); before == "" || before == after {
		t.Fatalf("tree %q then %q: other bytes in data\\r must give another tree", before, after)
	}
}

func TestAnUntrackedPathDifferingOnlyInCaseCountsUnderIgnorecase(t *testing.T) {
	dir := committed(t, map[string]string{"data": "same\n"}, "core.ignorecase", "true")
	write(t, dir, map[string]string{"DATA": "ok\n"})
	before := treeOf(t, dir)
	write(t, dir, map[string]string{"DATA": "bad\n"})
	if after := treeOf(t, dir); before == "" || before == after {
		t.Fatalf("tree %q then %q: other bytes in DATA must give another tree", before, after)
	}
}

func TestADirtyTreeHashesToTheTreeGitWouldWrite(t *testing.T) {
	dir := committed(t, map[string]string{"a-b": "1\n", "a.txt": "2\n", "a/x": "3\n", "a0": "4\n", "run.sh": "echo\n"})
	write(t, dir, map[string]string{"a/y": "5\n", "a-c/z": "6\n", "b.txt": "7\n", "a.txt": "8\n"})
	if err := os.Chmod(filepath.Join(dir, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.txt", filepath.Join(dir, "a.link")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_INDEX_FILE", filepath.Join(t.TempDir(), "index"))
	git(t, dir, "add", "-A")
	want := git(t, dir, "write-tree")
	os.Unsetenv("GIT_INDEX_FILE")
	if got := treeOf(t, dir); got != want {
		t.Fatalf("tree %s, want %s as git write-tree gives", got, want)
	}
}

func TestASHA256RepositoryHashesToItsCommittedTree(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	write(t, dir, map[string]string{"a.txt": "a\n", "sub/b.txt": "b\n"})
	git(t, dir, "init", "-q", "--object-format=sha256")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "base")
	if got, want := treeOf(t, dir), git(t, dir, "rev-parse", "HEAD^{tree}"); got != want || len(want) != 64 {
		t.Fatalf("tree %s, want the committed sha256 tree %s", got, want)
	}
}

func TestASubmoduleSortsAsAPlainName(t *testing.T) {
	sub := committed(t, map[string]string{"s.txt": "s\n"})
	dir := committed(t, map[string]string{"m.txt": "m\n", "m-x": "x\n", "m0": "0\n"})
	git(t, dir, "-c", "protocol.file.allow=always", "submodule", "add", "-q", sub, "m")
	git(t, dir, "commit", "-q", "-m", "submodule")
	inner := treeOf(t, filepath.Join(dir, "m"))
	top := filepath.Clean(git(t, dir, "rev-parse", "--path-format=absolute", "--show-toplevel"))
	field := func(s string) string { return fmt.Sprintf("%d:%s", len(s), s) }
	sum := sha256.Sum256([]byte(field(git(t, dir, "rev-parse", "HEAD^{tree}")) + field("nested "+inner+" "+filepath.Join(top, "m"))))
	if got, want := treeOf(t, dir), "nested-"+hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("tree %s, want %s: the root must be the committed tree with the submodule entry", got, want)
	}
	if _, files, ok := (gitrepo.Repo{}).Snapshot(t.Context(), dir); !ok || files[gitrepo.NestedPrefix+"m"] != inner {
		t.Fatalf("snapshot names the submodule by its path in the repository: %v", slices.Sorted(maps.Keys(files)))
	}
}

func TestAnIgnoredGoFileCountsAndOtherIgnoredFilesDoNot(t *testing.T) {
	dir := committed(t, map[string]string{".gitignore": "zz_*\n*.log\nout/\n", "p/p.go": "package p\n"})
	clean := treeOf(t, dir)
	write(t, dir, map[string]string{"run.log": "x\n", "out/gen.go": "package out\n"})
	if got := treeOf(t, dir); got != clean {
		t.Fatalf("tree %q then %q: an ignored log and a file under an ignored folder are outside the tree", clean, got)
	}
	write(t, dir, map[string]string{"p/zz_gen_test.go": "package p\n"})
	one := treeOf(t, dir)
	write(t, dir, map[string]string{"p/zz_gen_test.go": "package p\n\nvar X = 1\n"})
	two := treeOf(t, dir)
	if one == clean || two == one {
		t.Fatalf("trees %q, %q, %q: an ignored Go file and its bytes must count", clean, one, two)
	}
}

func TestAProjectInASubfolderSeesItsUntrackedAndIgnoredGoFiles(t *testing.T) {
	dir := committed(t, map[string]string{".gitignore": "zz_*\n", "sub/a.go": "package a\n"})
	sub := filepath.Join(dir, "sub")
	write(t, dir, map[string]string{"sub/u.txt": "1\n", "sub/zz_g.go": "package a\n"})
	before := treeOf(t, sub)
	for _, f := range []string{"sub/u.txt", "sub/zz_g.go"} {
		write(t, dir, map[string]string{f: "edited\n"})
		after := treeOf(t, sub)
		if after == before {
			t.Fatalf("%s: tree %q stayed: an edit seen from a subfolder must change the tree", f, after)
		}
		before = after
	}
}

func TestIgnoredNamesWithANewlineCannotForgeAnotherFileSet(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows file names cannot contain a newline")
	}
	blob := func(dir, content string) string {
		path := filepath.Join(dir, "blob.tmp")
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		defer os.Remove(path)
		return git(t, dir, "hash-object", path)
	}
	one := committed(t, map[string]string{".gitignore": "x*.go\ny*.go\n", "p.go": "package p\n"})
	id := blob(one, "package two\n")
	forged := "x.go\nignored " + id + " y.go"
	write(t, one, map[string]string{forged: "package one\n"})
	two := committed(t, map[string]string{".gitignore": "x*.go\ny*.go\n", "p.go": "package p\n"})
	write(t, two, map[string]string{"x.go": "package one\n", "y.go": "package two\n"})
	a, b := treeOf(t, one), treeOf(t, two)
	if a == "" || a == b {
		t.Fatalf("trees %q and %q: one file whose name embeds a line and two real files must differ", a, b)
	}
}

func TestTheExecutableBitOfAnIgnoredGoFileCounts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows file modes do not record an executable bit")
	}
	dir := committed(t, map[string]string{".gitignore": "zz_*\n", "p/p.go": "package p\n", "p/zz_g.go": "package p\n"})
	before := treeOf(t, dir)
	if err := os.Chmod(filepath.Join(dir, "p", "zz_g.go"), 0o755); err != nil {
		t.Fatal(err)
	}
	if after := treeOf(t, dir); before == "" || before == after {
		t.Fatalf("tree %q then %q: the executable bit of an ignored Go file must change the tree", before, after)
	}
}

func nextFileTime(t *testing.T) {
	t.Helper()
	probe := filepath.Join(t.TempDir(), "probe")
	var first time.Time
	for range 1 << 20 {
		if err := os.WriteFile(probe, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(probe)
		if err != nil {
			t.Fatal(err)
		}
		if first.IsZero() {
			first = info.ModTime()
		}
		if info.ModTime().After(first) {
			return
		}
	}
	t.Fatal("the file system gives every file the same time")
}

func TestAnEditThatKeepsSizeAndModTimeStillChangesTheTree(t *testing.T) {
	dir := committed(t, map[string]string{"data": "line one\n", "other": "same\n"})
	path := filepath.Join(dir, "data")
	old := time.Now().Add(-time.Hour)
	for _, name := range []string{"data", "other"} {
		if err := os.Chtimes(filepath.Join(dir, name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().Add(time.Hour)
	repo := gitrepo.Repo{Now: func() time.Time { return now }}
	first, _ := repo.Head(t.Context(), dir)
	now = now.Add(3 * time.Second)
	again, _ := repo.Head(t.Context(), dir)
	if first.Tree == "" || again.Tree != first.Tree {
		t.Fatalf("tree %q then %q: an untouched tree must hash the same", first.Tree, again.Tree)
	}
	nextFileTime(t)
	write(t, dir, map[string]string{"data": "line two\n"})
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if after, _ := repo.Head(t.Context(), dir); after.Tree == first.Tree {
		t.Fatalf("tree %q after a same-size edit with the old mtime: it must still be seen", after.Tree)
	}
}

func TestATreeThatCannotBeHashedSaysWhy(t *testing.T) {
	dir := committed(t, map[string]string{"data": "x\n"})
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "escape")); err != nil {
		t.Fatal(err)
	}
	g, ok := gitrepo.Repo{}.Head(t.Context(), dir)
	if !ok || g.Tree != "" || g.TreeError == "" {
		t.Fatalf("Head = %+v, %v: a tree that cannot be hashed must leave Tree empty and say why in TreeError", g, ok)
	}
}
