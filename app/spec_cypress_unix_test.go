//go:build unix

package app_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/app"
	"github.com/versatile-sh/vtc/internal/split/spec"
)

const oddCypressSpec = "cypress/e2e/nested/it's $HOME;`touch pwned`.cy.js"

func cypressProject(t *testing.T) (string, app.Env) {
	t.Helper()
	if testing.Short() || os.Getenv("VTC_CYPRESS_E2E") != "1" {
		t.Skip("VTC_CYPRESS_E2E is not 1: skipping the Cypress runs")
	}
	from, err := filepath.Abs(filepath.Join("..", "internal", "split", "spec", "testdata", "project"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, name := range []string{"cypress", "broken"} {
		if err := os.CopyFS(filepath.Join(dir, name), os.DirFS(filepath.Join(from, name))); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"package.json", "cypress.config.js", "vtc.yml"} {
		data, err := os.ReadFile(filepath.Join(from, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	odd := filepath.Join(dir, oddCypressSpec)
	if err := os.MkdirAll(filepath.Dir(odd), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(odd, []byte("it('runs from a path a shell would read', () => {})\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(from, "node_modules"), filepath.Join(dir, "node_modules")); err != nil {
		t.Fatal(err)
	}
	return dir, newEnv(t, dir)
}

func cypressShards(t *testing.T, env app.Env, task, count string, dirs ...string) (all []spec.SpecResult, check result) {
	t.Helper()
	if r := cli(t, env, "spec", "plan", task, "--shards", count); r.code != app.ExitOK {
		t.Fatalf("plan: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	for i, dir := range dirs {
		r := cli(t, env, "spec", "test", "--shard", string(rune('0'+i)))
		t.Logf("shard %d: exit %d\n%s%s", i, r.code, r.stdout, r.stderr)
		data, err := os.ReadFile(filepath.Join(env.Dir, dir, "results.json"))
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("results of shard %d:\n%s", i, data)
		got, err := spec.ReadResults(data)
		if err != nil {
			t.Fatal(err)
		}
		if got.RunnerVersion == "" || got.Browser == nil || got.Browser.Version == "" || got.Pattern == nil {
			t.Errorf("shard %d does not name its Cypress, its browser and its specPattern: %+v", i, got)
		}
		for _, s := range got.Specs {
			for _, shot := range s.Screenshots {
				if _, err := os.Stat(filepath.Join(env.Dir, dir, filepath.FromSlash(shot.Path))); err != nil {
					t.Errorf("%s: %v", s.Path, err)
				}
			}
			if s.Video != "" {
				if _, err := os.Stat(filepath.Join(env.Dir, dir, filepath.FromSlash(s.Video))); err != nil {
					t.Errorf("%s: %v", s.Path, err)
				}
			}
		}
		all = append(all, got.Specs...)
	}
	return all, cli(t, env, append([]string{"spec", "check", ".vtc/spec-plan.json"}, dirs...)...)
}

func bySpec(t *testing.T, all []spec.SpecResult, path string) spec.SpecResult {
	t.Helper()
	i := slices.IndexFunc(all, func(s spec.SpecResult) bool { return s.Path == path })
	if i < 0 {
		t.Fatalf("no result of %s", path)
	}
	return all[i]
}

func TestCypressEndToEnd(t *testing.T) {
	dir, env := cypressProject(t)
	all, check := cypressShards(t, env, "e2e", "2", ".vtc/spec/0", ".vtc/spec/1")
	if check.code != app.ExitOK || !strings.Contains(check.stdout, "every one of the 3 specs ran exactly once") || !strings.Contains(check.stdout, "4 passed, 0 failed, 1 skipped, 1 flaky") {
		t.Errorf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
	if s := bySpec(t, all, "cypress/e2e/retry.cy.js"); !slices.Equal(s.Tests[0].Attempts, []string{"failed", "passed"}) || !s.Tests[0].Flaky() || s.Video == "" || s.StartedAt == nil || s.EndedAt == nil || s.MS == nil {
		t.Errorf("a pass on the second attempt: %+v", s)
	}
	if s := bySpec(t, all, "cypress/e2e/pass.cy.js"); len(s.Tests) != 3 || s.Tests[2].Name != "sums › of big numbers › adds" || len(s.Screenshots) != 1 || s.Screenshots[0].Width == 0 {
		t.Errorf("titles and screenshots: %+v", s)
	}
	bySpec(t, all, oddCypressSpec)
	if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
		t.Error("the name of a spec ran as a command")
	}
}

func TestCypressRunByVtcAgreesWithTheUnsplitRun(t *testing.T) {
	dir, env := cypressProject(t)
	commitAll(t, dir, ".vtc/\nnode_modules\n")
	for _, args := range [][]string{{"run", "e2e", "--serial", "--label", "reference"}, {"run", "e2e", "--concurrency", "2"}, {"compare"}} {
		if r := cli(t, env, args...); r.code != app.ExitOK {
			t.Fatalf("%v: exit %d\n%s%s", args, r.code, r.stdout, r.stderr)
		}
	}
}

func TestCypressFailuresAreNamed(t *testing.T) {
	_, env := cypressProject(t)
	all, check := cypressShards(t, env, "broken", "2", ".vtc/spec/0", ".vtc/spec/1")
	if check.code != app.ExitFail || strings.Contains(check.stdout, "no record") {
		t.Errorf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
	if s := bySpec(t, all, "broken/fail.cy.js"); !slices.Equal(s.Tests[0].Attempts, []string{"failed", "failed"}) || !strings.Contains(s.Tests[0].Message, "to equal 'right'") || s.Tests[1].Result != spec.Pass || len(s.Screenshots) == 0 {
		t.Errorf("a failed test: %+v", s)
	}
	for _, path := range []string{"broken/compile.cy.js", "broken/hook.cy.js"} {
		if s := bySpec(t, all, path); !s.Failed() {
			t.Errorf("%s must fail: %+v", path, s)
		}
	}
	if s := bySpec(t, all, "broken/empty.cy.js"); len(s.Tests) != 0 {
		t.Errorf("a spec with no tests: %+v", s)
	}
	if r := cli(t, env, "spec", "times", "merge", ".vtc/spec/0", ".vtc/spec/1"); r.code != app.ExitOK {
		t.Fatalf("times: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	again, _ := cypressShards(t, env, "broken", "1", ".vtc/spec/0")
	if order := inStartOrder(t, again); !slices.Equal(order, []string{"broken/compile.cy.js", "broken/fail.cy.js", "broken/hook.cy.js", "broken/empty.cy.js"}) {
		t.Errorf("Cypress must run the specs that failed last time first, got %v", order)
	}
}

func inStartOrder(t *testing.T, all []spec.SpecResult) []string {
	t.Helper()
	for _, s := range all {
		if s.StartedAt == nil {
			t.Fatalf("Cypress did not tell when it started %s", s.Path)
		}
	}
	return spec.Results{Specs: slices.SortedFunc(slices.Values(all), func(a, b spec.SpecResult) int { return a.StartedAt.Compare(*b.StartedAt) })}.Paths()
}

func TestCypressSpecsThatFilesMissesFailTheShard(t *testing.T) {
	_, env := cypressProject(t)
	_, check := cypressShards(t, env, "narrow", "1", ".vtc/spec/0")
	if check.code != app.ExitFail || !strings.Contains(check.stdout, "the specPattern of Cypress selects "+oddCypressSpec+", and no glob of files does") {
		t.Errorf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
}
