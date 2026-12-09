//go:build linux

package gitrepo

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func countHashes(t *testing.T) *int {
	t.Helper()
	n := new(int)
	hashBlob = func(f format, e entry, buf []byte) ([]byte, error) {
		*n++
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
	if *n != 3 || first.native.list.dirty {
		t.Fatalf("first run hashed %d files, dirty %v: files written within 2 s of the index are hashed, and the tree is clean", *n, first.native.list.dirty)
	}
	forgetHashes()
	*n = 0
	second, err := native(dir, later, os.Environ(), cache)
	if err != nil {
		t.Fatal(err)
	}
	if *n != 0 || second.native.list.dirty {
		t.Fatalf("a new run hashed %d files, dirty %v: unchanged files take their hash from the cache folder", *n, second.native.list.dirty)
	}
	putFiles(t, dir, map[string]string{"b.go": "package x\n"})
	forgetHashes()
	*n = 0
	third, err := native(dir, later, os.Environ(), cache)
	if err != nil {
		t.Fatal(err)
	}
	if *n != 1 || !third.native.list.dirty {
		t.Fatalf("after b.go changed a run hashed %d files, dirty %v: only the changed file is hashed and the tree is dirty", *n, third.native.list.dirty)
	}
}

func TestAHashMadeWithinTwoSecondsOfAChangeIsNeverReused(t *testing.T) {
	skipUnlessNative(t)
	dir := repo(t, map[string]string{"a.go": "package a\n", "b.go": "package b\n"})
	cache := filepath.Join(t.TempDir(), "githashes")
	n := countHashes(t)
	for run := range 2 {
		forgetHashes()
		*n = 0
		if _, err := native(dir, time.Now(), os.Environ(), cache); err != nil {
			t.Fatal(err)
		}
		if *n != 2 {
			t.Fatalf("run %d hashed %d files, want 2: a hash made within 2 s of the file's change could miss a later change in the same tick", run, *n)
		}
	}
}
