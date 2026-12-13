package playwright_test

import (
	"context"
	"errors"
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

func TestCoverageSelectorTakesTheBuildOptionAndNothingElse(t *testing.T) {
	sel := playwright.Coverage{Selector: playwright.Selector{Runner: noRun{}}}
	step := split()
	step.Select = &port.Select{By: playwright.CoverageName, Options: map[string][]string{"build": {"dist"}}}
	if err := sel.Validate(step); err != nil {
		t.Fatalf("build: %v", err)
	}
	for name, opts := range map[string]map[string][]string{
		"unknown":  {"dist": {"dist"}},
		"absolute": {"build": {"/srv/dist"}},
		"outside":  {"build": {"../dist"}},
		"two":      {"build": {"a", "b"}},
		"empty":    {"build": {""}},
	} {
		step.Select = &port.Select{By: playwright.CoverageName, Options: opts}
		if err := sel.Validate(step); !errors.Is(err, port.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	step.Select = &port.Select{By: playwright.Name, Options: map[string][]string{"build": {"dist"}}}
	if err := (playwright.Selector{}).Validate(step); !errors.Is(err, port.ErrInvalid) {
		t.Fatalf("the plain selector takes no build: %v", err)
	}
}
