package gitrepo_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/gitrepo"
	"github.com/versatile-sh/vtc/port"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	base := []string{"-C", dir, "-c", "user.email=vtc@example.com", "-c", "user.name=vtc", "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false", "-c", "init.defaultBranch=main"}
	out, err := exec.CommandContext(t.Context(), "git", append(base, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func repo(t *testing.T) (dir, base string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir = t.TempDir()
	write(t, dir, map[string]string{"keep.txt": "1\n", "rename-me.txt": "r\n", "delete-me.txt": "d\n", "sub/x.txt": "x\n", ".gitignore": "ignored.txt\n"})
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "base")
	base = git(t, dir, "rev-parse", "HEAD")
	git(t, dir, "switch", "-q", "-c", "feature")
	git(t, dir, "switch", "-q", "main")
	write(t, dir, map[string]string{"main-only.txt": "m\n"})
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "main moves on")
	git(t, dir, "switch", "-q", "feature")
	write(t, dir, map[string]string{"committed.txt": "c\n"})
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "feature work")
	git(t, dir, "mv", "rename-me.txt", "renamed.txt")
	git(t, dir, "commit", "-q", "-m", "rename")
	write(t, dir, map[string]string{"staged.txt": "s\n", "keep.txt": "2\n", "untracked.txt": "u\n", "ignored.txt": "i\n", "sub/y.txt": "y\n"})
	git(t, dir, "add", "staged.txt")
	if err := os.Remove(filepath.Join(dir, "delete-me.txt")); err != nil {
		t.Fatal(err)
	}
	return dir, base
}

func TestChangesSinceTheMergeBase(t *testing.T) {
	dir, base := repo(t)
	got, err := gitrepo.Repo{}.Changes(t.Context(), dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"committed.txt", "delete-me.txt", "keep.txt", "rename-me.txt", "renamed.txt", "staged.txt", "sub/y.txt", "untracked.txt"}
	if got.Base != base || got.Unknown != "" || !slices.Equal(got.Files, want) {
		t.Fatalf("got %+v\nwant base %s files %v", got, base, want)
	}
}

func TestChangesAreRelativeToTheProjectFolder(t *testing.T) {
	dir, _ := repo(t)
	got, err := gitrepo.Repo{}.Changes(t.Context(), filepath.Join(dir, "sub"), "main")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got.Files, "y.txt") || !slices.Contains(got.Files, "../keep.txt") {
		t.Fatalf("files %v", got.Files)
	}
}

func TestChangesNameTheFilesGitWasToldNotToWatch(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"assumed.txt", "skipped.txt", "absent.txt", "plain.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "init")
	git(t, dir, "update-index", "--assume-unchanged", "assumed.txt")
	git(t, dir, "update-index", "--skip-worktree", "skipped.txt", "absent.txt")
	if err := os.Remove(filepath.Join(dir, "absent.txt")); err != nil {
		t.Fatal(err)
	}
	got, err := gitrepo.Repo{}.Changes(t.Context(), dir, "main")
	if want := []string{"assumed.txt", "skipped.txt"}; err != nil || !slices.Equal(got.Files, want) {
		t.Fatalf("files %v, %v, want %v", got.Files, err, want)
	}
}

func TestUnknownRevisionIsInvalid(t *testing.T) {
	dir, _ := repo(t)
	_, err := gitrepo.Repo{}.Changes(t.Context(), dir, "no-such-branch")
	if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), `"no-such-branch" is not a commit`) {
		t.Fatalf("err %v", err)
	}
	_, err = gitrepo.Repo{}.Changes(t.Context(), t.TempDir(), "main")
	if !errors.Is(err, port.ErrInvalid) {
		t.Fatalf("outside a repository: %v", err)
	}
}

func TestNoMergeBaseLeavesTheChangeUnknown(t *testing.T) {
	dir, _ := repo(t)
	git(t, dir, "stash", "-q", "-u")
	git(t, dir, "switch", "-q", "--orphan", "island")
	write(t, dir, map[string]string{"alone.txt": "a\n"})
	git(t, dir, "add", "alone.txt")
	git(t, dir, "commit", "-q", "-m", "island")
	got, err := gitrepo.Repo{}.Changes(t.Context(), dir, "main")
	if err != nil || !strings.Contains(got.Unknown, "no merge base") || got.Files != nil {
		t.Fatalf("got %+v %v", got, err)
	}
}
