package gitrepo

import (
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func isolateGit(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "GIT_") {
			t.Setenv(name, value)
			_ = os.Unsetenv(name)
		}
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func putFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func repo(t *testing.T, files map[string]string, initArgs ...string) string {
	t.Helper()
	isolateGit(t)
	dir := t.TempDir()
	putFiles(t, dir, files)
	run(t, dir, append([]string{"init", "-q", "-b", "main"}, initArgs...)...)
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "-q", "-m", "init")
	return dir
}

func files(l []string) []string {
	return slices.DeleteFunc(slices.Clone(l), func(p string) bool { return strings.HasSuffix(p, "/") })
}

func agree(t *testing.T, dir string, wantNative bool) {
	t.Helper()
	got, err := native(dir, time.Now(), os.Environ(), "")
	if err != nil {
		if wantNative || !errors.Is(err, errFallback) {
			t.Fatalf("in-process read of %s fell back: %v", dir, err)
		}
	} else {
		if !wantNative {
			t.Fatalf("in-process read of %s was expected to fall back", dir)
		}
		wl, err := status(t.Context(), dir, ignoreState)
		if err != nil {
			t.Fatal(err)
		}
		gl := got.native.list
		top, prefix, f, err := layout(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		gtop, gprefix, gf := got.native.top, got.native.prefix, got.native.f
		wantPaths, _, _ := listed(t.Context(), top)
		wantHead := strings.TrimSpace(run(t, dir, "rev-parse", "--short", "HEAD"))
		switch {
		case got.head != wantHead:
			t.Fatalf("head %q, git %q", got.head, wantHead)
		case gtop != top || gprefix != prefix || gf.name != f.name:
			t.Fatalf("layout %q %q %s, git %q %q %s", gtop, gprefix, gf.name, top, prefix, f.name)
		case gl.dirty != wl.dirty:
			t.Fatalf("dirty %v, git %v (git untracked %q, ignored %q)", gl.dirty, wl.dirty, wl.untracked, wl.ignored)
		case !slices.Equal(gl.untracked, wl.untracked):
			t.Fatalf("untracked %q, git %q", gl.untracked, wl.untracked)
		case !slices.Equal(files(gl.ignored), files(wl.ignored)):
			t.Fatalf("ignored %q, git %q", files(gl.ignored), files(wl.ignored))
		case !slices.Equal(got.native.paths, wantPaths):
			t.Fatalf("paths %q, git %q", got.native.paths, wantPaths)
		}
	}
	fast, _ := Repo{Now: time.Now, Environ: os.Environ()}.Head(t.Context(), dir)
	slow, _ := Repo{}.Head(t.Context(), dir)
	if fast != slow {
		t.Fatalf("Head in process %+v, through git %+v", fast, slow)
	}
	fastGit, fastFiles, _ := Repo{Now: time.Now, Environ: os.Environ()}.Snapshot(t.Context(), dir)
	slowGit, slowFiles, _ := Repo{}.Snapshot(t.Context(), dir)
	if fastGit != slowGit || !maps.Equal(fastFiles, slowFiles) {
		t.Fatalf("Snapshot in process %+v %q, through git %+v %q", fastGit, fastFiles, slowGit, slowFiles)
	}
}

func TestTheInProcessReadAgreesWithGitOnACleanTree(t *testing.T) {
	skipUnlessNative(t)
	dir := repo(t, map[string]string{
		"a.go": "package a\n", "sub/b.go": "package sub\n", "sub/deep/c.txt": "c\n", "run.sh": "#!/bin/sh\n",
		".gitignore":     "*.log\n/build/\nvendor\n!keep.log\nsub/**/gen_*.go\n*.[ab]\n[._]*.s[a-w][a-z]\n",
		"sub/.gitignore": "local.go\n!a.log\n", "dot/.x": "x",
	})
	if err := os.Chmod(filepath.Join(dir, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.go", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "-q", "-m", "more")
	agree(t, dir, true)
	putFiles(t, dir, map[string]string{
		"x.log": "1", "keep.log": "2", "build/out.go": "package b\n", "vendor/v.go": "package v\n", "sub/a.log": "3",
		"sub/local.go": "package sub\n", "sub/deep/gen_x.go": "package deep\n", "new/n.go": "package n\n", "z.a": "z",
		".swp.sab": "s", "sub/deep/more/gen_y.go": "package more\n",
	})
	agree(t, dir, true)
	putFiles(t, filepath.Join(dir, ".config"), nil)
	putFiles(t, os.Getenv("XDG_CONFIG_HOME"), map[string]string{"git/ignore": "**/.claude/settings.local.json\n*.tmp\n"})
	putFiles(t, dir, map[string]string{".claude/settings.local.json": "{}", "t.tmp": "t", "sub/.claude/settings.local.json": "{}"})
	putFiles(t, dir, map[string]string{".git/info/exclude": "new/\n"})
	agree(t, dir, true)
}

func TestTheInProcessReadAgreesWithGitOnAChangedTree(t *testing.T) {
	skipUnlessNative(t)
	base := map[string]string{"a.go": "package a\n", "b.go": "package b\n", "c/c.go": "package c\n", "d.txt": "d\n"}
	for name, change := range map[string]func(t *testing.T, dir string){
		"edit": func(t *testing.T, dir string) {
			t.Helper()
			putFiles(t, dir, map[string]string{"a.go": "package a // x\n"})
		},
		"same size edit": func(t *testing.T, dir string) {
			t.Helper()
			putFiles(t, dir, map[string]string{"a.go": "package z\n"})
		},
		"touch only": func(t *testing.T, dir string) {
			t.Helper()

			later := time.Now().Add(-time.Hour)
			if err := os.Chtimes(filepath.Join(dir, "a.go"), later, later); err != nil {
				t.Fatal(err)
			}
		},
		"delete": func(t *testing.T, dir string) {
			t.Helper()
			_ = os.Remove(filepath.Join(dir, "c/c.go"))
		},
		"chmod": func(t *testing.T, dir string) {
			t.Helper()
			_ = os.Chmod(filepath.Join(dir, "b.go"), 0o755)
		},
		"untracked": func(t *testing.T, dir string) {
			t.Helper()
			putFiles(t, dir, map[string]string{"n/new.go": "package n\n"})
		},
		"to symlink": func(t *testing.T, dir string) {
			t.Helper()

			_ = os.Remove(filepath.Join(dir, "d.txt"))
			_ = os.Symlink("a.go", filepath.Join(dir, "d.txt"))
		},
		"staged edit": func(t *testing.T, dir string) {
			t.Helper()
			putFiles(t, dir, map[string]string{"a.go": "package q\n"})
			run(t, dir, "add", "a.go")
		},
		"staged edit undone on disk": func(t *testing.T, dir string) {
			t.Helper()
			putFiles(t, dir, map[string]string{"a.go": "package q\n"})
			run(t, dir, "add", "a.go")
			putFiles(t, dir, map[string]string{"a.go": "package a\n"})
		},
		"staged and edited again": func(t *testing.T, dir string) {
			t.Helper()
			putFiles(t, dir, map[string]string{"c/c.go": "package q\n"})
			run(t, dir, "add", "-A")
			putFiles(t, dir, map[string]string{"c/c.go": "package r\n"})
		},
		"staged new file": func(t *testing.T, dir string) {
			t.Helper()
			putFiles(t, dir, map[string]string{"c/deep/n.go": "package n\n", "c-d": "x"})
			run(t, dir, "add", "-A")
		},
		"staged removal": func(t *testing.T, dir string) {
			t.Helper()
			run(t, dir, "rm", "-q", "c/c.go")
		},
		"staged removal of a file still there": func(t *testing.T, dir string) {
			t.Helper()
			run(t, dir, "rm", "-q", "--cached", "c/c.go")
		},
		"staged mode": func(t *testing.T, dir string) {
			t.Helper()
			run(t, dir, "update-index", "--chmod=+x", "b.go")
		},
		"staged, then unstaged": func(t *testing.T, dir string) {
			t.Helper()
			putFiles(t, dir, map[string]string{"a.go": "package q\n"})
			run(t, dir, "add", "a.go")
			run(t, dir, "reset", "-q")
		},
		"staged on a packed repository": func(t *testing.T, dir string) {
			t.Helper()
			run(t, dir, "gc", "-q")
			putFiles(t, dir, map[string]string{"a.go": "package q\n"})
			run(t, dir, "add", "a.go")
		},
		"state folder": func(t *testing.T, dir string) {
			t.Helper()
			putFiles(t, dir, map[string]string{".vtc/x": "x", ".vtc/y": "y"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := repo(t, base)
			agree(t, dir, true)
			change(t, dir)
			agree(t, dir, true)
		})
	}
}

func TestTheInProcessReadFallsBackOnWhatItDoesNotRead(t *testing.T) {
	skipUnlessNative(t)
	base := map[string]string{"a.go": "package a\n", "b.go": "package b\n"}
	for name, c := range map[string]struct {
		change func(t *testing.T, dir string)
	}{
		"staged removal of the state folder": {func(t *testing.T, dir string) {
			t.Helper()
			putFiles(t, dir, map[string]string{".vtc/x": "x"})
			run(t, dir, "add", "-A")
			run(t, dir, "commit", "-q", "-m", "state")
			run(t, dir, "rm", "-r", "-q", "--cached", ".vtc")
		}},
		"staged state folder": {func(t *testing.T, dir string) {
			t.Helper()
			putFiles(t, dir, map[string]string{".vtc/x": "x"})
			run(t, dir, "add", "-A")
		}},
		"intent to add": {func(t *testing.T, dir string) {
			t.Helper()

			putFiles(t, dir, map[string]string{"n.go": "package n\n"})
			run(t, dir, "add", "-N", "n.go")
		}},
		"skip worktree": {func(t *testing.T, dir string) {
			t.Helper()
			run(t, dir, "update-index", "--skip-worktree", "a.go")
		}},
		"assume valid": {func(t *testing.T, dir string) {
			t.Helper()
			run(t, dir, "update-index", "--assume-unchanged", "a.go")
		}},
		"split index": {func(t *testing.T, dir string) {
			t.Helper()
			run(t, dir, "update-index", "--split-index")
		}},
		"core.abbrev": {func(t *testing.T, dir string) {
			t.Helper()
			run(t, dir, "config", "core.abbrev", "12")
		}},
		"include": {func(t *testing.T, dir string) {
			t.Helper()
			run(t, dir, "config", "include.path", "/dev/null")
		}},
		"sparse checkout": {func(t *testing.T, dir string) {
			t.Helper()
			run(t, dir, "config", "core.sparseCheckout", "true")
		}},
		"filter attribute": {func(t *testing.T, dir string) {
			t.Helper()

			putFiles(t, dir, map[string]string{".gitattributes": "*.go filter=x\n"})
		}},
		"nested repository": {func(t *testing.T, dir string) {
			t.Helper()

			putFiles(t, dir, map[string]string{"inner/x.go": "package x\n"})
			run(t, filepath.Join(dir, "inner"), "init", "-q")
		}},
		"git variable": {func(t *testing.T, dir string) {
			t.Helper()
			t.Setenv("GIT_INDEX_FILE", filepath.Join(dir, ".git", "index"))
		}},
		"multi-pack index": {func(t *testing.T, dir string) {
			t.Helper()

			run(t, dir, "repack", "-adq")
			run(t, dir, "multi-pack-index", "write")
		}},
		"bad pattern": {func(t *testing.T, dir string) {
			t.Helper()

			putFiles(t, dir, map[string]string{".gitignore": "[unclosed\n", "u.go": "u"})
		}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := repo(t, base)
			c.change(t, dir)
			agree(t, dir, false)
		})
	}
}

func TestTheInProcessReadAgreesWithGitOnRepositoryLayouts(t *testing.T) {
	skipUnlessNative(t)
	t.Run("sha256", func(t *testing.T) {
		agree(t, repo(t, map[string]string{"a.go": "package a\n"}, "--object-format=sha256"), true)
	})
	t.Run("index version 4 and packed refs", func(t *testing.T) {
		dir := repo(t, map[string]string{"a.go": "package a\n", "deep/er/b.go": "package b\n", "deep/er/c.go": "package c\n"})
		run(t, dir, "update-index", "--index-version", "4")
		run(t, dir, "pack-refs", "--all")
		run(t, dir, "gc", "-q")
		agree(t, dir, true)
	})
	t.Run("detached head in a subfolder", func(t *testing.T) {
		dir := repo(t, map[string]string{"a.go": "package a\n", "sub/b.go": "package b\n"})
		run(t, dir, "checkout", "-q", "--detach")
		agree(t, filepath.Join(dir, "sub"), true)
	})
	t.Run("linked worktree", func(t *testing.T) {
		dir := repo(t, map[string]string{"a.go": "package a\n"})
		wt := filepath.Join(t.TempDir(), "wt")
		run(t, dir, "worktree", "add", "-q", wt)
		putFiles(t, wt, map[string]string{"n.go": "package n\n"})
		agree(t, wt, true)
	})
	t.Run("abbreviation extended by a loose object", func(t *testing.T) {
		dir := repo(t, map[string]string{"a.go": "package a\n"})
		head := run(t, dir, "rev-parse", "HEAD")
		twin := head[:9] + strings.Repeat("0", len(head)-9)
		if twin == head {
			twin = head[:9] + strings.Repeat("1", len(head)-9)
		}
		putFiles(t, filepath.Join(dir, ".git", "objects"), map[string]string{twin[:2] + "/" + twin[2:]: ""})
		agree(t, dir, true)
	})
	t.Run("abbreviation of a large pack", func(t *testing.T) {
		dir := repo(t, map[string]string{"a.go": "package a\n"})
		var b strings.Builder
		for i := range 17000 {
			fmt.Fprintf(&b, "blob\ndata %d\n%d\n", len(fmt.Sprint(i))+1, i)
		}
		cmd := exec.Command("git", "fast-import", "--quiet")
		cmd.Dir, cmd.Stdin = dir, strings.NewReader(b.String())
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		if n := len(run(t, dir, "rev-parse", "--short", "HEAD")); n < 8 {
			t.Fatalf("the abbreviation is %d long, the test needs a longer one", n)
		}
		agree(t, dir, true)
	})
}

func TestTheInProcessReadAgreesWithGitOnRandomTreesAndIgnoreRules(t *testing.T) {
	skipUnlessNative(t)
	names := []string{"a", "b", "ab", "c.go", "x", "aa.go", ".h", "b c", "go.mod", "z_test.go", "]", "1_", "a ", "A"}
	atoms := []string{"*", "?", "**", "a", "b", "ab", ".go", "[ab]", "[!a]", "[a-c]", "x", "c", "\\a", "*a*", "a*", "[[:alpha:]]", "[]a]", "[^b]", "[[:digit:]_]", "*.go ", "\\ "}
	seed := uint64(time.Now().UnixNano())
	rng := rand.New(rand.NewPCG(seed, 7))
	for iter := range 40 {
		files := map[string]string{}
		for range 4 + rng.IntN(10) {
			depth := rng.IntN(3)
			var parts []string
			for range depth + 1 {
				parts = append(parts, names[rng.IntN(len(names))])
			}
			files[strings.Join(parts, "/")] = "v"
		}
		clean := map[string]string{}
		for p, v := range files {
			ok := true
			for q := range files {
				if strings.HasPrefix(q, p+"/") || strings.HasPrefix(p, q+"/") {
					ok = false
				}
			}
			if ok {
				clean[p] = v
			}
		}
		var rules []string
		for range 1 + rng.IntN(5) {
			var r strings.Builder
			if rng.IntN(5) == 0 {
				r.WriteString("!")
			}
			if rng.IntN(4) == 0 {
				r.WriteString("/")
			}
			for i := range 1 + rng.IntN(3) {
				if i > 0 && rng.IntN(2) == 0 {
					r.WriteString("/")
				}
				r.WriteString(atoms[rng.IntN(len(atoms))])
			}
			if rng.IntN(4) == 0 {
				r.WriteString("/")
			}
			rules = append(rules, r.String())
		}
		tracked := map[string]string{"keep.go": "package k\n"}
		dir := repo(t, tracked)
		putFiles(t, dir, clean)
		putFiles(t, dir, map[string]string{".gitignore": strings.Join(rules, "\n") + "\n"})
		if rng.IntN(2) == 0 {
			for p := range clean {
				if strings.Contains(p, "/") && rng.IntN(2) == 0 {
					sub := filepath.Dir(filepath.Join(dir, p))
					putFiles(t, sub, map[string]string{".gitignore": rules[rng.IntN(len(rules))] + "\n"})
					break
				}
			}
		}
		t.Run(fmt.Sprintf("seed %d iteration %d", seed, iter), func(t *testing.T) {
			agree(t, dir, true)
		})
	}
}

func TestACachedTreeIsReadWithNoGitProcess(t *testing.T) {
	skipUnlessNative(t)
	dir := repo(t, map[string]string{"a.go": "package a\n", "sub/b.go": "package b\n", ".gitignore": "*.log\n"})
	putFiles(t, dir, map[string]string{"x.log": "x", "n.go": "package n\n"})
	want, ok := Repo{}.Head(t.Context(), dir)
	if !ok || want.Tree == "" {
		t.Fatalf("git read %+v", want)
	}
	bin := t.TempDir()
	calls := filepath.Join(bin, "calls")
	putFiles(t, bin, map[string]string{"git": "#!/bin/sh\necho \"$@\" >> " + calls + "\nexit 1\n"})
	if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	got, ok := Repo{Now: time.Now, Environ: os.Environ()}.Head(t.Context(), dir)
	if logged, _ := os.ReadFile(calls); len(logged) > 0 {
		t.Fatalf("a cached tree started git:\n%s", logged)
	}
	if !ok || got != want {
		t.Fatalf("in process %+v, git %+v", got, want)
	}
}

func TestASnapshotWithIgnoredFoldersIsReadWithNoGitProcess(t *testing.T) {
	skipUnlessNative(t)
	dir := repo(t, map[string]string{"a.go": "package a\n", ".gitignore": "*.log\n/build/\n"})
	putFiles(t, dir, map[string]string{"x.log": "x", "build/out": "1", "build/deep/out.go": "package b\n", "sub/y.log": "y", "n.go": "package n\n"})
	agree(t, dir, true)
	wantGit, want, ok := Repo{}.Snapshot(t.Context(), dir)
	if !ok || want["build/deep/out.go"] == "" || want["x.log"] == "" {
		t.Fatalf("git read %+v %q", wantGit, want)
	}
	t.Setenv("PATH", t.TempDir())
	got, files, ok := Repo{Now: time.Now, Environ: os.Environ()}.Snapshot(t.Context(), dir)
	if !ok || got != wantGit || !maps.Equal(files, want) {
		t.Fatalf("with no git on PATH: %+v %q, want %+v %q", got, files, wantGit, want)
	}
}

func TestANestedRepositoryInAnIgnoredFolderIsLeftToGit(t *testing.T) {
	skipUnlessNative(t)
	dir := repo(t, map[string]string{"a.go": "package a\n", ".gitignore": "/build/\n"})
	putFiles(t, dir, map[string]string{"build/out": "1", "build/inner/x.go": "package x\n"})
	run(t, filepath.Join(dir, "build", "inner"), "init", "-q")
	fast, fastFiles, _ := Repo{Now: time.Now, Environ: os.Environ()}.Snapshot(t.Context(), dir)
	slow, slowFiles, _ := Repo{}.Snapshot(t.Context(), dir)
	if fast != slow || !maps.Equal(fastFiles, slowFiles) {
		t.Fatalf("Snapshot %+v %q, through git %+v %q", fast, fastFiles, slow, slowFiles)
	}
}

func TestAVariableOnlyTheNetworkReadsKeepsTheReadInProcess(t *testing.T) {
	skipUnlessNative(t)
	dir := repo(t, map[string]string{"a.go": "package a\n", ".gitignore": "*.log\n"})
	putFiles(t, dir, map[string]string{"x.log": "x", "n.go": "package n\n"})
	for name, value := range map[string]string{
		"GIT_SSL_CAINFO": "/etc/ssl/ca.pem", "GIT_SSL_NO_VERIFY": "1", "GIT_PROXY_SSL_CAINFO": "/etc/ssl/ca.pem", "GIT_SSH_VARIANT": "ssh",
		"GIT_HTTP_USER_AGENT": "x", "GIT_ALLOW_PROTOCOL": "https", "GIT_MERGE_AUTOEDIT": "no", "GIT_OPTIONAL_LOCKS": "0",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, value)
			agree(t, dir, true)
		})
	}
}

func TestAnEditThatKeepsTheSizeAndTheModifiedTimeChangesTheTree(t *testing.T) {
	skipUnlessNative(t)
	dir := repo(t, map[string]string{"a.go": "package a\n"})
	file := filepath.Join(dir, "a.go")
	before, _ := Repo{Now: time.Now, Environ: os.Environ()}.Head(t.Context(), dir)
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	putFiles(t, dir, map[string]string{"a.go": "package b\n"})
	if err := os.Chtimes(file, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	after, _ := Repo{Now: time.Now, Environ: os.Environ()}.Head(t.Context(), dir)
	if after.Tree == before.Tree || !after.Dirty {
		t.Fatalf("an edited input kept the tree %s (dirty %v): a stale result could be served", after.Tree, after.Dirty)
	}
	agree(t, dir, true)
}

func TestAnAgedTreeReusesTheIndexBlobIdsAndStillAgreesWithGit(t *testing.T) {
	skipUnlessNative(t)
	isolateGit(t)
	dir := t.TempDir()
	putFiles(t, dir, map[string]string{"a.go": "package a\n", "b.go": "package b\n", "c/c.go": "package c\n", "d.txt": "d\n", ".gitattributes": "* text=auto\n*.go text eol=lf\n"})
	time.Sleep(2100 * time.Millisecond)
	run(t, dir, "init", "-q", "-b", "main")
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "-q", "-m", "init")
	agree(t, dir, true)
	snap, err := native(dir, time.Now(), os.Environ(), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"a.go", "b.go", "c/c.go", "d.txt"} {
		if _, ok := snap.native.known[p]; !ok {
			t.Fatalf("%s is older than the racy margin and its stat matches the index, so its blob id must come from the index", p)
		}
	}
	putFiles(t, dir, map[string]string{"a.go": "package z\n", "n.go": "package n\n"})
	if err := os.Chmod(filepath.Join(dir, "d.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	agree(t, dir, true)
	snap, err = native(dir, time.Now(), os.Environ(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := snap.native.known["b.go"]; !ok {
		t.Fatal("an untouched entry must still reuse its index blob id")
	}
	if _, ok := snap.native.known["a.go"]; ok {
		t.Fatal("an edited entry must never reuse its index blob id")
	}
}

func skipUnlessNative(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the in-process read is Linux only; other systems read through git")
	}
}

func TestThePrefixReadInProcessEqualsGitsAtTheTopAndInASubfolder(t *testing.T) {
	skipUnlessNative(t)
	dir := repo(t, map[string]string{"a.go": "package a\n", "sub/deep/b.go": "package b\n"})
	r := Repo{Now: time.Now, Environ: os.Environ()}
	for _, d := range []string{dir, filepath.Join(dir, "sub"), filepath.Join(dir, "sub", "deep")} {
		got, err := r.Prefix(t.Context(), d)
		if err != nil {
			t.Fatal(err)
		}
		if want := strings.TrimSpace(run(t, d, "rev-parse", "--show-prefix")); got != want {
			t.Fatalf("prefix of %s: got %q, git says %q", d, got, want)
		}
		if _, ok := r.prefixInProcess(d); !ok {
			t.Fatalf("prefix of %s fell back to git", d)
		}
	}
	if _, ok := r.prefixInProcess(t.TempDir()); ok {
		t.Fatal("a folder outside any repository was answered in process")
	}
}

func TestThePrefixReadInProcessAgreesWithGitOrAsksGit(t *testing.T) {
	skipUnlessNative(t)
	cases := []struct {
		name     string
		fallback bool
		setup    func(t *testing.T) string
	}{
		{"core.worktree points to a subfolder", true, func(t *testing.T) string {
			t.Helper()
			dir := repo(t, map[string]string{"sub/x/a.go": "package a\n"})
			run(t, dir, "config", "core.worktree", filepath.Join(dir, "sub"))
			return filepath.Join(dir, "sub", "x")
		}},
		{"core.bare is true", true, func(t *testing.T) string {
			t.Helper()
			dir := repo(t, map[string]string{"x/a.go": "package a\n"})
			run(t, dir, "config", "core.bare", "true")
			return filepath.Join(dir, "x")
		}},
		{"a bare repository inside the work tree", true, func(t *testing.T) string {
			t.Helper()
			dir := repo(t, map[string]string{"x/a.go": "package a\n"})
			run(t, dir, "init", "-q", "--bare", filepath.Join(dir, "x", "inner.git"))
			return filepath.Join(dir, "x", "inner.git", "refs")
		}},
		{"the folder is inside .git", true, func(t *testing.T) string {
			t.Helper()
			dir := repo(t, map[string]string{"x/a.go": "package a\n"})
			return filepath.Join(dir, ".git", "refs")
		}},
		{"linked worktree", false, func(t *testing.T) string {
			t.Helper()
			dir := repo(t, map[string]string{"x/a.go": "package a\n"})
			wt := filepath.Join(t.TempDir(), "wt")
			run(t, dir, "worktree", "add", "-q", "--detach", wt)
			return filepath.Join(wt, "x")
		}},
		{"submodule checkout", false, func(t *testing.T) string {
			t.Helper()
			sub := repo(t, map[string]string{"y/b.go": "package b\n"})
			dir := repo(t, map[string]string{"top.go": "package top\n"})
			run(t, dir, "-c", "protocol.file.allow=always", "submodule", "add", "-q", sub, "s")
			return filepath.Join(dir, "s", "y")
		}},
		{"symlinked folder", false, func(t *testing.T) string {
			t.Helper()
			dir := repo(t, map[string]string{"x/a.go": "package a\n"})
			link := filepath.Join(t.TempDir(), "link")
			if err := os.Symlink(filepath.Join(dir, "x"), link); err != nil {
				t.Fatal(err)
			}
			return link
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := c.setup(t)
			got, ok := Repo{Now: time.Now, Environ: os.Environ()}.prefixInProcess(d)
			if c.fallback {
				if ok {
					t.Fatalf("answered %q in process, want a fallback to git", got)
				}
				return
			}
			cmd := exec.Command("git", "rev-parse", "--show-prefix")
			cmd.Dir = d
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("git rev-parse --show-prefix: %v", err)
			}
			if want := strings.TrimSpace(string(out)); ok && got != want {
				t.Fatalf("in process %q, git %q", got, want)
			}
		})
	}
}

func TestATrackedFileRemovedAfterItsHashMakesTheTreeDirty(t *testing.T) {
	skipUnlessNative(t)
	dir := repo(t, map[string]string{"a.go": "package a\n", "b.go": "package b\n"})
	gone := filepath.Join(dir, "a.go")
	removed := false
	hashBlob = func(f format, e entry, buf []byte) ([]byte, error) {
		sha, err := blob(f, e, buf)
		if e.file == gone {
			removed = os.Remove(gone) == nil
		}
		return sha, err
	}
	t.Cleanup(func() { hashBlob = blob })
	snap, err := native(dir, time.Now(), os.Environ(), "")
	if err != nil {
		t.Fatalf("a file removed after its hash fell back: %v", err)
	}
	if !removed {
		t.Fatal("a.go was not hashed in the second pass, so the test did not reach it")
	}
	if !snap.native.list.dirty {
		t.Fatal("a tracked file removed after its hash left the tree clean")
	}
}

func TestAnIndexWithoutATreeExtensionBuildsItsRootOnceAndItMatchesHeadsTree(t *testing.T) {
	isolateGit(t)
	dir := t.TempDir()
	run(t, dir, "init", "-q")
	files := map[string]string{}
	for i := range 300 {
		files[fmt.Sprintf("p%d/q%d.go", i%7, i)] = "package p\n"
	}
	putFiles(t, dir, files)
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "-q", "-m", "base")
	run(t, dir, "rm", "-r", "--cached", "-q", ".")
	run(t, dir, "add", "-A")
	data, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	f := formats["sha1"]
	first, err := parseIndex(data, f)
	if err != nil {
		t.Fatal(err)
	}
	if want := run(t, dir, "rev-parse", "HEAD^{tree}"); fmt.Sprintf("%x", first.root) != want {
		t.Fatalf("root %x, want HEAD's tree %s", first.root, want)
	}
	if allocs := testing.AllocsPerRun(5, func() {
		if _, err := parseIndex(data, f); err != nil {
			t.Fatal(err)
		}
	}); allocs > 2*300 {
		t.Fatalf("parsing the same index again made %v allocations, want the root reused", allocs)
	}
}
