package gobin

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func tinyModule(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{"go.mod": "module m\n\ngo 1.21\n", "a_test.go": "package m\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func binariesIn(t *testing.T, cache string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(cache, "*", "*"+testSuffix()))
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

func withLegacy(t *testing.T, dir, cache, legacy string) int {
	t.Helper()
	var out, errs bytes.Buffer
	args := []string{"-json", "-count=1", "./..."}
	code := Run(context.Background(), Request{Dir: dir, Args: args, Environ: os.Environ(), Now: time.Now, Stdout: &out, Stderr: &errs, Cache: cache, Legacy: legacy})
	return code
}

func TestRunAdoptsTheLegacyStoreOfItsCheckout(t *testing.T) {
	dir := tinyModule(t)
	cache, legacy := t.TempDir(), t.TempDir()
	r := Request{Dir: dir, Environ: os.Environ()}
	p, _ := parse([]string{"-json", "-count=1", "./..."})
	withLegacy(t, dir, cache, "")
	if err := os.Rename(filepath.Join(cache, key(r, p)), filepath.Join(legacy, legacyKey(r, p))); err != nil {
		t.Fatal(err)
	}
	fresh := t.TempDir()
	old := filepath.Join(legacy, legacyKey(r, p))
	before := binariesIn(t, legacy)
	got := withLegacy(t, dir, fresh, legacy)
	if len(before) != 1 || len(binariesIn(t, fresh)) != 1 || exists(old) {
		t.Fatalf("legacy binaries %d, adopted %d, old store left %v", len(before), len(binariesIn(t, fresh)), exists(old))
	}
	if got != 0 {
		t.Fatalf("exit %d", got)
	}
}

func TestRunDeletesStaleLegacyStoresAndKeepsFreshOnes(t *testing.T) {
	dir := tinyModule(t)
	cache, legacy := t.TempDir(), t.TempDir()
	stale, fresh := filepath.Join(legacy, strings.Repeat("a", 24)), filepath.Join(legacy, strings.Repeat("b", 24))
	for _, d := range []string{stale, fresh} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-30 * 24 * time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	withLegacy(t, dir, cache, legacy)
	if exists(stale) || !exists(fresh) {
		t.Fatalf("stale kept %v, fresh kept %v", exists(stale), exists(fresh))
	}
}
