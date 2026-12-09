package gitrepo_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/versatile-sh/shinsoku/gitrepo"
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
		if got := gitrepo.Branch(filepath.Join(dir, "pkg")); got != want {
			t.Errorf("HEAD %q: branch %q, want %q", text, got, want)
		}
	}
	if got := gitrepo.Branch(t.TempDir()); got != "" {
		t.Errorf("outside a repository: %q", got)
	}
}
