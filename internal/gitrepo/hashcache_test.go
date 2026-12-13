//go:build linux

package gitrepo

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func countHashes(t *testing.T) *atomic.Int64 {
	t.Helper()
	n := new(atomic.Int64)
	hashBlob = func(f format, e entry, buf []byte) ([]byte, error) {
		n.Add(1)
		return blob(f, e, buf)
	}
	t.Cleanup(func() { hashBlob = blob })
	return n
}

func forgetHashes() {
	hashed.Lock()
	hashed.by, hashed.loaded, hashed.added = map[string]cached{}, map[string]bool{}, false
	hashed.Unlock()
}

func TestARacyIndexIsHashedOnceAcrossRunsThenOnlyWhatChanged(t *testing.T) {
	skipUnlessNative(t)
	dir := repo(t, map[string]string{"a.go": "package a\n", "b.go": "package b\n", "c/c.go": "package c\n"})
	cache := filepath.Join(t.TempDir(), "githashes")
	later := time.Now().Add(time.Minute)
	n := countHashes(t)
	forgetHashes()
	first, err := native(dir, later, os.Environ(), cache)
	if err != nil {
		t.Fatal(err)
	}
	if n.Load() != 3 || first.native.list.dirty {
		t.Fatalf("first run hashed %d files, dirty %v: files written within 2 s of the index are hashed, and the tree is clean", n.Load(), first.native.list.dirty)
	}
	forgetHashes()
	n.Store(0)
	second, err := native(dir, later, os.Environ(), cache)
	if err != nil {
		t.Fatal(err)
	}
	if n.Load() != 0 || second.native.list.dirty {
		t.Fatalf("a new run hashed %d files, dirty %v: unchanged files take their hash from the cache folder", n.Load(), second.native.list.dirty)
	}
	putFiles(t, dir, map[string]string{"b.go": "package x\n"})
	forgetHashes()
	n.Store(0)
	third, err := native(dir, later, os.Environ(), cache)
	if err != nil {
		t.Fatal(err)
	}
	if n.Load() != 1 || !third.native.list.dirty {
		t.Fatalf("after b.go changed a run hashed %d files, dirty %v: only the changed file is hashed and the tree is dirty", n.Load(), third.native.list.dirty)
	}
}

func TestAHashMadeWithinTwoSecondsOfAChangeIsNeverReused(t *testing.T) {
	skipUnlessNative(t)
	dir := repo(t, map[string]string{"a.go": "package a\n", "b.go": "package b\n"})
	cache := filepath.Join(t.TempDir(), "githashes")
	n := countHashes(t)
	for run := range 2 {
		forgetHashes()
		n.Store(0)
		if _, err := native(dir, time.Now(), os.Environ(), cache); err != nil {
			t.Fatal(err)
		}
		if n.Load() != 2 {
			t.Fatalf("run %d hashed %d files, want 2: a hash made within 2 s of the file's change could miss a later change in the same tick", run, n.Load())
		}
	}
}

func hashesAgain(t *testing.T, dir, cache string, later time.Time, n *atomic.Int64) int {
	t.Helper()
	forgetHashes()
	n.Store(0)
	snap, err := native(dir, later, os.Environ(), cache)
	if err != nil {
		t.Fatal(err)
	}
	if snap.native.list.dirty {
		t.Fatalf("%s reads dirty", dir)
	}
	return int(n.Load())
}

func TestACorruptHashFileIsIgnoredAndRewritten(t *testing.T) {
	skipUnlessNative(t)
	dir := repo(t, map[string]string{"a.go": "package a\n", "b.go": "package b\n"})
	top, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(t.TempDir(), "githashes")
	if err := os.MkdirAll(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	junk := "garbage\na.go\tsha1\t1\t2\t3\t4\t5\t6\t7\tabcd\nb.go\tmd5\t1\t2\t3\t4\t5\t6\t7\t" + strings.Repeat("00", 20) + "\n\x00\t\t\n"
	if err := os.WriteFile(hashesFile(cache, top), []byte(junk), 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	n := countHashes(t)
	if got := hashesAgain(t, dir, cache, later, n); got != 2 {
		t.Fatalf("a run over a corrupt hash file hashed %d files, want 2: no line of it is trusted", got)
	}
	if got := hashesAgain(t, dir, cache, later, n); got != 0 {
		t.Fatalf("the next run hashed %d files, want 0: the corrupt file was rewritten", got)
	}
}

func TestTwoRepositoriesKeepTheirOwnHashFiles(t *testing.T) {
	skipUnlessNative(t)
	one := repo(t, map[string]string{"a.go": "package a\n"})
	two := repo(t, map[string]string{"a.go": "package b\n", "b.go": "package b\n"})
	cache := filepath.Join(t.TempDir(), "githashes")
	later := time.Now().Add(time.Minute)
	n := countHashes(t)
	if a, b := hashesAgain(t, one, cache, later, n), hashesAgain(t, two, cache, later, n); a != 1 || b != 2 {
		t.Fatalf("first runs hashed %d and %d files, want 1 and 2", a, b)
	}
	if a, b := hashesAgain(t, one, cache, later, n), hashesAgain(t, two, cache, later, n); a != 0 || b != 0 {
		t.Fatalf("second runs hashed %d and %d files, want 0 and 0: each repository reads its own file", a, b)
	}
	if entries, err := os.ReadDir(cache); err != nil || len(entries) != 2 {
		t.Fatalf("cache folder holds %d files (%v), want one per repository", len(entries), err)
	}
}

func TestTheHashFolderDropsOldFilesStaleTemporariesAndTheOldestOverTheCap(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	put := func(name string, age time.Duration) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	put("old", 31*24*time.Hour)
	put("tmp-stale", 2*time.Hour)
	put("tmp-live", time.Minute)
	for i := range keptHashFiles + 2 {
		put(fmt.Sprintf("repo%03d", i), time.Duration(i)*time.Minute)
	}
	pruneHashes(dir, now)
	for name, want := range map[string]bool{"old": false, "tmp-stale": false, "tmp-live": true, "repo000": true, fmt.Sprintf("repo%03d", keptHashFiles-1): true, fmt.Sprintf("repo%03d", keptHashFiles): false, fmt.Sprintf("repo%03d", keptHashFiles+1): false} {
		if _, err := os.Stat(filepath.Join(dir, name)); (err == nil) != want {
			t.Fatalf("%s kept %v, want %v", name, err == nil, want)
		}
	}
}
