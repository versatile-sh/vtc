package gotest_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/splitter/gotest"
)

type counted struct {
	inner fakeRunner
	mu    sync.Mutex
	calls []string
}

func (c *counted) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	c.mu.Lock()
	c.calls = append(c.calls, name+" "+strings.Join(args, " "))
	c.mu.Unlock()
	return c.inner.Run(ctx, dir, name, args...)
}

func replayStep() port.Step {
	split := port.Split{By: gotest.Name, Shards: 4, Options: map[string][]string{"packages": {"./..."}, "flags": {"-race"}, "tests": {"true"}}}
	return port.Step{ID: "test", Run: []string{"go test -race ./..."}, Dir: "sub", Split: &split}
}

func replayRunner() *counted {
	return &counted{inner: fakeRunner{
		"/repo/sub|go list -race ./...":                          "m/a\nm/b\nm/c\nm/d\nm/e\n",
		"/repo/sub|go test -race -list ^Test|^Fuzz|^Example m/a": "TestA1\nTestA2\nTestA3\nTestA4\n",
	}}
}

func replayTimes() map[string]time.Duration {
	times := map[string]time.Duration{"m/a": 40 * time.Second}
	for _, name := range []string{"TestA1", "TestA2", "TestA3", "TestA4"} {
		times["m/a "+name] = 10 * time.Second
	}
	for _, p := range []string{"m/b", "m/c", "m/d", "m/e"} {
		times[p] = 10 * time.Millisecond
	}
	return times
}

func goTests(p port.SplitPlan) int {
	n := 0
	for _, c := range commands(p) {
		n += strings.Count(c, "go test ")
	}
	return n
}

func TestAStepGoTestReplayedWhollyLastRunStartsOneGoTestAndListsNothing(t *testing.T) {
	r := replayRunner()
	req := port.SplitRequest{Step: replayStep(), Root: "/repo", Times: replayTimes(),
		Replayed: port.Replayed{Units: []string{"m/a", "m/b", "m/c", "m/d", "m/e"}, All: true}}
	p, err := gotest.Splitter{Runner: r}.Plan(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Shards) != 1 || goTests(p) != 1 || !p.Whole {
		t.Fatalf("%d shards, %d go test processes, commands %q: want one go test of the whole step", len(p.Shards), goTests(p), commands(p))
	}
	if want := []string{`go test -json -race ./... > "$SHINSOKU_RESULTS"`}; !slices.Equal(commands(p), want) {
		t.Fatalf("commands %q, want %q: the step's own packages and flags, so go's cache answers as for the shards", commands(p), want)
	}
	if slices.ContainsFunc(r.calls, func(c string) bool { return strings.HasPrefix(c, "go list") || strings.HasPrefix(c, "go test") }) {
		t.Fatalf("calls %q: a fully replayed step must not pay for a listing", r.calls)
	}
}

func TestAStepWithOneUncachedPackageStillCutsThatPackageAndRunsTheReplayedOnesTogether(t *testing.T) {
	r := replayRunner()
	r.inner["/repo/sub|go list -race ./..."] = "m/a\nm/b\nm/c\nm/d\nm/e\nm/f\n"
	times := replayTimes()
	for _, name := range []string{"TestA1", "TestA2", "TestA3", "TestA4"} {
		times["m/a "+name] = 15 * time.Second
	}
	times["m/a"], times["m/f"] = time.Minute, 30*time.Second
	req := port.SplitRequest{Step: replayStep(), Root: "/repo", Times: times, Replayed: port.Replayed{Units: []string{"m/b", "m/c", "m/d", "m/e"}}}
	p, err := gotest.Splitter{Runner: r}.Plan(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Shards) != 4 || !slices.Equal(p.Cut, []string{"m/a"}) {
		t.Fatalf("%d shards, cut %v, note %q: want m/a cut over the 4 shards", len(p.Shards), p.Cut, p.Note)
	}
	together := slices.DeleteFunc(commands(p), func(c string) bool { return !strings.Contains(c, "m/b") })
	if len(together) != 1 || strings.Contains(together[0], "m/a") || strings.Contains(together[0], "-run") {
		t.Fatalf("commands %q: want the replayed packages in one shard of whole packages, beside no bucket of m/a", commands(p))
	}
	for _, pkg := range []string{"m/c", "m/d", "m/e", "m/f"} {
		if strings.Count(together[0], " "+pkg) != 1 {
			t.Fatalf("command %q: want %s in the same go test as m/b", together[0], pkg)
		}
	}
	if got := slices.Sorted(slices.Values(p.Units.All)); !slices.Equal(got, []string{"m/a", "m/b", "m/c", "m/d", "m/e", "m/f"}) {
		t.Fatalf("units %q: Check must still see every package", got)
	}
	if !strings.Contains(p.Note, "4 packages replayed") {
		t.Fatalf("note %q: want it to say why the replayed packages run together", p.Note)
	}
}

func TestReplayedPackagesAreSplitAsBeforeWhenEveryShardHoldsABucket(t *testing.T) {
	plain := port.SplitRequest{Step: replayStep(), Root: "/repo", Times: replayTimes()}
	want, err := gotest.Splitter{Runner: replayRunner()}.Plan(t.Context(), plain)
	if err != nil {
		t.Fatal(err)
	}
	replayed := plain
	replayed.Replayed = port.Replayed{Units: []string{"m/b", "m/c", "m/d", "m/e"}}
	got, err := gotest.Splitter{Runner: replayRunner()}.Plan(t.Context(), replayed)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(commands(got), commands(want)) {
		t.Fatalf("commands\n%q\nwant\n%q: a shard holding a bucket has its own TMPDIR, so a replayed package cannot join it and still replay", commands(got), commands(want))
	}
}

func TestReplayedPackagesWithNothingElseRunAsOneGoTest(t *testing.T) {
	req := port.SplitRequest{Step: replayStep(), Root: "/repo", Times: replayTimes(),
		Replayed: port.Replayed{Units: []string{"m/a", "m/b", "m/c", "m/d", "m/e", "m/gone"}}}
	p, err := gotest.Splitter{Runner: replayRunner()}.Plan(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Shards) != 1 || goTests(p) != 1 || strings.Contains(commands(p)[0], "m/gone") {
		t.Fatalf("commands %q: want one go test of the listed packages", commands(p))
	}
}

func TestAReplayIsIgnoredWhenGoTestCannotReplay(t *testing.T) {
	fresh := replayStep()
	fresh.Split.Options["flags"] = []string{"-race -count=1"}
	fresh.Run = []string{"go test -race -count=1 ./..."}
	cases := map[string]struct {
		req     port.SplitRequest
		goflags string
	}{
		"-count=1 in the flags":    {req: port.SplitRequest{Step: fresh}},
		"-count=1 in GOFLAGS":      {req: port.SplitRequest{Step: replayStep()}, goflags: "-count=1\n"},
		"a run narrowed by --only": {req: port.SplitRequest{Step: replayStep(), Only: []string{"./..."}}},
	}
	for name, c := range cases {
		req := c.req
		req.Root, req.Times, req.Replayed = "/repo", replayTimes(), port.Replayed{Units: []string{"m/a", "m/b", "m/c", "m/d", "m/e"}, All: true}
		r := replayRunner()
		if c.goflags != "" {
			r.inner["/repo|go env GOFLAGS"] = c.goflags
		}
		p, err := gotest.Splitter{Runner: r}.Plan(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Shards) != 4 {
			t.Fatalf("%s: %d shards, note %q: want the split as without a replay", name, len(p.Shards), p.Note)
		}
	}
}

func TestReplayedKeepsOnlyPackagesTheCacheServedWhole(t *testing.T) {
	pkg := func(name, result string, cached bool) port.TestResult {
		return port.TestResult{Name: name, Package: name, Result: result, Cached: cached}
	}
	req := port.SplitRequest{Cut: []string{"m/a"}}
	ran := []port.ShardResults{
		{Packages: []port.TestResult{pkg("m/a", "pass", true), pkg("m/b", "pass", true)}},
		{Packages: []port.TestResult{pkg("m/a", "pass", true), pkg("m/c", "pass", false), pkg("m/d", "no-tests", false)}},
	}
	got, ok := gotest.Splitter{}.Replayed(req, ran)
	if !ok || got.All || len(got.Units) != 0 {
		t.Fatalf("replayed %+v %v: want none; every shard held a bucket of m/a, so its TMPDIR was its own", got, ok)
	}
	ran = append(ran, port.ShardResults{Packages: []port.TestResult{pkg("m/e", "pass", true), pkg("m/f", "no-tests", false), pkg("m/g", "pass", false)}})
	if got, _ := (gotest.Splitter{}).Replayed(req, ran); got.All || !slices.Equal(got.Units, []string{"m/e", "m/f"}) {
		t.Fatalf("replayed %+v: want m/e and m/f, from the shard of whole packages; m/g ran", got)
	}
	got, ok = gotest.Splitter{}.Replayed(port.SplitRequest{}, ran[:1])
	if !ok || !got.All {
		t.Fatalf("replayed %+v %v: want all, every package was replayed whole", got, ok)
	}
	if _, ok := (gotest.Splitter{}).Replayed(port.SplitRequest{Only: []string{"m/b"}}, ran); ok {
		t.Fatal("a narrowed run says nothing about the packages it left out")
	}
}

func TestAReplayIsSkippedUpFrontWhenLastLayoutLeavesNoShardWithoutABucket(t *testing.T) {
	for name, prev := range map[string][][]string{
		"replayed beside buckets": {{"m/a TestA1", "m/b"}, {"m/a TestA2", "m/c"}, {"m/a TestA3", "m/d"}, {"m/a TestA4", "m/e"}},
		"replayed alone":          {{"m/b", "m/c", "m/d", "m/e"}, {"m/a TestA1"}, {"m/a TestA2"}, {"m/a TestA3", "m/a TestA4"}},
	} {
		t.Run(name, func(t *testing.T) { assertPlannedOnceAsBefore(t, prev) })
	}
}

func assertPlannedOnceAsBefore(t *testing.T, prev [][]string) {
	t.Helper()
	plain := port.SplitRequest{Step: replayStep(), Root: "/repo", Times: replayTimes(), Previous: prev}
	want, err := gotest.Splitter{Runner: replayRunner()}.Plan(t.Context(), plain)
	if err != nil {
		t.Fatal(err)
	}
	r := replayRunner()
	replayed := plain
	replayed.Replayed = port.Replayed{Units: []string{"m/b", "m/c", "m/d", "m/e"}}
	got, err := gotest.Splitter{Runner: r}.Plan(t.Context(), replayed)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(commands(got), commands(want)) {
		t.Fatalf("commands\n%q\nwant\n%q: no shard can take the replayed packages, so the plan stays as before", commands(got), commands(want))
	}
	listings := 0
	for _, c := range r.calls {
		if strings.Contains(c, " -list ") {
			listings++
		}
	}
	if listings != 1 {
		t.Fatalf("calls %q: want the tests of m/a listed once, not planned twice", r.calls)
	}
}
