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

const loginFirst = `{"projects": [{"name": "setup"}, {"name": "chromium", "dependencies": ["setup"]}]}`

type realReport struct {
	root, facts string
}

func (r realReport) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	raw, err := reachRunner{root: r.root}.Run(ctx, dir, name, args...)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	config, _ := doc["config"].(map[string]any)
	projects, _ := config["projects"].([]any)
	for _, p := range projects {
		if m, ok := p.(map[string]any); ok {
			delete(m, "dependencies")
		}
	}
	if at := slices.IndexFunc(args, func(a string) bool { return strings.HasPrefix(a, "--reporter=json,") }); at >= 0 && r.facts != "" {
		script := strings.TrimPrefix(args[at], "--reporter=json,")
		if err := os.WriteFile(filepath.Join(filepath.Dir(script), "facts.json"), []byte(r.facts), 0o600); err != nil {
			return nil, err
		}
	}
	return json.Marshal(doc)
}

func TestAChangedLoginSetupRunsEveryTestAlthoughTheJSONReportHidesTheDependency(t *testing.T) {
	root := reachTree(t)
	for name, facts := range map[string]string{"told by the reporter": loginFirst, "told by nobody": ""} {
		t.Run(name, func(t *testing.T) {
			tests, err := playwright.New(realReport{root: root, facts: facts})
			if err != nil {
				t.Fatal(err)
			}
			reach, err := tests.Reached(t.Context(), root, nil, "base", []string{filepath.Join(root, "tests", "setup.spec.ts")}, playwright.Graph{})
			if err != nil {
				t.Fatal(err)
			}
			if !reach.All {
				t.Fatalf("only %d tests run after the login changed", len(reach.Listing.Tests))
			}
			listing, err := tests.List(t.Context(), root, nil)
			if err != nil {
				t.Fatal(err)
			}
			if roots := playwright.CacheRootsOf(root, listing); roots == nil || !roots.Dependent {
				t.Fatalf("the result cache is on for a suite with a setup project: %+v", roots)
			}
		})
	}
}

func TestASuiteWhoseProjectsAreAloneStaysNarrow(t *testing.T) {
	root := reachTree(t)
	tests, err := playwright.New(realReport{root: root, facts: `{"projects": [{"name": "setup"}, {"name": "chromium"}]}`})
	if err != nil {
		t.Fatal(err)
	}
	reach, err := tests.Reached(t.Context(), root, nil, "base", []string{filepath.Join(root, "tests", "b.spec.ts")}, playwright.Graph{})
	if err != nil || reach.All || len(reach.Listing.Tests) != 1 {
		t.Fatalf("reach %+v, %v; want b.spec.ts alone", reach, err)
	}
}

func TestASetupProjectRunsInEveryShardWithoutBeingNamedAsShared(t *testing.T) {
	root := reachTree(t)
	tests, err := playwright.New(realReport{root: root, facts: loginFirst})
	if err != nil {
		t.Fatal(err)
	}
	listing, err := tests.List(t.Context(), root, nil)
	if err != nil {
		t.Fatal(err)
	}
	times := playwright.Times{}
	setup := ""
	for _, test := range listing.Tests {
		times[test.ID] = 10e9
		if test.Project == "setup" {
			setup = test.ID
		}
	}
	plan, err := playwright.Build(playwright.Input{Listing: listing, Times: times, Count: 3, Mode: playwright.ModeList})
	if err != nil {
		t.Fatal(err)
	}
	ran := make([][]string, len(plan.Shards))
	for i, s := range plan.Shards {
		if !slices.Contains(s.IDs, setup) {
			t.Fatalf("shard %d runs %q without the setup Playwright runs there", i, s.IDs)
		}
		ran[i] = s.IDs
	}
	if err := playwright.CheckRan(plan.IDs(), []string{setup}, ran); err != nil {
		t.Fatal(err)
	}
}

type toldRunner struct {
	list, facts string
}

func (r toldRunner) Run(_ context.Context, _, _ string, args ...string) ([]byte, error) {
	for _, a := range args {
		if names, ok := strings.CutPrefix(a, "--reporter=json,"); ok {
			return []byte(r.list), os.WriteFile(filepath.Join(filepath.Dir(names), "facts.json"), []byte(r.facts), 0o600)
		}
	}
	return nil, nil
}
