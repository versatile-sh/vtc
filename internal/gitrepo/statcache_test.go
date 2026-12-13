//go:build linux

package gitrepo

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestAHashTakenInsideTheRacyWindowIsNeverReusedLater(t *testing.T) {
	t0 := time.Now()
	at := stamp{format: "sha1", size: 4, mtime: t0.UnixNano(), ctime: t0.UnixNano(), ino: 1}
	remember("racy-file", at, []byte("old"), t0)
	if sha, ok := remembered("racy-file", at); ok {
		t.Fatalf("reused %q: a file stamped at the hash time proves nothing, however late it is asked", sha)
	}
}

func TestAHashOfAnOldFileIsReused(t *testing.T) {
	t0 := time.Now()
	old := t0.Add(-time.Hour).UnixNano()
	at := stamp{format: "sha1", size: 4, mtime: old, ctime: old, ino: 2}
	remember("old-file", at, []byte("sha"), t0)
	if sha, ok := remembered("old-file", at); !ok || string(sha) != "sha" {
		t.Fatalf("got %q, %v: a file older than the window must be reused", sha, ok)
	}
}

func TestTheCacheIsConsultedForAnAgedFileOfARealTree(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	file := filepath.Join(dir, "data")
	if err := os.WriteFile(file, []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(file, old, old); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), "git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	now := time.Now().Add(time.Hour)
	repo := Repo{Now: func() time.Time { return now }}
	repo.Head(t.Context(), dir)
	fi, err := os.Lstat(file)
	if err != nil {
		t.Fatal(err)
	}
	at, _ := stampOf("sha1", fi)
	real, err := filepath.EvalSymlinks(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := remembered(real, at); !ok {
		t.Fatal("the first hash must leave an aged file in the cache for the next call")
	}
}
