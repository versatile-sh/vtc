package gitrepo_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/versatile-sh/vtc/internal/gitrepo"
)

func TestBranchReadsHEADWithoutGit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("HEAD is read in process on Linux only")
	}
	dir := t.TempDir()
	for _, sub := range []string{".git/objects", ".git/refs", "pkg"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	head := filepath.Join(dir, ".git", "HEAD")
	for text, want := range map[string]string{
		"ref: refs/heads/feat/314-run-record\n":      "feat/314-run-record",
		"0123456789abcdef0123456789abcdef01234567\n": "",
		"ref: refs/tags/v1\n":                        "",
	} {
		if err := os.WriteFile(head, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := gitrepo.Branch(t.Context(), filepath.Join(dir, "pkg")); got != want {
			t.Errorf("HEAD %q: branch %q, want %q", text, got, want)
		}
	}
	if got := gitrepo.Branch(t.Context(), t.TempDir()); got != "" {
		t.Errorf("outside a repository: %q", got)
	}
}

func TestBranchReadsTheHEADOfALinkedWorktree(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("HEAD is read in process on Linux only")
	}
	root := t.TempDir()
	main, linked := filepath.Join(root, "main"), filepath.Join(root, "linked")
	admin := filepath.Join(main, ".git", "worktrees", "linked")
	for _, sub := range []string{filepath.Join(main, ".git", "objects"), filepath.Join(main, ".git", "refs"), admin, linked} {
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		filepath.Join(main, ".git", "HEAD"): "ref: refs/heads/main\n",
		filepath.Join(admin, "HEAD"):        "ref: refs/heads/feat/316-runs\n",
		filepath.Join(admin, "commondir"):   "../..\n",
		filepath.Join(linked, ".git"):       "gitdir: " + admin + "\n",
	}
	for path, text := range files {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := gitrepo.Branch(t.Context(), linked); got != "feat/316-runs" {
		t.Fatalf("linked worktree: branch %q, want its own HEAD's", got)
	}
	if got := gitrepo.Branch(t.Context(), main); got != "main" {
		t.Fatalf("main worktree: branch %q", got)
	}
}

func TestBranchNamesTheBranchOfARealRepositoryOnEveryPlatform(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "feat/42-ui"}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "x"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	sub := filepath.Join(dir, "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := gitrepo.Branch(t.Context(), sub); got != "feat/42-ui" {
		t.Fatalf("branch %q, want feat/42-ui", got)
	}
	if out, err := exec.Command("git", "-C", dir, "checkout", "-q", "--detach").CombinedOutput(); err != nil {
		t.Fatalf("detach: %v: %s", err, out)
	}
	if got := gitrepo.Branch(t.Context(), dir); got != "" {
		t.Fatalf("detached HEAD: branch %q, want none", got)
	}
}
