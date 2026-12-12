package vxc_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/core/affect"
	"github.com/versatile-sh/shinsoku/port"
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

func TestPackageArgsAskForAPackageLevelJSONDryRun(t *testing.T) {
	got := vxc.PackageArgs([]string{"./..."}, []string{"-race"}, "abc123")
	want := []string{"-dry-run", "-format", "json", "-granularity", "package", "-no-config", "-no-cache", "-remote=", "-since", "abc123", "./...", "--", "-race"}
	if !slices.Equal(got, want) {
		t.Fatalf("args %q, want %q", got, want)
	}
}

func packagePlan() app.Plan {
	return app.Plan{Result: selection.Result{
		Total:    3,
		Selected: []selection.Selected{{Package: "m/b"}, {Package: "m/a"}},
		Files:    []selection.Trigger{{Class: selection.Go, File: "a/a.go", Package: "m/a"}},
	}}
}

func TestFromPlanPackagesReturnsTheSelectedPackagesSorted(t *testing.T) {
	top, changed := repo(t)
	got := vxc.FromPlanPackages(packagePlan(), top, []string{changed})
	if got.All || !slices.Equal(got.Units, []string{"m/a", "m/b"}) || !strings.Contains(got.Reason, "2 of 3 packages reached") {
		t.Fatalf("selection %+v", got)
	}
}

func TestFromPlanPackagesRunsEverythingWhenVxcCannotProve(t *testing.T) {
	top, changed := repo(t)
	cases := map[string]func(*app.Plan) []string{
		"warning": func(p *app.Plan) []string { p.Warning = "no merge base"; return nil },
		"fallback": func(p *app.Plan) []string {
			p.Result.Why = []selection.Trigger{{Class: "fallback", File: "x"}}
			return nil
		},
		"all": func(p *app.Plan) []string {
			p.Result.All = true
			p.Result.Why = []selection.Trigger{{Class: selection.Module, File: "go.mod"}}
			return nil
		},
		"unseen": func(*app.Plan) []string { return []string{filepath.Join(top, "b", "b.go")} },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			p := packagePlan()
			files := []string{changed}
			if extra := edit(&p); extra != nil {
				files = extra
			}
			if got := vxc.FromPlanPackages(p, top, files); !got.All {
				t.Fatalf("narrowed anyway: %+v", got)
			}
		})
	}
}

func TestEngineDeclinesWhatVxcCannotSeeAsTheStepRunsIt(t *testing.T) {
	base := port.SelectRequest{Step: port.Step{ID: "t"}, Root: "/r", Changed: []string{"a.go"}, Base: "abc"}
	cases := map[string]func(*port.SelectRequest){
		"no base":   func(r *port.SelectRequest) { r.Base = "" },
		"no change": func(r *port.SelectRequest) { r.Changed = nil },
		"isolation": func(r *port.SelectRequest) { r.Step.Isolate = "tmp" },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			req := base
			edit(&req)
			if got, declined := (vxc.PackageEngine{}).Select(t.Context(), req, "/r", nil, nil); declined == "" {
				t.Fatalf("answered a request vxc cannot see as the step runs it: %+v", got)
			}
		})
	}
}

func TestEngineRunsEveryPackageWhenAChangedFileIsNoGoFileUnderStrict(t *testing.T) {
	req := port.SelectRequest{Step: port.Step{ID: "t"}, Root: "/r", Changed: []string{"a.go", "data.json"}, Base: "abc", Strict: true}
	got, declined := (vxc.PackageEngine{}).Select(t.Context(), req, "/r", nil, nil)
	if declined != "" || !got.All || got.Selector != vxc.Selector() {
		t.Fatalf("selection %+v, declined %q", got, declined)
	}
}

func TestTheSelectorNameMatchesTheStepOwnSelectorAndCarriesAVersion(t *testing.T) {
	want := affect.OwnSelector(port.Step{Select: &port.Select{By: "gotest"}})
	if vxc.Selector() != want || strings.HasSuffix(want, "unknown") {
		t.Fatalf("engine %q, step %q", vxc.Selector(), want)
	}
}

func TestConcurrentSelectionsWithDifferentStepEnvEachSeeOnlyTheirOwn(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	files := map[string]string{
		"go.mod":      "module example.com/m\n\ngo 1.24\n",
		"p/p_a.go":    "//go:build a\n\npackage p\n\nconst X = 1\n",
		"p/p.go":      "package p\n",
		"p/p_test.go": "package p\n\nimport \"testing\"\n\nfunc TestP(t *testing.T) {}\n",
		"q/q.go":      "package q\n",
		"q/q_test.go": "package q\n\nimport \"testing\"\n\nfunc TestQ(t *testing.T) {}\n",
	}
	for name, body := range files {
		if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q", "-b", "main")
	run("add", ".")
	run("commit", "-q", "-m", "base")
	base := run("rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(dir, "p", "p_a.go"), []byte("//go:build a\n\npackage p\n\nconst X = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-q", "-m", "change")

	t.Setenv("GOWORK", "off")
	real := os.Environ()
	nowhere := t.TempDir()
	t.Setenv("PATH", nowhere)
	before := os.Environ()
	engine := vxc.PackageEngine{Environ: real}
	req := func(step map[string]string) port.SelectRequest {
		return port.SelectRequest{Step: port.Step{ID: "t", Env: step}, Root: dir, Changed: []string{"p/p_a.go"}, Base: base}
	}

	stop, same := make(chan struct{}), make(chan bool, 1)
	go func() {
		ok := true
		for {
			select {
			case <-stop:
				same <- ok
				return
			default:
				ok = ok && slices.Equal(before, os.Environ())
				time.Sleep(time.Millisecond)
			}
		}
	}()
	type answer struct {
		sel      port.Selection
		declined string
	}
	answers := make([]answer, 6)
	var wg sync.WaitGroup
	for i := range answers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var step map[string]string
			if i%2 == 1 {
				step = map[string]string{"PATH": t.TempDir()}
			}
			sel, declined := engine.Select(t.Context(), req(step), dir, []string{"./..."}, nil)
			answers[i] = answer{sel, declined}
		}()
	}
	wg.Wait()
	close(stop)
	if !<-same {
		t.Fatal("os.Environ changed while the selections ran")
	}
	if !slices.Equal(before, os.Environ()) {
		t.Fatal("os.Environ changed after the selections")
	}
	for i, a := range answers {
		if a.declined != "" {
			t.Fatalf("selection %d declined: %s", i, a.declined)
		}
		if i%2 == 0 && (a.sel.All || !slices.Equal(a.sel.Units, []string{"example.com/m/p"})) {
			t.Fatalf("selection %d with the step env of the environment that has go: %+v, want only example.com/m/p", i, a.sel)
		}
		if i%2 == 1 && !a.sel.All {
			t.Fatalf("selection %d with a PATH that has no go: %+v, want all", i, a.sel)
		}
	}
}
