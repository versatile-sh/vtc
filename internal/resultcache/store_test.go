package resultcache_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/resultcache"
)

const keyA = "aa00000000000000000000000000000000000000000000000000000000000001"
const keyB = "bb00000000000000000000000000000000000000000000000000000000000002"

func jestFragment(name, status string, assertions ...string) json.RawMessage {
	var as []map[string]any
	for i, s := range assertions {
		as = append(as, map[string]any{"fullName": "t" + string(rune('a'+i)), "status": s, "duration": 1})
	}
	data, _ := json.Marshal(map[string]any{
		"name": name, "status": status, "message": "", "startTime": 1000, "endTime": 1010, "assertionResults": as,
	})
	return data
}

func jestEntry(file string) resultcache.Entry {
	return resultcache.Entry{
		Tool: resultcache.Jest, File: file, Fragment: jestFragment(file, "passed", "passed", "pending"),
		Stdout: []byte("out <ok>\n"), Stderr: []byte("warn\n"), Duration: 10 * time.Millisecond,
	}
}

func open(t *testing.T, max int64) (*resultcache.Cache, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "results")
	c, err := resultcache.Open(dir, max, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	return c, dir
}

func TestStoreThenLookupReplaysTheEntry(t *testing.T) {
	c, _ := open(t, 0)
	want := jestEntry("src/a.test.js")
	if err := c.Store(keyA, want); err != nil {
		t.Fatal(err)
	}
	got, ok := c.Lookup(keyA)
	if !ok {
		t.Fatal("miss after store")
	}
	if got.File != want.File || !bytes.Equal(got.Stdout, want.Stdout) || !bytes.Equal(got.Stderr, want.Stderr) || got.Duration != want.Duration {
		t.Fatalf("got %+v", got)
	}
	if _, ok := c.Lookup(keyB); ok {
		t.Fatal("hit on a key never stored")
	}
}

func TestForgetDropsOneEntry(t *testing.T) {
	c, _ := open(t, 0)
	for _, key := range []string{keyA, keyB} {
		if err := c.Store(key, jestEntry("src/a.test.js")); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := c.Forget(keyA); err != nil {
			t.Fatal(err)
		}
	}
	_, first := c.Lookup(keyA)
	if _, second := c.Lookup(keyB); first || !second {
		t.Fatalf("after forgetting the first: first %v, second %v", first, second)
	}
}

func TestStoreRefusesWhatDidNotPassCleanly(t *testing.T) {
	c, _ := open(t, 0)
	bad := map[string]resultcache.Entry{
		"failed file":      {Tool: resultcache.Jest, File: "a.test.js", Fragment: jestFragment("a.test.js", "failed", "failed")},
		"failed test":      {Tool: resultcache.Jest, File: "a.test.js", Fragment: jestFragment("a.test.js", "passed", "passed", "failed")},
		"no tests":         {Tool: resultcache.Jest, File: "a.test.js", Fragment: jestFragment("a.test.js", "passed")},
		"other name":       {Tool: resultcache.Jest, File: "a.test.js", Fragment: jestFragment("b.test.js", "passed", "passed")},
		"absolute file":    {Tool: resultcache.Jest, File: "/abs/a.test.js", Fragment: jestFragment("/abs/a.test.js", "passed", "passed")},
		"parent file":      {Tool: resultcache.Jest, File: "../a.test.js", Fragment: jestFragment("../a.test.js", "passed", "passed")},
		"retried test":     {Tool: resultcache.Playwright, File: "a.spec.ts", Fragment: playwrightFragment("a.spec.ts", "expected", "passed", 1)},
		"flaky test":       {Tool: resultcache.Playwright, File: "a.spec.ts", Fragment: playwrightFragment("a.spec.ts", "flaky", "passed", 0)},
		"unexpected test":  {Tool: resultcache.Playwright, File: "a.spec.ts", Fragment: playwrightFragment("a.spec.ts", "unexpected", "failed", 0)},
		"unknown tool":     {Tool: "mocha", File: "a.test.js", Fragment: jestFragment("a.test.js", "passed", "passed")},
		"jest all pending": {Tool: resultcache.Jest, File: "a.test.js", Fragment: jestFragment("a.test.js", "passed", "pending", "todo")},
		"cut short": {Tool: resultcache.Playwright, File: "a.spec.ts", Fragment: playwrightSpecs("a.spec.ts",
			pwTest{"passed", "expected", []string{"passed"}, 0}, pwTest{"passed", "skipped", nil, 0})},
		"all skipped by abort": {Tool: resultcache.Playwright, File: "a.spec.ts", Fragment: playwrightSpecs("a.spec.ts",
			pwTest{"passed", "skipped", nil, 0}, pwTest{"passed", "skipped", []string{"skipped"}, 0})},
		"all declared skips": {Tool: resultcache.Playwright, File: "a.spec.ts", Fragment: playwrightSpecs("a.spec.ts",
			pwTest{"skipped", "skipped", []string{"skipped"}, 0})},
		"expected without result": {Tool: resultcache.Playwright, File: "a.spec.ts", Fragment: playwrightSpecs("a.spec.ts",
			pwTest{"passed", "expected", nil, 0})},
		"huge output": {Tool: resultcache.Jest, File: "a.test.js", Fragment: jestFragment("a.test.js", "passed", "passed"),
			Stdout: make([]byte, resultcache.MaxStreamBytes+1)},
	}
	for name, e := range bad {
		if err := c.Store(keyA, e); !errors.Is(err, resultcache.ErrUncacheable) {
			t.Errorf("%s: err %v", name, err)
		}
	}
	if err := c.Store("../../etc/passwd", jestEntry("a.test.js")); !errors.Is(err, resultcache.ErrUncacheable) {
		t.Errorf("malformed key: err %v", err)
	}
}

func TestACorruptEntryIsAMissAndIsRemoved(t *testing.T) {
	c, dir := open(t, 0)
	if err := c.Store(keyA, jestEntry("a.test.js")); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, keyA[:2], keyA)
	if err := os.WriteFile(p, []byte(`{"version":1,"key":"`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Lookup(keyA); ok {
		t.Fatal("hit on a corrupt entry")
	}
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("corrupt entry kept: %v", err)
	}
}

func TestAnEntryUnderAnotherKeyIsAMiss(t *testing.T) {
	c, dir := open(t, 0)
	if err := c.Store(keyA, jestEntry("a.test.js")); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(dir, keyB[:2], keyB)
	if err := os.MkdirAll(filepath.Dir(moved), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, keyA[:2], keyA), moved); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Lookup(keyB); ok {
		t.Fatal("hit on an entry stamped with another key")
	}
}

func TestStoreLeavesNoTemporaryFileAndKeepsEntriesPrivate(t *testing.T) {
	c, dir := open(t, 0)
	if err := c.Store(keyA, jestEntry("a.test.js")); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, keyA[:2]))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || strings.HasSuffix(entries[0].Name(), ".tmp") {
		t.Fatalf("entries %v", entries)
	}
	assertPrivate(t, filepath.Join(dir, keyA[:2], entries[0].Name()))
}

func TestPruneRemovesTheLeastRecentlyUsedFirst(t *testing.T) {
	probe, dir := open(t, 0)
	if err := probe.Store(keyA, jestEntry("a.test.js")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, keyA[:2], keyA))
	if err != nil {
		t.Fatal(err)
	}
	c, err := resultcache.Open(dir, info.Size()+info.Size()/2, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store(keyB, jestEntry("a.test.js")); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(dir, keyA[:2], keyA), old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(dir, keyB[:2], keyB), old.Add(-time.Hour), old.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Lookup(keyB); !ok {
		t.Fatal("miss on b")
	}
	if err := c.Prune(); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Lookup(keyA); ok {
		t.Error("the least recently used entry survived the prune")
	}
	if _, ok := c.Lookup(keyB); !ok {
		t.Error("the entry used last was pruned")
	}
}

func TestPruneRemovesStaleTemporaryFiles(t *testing.T) {
	c, dir := open(t, 0)
	stale := filepath.Join(dir, "aa", keyA+".123.tmp")
	if err := os.MkdirAll(filepath.Dir(stale), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	if err := c.Prune(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale temporary file kept: %v", err)
	}
}
