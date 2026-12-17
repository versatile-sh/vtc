package playwright_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/internal/selector/playwright"
	"github.com/versatile-sh/vtc/port"
)

type noRun struct{}

func (noRun) Run(context.Context, string, string, ...string) ([]byte, error) {
	return nil, errors.New("no listing expected")
}

func split() port.Step {
	return port.Step{ID: "e2e", Run: []string{"npx playwright test"}, Split: &port.Split{By: "playwright", Shards: 2}, Select: &port.Select{By: "playwright"}}
}

func TestSelectorNeedsAPlaywrightSplit(t *testing.T) {
	step := split()
	step.Split = nil
	if err := (playwright.Selector{}).Validate(step); !errors.Is(err, port.ErrInvalid) {
		t.Fatalf("unsplit step: %v", err)
	}
	if err := (playwright.Selector{}).Validate(split()); err != nil {
		t.Fatalf("split step: %v", err)
	}
}

func TestSelectorRunsEveryTestWithoutABaseToCompareWith(t *testing.T) {
	sel := playwright.Selector{Runner: noRun{}}
	got, err := sel.Select(context.Background(), port.SelectRequest{Step: split(), Root: "/repo", Changed: []string{"tests/a.spec.ts"}, Strict: true})
	if err != nil || !got.All {
		t.Fatalf("strict: %+v %v", got, err)
	}
	got, err = sel.Select(context.Background(), port.SelectRequest{Step: split(), Root: "/repo", Changed: []string{"tests/a.spec.ts"}})
	if err != nil || !got.All || got.Reason == "" {
		t.Fatalf("no base: %+v %v", got, err)
	}
}

func TestCoverageSelectorValidatesAndRunsEveryTestWithoutABase(t *testing.T) {
	step := split()
	step.Select = &port.Select{By: playwright.CoverageName}
	sel := playwright.Coverage{Selector: playwright.Selector{Runner: noRun{}}}
	if err := sel.Validate(step); err != nil {
		t.Fatalf("split step: %v", err)
	}
	step.Split = nil
	if err := sel.Validate(step); !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "playwright-coverage") {
		t.Fatalf("unsplit step: %v", err)
	}
	got, err := sel.Select(context.Background(), port.SelectRequest{Step: split(), Root: "/repo", Changed: []string{"src/app.ts"}})
	if err != nil || !got.All || got.Reason == "" {
		t.Fatalf("no base: %+v %v", got, err)
	}
}

type loginSuite string

func (root loginSuite) Run(context.Context, string, string, ...string) ([]byte, error) {
	spec := func(file, project string) map[string]any {
		return map[string]any{"title": file, "file": file, "specs": []any{map[string]any{"title": "works", "file": file, "line": 1, "column": 1,
			"tests": []any{map[string]any{"projectName": project, "results": []any{}}}}}}
	}
	projects := []any{map[string]any{"name": "setup", "testDir": string(root), "dependencies": []string{}},
		map[string]any{"name": "chromium", "testDir": string(root), "dependencies": []string{"setup"}}}
	return json.Marshal(map[string]any{"errors": []any{}, "suites": []any{spec("a.spec.ts", "chromium"), spec("b.spec.ts", "chromium"), spec("login.setup.ts", "setup")},
		"config": map[string]any{"rootDir": string(root), "configFile": filepath.Join(string(root), "playwright.config.ts"), "version": "1.65.2", "projects": projects, "filteredProjects": projects}})
}

func TestASelectionHoldsTheSetupPlaywrightRunsBeforeIt(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a.spec.ts", "b.spec.ts", "login.setup.ts", "playwright.config.ts"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("export {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := playwright.Selector{Runner: loginSuite(root)}.Select(t.Context(), port.SelectRequest{Step: split(), Root: root, Base: "base", Changed: []string{"a.spec.ts"}})
	want := []string{"setup › login.setup.ts:1 › works", "chromium › a.spec.ts:1 › works"}
	if err != nil || got.All || !slices.Equal(got.Units, want) {
		t.Fatalf("selection %+v, %v; want %q", got, err, want)
	}
}
