package vxc_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/selector/gotest"
	"github.com/versatile-sh/shinsoku/selector/vxc"
	"github.com/versatile-sh/vxc/test/app"
	"github.com/versatile-sh/vxc/test/selection"
)

func TestArgsAskForAJSONDryRunAtTestLevelWithTheStepFlagsAfterTheSeparator(t *testing.T) {
	got := vxc.Args(gotest.NarrowRequest{Packages: []string{"./x/..."}, Flags: []string{"-race", "-count=1"}, Base: "abc123"})
	want := []string{"-dry-run", "-format", "json", "-granularity", "test", "-no-config", "-no-cache", "-remote=", "-since", "abc123", "./x/...", "--", "-race", "-count=1"}
	if !slices.Equal(got, want) {
		t.Fatalf("args %q, want %q", got, want)
	}
}

func repo(t *testing.T) (string, string) {
	t.Helper()
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return top, filepath.Join(top, "a", "a.go")
}

func narrowed() app.Plan {
	return app.Plan{
		Result: selection.Result{Files: []selection.Trigger{{Class: selection.Go, File: "a/a.go", Package: "m/a"}}},
		Granular: &app.Granular{
			Whole:   map[string]string{"m/w": "a changed file of class embed"},
			Tests:   map[string][]string{"m/a": {"TestHit"}},
			Build:   []string{"m/b"},
			Changed: 1,
		},
	}
}

func TestFromPlanMapsWholeAndTestsAndLeavesBuildToCompileOnly(t *testing.T) {
	top, changed := repo(t)
	got, err := vxc.FromPlan(narrowed(), top, []string{changed})
	if err != nil {
		t.Fatal(err)
	}
	if got.All || !slices.Equal(got.Whole, []string{"m/w"}) || !slices.Equal(got.Tests["m/a"], []string{"TestHit"}) || len(got.Tests) != 1 || !strings.HasPrefix(got.Engine, "vxc/test") {
		t.Fatalf("narrowing %+v", got)
	}
}

func TestFromPlanRefusesWhatCannotNarrow(t *testing.T) {
	top, changed := repo(t)
	cases := map[string]func(*app.Plan) []string{
		"fallback warning": func(p *app.Plan) []string { p.Warning = "no merge base; running every package"; return nil },
		"fallback trigger": func(p *app.Plan) []string {
			p.Result.All, p.Result.Why = true, []selection.Trigger{{Class: "fallback", File: "x"}}
			return nil
		},
		"no test level":  func(p *app.Plan) []string { p.Granular = nil; return nil },
		"skipped":        func(p *app.Plan) []string { p.Granular.Skipped = "go test flag -run"; return nil },
		"unseen change":  func(*app.Plan) []string { return []string{filepath.Join(top, "b", "b.go")} },
		"unseen sibling": func(*app.Plan) []string { return []string{filepath.Join(top, "a", "other.go")} },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			p := narrowed()
			files := []string{changed}
			if extra := edit(&p); extra != nil {
				files = extra
			}
			if got, err := vxc.FromPlan(p, top, files); err == nil {
				t.Fatalf("narrowed anyway: %+v", got)
			}
		})
	}
}

func TestFromPlanRunsEveryPackageWhenVxcSelectsAll(t *testing.T) {
	top, changed := repo(t)
	p := narrowed()
	p.Result.All, p.Result.Why, p.Granular = true, []selection.Trigger{{Class: selection.Module, File: "go.mod"}}, nil
	got, err := vxc.FromPlan(p, top, []string{changed})
	if err != nil {
		t.Fatal(err)
	}
	if !got.All || got.Reason != "module file go.mod selects every package" {
		t.Fatalf("a real All runs every package: %+v", got)
	}
}

func TestTheNarrowingIsOffUnlessTheEnvironmentAsksForVxc(t *testing.T) {
	for environ, want := range map[string]bool{"": false, vxc.EnableVar + "=": false, vxc.EnableVar + "=off": false, vxc.EnableVar + "=vxc": true} {
		if got := vxc.Enabled([]string{"PATH=/bin", environ}); got != want {
			t.Fatalf("Enabled with %q = %v, want %v", environ, got, want)
		}
	}
}
