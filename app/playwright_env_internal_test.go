package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

func invocationOf(t *testing.T, step port.Step, environ ...string) port.Invocation {
	t.Helper()
	var got port.Invocation
	e := callExec(func(_ context.Context, inv port.Invocation) port.Outcome {
		got = inv
		return port.Outcome{Status: schema.StatusPassed}
	})
	env := Env{Dir: t.TempDir(), Temp: t.TempDir(), Cache: t.TempDir(), Environ: environ, Registry: DefaultRegistry(environ)}
	if out := newStepRunner(env, e, port.RunDir{Name: "r", Path: t.TempDir()}).run(t.Context(), step); out.Status != schema.StatusPassed {
		t.Fatalf("outcome %+v", out)
	}
	return got
}

func TestOnlyAPlaywrightStepIsStoppedGently(t *testing.T) {
	for name, c := range map[string]struct {
		step port.Step
		want bool
	}{
		"a shard":          {port.Step{ID: "e2e#01", SplitOf: "e2e", Splitter: "playwright", Run: []string{"true"}}, true},
		"an unsplit suite": {port.Step{ID: "e2e", Run: []string{"npx playwright test"}}, true},
		"go test":          {port.Step{ID: "unit", Run: []string{"go test ./..."}}, false},
	} {
		if got := invocationOf(t, c.step).Gentle; got != c.want {
			t.Errorf("%s: gentle %v, want %v", name, got, c.want)
		}
	}
}

func TestAPlaywrightStepKeepsItsTransformedSpecsBetweenRuns(t *testing.T) {
	step := port.Step{ID: "e2e#01", SplitOf: "e2e", Splitter: "playwright", Run: []string{"true"}, Env: map[string]string{"A": "1"}}
	got := invocationOf(t, step, "TMPDIR=/machine/tmp").Step.Env
	for _, k := range []string{"PLAYWRIGHT_TRANSFORM_CACHE_DIR", "PWTEST_CACHE_DIR"} {
		if !strings.HasPrefix(got[k], filepath.Join("/machine/tmp", "playwright-transform-cache")) {
			t.Errorf("%s %q, want the folder a plain run uses", k, got[k])
		}
	}
	if got["A"] != "1" || len(step.Env) != 1 {
		t.Fatalf("the step's own variables: %v, before %v", got, step.Env)
	}
}

func TestTheTransformFolderOfTheUserAndOtherStepsAreLeftAlone(t *testing.T) {
	step := port.Step{ID: "e2e", Run: []string{"npx playwright test"}}
	if got := invocationOf(t, step, "PWTEST_CACHE_DIR=/mine").Step.Env; len(got) != 0 {
		t.Fatalf("the user's folder was replaced: %v", got)
	}
	if got := invocationOf(t, port.Step{ID: "unit", Run: []string{"go test ./..."}}, "TMPDIR=/machine/tmp").Step.Env; len(got) != 0 {
		t.Fatalf("a go test step got %v", got)
	}
}
