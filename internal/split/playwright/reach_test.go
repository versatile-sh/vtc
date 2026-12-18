package playwright_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/split/playwright"
)

type reachRunner struct {
	root   string
	server map[string]any
}

func (r reachRunner) Run(_ context.Context, _, _ string, _ ...string) ([]byte, error) {
	tests := filepath.Join(r.root, "tests")
	var suites []any
	for _, f := range []string{"a.spec.ts", "b.spec.ts", "c.spec.ts", "setup.spec.ts"} {
		project := "chromium"
		if strings.HasPrefix(f, "setup") {
			project = "setup"
		}
		test := map[string]any{"projectName": project, "results": []any{}}
		suites = append(suites, map[string]any{"title": f, "file": f, "specs": []any{map[string]any{
			"title": "works", "file": f, "line": 3, "column": 5, "tests": []any{test}}}})
	}
	doc := map[string]any{"config": map[string]any{
		"rootDir": tests, "configFile": filepath.Join(r.root, "playwright.config.ts"), "version": "1.56.1",
		"globalSetup": filepath.Join(tests, "global-setup.ts"),
		"projects": []any{
			map[string]any{"name": "setup", "testDir": tests, "outputDir": filepath.Join(r.root, "test-results")},
			map[string]any{"name": "chromium", "testDir": tests, "outputDir": filepath.Join(r.root, "test-results"), "dependencies": []string{"setup"}},
		},
	}, "suites": suites, "errors": []any{}}
	if r.server != nil {
		doc["config"].(map[string]any)["webServer"] = r.server
	}
	return json.Marshal(doc)
}

func reachTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"package.json":            `{"name":"e2e"}`,
		"playwright.config.ts":    "export default {}\n",
		"tests/global-setup.ts":   "export default async () => {}\n",
		"tests/helpers/login.ts":  "export const login = 1\n",
		"tests/a.spec.ts":         "import { login } from './helpers/login'\n",
		"tests/b.spec.ts":         "import { login } from './helpers/login'\n",
		"tests/c.spec.ts":         "export const doc = 'docs/guide.md'\n",
		"tests/setup.spec.ts":     "export {}\n",
		"tests/fixtures/one.json": `{"n":1}`,
		"src/app.ts":              "export const app = 1\n",
		".changeset/x.md":         "release note\n",
		"docs/guide.md":           "guide\n",
		"README.md":               "readme\n",
		"pnpm-lock.yaml":          "lockfileVersion: 9\n",
		"tsconfig.json":           "{}\n",
	}
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func reached(t *testing.T, root, base string, changed ...string) playwright.Reach {
	t.Helper()
	pw, err := playwright.New(reachRunner{root: root})
	if err != nil {
		t.Fatal(err)
	}
	abs := make([]string, len(changed))
	for i, c := range changed {
		abs[i] = filepath.Join(root, filepath.FromSlash(c))
	}
	r, err := pw.Reached(context.Background(), root, nil, base, abs, playwright.Graph{CacheDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func files(r playwright.Reach) []string {
	var out []string
	for _, test := range r.Listing.Tests {
		out = append(out, test.File)
	}
	return out
}

func TestReachedNarrowsToTheSpecsTheImportGraphReaches(t *testing.T) {
	root := reachTree(t)
	if r := reached(t, root, "base", "tests/c.spec.ts"); r.All || !slices.Equal(files(r), []string{"c.spec.ts"}) {
		t.Fatalf("changed spec: %+v", r)
	}
	if r := reached(t, root, "base", "tests/helpers/login.ts"); r.All || !slices.Equal(files(r), []string{"a.spec.ts", "b.spec.ts"}) {
		t.Fatalf("helper imported by two specs: %+v", r)
	}
	if r := reached(t, root, "base"); r.All || len(r.Listing.Tests) != 0 {
		t.Fatalf("no change: %+v", r)
	}
}

func TestReachedIgnoresANonScriptNoScriptNames(t *testing.T) {
	root := reachTree(t)
	if r := reached(t, root, "base", ".changeset/x.md"); r.All || len(r.Listing.Tests) != 0 {
		t.Fatalf("inert changeset: %+v", r)
	}
	for _, c := range []string{"docs/guide.md", "package.json", "pnpm-lock.yaml", "tsconfig.json"} {
		if r := reached(t, root, "base", c); !r.All || len(r.Listing.Tests) != 4 {
			t.Fatalf("%s: %+v, want every test", c, r)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "tests", "c.spec.ts"), []byte("export const doc = 'README.md'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := reached(t, root, "base", "README.md")
	if !r.All || !strings.Contains(r.Reason, "names it") || len(r.Listing.Tests) != 4 {
		t.Fatalf("README named by a spec: %+v", r)
	}
}

func TestReachedRunsEveryTestWhenItCannotBeSure(t *testing.T) {
	root := reachTree(t)
	cases := []struct {
		base, changed, why string
	}{
		{"base", "playwright.config.ts", "config"},
		{"base", "tests/global-setup.ts", "global setup"},
		{"base", "src/app.ts", "outside the test directories"},
		{"base", "tests/fixtures/one.json", "not a script"},
		{"", "tests/a.spec.ts", "no base"},
		{"base", "tests/setup.spec.ts", "depend on"},
	}
	for _, c := range cases {
		r := reached(t, root, c.base, c.changed)
		if !r.All || !strings.Contains(r.Reason, c.why) || len(r.Listing.Tests) != 4 {
			t.Fatalf("%s: %+v, want every test because of %q", c.changed, r, c.why)
		}
	}
}

type renamed struct {
	reachRunner
	title string
}

func (r renamed) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	raw, err := r.reachRunner.Run(ctx, dir, name, args...)
	return []byte(strings.ReplaceAll(string(raw), `"title":"works"`, `"title":"`+r.title+`"`)), err
}

func TestAChangeThatReachesATestNoListCanNameRunsEveryTest(t *testing.T) {
	root := reachTree(t)
	for title, all := range map[string]bool{"left › right": true, `two\nlines`: true, "blank end ": false, "works": false} {
		pw, err := playwright.New(renamed{reachRunner{root: root}, title})
		if err != nil {
			t.Fatal(err)
		}
		r, err := pw.Reached(t.Context(), root, nil, "base", []string{filepath.Join(root, "tests", "c.spec.ts")}, playwright.Graph{})
		if err != nil || r.All != all {
			t.Fatalf("%q: all %v (%s), %v; want all %v", title, r.All, r.Reason, err, all)
		}
	}
}
