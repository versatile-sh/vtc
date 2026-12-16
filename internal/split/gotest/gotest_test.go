package gotest_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/gotest"
)

type fakeRunner struct {
	mu      sync.Mutex
	outputs map[string]string
	calls   []string
}

func (f *fakeRunner) Run(_ context.Context, dir, name string, args ...string) ([]byte, error) {
	key := dir + "|" + name + "|" + strings.Join(args, "\x00")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, key)
	out, ok := f.outputs[key]
	if !ok {
		return nil, errors.New("exit status 1")
	}
	return []byte(out), nil
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func listKey(dir string, patterns ...string) string {
	return dir + "|go|" + strings.Join(append([]string{"list"}, patterns...), "\x00")
}

func testsKey(dir, pkg string) string {
	return dir + "|go|" + strings.Join([]string{"test", "-list", "^Test|^Fuzz|^Example", pkg}, "\x00")
}

func newRunner(t *testing.T) *fakeRunner {
	t.Helper()
	return &fakeRunner{outputs: map[string]string{
		listKey("/repo", "./..."):                  fixture(t, "list.txt"),
		testsKey("/repo", "example.com/app/slow"):  fixture(t, "list-slow.txt"),
		testsKey("/repo", "example.com/app/fast"):  "TestA\nTestB\nok  \texample.com/app/fast\t0.003s\n",
		testsKey("/repo", "example.com/app/empty"): "?   \texample.com/app/empty\t[no test files]\n",
	}}
}

func newGo(t *testing.T, r gotest.Runner) *gotest.Go {
	t.Helper()
	g, err := gotest.New(r)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func streamTimes(t *testing.T) gotest.Times {
	t.Helper()
	times, err := gotest.ReadTimes(strings.NewReader(fixture(t, "stream.jsonl")))
	if err != nil {
		t.Fatal(err)
	}
	return times
}

func TestReadTimesFromJSONStream(t *testing.T) {
	times := streamTimes(t)
	wantPackages := map[string]time.Duration{
		"example.com/app/fast":  50 * time.Millisecond,
		"example.com/app/slow":  231200 * time.Millisecond,
		"example.com/app/empty": 0,
	}
	if !reflect.DeepEqual(times.Packages, wantPackages) {
		t.Fatalf("packages = %v, want %v", times.Packages, wantPackages)
	}
	wantTests := map[string]map[string]time.Duration{
		"example.com/app/fast": {"TestA": 10 * time.Millisecond, "TestB": 30 * time.Millisecond},
		"example.com/app/slow": {"TestBig": 200500 * time.Millisecond, "TestOther": 30 * time.Second, "TestPanics": 5 * time.Second},
	}
	if !reflect.DeepEqual(times.Tests, wantTests) {
		t.Fatalf("tests = %v, want %v", times.Tests, wantTests)
	}
}

func TestReadTimesFromPlainLog(t *testing.T) {
	times, err := gotest.ReadTimes(strings.NewReader(fixture(t, "plain.log")))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]time.Duration{
		"example.com/app/fast":  51 * time.Millisecond,
		"example.com/app/slow":  231200 * time.Millisecond,
		"example.com/app/cover": 1500 * time.Millisecond,
		"example.com/app/empty": 0,
	}
	if !reflect.DeepEqual(times.Packages, want) {
		t.Fatalf("packages = %v, want %v", times.Packages, want)
	}
	if len(times.Tests) != 0 {
		t.Fatalf("tests = %v, want none from a plain log", times.Tests)
	}
}

func TestReadTimesReportsReadErrors(t *testing.T) {
	_, err := gotest.ReadTimes(failingReader{})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v, want the read error", err)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("boom") }

func TestListTestsPassesOnePatternArgAndDropsTrailer(t *testing.T) {
	r := newRunner(t)
	names, err := newGo(t, r).ListTests(context.Background(), "/repo", "example.com/app/slow")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"TestBig", "TestOther", "TestSkip", "TestPanics", "TestFoo", "TestFooBar", "TestWeird.Name+(x)", "ExampleSlow"}
	if !slices.Equal(names, want) {
		t.Fatalf("names = %v, want %v", names, want)
	}
	if !slices.Contains(r.calls, testsKey("/repo", "example.com/app/slow")) {
		t.Fatalf("calls = %q", r.calls)
	}
	empty, err := newGo(t, r).ListTests(context.Background(), "/repo", "example.com/app/empty")
	if err != nil || len(empty) != 0 {
		t.Fatalf("got %v, %v; want no tests and no error", empty, err)
	}
}

func TestListPackagesDefaultsToAll(t *testing.T) {
	pkgs, err := newGo(t, newRunner(t)).ListPackages(context.Background(), "/repo", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(pkgs) != 5 || pkgs[0] != "example.com/app/fast" {
		t.Fatalf("packages = %v", pkgs)
	}
}

func TestNewRejectsNilRunner(t *testing.T) {
	if _, err := gotest.New(nil); !errors.Is(err, gotest.ErrInvalidInput) {
		t.Fatalf("err = %v, want ErrInvalidInput", err)
	}
}

func planFixture(t *testing.T) (*gotest.Go, gotest.Plan) {
	t.Helper()
	times := streamTimes(t)
	times.Packages["example.com/app/huge"] = 500 * time.Second
	g := newGo(t, newRunner(t))
	plan, err := g.Plan(context.Background(), gotest.Options{Dir: "/repo", Times: times, Target: 120 * time.Second, Flags: "-race", CutTests: true})
	if err != nil {
		t.Fatal(err)
	}
	return g, plan
}

func TestPlanSplitsOversizedPackageAndVerifies(t *testing.T) {
	g, plan := planFixture(t)
	if err := g.VerifyPlan(context.Background(), plan); err != nil {
		t.Fatalf("VerifyPlan: %v", err)
	}
	var commands []string
	for _, s := range plan.Shards {
		commands = append(commands, s.Command)
	}
	want := []string{
		"go test -race example.com/app/huge",
		"go test -race -run '^(TestBig)$' example.com/app/slow",
		"go test -race example.com/app/empty example.com/app/fast example.com/app/fresh",
		`go test -race -run '^(ExampleSlow|TestFooBar|TestPanics|TestWeird\.Name\+\(x\))$' example.com/app/slow`,
		"go test -race -run '^(TestFoo|TestOther|TestSkip)$' example.com/app/slow",
		`go test -race -skip '^(TestBig|TestOther|TestSkip|TestPanics|TestFoo|TestFooBar|TestWeird\.Name\+\(x\)|ExampleSlow)$' example.com/app/slow`,
	}
	if !slices.Equal(commands, want) {
		t.Fatalf("commands =\n%s\nwant\n%s", strings.Join(commands, "\n"), strings.Join(want, "\n"))
	}
	if len(plan.Unsplit) != 1 || plan.Unsplit[0].Package != "example.com/app/huge" || !strings.Contains(plan.Unsplit[0].Reason, "exit status 1") {
		t.Fatalf("unsplit = %+v, want huge with the list error", plan.Unsplit)
	}
	if plan.Quality.Max != 500*time.Second || plan.Quality.Ratio <= 0 {
		t.Fatalf("quality = %+v", plan.Quality)
	}
	if !slices.Equal(plan.Cut, []string{"example.com/app/slow"}) {
		t.Fatalf("cut = %v", plan.Cut)
	}
}

func TestPlanKeepsPackagesWholeUnlessTestsMayBeCut(t *testing.T) {
	times := streamTimes(t)
	times.Packages["example.com/app/huge"] = 500 * time.Second
	g := newGo(t, newRunner(t))
	plan, err := g.Plan(context.Background(), gotest.Options{Dir: "/repo", Times: times, Target: 120 * time.Second, Flags: "-race"})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range plan.Shards {
		if s.Run != "" || s.Skip != "" {
			t.Fatalf("shard %+v cuts a package by test without CutTests", s)
		}
	}
	var whole []string
	for _, u := range plan.Unsplit {
		whole = append(whole, u.Package+" "+u.Reason)
	}
	if len(plan.Cut) != 0 || !slices.Contains(whole, "example.com/app/huge over target, whole (est 8m20s)") || len(whole) != 2 {
		t.Fatalf("cut %v, whole %v", plan.Cut, whole)
	}
}

func TestPlanKeepsAPackageWholeWhenItsPatternIsOverBudget(t *testing.T) {
	var names strings.Builder
	for i := range 3000 {
		fmt.Fprintf(&names, "TestAVeryLongDescriptiveNameForCase%05d\n", i)
	}
	r := &fakeRunner{outputs: map[string]string{
		listKey("/repo", "./..."):                "example.com/app/big\n",
		testsKey("/repo", "example.com/app/big"): names.String(),
	}}
	times := gotest.Times{Packages: map[string]time.Duration{"example.com/app/big": time.Hour}, Tests: map[string]map[string]time.Duration{}}
	plan, err := newGo(t, r).Plan(context.Background(), gotest.Options{Dir: "/repo", Times: times, Target: time.Minute, CutTests: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range plan.Shards {
		if len(s.Command) > gotest.PatternBudget+1024 {
			t.Fatalf("shard command of %d bytes", len(s.Command))
		}
	}
	if len(plan.Cut) != 0 || len(plan.Unsplit) != 1 || !strings.Contains(plan.Unsplit[0].Reason, "budget") {
		t.Fatalf("cut %v unsplit %+v", plan.Cut, plan.Unsplit)
	}
}

func TestPlanIsDeterministic(t *testing.T) {
	_, a := planFixture(t)
	_, b := planFixture(t)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("plans differ:\n%+v\n%+v", a, b)
	}
}

func TestPlanCustomCommandWithoutFlags(t *testing.T) {
	g := newGo(t, newRunner(t))
	plan, err := g.Plan(context.Background(), gotest.Options{Dir: "/repo", Count: 1, Command: "gotestsum -- {flags} {packages}"})
	if err != nil {
		t.Fatal(err)
	}
	want := "gotestsum -- example.com/app/empty example.com/app/fast example.com/app/fresh example.com/app/huge example.com/app/slow"
	if len(plan.Shards) != 1 || plan.Shards[0].Command != want {
		t.Fatalf("shards = %+v, want one shard %q naming every listed package", plan.Shards, want)
	}
	if err := g.VerifyPlan(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
}

func TestPlanRejectsBadOptions(t *testing.T) {
	g := newGo(t, newRunner(t))
	for name, opts := range map[string]gotest.Options{
		"no packages placeholder": {Dir: "/repo", Count: 1, Command: "go test ./..."},
		"no target or count":      {Dir: "/repo"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := g.Plan(context.Background(), opts); !errors.Is(err, gotest.ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			}
		})
	}
	if _, err := g.Plan(context.Background(), gotest.Options{Dir: "/elsewhere", Count: 1}); err == nil {
		t.Fatal("want an error when go list fails")
	}
}

func TestVerifyPlanCatchesBrokenPlans(t *testing.T) {
	cases := map[string]struct {
		edit func([]gotest.Shard) []gotest.Shard
		want string
	}{
		"unanchored bucket doubles a prefix match": {
			edit: func(s []gotest.Shard) []gotest.Shard {
				for i := range s {
					if slices.Contains(s[i].Tests, "TestFoo") {
						s[i].Run = "TestFoo|TestOther|TestSkip"
					}
				}
				return s
			},
			want: "doubled example.com/app/slow.TestFooBar",
		},
		"dropped bucket misses its tests": {
			edit: func(s []gotest.Shard) []gotest.Shard {
				return slices.DeleteFunc(s, func(x gotest.Shard) bool { return slices.Contains(x.Tests, "TestFoo") })
			},
			want: "missing example.com/app/slow.TestFoo, example.com/app/slow.TestOther, example.com/app/slow.TestSkip",
		},
		"dropped package": {
			edit: func(s []gotest.Shard) []gotest.Shard {
				return slices.DeleteFunc(s, func(x gotest.Shard) bool { return slices.Contains(x.Packages, "example.com/app/fast") })
			},
			want: "missing example.com/app/empty, example.com/app/fast, example.com/app/fresh",
		},
		"package run twice and an unknown package": {
			edit: func(s []gotest.Shard) []gotest.Shard {
				return append(s, gotest.Shard{Packages: []string{"example.com/app/fast", "example.com/app/gone"}})
			},
			want: "doubled example.com/app/fast; unexpected example.com/app/gone",
		},
		"whole package also split": {
			edit: func(s []gotest.Shard) []gotest.Shard {
				return append(s, gotest.Shard{Packages: []string{"example.com/app/slow"}})
			},
			want: "doubled example.com/app/slow",
		},
		"test named in two buckets and a test never listed": {
			edit: func(s []gotest.Shard) []gotest.Shard {
				for i := range s {
					if slices.Contains(s[i].Tests, "TestFoo") {
						s[i].Tests = append(s[i].Tests, "TestBig", "TestGhost")
					}
				}
				return s
			},
			want: "doubled example.com/app/slow.TestBig; unexpected example.com/app/slow.TestGhost",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			g, plan := planFixture(t)
			plan.Shards = c.edit(plan.Shards)
			err := g.VerifyPlan(context.Background(), plan)
			if !errors.Is(err, gotest.ErrIncomplete) {
				t.Fatalf("err = %v, want ErrIncomplete", err)
			}
			if !strings.HasSuffix(err.Error(), ": "+c.want) {
				t.Fatalf("err = %q, want it to end with %q", err, c.want)
			}
		})
	}
}

func TestVerifyPlanRejectsBadPattern(t *testing.T) {
	g, plan := planFixture(t)
	plan.Shards = append(plan.Shards, gotest.Shard{Packages: []string{"example.com/app/slow"}, Tests: []string{"X"}, Run: "("})
	if err := g.VerifyPlan(context.Background(), plan); !errors.Is(err, gotest.ErrIncomplete) {
		t.Fatalf("err = %v, want ErrIncomplete", err)
	}
}

func TestRunPatternQuotesMetacharacters(t *testing.T) {
	got := gotest.RunPattern([]string{"TestA", "Test.B*", "Test(C)|D"})
	want := `^(TestA|Test\.B\*|Test\(C\)\|D)$`
	if got != want {
		t.Fatalf("pattern = %q, want %q", got, want)
	}
}

type growingRunner struct {
	mu    sync.Mutex
	lists int
}

func (g *growingRunner) Run(_ context.Context, _, _ string, args ...string) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if args[0] != "list" {
		return nil, errors.New("unexpected command")
	}
	g.lists++
	if g.lists > 1 {
		return []byte("example.com/a\nexample.com/b\nexample.com/late\n"), nil
	}
	return []byte("example.com/a\nexample.com/b\n"), nil
}

func TestCheckRanAcceptsADeliberateTestNarrowing(t *testing.T) {
	listing := gotest.Listing{
		Packages: []string{"m/a", "m/z"},
		Tests:    map[string][]string{"m/a": {"TestHit"}, "m/z": {}},
		Narrowed: []string{"m/a", "m/z"},
	}
	ok := []gotest.Ran{
		{Packages: []string{"m/a"}, Tests: map[string][]string{"m/a": {"TestHit"}}},
		{Packages: []string{"m/z"}},
	}
	if err := gotest.CheckRan(listing, ok, nil); err != nil {
		t.Fatalf("a test left off the narrowed list is not missing: %v", err)
	}
	missed := []gotest.Ran{
		{Packages: []string{"m/a"}, Tests: map[string][]string{"m/a": {}}},
		{Packages: []string{"m/z"}},
	}
	if err := gotest.CheckRan(listing, missed, nil); err == nil || !strings.Contains(err.Error(), "missing m/a.TestHit") {
		t.Fatalf("err = %v, want the selected test missing", err)
	}
	doubled := []gotest.Ran{
		{Packages: []string{"m/a"}, Tests: map[string][]string{"m/a": {"TestHit", "TestHit"}}},
		{Packages: []string{"m/z"}},
	}
	if err := gotest.CheckRan(listing, doubled, nil); err == nil || !strings.Contains(err.Error(), "doubled m/a.TestHit") {
		t.Fatalf("err = %v, want the selected test doubled", err)
	}
}

func TestOnePlanListsOnceAndNamesEveryListedPackage(t *testing.T) {
	r := &growingRunner{}
	plan, err := newGo(t, r).Plan(t.Context(), gotest.Options{Dir: "/repo", Count: 2, Command: gotest.DefaultCommand})
	if err != nil {
		t.Fatal(err)
	}
	var named []string
	for _, s := range plan.Shards {
		named = append(named, s.Packages...)
		if strings.Contains(s.Command, "go list") {
			t.Fatalf("shard %q lists packages again when it starts", s.Command)
		}
	}
	slices.Sort(named)
	if r.lists != 1 || !slices.Equal(named, []string{"example.com/a", "example.com/b"}) || !slices.Equal(plan.Listing.Packages, named) {
		t.Fatalf("%d listings, shards name %v, listing %v: want one listing that every shard comes from", r.lists, named, plan.Listing.Packages)
	}
	ran := []gotest.Ran{{Packages: []string{"example.com/a"}}, {Packages: []string{"example.com/b"}}}
	if err := gotest.CheckRan(plan.Listing, ran, nil); err != nil {
		t.Fatalf("check against the frozen listing: %v", err)
	}
	if r.lists != 1 {
		t.Fatalf("the check listed again (%d listings): a package made during the run must not count", r.lists)
	}
	late := append(ran, gotest.Ran{Packages: []string{"example.com/late"}})
	if err := gotest.CheckRan(plan.Listing, late, nil); !errors.Is(err, gotest.ErrIncomplete) || !strings.Contains(err.Error(), "unexpected example.com/late") {
		t.Fatalf("a package outside the frozen listing: %v, want unexpected", err)
	}
}

func TestPlanOfAnEmptyListingHasNoShard(t *testing.T) {
	r := &fakeRunner{outputs: map[string]string{listKey("/repo", "./..."): ""}}
	plan, err := newGo(t, r).Plan(t.Context(), gotest.Options{Dir: "/repo", Count: 2})
	if err != nil || len(plan.Shards) != 0 {
		t.Fatalf("plan %+v err %v, want no shard", plan, err)
	}
}

func TestSubtestPatternMatchesEachLevelOfASharedParent(t *testing.T) {
	got := gotest.SubtestPattern("TestA", []string{"x/y/a", "x/y/b"})
	want := "^TestA$/^x$/^y$/^(a|b)$"
	if got != want {
		t.Fatalf("pattern = %q, want %q", got, want)
	}
	if got := gotest.SubtestPattern("TestA", []string{"x"}); got != "^TestA$/^(x)$" {
		t.Fatalf("first-level pattern = %q", got)
	}
}

func TestAWindowsCommandStaysUnderTheLimitOfItsShell(t *testing.T) {
	if got := gotest.PatternBudgetFor("windows"); got+2048 > 8191 {
		t.Fatalf("a windows pattern of %d bytes plus its command can pass the 8191 bytes the shell reads, which cut a shard command short", got)
	}
	if gotest.PatternBudgetFor("linux") != 64<<10 {
		t.Fatalf("linux budget %d", gotest.PatternBudgetFor("linux"))
	}
}
