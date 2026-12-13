package gotest_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	listing "github.com/versatile-sh/vtc/internal/split/gotest"
	"github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/port"
)

type fakeRunner map[string]string

type calls struct {
	mu   sync.Mutex
	list []string
}

type recorder struct {
	inner gotest.CLI
	env   map[string]string
	log   *calls
}

func newRecorder(inner gotest.CLI) *recorder {
	return &recorder{inner: inner, log: &calls{}}
}

func (r *recorder) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	r.log.mu.Lock()
	r.log.list = append(r.log.list, name+" "+strings.Join(args, " "))
	r.log.mu.Unlock()
	return r.inner.WithEnv(r.env).Run(ctx, dir, name, args...)
}

func (r *recorder) WithEnv(env map[string]string) listing.Runner {
	return &recorder{inner: r.inner, env: env, log: r.log}
}

func (r *recorder) calls() []string {
	r.log.mu.Lock()
	defer r.log.mu.Unlock()
	return slices.Clone(r.log.list)
}

func (f fakeRunner) Run(_ context.Context, dir, name string, args ...string) ([]byte, error) {
	out, ok := f[filepath.ToSlash(dir)+"|"+name+" "+strings.Join(args, " ")]
	if !ok && name == "go" && strings.Join(args, " ") == "env GOFLAGS" {
		return []byte("\n"), nil
	}
	if !ok {
		return nil, errors.New("exit status 1")
	}
	return []byte(out), nil
}

func runner() fakeRunner {
	return fakeRunner{
		"/repo/sub|go list -race ./...": "m/a\nm/b\nm/c\nm/d\nm/e\n",
	}
}

func step(split port.Split) port.Step {
	split.By = gotest.Name
	if split.Options == nil {
		split.Options = map[string][]string{"packages": {"./..."}, "flags": {"-race -count=1 -timeout 75m"}}
	}
	return port.Step{ID: "test", Run: []string{"go test -race -count=1  -timeout 75m ./..."}, Dir: "sub", Split: &split}
}

func commands(p port.SplitPlan) []string {
	var out []string
	for _, s := range p.Shards {
		out = append(out, s.Run...)
	}
	return out
}

func TestWholeIsRunWithItsStreamCaptured(t *testing.T) {
	got, err := gotest.Splitter{}.Whole(step(port.Split{Target: time.Minute}))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{`go test -json -race -count=1 -timeout 75m ./... > "$SHINSOKU_RESULTS"`}; !slices.Equal(got, want) {
		t.Fatalf("whole = %q, want %q", got, want)
	}
}

func TestOptionsAreCheckedAgainstRun(t *testing.T) {
	cases := map[string]struct {
		edit func(*port.Step)
		want string
	}{
		"run differs":     {func(s *port.Step) { s.Run = []string{"go test ./..."} }, "fix: set run: go test -race -count=1 -timeout 75m ./..."},
		"reserved flag":   {func(s *port.Step) { s.Split.Options["flags"] = []string{"-run=TestX"} }, "the flag -run=TestX"},
		"json flag":       {func(s *port.Step) { s.Split.Options["flags"] = []string{"-json"} }, "the flag -json"},
		"unknown option":  {func(s *port.Step) { s.Split.Options["tags"] = []string{"x"} }, `unknown gotest option "tags"`},
		"empty packages":  {func(s *port.Step) { s.Split.Options["packages"] = nil }, "empty packages list"},
		"two run entries": {func(s *port.Step) { s.Run = append(s.Run, "true") }, "does not match its split options"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := step(port.Split{Target: time.Minute})
			c.edit(&s)
			_, err := gotest.Splitter{}.Whole(s)
			if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}

func TestPlanWithoutTimesSpreadsEvenlyAndSaysUnbalanced(t *testing.T) {
	p, err := gotest.Splitter{Runner: runner()}.Plan(t.Context(), port.SplitRequest{Step: step(port.Split{Target: 2 * time.Minute}), Root: "/repo", Fallback: 3})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`go test -json -race -count=1 -timeout 75m m/a m/d > "$SHINSOKU_RESULTS"`,
		`go test -json -race -count=1 -timeout 75m m/b m/e > "$SHINSOKU_RESULTS"`,
		`go test -json -race -count=1 -timeout 75m m/c > "$SHINSOKU_RESULTS"`,
	}
	if got := commands(p); !slices.Equal(got, want) {
		t.Fatalf("commands =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if p.Balanced || !strings.Contains(p.Note, "no recorded times yet") {
		t.Fatalf("plan %+v must say it is unbalanced", p)
	}
}

func TestPlanUsesRecordedTimes(t *testing.T) {
	times := map[string]time.Duration{"m/a": 100 * time.Second, "m/b": 60 * time.Second, "m/c": 50 * time.Second, "m/d": 40 * time.Second, "m/e": 30 * time.Second}
	req := port.SplitRequest{Step: step(port.Split{Target: 2 * time.Minute}), Root: "/repo", Times: times, Fallback: 4}
	p, err := gotest.Splitter{Runner: runner()}.Plan(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Balanced || len(p.Shards) != 3 {
		t.Fatalf("plan %+v, want 3 balanced shards for 280s at a 120s target", p)
	}
	var estimates []time.Duration
	for _, s := range p.Shards {
		estimates = append(estimates, s.Estimate)
	}
	if want := []time.Duration{100 * time.Second, 90 * time.Second, 90 * time.Second}; !slices.Equal(estimates, want) {
		t.Fatalf("estimates %v, want %v", estimates, want)
	}
	again, err := gotest.Splitter{Runner: runner()}.Plan(t.Context(), req)
	if err != nil || !reflect.DeepEqual(p, again) {
		t.Fatalf("the same times gave another plan: %+v vs %+v (%v)", p, again, err)
	}
}

func TestStaleTimesCountAsNone(t *testing.T) {
	req := port.SplitRequest{Step: step(port.Split{Target: 2 * time.Minute}), Root: "/repo", Times: map[string]time.Duration{"m/gone": time.Hour}, Fallback: 2}
	p, err := gotest.Splitter{Runner: runner()}.Plan(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if p.Balanced || len(p.Shards) != 2 {
		t.Fatalf("plan %+v, want 2 unbalanced shards when no listed package has a time", p)
	}
}

func TestBuildFlagsReachTheListing(t *testing.T) {
	s := step(port.Split{Target: time.Hour})
	s.Split.Options["flags"] = []string{"-tags integration -race -count=1 -mod=mod"}
	s.Split.Options["tests"] = []string{"true"}
	s.Run = []string{"go test -tags integration -race -count=1 -mod=mod ./..."}
	tagged := fakeRunner{
		"/repo/sub|go list -tags integration -race -mod=mod ./...":                               "m/a\nm/tagged\n",
		"/repo/sub|go test -tags integration -race -mod=mod -list ^Test|^Fuzz|^Example m/tagged": "TestOnlyTagged\nTestTagged\n",
	}
	req := port.SplitRequest{Step: s, Root: "/repo", Times: map[string]time.Duration{"m/a": time.Second, "m/tagged": 3 * time.Hour, "m/tagged TestOnlyTagged": 2 * time.Hour, "m/tagged TestTagged": time.Hour}}
	p, err := gotest.Splitter{Runner: tagged}.Verify(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`go test -json -tags integration -race -count=1 -mod=mod -run '^(TestOnlyTagged)$' m/tagged > "$SHINSOKU_RESULTS"`,
		`go test -json -tags integration -race -count=1 -mod=mod -run '^(TestTagged)$' m/tagged > "$SHINSOKU_RESULTS"`,
		`go test -json -tags integration -race -count=1 -mod=mod m/a > "$SHINSOKU_RESULTS"`,
		`go test -json -tags integration -race -count=1 -mod=mod -skip '^(TestOnlyTagged|TestTagged)$' m/tagged > "$SHINSOKU_RESULTS"`,
	}
	if got := commands(p); !slices.Equal(got, want) {
		t.Fatalf("commands =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestVerifyFailsWhenListingFails(t *testing.T) {
	_, err := gotest.Splitter{Runner: fakeRunner{}}.Verify(t.Context(), port.SplitRequest{Step: step(port.Split{Shards: 2}), Root: "/repo"})
	if err == nil || !strings.Contains(err.Error(), "go list") {
		t.Fatalf("err = %v", err)
	}
}

func TestVerifyPassesForAPlanItMade(t *testing.T) {
	p, err := gotest.Splitter{Runner: runner()}.Verify(t.Context(), port.SplitRequest{Step: step(port.Split{Shards: 2}), Root: "/repo"})
	if err != nil || len(p.Shards) != 2 {
		t.Fatalf("plan %+v, err %v", p, err)
	}
}

const stream = `{"Action":"start","Package":"m/a"}
{"ImportPath":"m/b [m/b.test]","Action":"build-output","Output":"b_test.go:3:1: syntax error\n"}
{"Action":"run","Package":"m/a","Test":"TestOne"}
{"Action":"output","Package":"m/a","Test":"TestOne","Output":"=== RUN   TestOne\n"}
{"Action":"run","Package":"m/a","Test":"TestOne/sub"}
{"Action":"pass","Package":"m/a","Test":"TestOne/sub","Elapsed":0.5}
{"Action":"pass","Package":"m/a","Test":"TestOne","Elapsed":1.5}
{"Action":"skip","Package":"m/a","Test":"TestTwo","Elapsed":0}
{"Action":"output","Package":"m/a","Output":"ok  \tm/a\t2.000s\n"}
{"Action":"pass","Package":"m/a","Elapsed":2}
not json from a tool
`

func TestReadTurnsTheStreamIntoTextResultsAndTimes(t *testing.T) {
	var log strings.Builder
	got, err := gotest.Splitter{}.Read(strings.NewReader(stream), &log)
	if err != nil {
		t.Fatal(err)
	}
	wantLog := "b_test.go:3:1: syntax error\n=== RUN   TestOne\nok  \tm/a\t2.000s\nnot json from a tool\n"
	if log.String() != wantLog {
		t.Fatalf("log = %q, want %q", log.String(), wantLog)
	}
	wantTests := []port.TestResult{{Name: "m/a.TestOne/sub", Result: "pass", Package: "m/a"}, {Name: "m/a.TestOne", Result: "pass", Package: "m/a"}, {Name: "m/a.TestTwo", Result: "skip", Package: "m/a"}}
	if !slices.Equal(got.Tests, wantTests) {
		t.Fatalf("tests = %+v", got.Tests)
	}
	wantTimes := map[string]time.Duration{"m/a": 2 * time.Second, "m/a TestOne": 1500 * time.Millisecond}
	if !reflect.DeepEqual(got.Times, wantTimes) {
		t.Fatalf("times = %v, want %v", got.Times, wantTimes)
	}
	if _, err := (gotest.Splitter{}).Read(strings.NewReader(stream), nil); err != nil {
		t.Fatalf("read without a log: %v", err)
	}
}

func TestAPackageAddedAfterThePlanIsNeitherRunNorChecked(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/m\n\ngo 1.21\n")
	write("a/a_test.go", "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n")
	environ := append(os.Environ(), "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
	s := port.Step{ID: "test", Run: []string{"go test -count=1 ./..."}, Split: &port.Split{By: gotest.Name, Shards: 2, Options: map[string][]string{"flags": {"-count=1"}}}}
	p, err := gotest.Splitter{Runner: gotest.CLI{Environ: environ}}.Plan(t.Context(), port.SplitRequest{Step: s, Root: dir})
	if err != nil {
		t.Fatal(err)
	}
	write("z/z_test.go", "package z\n\nimport \"testing\"\n\nfunc TestLate(t *testing.T) {}\n")
	var all strings.Builder
	for i, sh := range p.Shards {
		results := filepath.Join(t.TempDir(), "r.json")
		cmd := exec.CommandContext(t.Context(), "sh", "-c", sh.Run[0])
		cmd.Dir, cmd.Env = dir, append(environ, "SHINSOKU_RESULTS="+results)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("shard %d %q: %v\n%s", i, sh.Run[0], err, out)
		}
		data, _ := os.ReadFile(results)
		all.Write(data)
	}
	got, err := gotest.Splitter{}.Read(strings.NewReader(all.String()), nil)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(got.Tests, func(r port.TestResult) bool { return r.Name == "example.com/m/z.TestLate" }) {
		t.Fatalf("tests %+v: a package that appeared after the step became ready ran, which the serial run, listing once, never does", got.Tests)
	}
	if err := (gotest.Splitter{}).Check(t.Context(), port.SplitRequest{Step: s, Root: dir, Units: p.Units}, []port.ShardResults{got}); err != nil {
		t.Fatalf("the check must judge against the listing frozen at plan time: %v", err)
	}
}

func TestOnlyDeclaredTopLevelTestsAreListed(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/g\n\ngo 1.21\n",
		"cut/cut_test.go": "package cut\n\nimport (\n\t\"fmt\"\n\t\"os\"\n\t\"testing\"\n)\n\n" +
			"func init() { fmt.Println(\"TestServer\") }\n\nfunc TestMain(m *testing.M) {\n\tfmt.Println(\"Testing...\")\n\tfmt.Println(\"TestA\")\n\tos.Exit(m.Run())\n}\n\n" +
			"func TestA(t *testing.T) {}\nfunc TestB(t *testing.T) {}\nfunc TestC(t *testing.T) {}\n" +
			"func FuzzD(f *testing.F) {}\nfunc Example() {\n\t// Output:\n}\nfunc Example_quiet() {}\nfunc Testable() {}\n",
		"cut/x_test.go": "package cut_test\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\nfunc TestE(t *testing.T) {}\n",
	}
	for name, content := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	environ := append(os.Environ(), "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
	s := port.Step{ID: "test", Run: []string{"go test -count=1 ./..."}, Split: &port.Split{By: gotest.Name, Target: time.Millisecond, Options: map[string][]string{"flags": {"-count=1"}, "tests": {"true"}}}}
	times := map[string]time.Duration{"example.com/g/cut": 3 * time.Second, "example.com/g/cut TestA": time.Second, "example.com/g/cut TestB": time.Second, "example.com/g/cut TestC": time.Second}
	r := newRecorder(gotest.CLI{Environ: environ})
	p, err := gotest.Splitter{Runner: r}.Plan(t.Context(), port.SplitRequest{Step: s, Root: dir, Times: times})
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Units.Parts["example.com/g/cut"]; !slices.Equal(got, []string{"TestA", "TestB", "TestC", "TestE", "FuzzD", "Example"}) {
		t.Fatalf("listed %q, want the declared tests, fuzz targets and examples with output: words TestMain or init print are not tests", got)
	}
	if strings.Contains(p.Note, "go test -list") || slices.ContainsFunc(r.calls(), func(c string) bool { return strings.HasPrefix(c, "go test") }) {
		t.Fatalf("note %q, calls %q: the test files parse, so planning builds and runs no test binary", p.Note, r.calls())
	}
}

func TestUnparsableTestFilesFallBackToTheListingAndSaySo(t *testing.T) {
	s := step(port.Split{Target: time.Millisecond})
	s.Split.Options = map[string][]string{"packages": {"./..."}, "flags": {"-count=1"}, "tests": {"true"}}
	s.Run = []string{"go test -count=1 ./..."}
	r := fakeRunner{
		"/repo/sub|go list ./...":                                  "m/a\n",
		"/repo/sub|go test -list ^Test|^Fuzz|^Example m/a":         "Testing...\nTestA\nTestB\nok  \tm/a\t0.1s\n",
		"/repo/sub|go list -json=Dir,TestGoFiles,XTestGoFiles m/a": `{"Dir": "/nonexistent", "TestGoFiles": ["a_test.go"]}`,
	}
	p, err := gotest.Splitter{Runner: r}.Plan(t.Context(), port.SplitRequest{Step: s, Root: "/repo", Times: map[string]time.Duration{"m/a": 2 * time.Second, "m/a TestA": time.Second, "m/a TestB": time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Units.Parts["m/a"]; !slices.Equal(got, []string{"Testing...", "TestA", "TestB"}) || !strings.Contains(p.Note, "m/a: tests listed by go test -list, which builds and runs the test binary") {
		t.Fatalf("listed %q note %q: an unparsable file keeps the old rule and says so", got, p.Note)
	}
}

func TestReadRecordsPackageResultsOfARealGoTestRun(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"go.mod":        "module example.com/pr\n\ngo 1.21\n",
		"tm/tm_test.go": "package tm\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestMain(m *testing.M) { m.Run(); os.Exit(3) }\n\nfunc TestA(t *testing.T) {}\n",
		"bf/bf_test.go": "package bf\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) { undefined() }\n",
		"nt/nt.go":      "package nt\n",
		"ok/ok_test.go": "package ok\n\nimport \"testing\"\n\nfunc TestO(t *testing.T) {}\n",
		"pn/pn.go":      "package pn\n\nfunc init() {}\n",
		"pn/pn_test.go": "package pn\n\nimport \"testing\"\n\nfunc init() { panic(\"boom\") }\n\nfunc TestP(t *testing.T) {}\n",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "go", "test", "-json", "-count=1", "./...")
	cmd.Dir, cmd.Env = dir, append(os.Environ(), "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
	out, _ := cmd.Output()
	got, err := gotest.Splitter{}.Read(strings.NewReader(string(out)), nil)
	if err != nil {
		t.Fatal(err)
	}
	results := map[string]string{}
	for _, p := range got.Packages {
		results[strings.TrimPrefix(p.Name, "example.com/pr/")] = p.Result
	}
	want := map[string]string{"tm": "fail", "bf": "build-failed", "nt": "no-tests", "ok": "pass", "pn": "fail"}
	if !reflect.DeepEqual(results, want) {
		t.Fatalf("package results %v, want %v", results, want)
	}
}

func TestListingErrorsShowTheEndOfStderr(t *testing.T) {
	_, err := gotest.CLI{}.Run(t.Context(), t.TempDir(), "sh", "-c", "x=cau; echo first >&2; echo middle >&2; echo \"real ${x}se\" >&2; exit 3")
	if err == nil || !strings.Contains(err.Error(), "real cause") || !strings.Contains(err.Error(), "first") {
		t.Fatalf("err %v", err)
	}
}

func TestListingRunsWithTheStepEnv(t *testing.T) {
	r := gotest.CLI{Environ: []string{"PATH=" + os.Getenv("PATH"), "SHINSOKU_X=base"}}.WithEnv(map[string]string{"SHINSOKU_X": "step"})
	out, err := r.Run(t.Context(), t.TempDir(), "sh", "-c", "echo $SHINSOKU_X")
	if err != nil || strings.TrimSpace(string(out)) != "step" {
		t.Fatalf("out %q err %v", out, err)
	}
}

func TestCheckFailsOnAMissingOrDoubledUnit(t *testing.T) {
	listed := fakeRunner{
		"/repo/sub|go list -race ./...":                          "m/a\nm/b\n",
		"/repo/sub|go test -race -list ^Test|^Fuzz|^Example m/b": "TestOne\nTestTwo\n",
	}
	req := port.SplitRequest{Step: step(port.Split{Shards: 2}), Root: "/repo", Cut: []string{"m/b"}, Units: port.Units{All: []string{"m/a", "m/b"}, Parts: map[string][]string{"m/b": {"TestOne", "TestTwo"}}}}
	pkg := func(name string) port.TestResult { return port.TestResult{Name: name, Result: "pass", Package: name} }
	test := func(p, name string) port.TestResult {
		return port.TestResult{Name: p + "." + name, Result: "pass", Package: p}
	}
	cases := map[string]struct {
		ran  []port.ShardResults
		want string
	}{
		"complete": {[]port.ShardResults{
			{Packages: []port.TestResult{pkg("m/a")}},
			{Packages: []port.TestResult{pkg("m/b")}, Tests: []port.TestResult{test("m/b", "TestOne"), test("m/b", "TestOne/sub")}},
			{Packages: []port.TestResult{pkg("m/b")}, Tests: []port.TestResult{test("m/b", "TestTwo")}},
		}, ""},
		"a package in no shard": {[]port.ShardResults{{Packages: []port.TestResult{pkg("m/b")}}}, "missing m/a"},
		"a test in no bucket": {[]port.ShardResults{
			{Packages: []port.TestResult{pkg("m/a")}},
			{Packages: []port.TestResult{pkg("m/b")}, Tests: []port.TestResult{test("m/b", "TestOne")}},
			{Packages: []port.TestResult{pkg("m/b")}},
		}, "missing m/b.TestTwo"},
		"a whole package twice": {[]port.ShardResults{
			{Packages: []port.TestResult{pkg("m/a")}},
			{Packages: []port.TestResult{pkg("m/b")}, Tests: []port.TestResult{test("m/b", "TestOne"), test("m/b", "TestTwo")}},
			{Packages: []port.TestResult{pkg("m/b")}, Tests: []port.TestResult{test("m/b", "TestOne"), test("m/b", "TestTwo")}},
		}, "doubled m/b.TestOne, m/b.TestTwo"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			err := gotest.Splitter{Runner: listed}.Check(t.Context(), req, c.ran)
			if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
				t.Fatalf("err %v, want %q", err, c.want)
			}
		})
	}
}

func TestCommandTemplateShapesTheWholeAndTheShards(t *testing.T) {
	s := step(port.Split{Shards: 2})
	s.Split.Options = map[string][]string{"flags": {"-count=1"}, "command": {".bin/vxtest --all {packages} -- {flags}"}}
	s.Run = []string{".bin/vxtest --all ./... -- -count=1"}
	whole, err := gotest.Splitter{}.Whole(s)
	if err != nil || whole[0] != `.bin/vxtest --all ./... -- -json -count=1 > "$SHINSOKU_RESULTS"` {
		t.Fatalf("whole %q err %v", whole, err)
	}
	r := fakeRunner{"/repo/sub|go list ./...": "m/a\nm/b\n"}
	p, err := gotest.Splitter{Runner: r}.Plan(t.Context(), port.SplitRequest{Step: s, Root: "/repo", Fallback: 2})
	if err != nil || len(p.Shards) != 1 || !p.Whole || p.Shards[0].Run[0] != whole[0] || !strings.Contains(p.Note, "wrapper command runs unsplit") {
		t.Fatalf("plan %+v err %v: a wrapper selects what shinsoku cannot list, so it runs unsplit until proven", p, err)
	}
	v, err := gotest.Splitter{Runner: r}.Verify(t.Context(), port.SplitRequest{Step: s, Root: "/repo", Fallback: 2})
	if err != nil || !v.Whole {
		t.Fatalf("verify %+v err %v", v, err)
	}
}

func TestANarrowedWrapperRunsOnlyTheSelectedPackages(t *testing.T) {
	s := step(port.Split{Shards: 2})
	s.Split.Options = map[string][]string{"flags": {"-count=1"}, "command": {"./tw {packages} -- {flags}"}}
	s.Run = []string{"./tw ./... -- -count=1"}
	p, err := gotest.Splitter{Runner: fakeRunner{}}.Plan(t.Context(), port.SplitRequest{Step: s, Root: "/repo", Fallback: 2, Only: []string{"m/p1"}})
	want := `./tw m/p1 -- -json -count=1 > "$SHINSOKU_RESULTS"`
	if err != nil || len(p.Shards) != 1 || !p.Whole || p.Shards[0].Run[0] != want {
		t.Fatalf("plan %+v err %v, want the one wrapper run %q", p, err, want)
	}
}

func TestAGoTestPrefixIsMergedInFrontOfTheFlagsEverywhere(t *testing.T) {
	s := step(port.Split{Shards: 2})
	s.Split.Options = map[string][]string{"flags": {"-tags=b -count=1"}, "command": {"go test -tags=a {flags} {packages}"}}
	s.Run = []string{"go test -tags=a -tags=b -count=1 ./..."}
	whole, err := gotest.Splitter{}.Whole(s)
	if err != nil || whole[0] != `go test -json -tags=a -tags=b -count=1 ./... > "$SHINSOKU_RESULTS"` {
		t.Fatalf("whole %q err %v: the prefix stays in front of flags, so the last -tags wins as in the run", whole, err)
	}
	r := fakeRunner{"/repo/sub|go list -tags=a -tags=b ./...": "m/a\nm/b\n"}
	p, err := gotest.Splitter{Runner: r}.Plan(t.Context(), port.SplitRequest{Step: s, Root: "/repo"})
	if err != nil || len(p.Shards) != 2 || !strings.HasPrefix(p.Shards[0].Run[0], "go test -json -tags=a -tags=b -count=1 m/") {
		t.Fatalf("plan %+v err %v: the listing and every shard must see the prefix, in the same order", p, err)
	}
	if flags, err := gotest.Flags(s); err != nil || flags != "-tags=a -tags=b -count=1" {
		t.Fatalf("flags %q err %v", flags, err)
	}
	s.Split.Options["flags"] = []string{"-tags=b"}
	s.Split.Options["command"] = []string{"go test -count=1 {flags} {packages}"}
	s.Run = []string{"go test -count=1 -tags=b ./..."}
	if _, err := (gotest.Splitter{}).Whole(s); err != nil {
		t.Fatalf("-count=1 in the prefix counts: %v", err)
	}
	s.Split.Options["flags"] = []string{"-count=2"}
	s.Run = []string{"go test -count=1 -count=2 ./..."}
	if _, err := (gotest.Splitter{}).Whole(s); err != nil || !(gotest.Splitter{}).Replays(s) {
		t.Fatalf("a later -count=2 wins over -count=1, so cached results may replay: %v", err)
	}
}

func TestOnlyTwoCommandShapesAreAccepted(t *testing.T) {
	for template, field := range map[string]string{
		"go -C sub test {flags} {packages}":              "between go and test",
		"/usr/bin/go test {flags} {packages}":            "/usr/bin/go",
		"go1.22.0 test {flags} {packages}":               "go1.22.0",
		"env go test -bench=. {flags} {packages}":        "launcher",
		"env GOFLAGS=-tags=x go test {flags} {packages}": "launcher",
		"GOFLAGS=-tags=x go test {flags} {packages}":     "environment assignment",
		"sh -c go {packages} -- {flags}":                 "launcher",
		"nice .bin/vxtest {packages} -- {flags}":         "launcher",
		"go test {packages} -- {flags}":                  "-- in its go test command",
		"go test {packages} {flags}":                     "has {packages} where",
		"go test {flags} {packages} -- -x":               "-- in its go test command",
		"go test -- {flags} {packages}":                  "-- in its go test command",
		"go test {flags} {packages} extra":               "has extra where",
		"go test -p=1 {flags} {packages}":                "-p",
		"go test -test.tags=x {flags} {packages}":        "-test.tags",
		".bin/vxtest {packages} -- -race {flags}":        "has -race in its wrapper command",
		".bin/vxtest {flags} {packages}":                 "has {flags} in its wrapper command",
		".bin/vxtest -- {packages} -- {flags}":           "has -- in its wrapper command",
		".bin/vxtest {packages} -- {flags} extra":        "has extra in its wrapper command",
	} {
		t.Run(template, func(t *testing.T) {
			if err := wholeWithFlags("-count=1", template); !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), field) {
				t.Fatalf("err = %v, want a refusal naming %s", err, field)
			}
		})
	}
	for _, template := range []string{"go test {flags} {packages}", "go test -race -tags=a,b {flags} {packages}", ".bin/vxtest --all --seed=3 -x {packages} -- {flags}"} {
		if err := wholeWithFlags("-count=1", template); err != nil {
			t.Fatalf("%q: %v", template, err)
		}
	}
}

func TestTestPrefixIsOnlyForTestFlags(t *testing.T) {
	for _, f := range []string{"-test.tags=x", "-test.race", "-test.p=1", "-test.mod=mod", "-test.ldflags=-s"} {
		if err := wholeWithFlags("-count=1 "+f, gotest.DefaultCommand); !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), f) {
			t.Fatalf("%s: err = %v, want a refusal", f, err)
		}
	}
	for _, f := range []string{"-test.short", "-test.v", "-test.count=1", "-test.timeout=5m"} {
		if err := wholeWithFlags("-count=1 "+f, gotest.DefaultCommand); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
}

func TestFlagsASplitCannotHonourAreRefusedInEverySpelling(t *testing.T) {
	cases := map[string]func(*port.Step){
		"-test.run=TestOK":       func(s *port.Step) { s.Split.Options["flags"] = []string{"-count=1 -test.run=TestOK"} },
		"-test.failfast":         func(s *port.Step) { s.Split.Options["flags"] = []string{"-count=1 -test.failfast"} },
		"--bench=.":              func(s *port.Step) { s.Split.Options["flags"] = []string{"-count=1 --bench=."} },
		"-coverprofile=c.out":    func(s *port.Step) { s.Split.Options["flags"] = []string{"-count=1 -coverprofile=c.out"} },
		"-test.cpuprofile=c":     func(s *port.Step) { s.Split.Options["flags"] = []string{"-count=1 -test.cpuprofile=c"} },
		"-memprofile=m":          func(s *port.Step) { s.Split.Options["flags"] = []string{"-count=1 -memprofile=m"} },
		"-blockprofile=b":        func(s *port.Step) { s.Split.Options["flags"] = []string{"-count=1 -blockprofile=b"} },
		"-mutexprofile=m":        func(s *port.Step) { s.Split.Options["flags"] = []string{"-count=1 -mutexprofile=m"} },
		"-trace=t":               func(s *port.Step) { s.Split.Options["flags"] = []string{"-count=1 -trace=t"} },
		"-outputdir=d":           func(s *port.Step) { s.Split.Options["flags"] = []string{"-count=1 -outputdir=d"} },
		"-o=bin":                 func(s *port.Step) { s.Split.Options["flags"] = []string{"-count=1 -o=bin"} },
		"-run in the command":    func(s *port.Step) { s.Split.Options["command"] = []string{"go test -run X {flags} {packages}"} },
		"-run=TestOK in GOFLAGS": func(s *port.Step) { s.Env = map[string]string{"GOFLAGS": "-run=TestOK"} },
		"-run=TestOK in GOFLAGS between single quotes":    func(s *port.Step) { s.Env = map[string]string{"GOFLAGS": "-mod=mod '-run=TestOK'"} },
		"-coverprofile=c.out in GOFLAGS in double quotes": func(s *port.Step) { s.Env = map[string]string{"GOFLAGS": `"-coverprofile=c.out"`} },
		"-args":                   func(s *port.Step) { s.Split.Options["flags"] = []string{"-count=1 -args -test.short"} },
		"-c":                      func(s *port.Step) { s.Split.Options["flags"] = []string{"-count=1 -c"} },
		"$COV in flags":           func(s *port.Step) { s.Split.Options["flags"] = []string{"-count=1 $COV"} },
		"'-run=X' in flags":       func(s *port.Step) { s.Split.Options["flags"] = []string{"-count=1 '-run=X'"} },
		`\-run=X in flags`:        func(s *port.Step) { s.Split.Options["flags"] = []string{`-count=1 \-run=X`} },
		"`echo in the command":    func(s *port.Step) { s.Split.Options["command"] = []string{"go test `echo -run=X` {flags} {packages}"} },
		"${X} in the command":     func(s *port.Step) { s.Split.Options["command"] = []string{"go test ${X} {flags} {packages}"} },
		`"-run=X" in the command`: func(s *port.Step) { s.Split.Options["command"] = []string{`go test "-run=X" {flags} {packages}`} },
	}
	for want, edit := range cases {
		t.Run(want, func(t *testing.T) {
			s := step(port.Split{Target: time.Minute})
			s.Split.Options["flags"] = []string{"-count=1"}
			edit(&s)
			o := s.Split.Options
			flags := strings.Join(o["flags"], " ")
			template := gotest.DefaultCommand
			if c, ok := o["command"]; ok {
				template = c[0]
			}
			s.Run = []string{strings.Join(strings.Fields(strings.NewReplacer("{flags}", flags, "{packages}", "./...").Replace(template)), " ")}
			_, err := gotest.Splitter{}.Whole(s)
			if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), strings.Fields(want)[0]) {
				t.Fatalf("err = %v, want a refusal naming %s", err, want)
			}
		})
	}
}

func TestValidateRefusesTheEffectiveGOFLAGS(t *testing.T) {
	s := step(port.Split{Shards: 2})
	r := runner()
	r["/repo|go env GOFLAGS"] = "-mod=mod -test.run=TestOK\n"
	err := gotest.Splitter{Runner: r}.Validate(t.Context(), port.SplitRequest{Step: s, Root: "/repo"})
	if !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "-test.run=TestOK in the effective GOFLAGS") {
		t.Fatalf("err = %v", err)
	}
	for _, goflags := range []string{"'-run=TestOK'\n", "-mod=mod \"-coverprofile=c.out\"\n", "'-mod=mod\n"} {
		r["/repo|go env GOFLAGS"] = goflags
		if err := (gotest.Splitter{Runner: r}).Validate(t.Context(), port.SplitRequest{Step: s, Root: "/repo"}); !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "the effective GOFLAGS") {
			t.Fatalf("GOFLAGS %q: err = %v", goflags, err)
		}
	}
	r["/repo|go env GOFLAGS"] = "-mod=mod -test.run=TestOK\n"
	if _, err := (gotest.Splitter{Runner: r}).Plan(t.Context(), port.SplitRequest{Step: s, Root: "/repo"}); !errors.Is(err, port.ErrInvalid) {
		t.Fatalf("plan err = %v", err)
	}
}

func TestPlanNamesPackagesNeverMeasuredAndRefusesATimeoutWithCutTests(t *testing.T) {
	s := step(port.Split{Target: time.Minute})
	p, err := gotest.Splitter{Runner: runner()}.Plan(t.Context(), port.SplitRequest{Step: s, Root: "/repo", Times: map[string]time.Duration{"m/a": 2 * time.Second, "m/a TestA": time.Second, "m/a TestB": time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "4 packages never measured, so estimated: m/b, m/c, m/d, m/e"; !strings.Contains(p.Note, want) {
		t.Fatalf("note %q, want %q", p.Note, want)
	}
	if strings.Contains(p.Note, "-timeout") {
		t.Fatalf("note %q: without a cut package, -timeout is per package binary in both modes", p.Note)
	}
	s.Split.Options["tests"] = []string{"true"}
	if _, err := (gotest.Splitter{}).Whole(s); !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "-timeout") {
		t.Fatalf("err %v: tests: true with -timeout must be refused, since a cut package runs in several processes", err)
	}
	s.Split.Options["flags"] = []string{"-race -count=1"}
	s.Run = []string{"go test -race -count=1 ./..."}
	for name, env := range map[string]string{"in the step env": "-timeout=1s", "with the test. prefix": "-test.timeout=1s"} {
		s.Env = map[string]string{"GOFLAGS": env}
		if _, err := (gotest.Splitter{}).Whole(s); !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "timeout") {
			t.Fatalf("GOFLAGS %s: err %v, want the -timeout refused", name, err)
		}
	}
	s.Env = nil
	r := runner()
	r["/repo|go env GOFLAGS"] = "-timeout=1s\n"
	if _, err := (gotest.Splitter{Runner: r}).Plan(t.Context(), port.SplitRequest{Step: s, Root: "/repo"}); !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("effective GOFLAGS: err %v, want the -timeout refused", err)
	}
}

func TestAZeroTimeoutIsAcceptedWithCutTests(t *testing.T) {
	s := step(port.Split{Target: time.Minute})
	for _, flag := range []string{"-timeout=0", "-timeout 0", "-test.timeout=0s"} {
		s.Split.Options = map[string][]string{"packages": {"./..."}, "flags": {"-count=1 " + flag}, "tests": {"true"}}
		s.Run = []string{"go test -count=1 " + flag + " ./..."}
		if _, err := (gotest.Splitter{}).Whole(s); err != nil {
			t.Fatalf("%s: %v: no limit in either mode is the same limit", flag, err)
		}
	}
}

func TestAQuotedGOFLAGSValueWithASpaceIsAccepted(t *testing.T) {
	s := step(port.Split{Shards: 2})
	s.Env = map[string]string{"GOFLAGS": `"-tags=a b" -count=1`}
	if _, err := (gotest.Splitter{}).Whole(s); err != nil {
		t.Fatalf("a valid quoted GOFLAGS value must pass: %v", err)
	}
}

func TestAnEmptyListingRunsTheUnsplitCommand(t *testing.T) {
	s := step(port.Split{Shards: 2})
	r := fakeRunner{"/repo/sub|go list -race ./...": ""}
	p, err := gotest.Splitter{Runner: r}.Verify(t.Context(), port.SplitRequest{Step: s, Root: "/repo", Fallback: 2})
	if err != nil {
		t.Fatal(err)
	}
	whole, err := gotest.Splitter{}.Whole(s)
	if err != nil {
		t.Fatal(err)
	}
	if got := commands(p); !slices.Equal(got, whole) || !strings.Contains(p.Note, "no package listed") {
		t.Fatalf("plan %+v, want the unsplit command %q as the only shard", p, whole)
	}
}

func TestCheckFollowsEveryTestOfACutPackage(t *testing.T) {
	listed := fakeRunner{
		"/repo/sub|go list -race ./...":                          "m/a\nm/b\n",
		"/repo/sub|go test -race -list ^Test|^Fuzz|^Example m/b": "TestOne\nTestTwo\n",
	}
	ran := []port.ShardResults{
		{Packages: []port.TestResult{{Name: "m/a", Result: "pass", Package: "m/a"}}},
		{Packages: []port.TestResult{{Name: "m/b", Result: "pass", Package: "m/b"}}, Tests: []port.TestResult{{Name: "m/b.TestOne", Result: "pass", Package: "m/b"}}},
	}
	req := port.SplitRequest{Step: step(port.Split{Shards: 2}), Root: "/repo", Units: port.Units{All: []string{"m/a", "m/b"}, Parts: map[string][]string{"m/b": {"TestOne", "TestTwo"}}}}
	if err := (gotest.Splitter{Runner: listed}).Check(t.Context(), req, ran); err != nil {
		t.Fatalf("a package run whole in one shard needs no test check: %v", err)
	}
	req.Cut = []string{"m/b"}
	if err := (gotest.Splitter{Runner: listed}).Check(t.Context(), req, ran); err == nil || !strings.Contains(err.Error(), "missing m/b.TestTwo") {
		t.Fatalf("err = %v, want TestTwo missing from the cut package", err)
	}
}

func TestOnlyTestsRunsAnAnchoredPatternAndCheckDropsTheOmittedTest(t *testing.T) {
	s := step(port.Split{Target: time.Hour})
	r := fakeRunner{"/repo/sub|go list -race m/a m/z m/b": "m/a\nm/z\nm/b\n"}
	req := port.SplitRequest{
		Step: s, Root: "/repo", Fallback: 2, Only: []string{"m/a", "m/z", "m/b"},
		OnlyTests: map[string][]string{"m/a": {"TestOther", "TestHit"}, "m/z": {}},
		Times:     map[string]time.Duration{"m/a": time.Millisecond, "m/z": time.Millisecond, "m/b": time.Millisecond},
	}
	p, err := gotest.Splitter{Runner: r}.Plan(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	got := commands(p)
	if !commandHas(got, "m/a", "-run '^(TestHit|TestOther)$'") || !commandHas(got, "m/z", "-run '^$'") || commandHas(got, "m/b", "-run ") {
		t.Fatalf("commands =\n%s\nwant m/a anchored to its tests, m/z built with ^$, m/b whole", strings.Join(got, "\n"))
	}
	req.Units, req.Cut = p.Units, p.Cut
	pkg := func(name string) port.TestResult { return port.TestResult{Name: name, Result: "pass", Package: name} }
	hit := port.TestResult{Name: "m/a.TestHit", Result: "pass", Package: "m/a"}
	other := port.TestResult{Name: "m/a.TestOther", Result: "pass", Package: "m/a"}
	ran := []port.ShardResults{
		{Packages: []port.TestResult{pkg("m/a")}, Tests: []port.TestResult{hit, other}},
		{Packages: []port.TestResult{pkg("m/z")}},
		{Packages: []port.TestResult{pkg("m/b")}, Tests: []port.TestResult{{Name: "m/b.TestB", Result: "pass", Package: "m/b"}}},
	}
	if err := (gotest.Splitter{}).Check(t.Context(), req, ran); err != nil {
		t.Fatalf("a test left off the narrowed list is not missing: %v", err)
	}
	ran[0].Tests = []port.TestResult{hit}
	if err := (gotest.Splitter{}).Check(t.Context(), req, ran); err == nil || !strings.Contains(err.Error(), "missing m/a.TestOther") {
		t.Fatalf("err = %v, want the selected test missing", err)
	}
	ran[0].Tests = []port.TestResult{hit, other, other}
	if err := (gotest.Splitter{}).Check(t.Context(), req, ran); err == nil || !strings.Contains(err.Error(), "doubled m/a.TestOther") {
		t.Fatalf("err = %v, want the selected test doubled", err)
	}
}

func commandHas(commands []string, pkg, fragment string) bool {
	for _, c := range commands {
		if strings.Contains(c, pkg) && strings.Contains(c, fragment) {
			return true
		}
	}
	return false
}

func TestANarrowedSplitStaysCompleteOverTheSelectedPackagesOnly(t *testing.T) {
	r := runner()
	r["/repo/sub|go list -race m/a m/c"] = "m/a\nm/c\n"
	req := port.SplitRequest{Step: step(port.Split{Shards: 2}), Root: "/repo", Only: []string{"m/a", "m/c"}}
	p, err := gotest.Splitter{Runner: r}.Plan(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	got := commands(p)
	if !slices.Equal(p.Units.All, []string{"m/a", "m/c"}) {
		t.Fatalf("frozen units %v, want the selected packages only", p.Units.All)
	}
	req.Units = p.Units
	for _, c := range got {
		if strings.Contains(c, "m/b") || strings.Contains(c, "./...") {
			t.Fatalf("a shard runs an excluded package: %s", c)
		}
	}
	pkg := func(name string) port.TestResult { return port.TestResult{Name: name, Result: "pass", Package: name} }
	ran := []port.ShardResults{{Packages: []port.TestResult{pkg("m/a")}}, {Packages: []port.TestResult{pkg("m/c")}}, {}}
	if err := (gotest.Splitter{Runner: r}).Check(t.Context(), req, ran); err != nil {
		t.Fatalf("the check judges against the selected packages, not ./...: %v", err)
	}
	ran[2].Packages = []port.TestResult{pkg("m/b")}
	if err := (gotest.Splitter{Runner: r}).Check(t.Context(), req, ran); err == nil || !strings.Contains(err.Error(), "unexpected m/b") {
		t.Fatalf("a package the selection excluded must fail the check: %v", err)
	}
	ran[2].Packages = nil
	ran = ran[1:]
	if err := (gotest.Splitter{Runner: r}).Check(t.Context(), req, ran); err == nil || !strings.Contains(err.Error(), "missing m/a") {
		t.Fatalf("a selected package that did not run must fail the check: %v", err)
	}
}

func TestReplaysUnlessTheFlagsEndOnCountOne(t *testing.T) {
	cases := map[string]struct {
		flags, cached string
		want          bool
	}{
		"-count=1":                      {"-count=1", "", false},
		"no -count":                     {"-race", "", true},
		"-count=2":                      {"-count=2", "", true},
		"allow-cached, no -count":       {"-race", "true", true},
		"allow-cached with -count 1":    {"-count 1", "true", false},
		"allow-cached: false, no count": {"-race", "false", true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			opts := map[string][]string{"packages": {"./..."}, "flags": {c.flags}}
			if c.cached != "" {
				opts["allow-cached"] = []string{c.cached}
			}
			s := step(port.Split{Shards: 2, Options: opts})
			s.Run = []string{"go test " + c.flags + " ./..."}
			if got := (gotest.Splitter{}).Replays(s); got != c.want {
				t.Fatalf("Replays = %t, want %t", got, c.want)
			}
		})
	}
}

func wholeWithFlags(flags, template string) error {
	s := step(port.Split{Shards: 2})
	s.Split.Options = map[string][]string{"flags": {flags}, "command": {template}}
	s.Run = []string{strings.Join(strings.Fields(strings.NewReplacer("{flags}", flags, "{packages}", "./...").Replace(template)), " ")}
	_, err := gotest.Splitter{}.Whole(s)
	return err
}

func TestOnlyFlagsKnownToBeSafeWhenSplitPass(t *testing.T) {
	for _, flags := range []string{
		"-count=1 -race -short -v -parallel=2 -shuffle=on -cpu 1,2 -timeout 5m -tags=a,b -vet=off",
		"--count 1 -test.short -mod=mod -trimpath -cover -covermode=atomic -coverpkg=./... -ldflags=-s -gcflags=all=-N",
		"-count=1 -race -gcflags=modernc.org/...=-d=checkptr=0 -asmflags=std=-trimpath",
	} {
		if err := wholeWithFlags(flags, gotest.DefaultCommand); err != nil {
			t.Fatalf("flags %q: %v", flags, err)
		}
	}
	if err := wholeWithFlags("-count=1", ".bin/vxtest --all --seed=3 -x {packages} -- {flags}"); err != nil {
		t.Fatalf("the wrapper's own arguments before the first placeholder must pass verbatim: %v", err)
	}
	for field, c := range map[string]struct{ flags, template string }{
		"-newflag":            {"-count=1 -newflag", gotest.DefaultCommand},
		"--all":               {"-count=1", ".bin/vxtest {packages} --all -- {flags}"},
		"-afterflag":          {"-count=1", ".bin/vxtest --all {packages} -- -afterflag {flags}"},
		"-coverprofile=c.out": {"-count=1", "go test -coverprofile=c.out {flags} {packages}"},
		"$SEL":                {"-count=1", ".bin/vxtest $SEL {packages} -- {flags}"},
		"./extra/...":         {"-count=1 ./extra/...", gotest.DefaultCommand},
		"extra":               {"-count=1", "go test {flags} {packages} extra"},
		"-gcflags=-N":         {"-count=1 -gcflags=-N", gotest.DefaultCommand},
		"-p":                  {"-count=1 -p", gotest.DefaultCommand},
		"&&":                  {"-count=1", "go test {flags} {packages} && true"},
		"*":                   {"-count=1 -tags *", gotest.DefaultCommand},
		"~/x":                 {"-count=1 -modfile ~/x", gotest.DefaultCommand},
		";":                   {"-count=1 ;", gotest.DefaultCommand},
	} {
		t.Run(field, func(t *testing.T) {
			if err := wholeWithFlags(c.flags, c.template); !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), field) {
				t.Fatalf("err = %v, want a refusal naming %s", err, field)
			}
		})
	}
}

var helpFlag = regexp.MustCompile(`(?m)^\t-([A-Za-z][A-Za-z0-9._-]*)`)

func TestEveryDocumentedFlagIsDecided(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatalf("this test reads the help of the go tool, which is not on PATH: %v", err)
	}
	seen := map[string]bool{}
	for _, topic := range []string{"testflag", "test", "build"} {
		out, err := exec.CommandContext(t.Context(), "go", "help", topic).Output()
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range helpFlag.FindAllStringSubmatch(string(out), -1) {
			seen[m[1]] = true
		}
	}
	if len(seen) < 50 {
		t.Fatalf("read only %d flags from go help: the help format changed", len(seen))
	}
	for name := range seen {
		err := wholeWithFlags("-count=1 -"+name+"=1", gotest.DefaultCommand)
		if err != nil && strings.Contains(err.Error(), "does not know to be safe") {
			t.Errorf("-%s is documented by go help but neither safe nor refused: decide it in the flag table", name)
		}
	}
}

func TestASplitThatCannotPayRunsAsOneCheckedUnsplitGoTest(t *testing.T) {
	small := map[string]time.Duration{"m/a": 10 * time.Second, "m/b": 10 * time.Second, "m/c": 10 * time.Second, "m/d": 10 * time.Second, "m/e": 10 * time.Second}
	cases := map[string]struct {
		split    port.Split
		min      string
		times    map[string]time.Duration
		jobs     int
		unsplit  string
		wantMore bool
	}{
		"one shard":                   {split: port.Split{Shards: 1}, jobs: 8, unsplit: "the plan has one shard"},
		"recorded total under 2x":     {split: port.Split{Target: 30 * time.Second}, times: small, jobs: 2, unsplit: "its recorded total 50s is under the 1m0s a split needs to pay (min)"},
		"recorded total under min":    {split: port.Split{Target: 10 * time.Second}, min: "1m", times: small, jobs: 2, unsplit: "under the 1m0s"},
		"recorded total over min":     {split: port.Split{Target: 10 * time.Second}, min: "40s", times: small, jobs: 2, wantMore: true},
		"no more packages than jobs":  {split: port.Split{Target: 2 * time.Minute}, jobs: 5, unsplit: "5 packages, no more than the 5 jobs"},
		"more packages than jobs":     {split: port.Split{Target: 2 * time.Minute}, jobs: 4, wantMore: true},
		"min 0s always splits":        {split: port.Split{Target: 2 * time.Minute}, min: "0s", jobs: 8, wantMore: true},
		"a shard count is the user's": {split: port.Split{Shards: 3}, jobs: 8, wantMore: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := step(c.split)
			s.Split.Options["local"] = []string{"shards"}
			if c.min != "" {
				s.Split.Options["min"] = []string{c.min}
			}
			req := port.SplitRequest{Step: s, Root: "/repo", Times: c.times, Fallback: c.jobs}
			p, err := gotest.Splitter{Runner: runner()}.Plan(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			if c.wantMore {
				if len(p.Shards) < 2 || strings.Contains(p.Note, "unsplit") {
					t.Fatalf("plan %+v, want a split", p)
				}
				return
			}
			want := []string{`go test -json -race -count=1 -timeout 75m m/a m/b m/c m/d m/e > "$SHINSOKU_RESULTS"`}
			if got := commands(p); !slices.Equal(got, want) || p.Whole || !p.Balanced || !strings.Contains(p.Note, "runs unsplit as one go test") || !strings.Contains(p.Note, c.unsplit) {
				t.Fatalf("plan %+v, want one unsplit go test that is still checked, saying %q", p, c.unsplit)
			}
			if len(p.Shards) != 1 || !slices.Equal(p.Shards[0].Units, []string{"m/a", "m/b", "m/c", "m/d", "m/e"}) {
				t.Fatalf("unsplit shard units %+v, want every listed package, so the result cache can key the shard", p.Shards)
			}
			req.Units, req.Cut = p.Units, p.Cut
			pkg := func(name string) port.TestResult { return port.TestResult{Name: name, Result: "pass", Package: name} }
			all := port.ShardResults{Packages: []port.TestResult{pkg("m/a"), pkg("m/b"), pkg("m/c"), pkg("m/d"), pkg("m/e")}}
			if err := (gotest.Splitter{}).Check(t.Context(), req, []port.ShardResults{all}); err != nil {
				t.Fatalf("the one shard ran every listed package: %v", err)
			}
			short := port.ShardResults{Packages: all.Packages[:4]}
			if err := (gotest.Splitter{}).Check(t.Context(), req, []port.ShardResults{short}); err == nil || !strings.Contains(err.Error(), "missing m/e") {
				t.Fatalf("err %v: the completeness check still judges the unsplit run against the frozen listing", err)
			}
			again, err := gotest.Splitter{Runner: runner()}.Verify(t.Context(), req)
			if err != nil || !slices.Equal(commands(again), want) {
				t.Fatalf("verify %+v: %v", again, err)
			}
		})
	}
}

func TestMinMustBeADuration(t *testing.T) {
	for _, v := range []string{"soon", "-1s"} {
		s := step(port.Split{Target: time.Minute})
		s.Split.Options["min"] = []string{v}
		if _, err := (gotest.Splitter{}).Whole(s); !errors.Is(err, port.ErrInvalid) || !strings.Contains(err.Error(), "min that is not a duration") {
			t.Fatalf("min %q: err %v", v, err)
		}
	}
}

func TestTestFilesAreReadThroughTheOverlay(t *testing.T) {
	files := map[string]string{
		"go.mod":         "module example.com/o\n\ngo 1.21\n",
		"p/a_test.go":    "package p\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\nfunc TestB(t *testing.T) {}\n",
		"p/gone_test.go": "package p\n\nimport \"testing\"\n\nfunc TestGone(t *testing.T) {}\n",
		"ov/a.txt":       "package p\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\nfunc TestOverlay(t *testing.T) {}\n",
		"ov/new.txt":     "package p\n\nimport \"testing\"\n\nfunc TestAdded(t *testing.T) {}\n",
		"ov.json":        `{"Replace":{"p/a_test.go":"ov/a.txt","p/gone_test.go":"","p/new_test.go":"ov/new.txt"}}`,
	}
	times := map[string]time.Duration{"example.com/o/p": 3 * time.Second, "example.com/o/p TestA": time.Second, "example.com/o/p TestB": time.Second, "example.com/o/p TestGone": time.Second}
	for name, c := range map[string]struct{ flags, goflags string }{
		"in flags":            {flags: "-count=1 -overlay=ov.json"},
		"in the step GOFLAGS": {flags: "-count=1", goflags: "-overlay=ov.json"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for f, content := range files {
				if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, f), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			s := port.Step{ID: "test", Run: []string{"go test " + c.flags + " ./..."}, Split: &port.Split{By: gotest.Name, Target: time.Millisecond,
				Options: map[string][]string{"flags": {c.flags}, "tests": {"true"}, "min": {"0s"}}}}
			if c.goflags != "" {
				s.Env = map[string]string{"GOFLAGS": c.goflags}
			}
			environ := append(os.Environ(), "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
			r := newRecorder(gotest.CLI{Environ: environ})
			p, err := gotest.Splitter{Runner: r}.Plan(t.Context(), port.SplitRequest{Step: s, Root: dir, Times: times})
			if err != nil {
				t.Fatal(err)
			}
			if got := p.Units.Parts["example.com/o/p"]; !slices.Equal(got, []string{"TestA", "TestOverlay", "TestAdded"}) {
				t.Fatalf("listed %q, want the tests of the files the overlay gives go test, not the files on disk (note %q)", got, p.Note)
			}
			if slices.ContainsFunc(r.calls(), func(c string) bool { return strings.HasPrefix(c, "go test") }) {
				t.Fatalf("calls %q: the overlay is read, not run", r.calls())
			}
		})
	}
}
