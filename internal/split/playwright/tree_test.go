package playwright_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/playwright"
)

type listOnly []byte

func (l listOnly) Run(context.Context, string, string, ...string) ([]byte, error) { return l, nil }

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func treeListing(t *testing.T, dir, shared string) playwright.Listing {
	t.Helper()
	doc := map[string]any{"config": map[string]any{
		"rootDir": filepath.Join(dir, "tests"), "configFile": filepath.Join(dir, "playwright.config.ts"), "version": "1.56.1",
		"projects": []any{map[string]any{"outputDir": filepath.Join(dir, "test-results"), "testDir": filepath.Join(dir, "tests")},
			map[string]any{"outputDir": filepath.Join(dir, "test-results"), "testDir": shared}},
	}, "suites": []any{}, "errors": []any{}}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	pw, err := playwright.New(listOnly(raw))
	if err != nil {
		t.Fatal(err)
	}
	l, err := pw.List(context.Background(), dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestTreeStaysTheSameUntilAnInputChanges(t *testing.T) {
	root := t.TempDir()
	dir, shared := filepath.Join(root, "e2e"), filepath.Join(root, "shared")
	write(t, filepath.Join(dir, "playwright.config.ts"), "export default {}")
	write(t, filepath.Join(dir, "tests", "a.spec.ts"), "test('a')")
	write(t, filepath.Join(shared, "b.spec.ts"), "test('b')")
	tree, err := playwright.TreeOf(dir, treeListing(t, dir, shared))
	if err != nil || tree.Sum == "" {
		t.Fatalf("tree %+v %v", tree, err)
	}
	same := func(want bool, why string) {
		t.Helper()
		got, err := tree.Same(dir)
		if err != nil || got != want {
			t.Fatalf("%s: same %v %v, want %v", why, got, err, want)
		}
	}
	same(true, "unchanged")
	write(t, filepath.Join(dir, "test-results", "trace.zip"), "x")
	write(t, filepath.Join(dir, "node_modules", "x", "index.js"), "x")
	write(t, filepath.Join(dir, ".shinsoku", "playwright-plan.json"), "{}")
	same(true, "only outputs, node_modules and dot directories changed")
	write(t, filepath.Join(dir, "tests", "new.spec.ts"), "test('new')")
	same(false, "a spec file was added")
	if err := os.Remove(filepath.Join(dir, "tests", "new.spec.ts")); err != nil {
		t.Fatal(err)
	}
	same(true, "the added file is gone again")
	write(t, filepath.Join(shared, "b.spec.ts"), "test('b2')")
	same(false, "a spec file outside the step directory changed")
	if got, err := (playwright.Tree{}).Same(dir); err != nil || got {
		t.Fatalf("a tree with no sum matched: %v %v", got, err)
	}
}

func TestInstalledReadsThePackageVersionWithoutNpx(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "node_modules", "@playwright", "test", "package.json"), `{"name":"@playwright/test","version":"1.65.2"}`)
	dir := filepath.Join(root, "e2e")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	pw, err := playwright.New(fakeRunner{version: "Version 9.9.9", calls: &calls})
	if err != nil {
		t.Fatal(err)
	}
	v, err := pw.Installed(context.Background(), dir)
	if err != nil || v != "1.65.2" || len(calls) != 0 {
		t.Fatalf("version %q %v, npx calls %q", v, err, calls)
	}
}
