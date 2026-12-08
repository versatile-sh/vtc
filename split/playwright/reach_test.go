package playwright_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/split/playwright"
)

type reachRunner struct {
	reached []string
	calls   *[][]string
}

func reachDoc(files []string) []byte {
	var suites []any
	for _, f := range files {
		project := "chromium"
		if strings.HasPrefix(f, "setup") {
			project = "setup"
		}
		suites = append(suites, map[string]any{"title": f, "file": f, "specs": []any{map[string]any{
			"title": "works", "file": f, "line": 3, "column": 5, "tests": []any{map[string]any{"projectName": project, "results": []any{}}}}}})
	}
	doc := map[string]any{"config": map[string]any{
		"rootDir": "/repo/tests", "configFile": "/repo/playwright.config.ts", "version": "1.56.1", "globalSetup": "/repo/tests/global-setup.ts",
		"projects": []any{
			map[string]any{"name": "setup", "testDir": "/repo/tests", "outputDir": "/repo/test-results"},
			map[string]any{"name": "chromium", "testDir": "/repo/tests", "outputDir": "/repo/test-results", "dependencies": []string{"setup"}},
		},
	}, "suites": suites, "errors": []any{}}
	raw, _ := json.Marshal(doc)
	return raw
}

func (r reachRunner) Run(_ context.Context, _, _ string, args ...string) ([]byte, error) {
	*r.calls = append(*r.calls, args)
	if slices.Contains(args, "--only-changed=base") {
		return reachDoc(r.reached), nil
	}
	return reachDoc([]string{"a.spec.ts", "b.spec.ts", "c.spec.ts"}), nil
}

func reached(t *testing.T, playwrightReaches []string, base string, changed ...string) (playwright.Reach, [][]string) {
	t.Helper()
	var calls [][]string
	pw, err := playwright.New(reachRunner{reached: playwrightReaches, calls: &calls})
	if err != nil {
		t.Fatal(err)
	}
	r, err := pw.Reached(context.Background(), "/repo", nil, base, changed)
	if err != nil {
		t.Fatal(err)
	}
	return r, calls
}

func files(r playwright.Reach) []string {
	var out []string
	for _, test := range r.Listing.Tests {
		out = append(out, test.File)
	}
	return out
}

func TestReachedNarrowsToTheSpecsPlaywrightSaysAChangeReaches(t *testing.T) {
	r, calls := reached(t, []string{"a.spec.ts"}, "base", "/repo/tests/a.spec.ts")
	if r.All || !slices.Equal(files(r), []string{"a.spec.ts"}) || len(calls) != 1 || !slices.Contains(calls[0], "--only-changed=base") {
		t.Fatalf("changed spec: %+v, calls %q", r, calls)
	}
	r, _ = reached(t, []string{"a.spec.ts", "b.spec.ts"}, "base", "/repo/tests/helpers/login.ts")
	if r.All || !slices.Equal(files(r), []string{"a.spec.ts", "b.spec.ts"}) {
		t.Fatalf("helper imported by two specs: %+v", r)
	}
	r, _ = reached(t, nil, "base")
	if r.All || len(r.Listing.Tests) != 0 {
		t.Fatalf("no change: %+v", r)
	}
}

func TestReachedRunsEveryTestWhenItCannotBeSure(t *testing.T) {
	cases := []struct {
		base, changed, why string
	}{
		{"base", "/repo/playwright.config.ts", "config"},
		{"base", "/repo/tests/global-setup.ts", "global setup"},
		{"base", "/repo/src/app.ts", "outside the test directories"},
		{"base", "/repo/tests/fixtures/users.json", "not a script"},
		{"", "/repo/tests/a.spec.ts", "no base"},
	}
	for _, c := range cases {
		r, _ := reached(t, []string{"a.spec.ts"}, c.base, c.changed)
		if !r.All || !strings.Contains(r.Reason, c.why) {
			t.Fatalf("%s: %+v, want every test because of %q", c.changed, r, c.why)
		}
	}
	r, _ := reached(t, []string{"setup.spec.ts"}, "base", "/repo/tests/setup.spec.ts")
	if !r.All || !strings.Contains(r.Reason, "depend on") {
		t.Fatalf("a setup project test: %+v", r)
	}
}
