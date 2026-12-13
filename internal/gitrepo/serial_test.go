package gitrepo

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func put(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestTheConcurrentReadEqualsTheSerialReadInEveryRepositoryState(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, dir string) string
	}{
		{"clean", func(t *testing.T, dir string) string {
			t.Helper()
			return dir
		}},
		{"modified", func(t *testing.T, dir string) string {
			t.Helper()
			put(t, dir, "a.go", "package a // edited\n")
			return dir
		}},
		{"untracked", func(t *testing.T, dir string) string {
			t.Helper()
			put(t, dir, "new.go", "package n\n")
			return dir
		}},
		{"ignored go file", func(t *testing.T, dir string) string {
			t.Helper()
			put(t, dir, ".gitignore", "gen.go\n")
			put(t, dir, "gen.go", "package g\n")
			return dir
		}},
		{"subfolder", func(t *testing.T, dir string) string {
			t.Helper()
			return filepath.Join(dir, "sub")
		}},
		{"symlink escape", func(t *testing.T, dir string) string {
			t.Helper()
			if err := os.Symlink(t.TempDir(), filepath.Join(dir, "escape")); err != nil {
				t.Fatal(err)
			}
			return dir
		}},
		{"sparse", func(t *testing.T, dir string) string {
			t.Helper()
			gitIn(t, dir, "sparse-checkout", "set", "sub")
			return dir
		}},
		{"nested repository", func(t *testing.T, dir string) string {
			t.Helper()
			nested := filepath.Join(dir, "inner")
			put(t, nested, "x.go", "package x\n")
			gitIn(t, nested, "init", "-q", "-b", "main")
			gitIn(t, nested, "add", ".")
			gitIn(t, nested, "commit", "-q", "-m", "inner")
			return dir
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			put(t, dir, "a.go", "package a\n")
			put(t, dir, "sub/b.go", "package b\n")
			gitIn(t, dir, "init", "-q", "-b", "main")
			gitIn(t, dir, "add", ".")
			gitIn(t, dir, "commit", "-q", "-m", "base")
			at := c.setup(t, dir)
			got, gotOK := Repo{}.Head(t.Context(), at)
			want, wantOK := Repo{}.Head(t.Context(), at)
			if got != want || gotOK != wantOK {
				t.Fatalf("concurrent %+v %v, serial %+v %v", got, gotOK, want, wantOK)
			}
		})
	}
}

func TestTheConcurrentReadEqualsTheSerialReadWithoutACommitOrARepository(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	unborn := t.TempDir()
	put(t, unborn, "a.go", "package a\n")
	gitIn(t, unborn, "init", "-q", "-b", "main")
	sha256 := t.TempDir()
	put(t, sha256, "a.go", "package a\n")
	gitIn(t, sha256, "init", "-q", "--object-format=sha256", "-b", "main")
	gitIn(t, sha256, "add", ".")
	gitIn(t, sha256, "commit", "-q", "-m", "base")
	for name, dir := range map[string]string{"unborn": unborn, "sha256": sha256, "no repository": t.TempDir()} {
		got, gotOK := Repo{}.Head(t.Context(), dir)
		want, wantOK := Repo{}.Head(t.Context(), dir)
		if got != want || gotOK != wantOK {
			t.Fatalf("%s: concurrent %+v %v, serial %+v %v", name, got, gotOK, want, wantOK)
		}
	}
}
