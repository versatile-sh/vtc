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
	if got := gitrepo.Detached(t.Context(), t.TempDir()); got != "" {
		t.Errorf("outside a repository: detached at %q", got)
	}
	if got := gitrepo.Commit(t.Context(), t.TempDir()); got != "" {
		t.Errorf("outside a repository: commit %q", got)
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

func TestBranchNamesTheCheckedOutBranchOnEverySystem(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	if got := gitrepo.Commit(t.Context(), dir); got != "" {
		t.Errorf("before the first commit: commit %q", got)
	}
	run("commit", "-q", "--allow-empty", "-m", "first")
	if got := gitrepo.Branch(t.Context(), dir); got != "main" {
		t.Errorf("on main: branch %q", got)
	}
	run("checkout", "-q", "-b", "feat/661-darwin")
	if got := gitrepo.Branch(t.Context(), dir); got != "feat/661-darwin" {
		t.Errorf("on feat/661-darwin: branch %q", got)
	}
	run("tag", "feat/661-darwin")
	for _, in := range []string{dir, filepath.Join(dir, ".git")} {
		if got := gitrepo.Branch(t.Context(), in); got != "feat/661-darwin" {
			t.Errorf("beside a tag of the same name, asked in %s: branch %q", in, got)
		}
	}
	if got := gitrepo.Detached(t.Context(), dir); got != "" {
		t.Errorf("on a branch: detached at %q", got)
	}
	onBranch := gitrepo.Commit(t.Context(), dir)
	run("checkout", "-q", "--detach")
	if got := gitrepo.Branch(t.Context(), dir); got != "" {
		t.Errorf("detached: branch %q", got)
	}
	if got := gitrepo.Detached(t.Context(), dir); len(got) != 40 || got != onBranch {
		t.Errorf("detached: commit %q, on the branch it was %q", got, onBranch)
	}
}
