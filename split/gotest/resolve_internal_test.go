package gotest

import (
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func symlinkTree(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	root := t.TempDir()
	for _, d := range []string{"real/sub", "other"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"real/a.go", "real/b.go", "real/sub/x.txt", "other/c.go"} {
		if err := os.WriteFile(filepath.Join(root, f), []byte("package a\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	links := map[string]string{"link": "real", "real/ln.go": "a.go", "real/up.go": "../other/c.go", "real/dangling.go": "nowhere.go", "real/sub/back": ".."}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestResolverResolvesAFileAsEvalSymlinksDoes(t *testing.T) {
	root := symlinkTree(t)
	files := []string{
		"real/a.go", "real/b.go", "real/ln.go", "real/up.go", "real/dangling.go", "real/missing.go", "real/sub/x.txt",
		"link/a.go", "link/ln.go", "link/sub/x.txt", "link/missing.go", "real/sub/back/a.go", "link/sub/back/sub/x.txt",
		"gone/a.go", "other/c.go",
	}
	r := newResolver(filepath.EvalSymlinks)
	for _, f := range files {
		file := filepath.Join(root, f)
		got, gotErr := r.real(file)
		want, wantErr := filepath.EvalSymlinks(file)
		if got != want || (gotErr == nil) != (wantErr == nil) {
			t.Fatalf("%s: resolver %q, %v; EvalSymlinks %q, %v", f, got, gotErr, want, wantErr)
		}
	}
}

func TestResolverResolvesEachFolderOnce(t *testing.T) {
	root := symlinkTree(t)
	calls := map[string]int{}
	r := newResolver(func(p string) (string, error) {
		calls[p]++
		return filepath.EvalSymlinks(p)
	})
	for range 3 {
		for _, f := range []string{"real/a.go", "real/b.go", "link/a.go", "link/b.go"} {
			if _, err := r.real(filepath.Join(root, f)); err != nil {
				t.Fatal(err)
			}
		}
	}
	want := map[string]int{filepath.Join(root, "real"): 1, filepath.Join(root, "link"): 1}
	if !maps.Equal(calls, want) {
		t.Fatalf("resolved %v, want each folder once and no plain file: %v", calls, want)
	}
}
