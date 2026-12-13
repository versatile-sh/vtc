package gotest_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/selector/gotest"
	gosplit "github.com/versatile-sh/vtc/internal/split/gotest"
	"github.com/versatile-sh/vtc/port"
)

type recorder struct {
	dir  string
	args []string
}

func (r *recorder) Run(_ context.Context, dir, name string, args ...string) ([]byte, error) {
	r.dir, r.args = filepath.ToSlash(dir), append([]string{name}, args...)
	return nil, errors.New("exit status 1")
}

func TestSelectTakesItsOptionsFromTheGotestSplit(t *testing.T) {
	r := &recorder{}
	step := port.Step{ID: "test", Dir: "svc", Select: &port.Select{By: "gotest"}, Split: &port.Split{By: "gotest", Target: time.Minute, Options: map[string][]string{"packages": {"./x/..."}, "flags": {"-race -count=1"}}}}
	got, err := gotest.Selector{Runner: r}.Select(t.Context(), port.SelectRequest{Step: step, Root: "/repo", Changed: []string{"svc/x/a.go"}})
	if err != nil {
		t.Fatal(err)
	}
	if !got.All || r.dir != "/repo/svc" || !slices.Equal(r.args, []string{"go", "list", "-race", "-deps", "-test", gosplit.AffectedJSON, "./x/..."}) {
		t.Fatalf("a listing error widens to all: %+v, ran %s %v", got, r.dir, r.args)
	}
}

func TestSelectOptionsOverrideAndUnknownOnesAreInvalid(t *testing.T) {
	r := &recorder{}
	step := port.Step{ID: "unit", Select: &port.Select{By: "gotest", Options: map[string][]string{"packages": {"./a"}, "flags": {"-tags=e2e"}}}}
	if _, err := (gotest.Selector{Runner: r}).Select(t.Context(), port.SelectRequest{Step: step, Root: "/repo", Changed: []string{"a/a.go"}}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.args, []string{"go", "list", "-tags=e2e", "-deps", "-test", gosplit.AffectedJSON, "./a"}) {
		t.Fatalf("args %v", r.args)
	}
	step.Select.Options["shards"] = []string{"3"}
	if _, err := (gotest.Selector{Runner: r}).Select(t.Context(), port.SelectRequest{Step: step}); !errors.Is(err, port.ErrInvalid) {
		t.Fatalf("unknown option: %v", err)
	}
}

type envRecorder struct {
	recorder
	env map[string]string
}

func (e *envRecorder) WithEnv(env map[string]string) gosplit.Runner {
	e.env = env
	return &e.recorder
}

func TestSelectListsUnderTheStepEnv(t *testing.T) {
	r := &envRecorder{}
	step := port.Step{ID: "test", Env: map[string]string{"GOFLAGS": "-tags=e2e"}, Select: &port.Select{By: "gotest"}}
	if _, err := (gotest.Selector{Runner: r}).Select(t.Context(), port.SelectRequest{Step: step, Root: "/repo", Changed: []string{"a.go"}}); err != nil {
		t.Fatal(err)
	}
	if r.env["GOFLAGS"] != "-tags=e2e" || len(r.args) == 0 {
		t.Fatalf("the listing must see the step env, as the step does: env %v, ran %v", r.env, r.args)
	}
}

func TestValidateRefusesSelectOptionsThatDifferFromTheSplit(t *testing.T) {
	split := &port.Split{By: "gotest", Target: time.Minute, Options: map[string][]string{"packages": {"./x/..."}, "flags": {"-race  -count=1"}}}
	cases := map[string]struct {
		options map[string][]string
		ok      bool
	}{
		"the same packages and flags": {map[string][]string{"packages": {"./x/..."}, "flags": {"-race -count=1"}}, true},
		"no options":                  {nil, true},
		"other packages":              {map[string][]string{"packages": {"./..."}}, false},
		"other flags":                 {map[string][]string{"flags": {"-tags=it -count=1"}}, false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			step := port.Step{ID: "test", Split: split, Select: &port.Select{By: "gotest", Options: c.options}}
			err := gotest.Selector{}.Validate(step)
			if c.ok != (err == nil) || (err != nil && !errors.Is(err, port.ErrInvalid)) {
				t.Fatalf("err = %v, want ok %t", err, c.ok)
			}
		})
	}
	plain := port.Step{ID: "lint", Select: &port.Select{By: "gotest", Options: map[string][]string{"packages": {"./..."}, "flags": {"-tags=it"}}}}
	if err := (gotest.Selector{}).Validate(plain); err != nil {
		t.Fatalf("a step without a split takes its own options: %v", err)
	}
}

type listed struct {
	calls [][]string
}

func (l *listed) Run(_ context.Context, dir, name string, args ...string) ([]byte, error) {
	l.calls = append(l.calls, append([]string{filepath.ToSlash(dir), name}, args...))
	if args[len(args)-1] == "./..." {
		return []byte("m/svc/a\nm/svc/b\nm/svc/x/c\n"), nil
	}
	if args[len(args)-1] == "./x/..." {
		return []byte("m/svc/x/c\n"), nil
	}
	return []byte("m/svc/b\n"), nil
}

func TestPackagesResolvesPatternsFromTheProjectRoot(t *testing.T) {
	r := &listed{}
	step := port.Step{ID: "test", Dir: "svc", Split: &port.Split{By: "gotest", Shards: 2, Options: map[string][]string{"flags": {"-tags=it -count=1"}}}}
	got, err := gotest.Selector{Runner: r}.Packages(t.Context(), step, "/repo", []string{"./svc/x/...", "m/svc/b"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"m/svc/b", "m/svc/x/c"}) {
		t.Fatalf("got %v", got)
	}
	want := [][]string{
		{"/repo/svc", "go", "list", "-tags=it", "./..."},
		{"/repo/svc", "go", "list", "-tags=it", "./x/..."},
		{"/repo/svc", "go", "list", "-tags=it", "m/svc/b"},
	}
	if len(r.calls) != len(want) {
		t.Fatalf("calls %v", r.calls)
	}
	for i := range want {
		if !slices.Equal(r.calls[i], want[i]) {
			t.Fatalf("call %d: %v, want %v", i, r.calls[i], want[i])
		}
	}
	r.calls = nil
	if _, err := (gotest.Selector{Runner: r}).Packages(t.Context(), step, "/repo", []string{"./other/..."}); err != nil || r.calls[1][4] != "../other/..." {
		t.Fatalf("a pattern outside the step's dir: %v %v", err, r.calls)
	}
}

func TestSelectFlagsThatGoListWouldNotSeeAreRefused(t *testing.T) {
	for _, flags := range []string{"-count=1", "-toolexec=x", "-tags", "./a", "-race $X"} {
		step := port.Step{ID: "unit", Select: &port.Select{By: "gotest", Options: map[string][]string{"flags": {flags}}}}
		if err := (gotest.Selector{}).Validate(step); !errors.Is(err, port.ErrInvalid) {
			t.Fatalf("flags %q: %v, want a refusal", flags, err)
		}
	}
	for _, flags := range []string{"-tags=e2e -race", "-tags e2e", "-mod=mod"} {
		step := port.Step{ID: "unit", Select: &port.Select{By: "gotest", Options: map[string][]string{"flags": {flags}}}}
		if err := (gotest.Selector{}).Validate(step); err != nil {
			t.Fatalf("flags %q: %v", flags, err)
		}
	}
}

type fakeEngine struct {
	sel      port.Selection
	declined string
	calls    int
}

func (f *fakeEngine) Select(context.Context, port.SelectRequest, string, []string, []string) (port.Selection, string) {
	f.calls++
	return f.sel, f.declined
}

func TestSelectUsesTheEngineByDefaultAndGoListWhenAsked(t *testing.T) {
	req := port.SelectRequest{Step: port.Step{ID: "test", Select: &port.Select{By: "gotest"}}, Root: "/repo", Changed: []string{"a/a.go"}}
	r := &recorder{}
	e := &fakeEngine{sel: port.Selection{Units: []string{"m/a"}, Reason: "engine"}}
	got, err := (gotest.Selector{Runner: r, Engine: e}).Select(t.Context(), req)
	if err != nil || got.Reason != "engine" || e.calls != 1 || len(r.args) != 0 {
		t.Fatalf("default engine: %+v %v, engine calls %d, go list ran %v", got, err, e.calls, r.args)
	}
	req.Step.Select.Options = map[string][]string{"engine": {"golist"}}
	if _, err := (gotest.Selector{Runner: r, Engine: e}).Select(t.Context(), req); err != nil || e.calls != 1 || len(r.args) == 0 {
		t.Fatalf("engine golist: %v, engine calls %d, go list ran %v", err, e.calls, r.args)
	}
}

func TestSelectFallsBackToGoListWhenTheEngineDeclines(t *testing.T) {
	req := port.SelectRequest{Step: port.Step{ID: "test", Select: &port.Select{By: "gotest"}}, Root: "/repo", Changed: []string{"a/a.go"}}
	r := &recorder{}
	got, err := (gotest.Selector{Runner: r, Engine: &fakeEngine{declined: "the step isolates its run"}}).Select(t.Context(), req)
	if err != nil || len(r.args) == 0 || !strings.Contains(got.Reason, "go list answered, vxc declined: the step isolates its run") || got.Selector != "" {
		t.Fatalf("a declined request must be answered by go list and say why: %+v %v, ran %v", got, err, r.args)
	}
}

func TestSelectRefusesAnUnknownEngine(t *testing.T) {
	step := port.Step{ID: "test", Select: &port.Select{By: "gotest", Options: map[string][]string{"engine": {"magic"}}}}
	if _, err := (gotest.Selector{Runner: &recorder{}}).Select(t.Context(), port.SelectRequest{Step: step}); !errors.Is(err, port.ErrInvalid) {
		t.Fatalf("unknown engine: %v", err)
	}
}
