package gotest_test

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/gotest"
)

func ms(n int) time.Duration { return time.Duration(n) * time.Millisecond }

func everyUnitOnce(t *testing.T, in gotest.AssignInput, a gotest.Assignment) {
	t.Helper()
	seen := map[string]int{}
	for _, b := range a.Bins {
		var cost time.Duration
		for _, c := range b.Calls {
			cost += c.Cost
		}
		if cost != b.Cost {
			t.Fatalf("bin %v costs %s, its calls %s", b.Units, b.Cost, cost)
		}
		for _, u := range b.Units {
			seen[u]++
		}
	}
	want := map[string]int{}
	for _, p := range in.Packages {
		if !slices.Contains(a.Cut, p) {
			want[p] = 1
			continue
		}
		for _, name := range in.Tests[p] {
			want[p+" "+name] = 1
		}
	}
	if !reflect.DeepEqual(seen, want) {
		t.Fatalf("units %v, want each of %v exactly once", seen, want)
	}
}

func dominant() gotest.AssignInput {
	in := gotest.AssignInput{Times: gotest.Times{Packages: map[string]time.Duration{}, Tests: map[string]map[string]time.Duration{}},
		Tests: map[string][]string{}, Count: 4}
	in.Packages = []string{"m/big", "m/s1", "m/s2", "m/s3"}
	in.Times.Packages["m/big"] = 8 * time.Second
	in.Times.Tests["m/big"] = map[string]time.Duration{}
	for i := range 8 {
		name := fmt.Sprintf("Test%d", i)
		in.Tests["m/big"] = append(in.Tests["m/big"], name)
		in.Times.Tests["m/big"][name] = time.Second
	}
	for _, p := range in.Packages[1:] {
		in.Times.Packages[p] = 500 * time.Millisecond
	}
	return in
}

func TestAssignCutsOneDominantPackageIntoExactlyKBins(t *testing.T) {
	in := dominant()
	a, err := gotest.Assign(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Bins) != 4 || !slices.Equal(a.Cut, []string{"m/big"}) {
		t.Fatalf("bins %d cut %v, want 4 bins and m/big cut by test", len(a.Bins), a.Cut)
	}
	if bound := a.Ideal + time.Second + 2*gotest.DefaultOverhead; a.Max > bound {
		t.Fatalf("slowest bin %s, want within one test and one invocation of the %s ideal (%s), not the 8s package alone", a.Max, a.Ideal, bound)
	}
	everyUnitOnce(t, in, a)
}

func TestAssignNeverCutsManyTinyPackages(t *testing.T) {
	in := gotest.AssignInput{Times: gotest.Times{Packages: map[string]time.Duration{}, Tests: map[string]map[string]time.Duration{}},
		Tests: map[string][]string{}, Count: 4}
	for i := range 200 {
		p := fmt.Sprintf("m/p%03d", i)
		in.Packages = append(in.Packages, p)
		in.Times.Packages[p] = ms(40 + i%7*10)
		in.Tests[p] = []string{"TestA", "TestB"}
		in.Times.Tests[p] = map[string]time.Duration{"TestA": in.Times.Packages[p] / 2, "TestB": in.Times.Packages[p] / 2}
	}
	a, err := gotest.Assign(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Cut) != 0 || len(a.Bins) != 4 {
		t.Fatalf("cut %v into %d bins: a package must be cut only when the gain beats one more invocation", a.Cut, len(a.Bins))
	}
	if r := float64(a.Max) / float64(a.Ideal); r > 1.01 {
		t.Fatalf("max/ideal %.3f, want whole packages already balanced", r)
	}
	everyUnitOnce(t, in, a)
}

func TestAssignSpreadsEqualWeightsEvenly(t *testing.T) {
	in := gotest.AssignInput{Times: gotest.Times{Packages: map[string]time.Duration{}}, Count: 4}
	for i := range 12 {
		p := fmt.Sprintf("m/p%02d", i)
		in.Packages = append(in.Packages, p)
		in.Times.Packages[p] = time.Second
	}
	a, err := gotest.Assign(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range a.Bins {
		if len(b.Units) != 3 || b.Cost != 3*(time.Second+gotest.DefaultOverhead) {
			t.Fatalf("bin %v costs %s, want 3 packages each", b.Units, b.Cost)
		}
	}
}

func TestAssignLeavesBinsEmptyWhenThereIsLessWorkThanShards(t *testing.T) {
	in := gotest.AssignInput{Packages: []string{"m/a", "m/b"}, Times: gotest.Times{Packages: map[string]time.Duration{"m/a": time.Second, "m/b": time.Second}}, Count: 5}
	a, err := gotest.Assign(in)
	if err != nil {
		t.Fatal(err)
	}
	var full int
	for i, b := range a.Bins {
		if len(b.Calls) > 0 {
			full++
			continue
		}
		if i < 2 {
			t.Fatalf("empty bin at %d: empty bins come last", i)
		}
	}
	if len(a.Bins) != 5 || full != 2 {
		t.Fatalf("%d bins, %d with work: want the 5 asked, 2 holding one package each", len(a.Bins), full)
	}
	everyUnitOnce(t, in, a)
}

func TestAssignCutsOnlyWhenTheGainBeatsTheOverhead(t *testing.T) {
	in := gotest.AssignInput{Packages: []string{"m/a", "m/b"}, Count: 2, Tests: map[string][]string{"m/a": {"TestA", "TestB"}},
		Times: gotest.Times{Packages: map[string]time.Duration{"m/a": ms(1200), "m/b": ms(800)},
			Tests: map[string]map[string]time.Duration{"m/a": {"TestA": ms(600), "TestB": ms(600)}}}}
	cheap, err := gotest.Assign(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(cheap.Cut) != 0 {
		t.Fatalf("cut %v: each bucket of m/a pays the overhead, so halving it makes the slowest shard 1.4s, not 1.3s", cheap.Cut)
	}
	in.Overhead = 10 * time.Millisecond
	in.Times.Packages["m/b"] = ms(200)
	worth, err := gotest.Assign(in)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(worth.Cut, []string{"m/a"}) {
		t.Fatalf("cut %v: with a 10ms overhead, cutting m/a takes the slowest shard from 1.21s to 820ms", worth.Cut)
	}
	everyUnitOnce(t, in, worth)
}

func TestAssignIsDeterministic(t *testing.T) {
	in := dominant()
	first, err := gotest.Assign(in)
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for range 20 {
		again := in
		again.Packages = slices.Clone(in.Packages)
		rng.Shuffle(len(again.Packages), func(i, j int) { again.Packages[i], again.Packages[j] = again.Packages[j], again.Packages[i] })
		again.Tests = map[string][]string{"m/big": slices.Clone(in.Tests["m/big"])}
		rng.Shuffle(len(again.Tests["m/big"]), func(i, j int) {
			again.Tests["m/big"][i], again.Tests["m/big"][j] = again.Tests["m/big"][j], again.Tests["m/big"][i]
		})
		got, err := gotest.Assign(again)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, first) {
			t.Fatalf("assignment changed with input order:\n%+v\nwant\n%+v", got, first)
		}
	}
}

func TestAssignRejectsBadInput(t *testing.T) {
	for name, in := range map[string]gotest.AssignInput{
		"no shard":          {Packages: []string{"m/a"}},
		"negative overhead": {Packages: []string{"m/a"}, Count: 2, Overhead: -time.Millisecond},
	} {
		if _, err := gotest.Assign(in); !errors.Is(err, gotest.ErrInvalidInput) {
			t.Errorf("%s: err %v, want ErrInvalidInput", name, err)
		}
	}
}

func TestPlanByCountGroupsBucketsIntoBinsAndVerifies(t *testing.T) {
	r := newRunner(t)
	plan, err := newGo(t, r).Plan(t.Context(), gotest.Options{Dir: "/repo", Count: 2, Times: streamTimes(t), CutTests: true})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Bins != 2 || !slices.Equal(plan.Cut, []string{"example.com/app/slow"}) {
		t.Fatalf("bins %d cut %v, want 2 bins with the slow package cut", plan.Bins, plan.Cut)
	}
	var skips int
	for _, s := range plan.Shards {
		if s.Bin < 0 || s.Bin >= plan.Bins {
			t.Fatalf("shard %+v outside the bins", s)
		}
		if s.Skip != "" {
			skips++
			if s.Run != "" || len(s.Tests) == 0 || !strings.Contains(s.Command, "-skip") {
				t.Fatalf("skip bucket %+v must run its own tests and every unlisted one", s)
			}
		}
	}
	if skips != 1 {
		t.Fatalf("%d -skip buckets, want one per cut package, so a test the listing missed still runs once", skips)
	}
	if err := newGo(t, r).VerifyPlan(t.Context(), plan); err != nil {
		t.Fatalf("verify: %v", err)
	}
	again, err := newGo(t, r).Plan(t.Context(), gotest.Options{Dir: "/repo", Count: 2, Times: streamTimes(t), CutTests: true})
	if err != nil || !reflect.DeepEqual(again, plan) {
		t.Fatalf("second plan differs (%v): the same times must give the same shards", err)
	}
}

func TestCommandsRunEveryCommandAndKeepTheFailure(t *testing.T) {
	got := gotest.Commands([]string{`a > "$R"`, `b > "$R"`}, ` > "$R"`)
	if want := `{ s=0; a || s=$?; b || s=$?; exit $s; } > "$R"`; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if one := gotest.Commands([]string{`a > "$R"`}, ` > "$R"`); one != `a > "$R"` {
		t.Fatalf("one command %q, want it unchanged", one)
	}
}

func invocationBound() gotest.AssignInput {
	in := gotest.AssignInput{Packages: []string{"m/core", "m/mw", "m/tiny"}, Overhead: 360 * time.Millisecond,
		Tests: map[string][]string{}, Times: gotest.Times{Packages: map[string]time.Duration{"m/core": ms(680), "m/mw": ms(1246), "m/tiny": ms(3)},
			Tests: map[string]map[string]time.Duration{"m/core": {}, "m/mw": {}}}}
	add := func(p, name string, d time.Duration) {
		in.Tests[p] = append(in.Tests[p], name)
		in.Times.Tests[p][name] = d
	}
	add("m/core", "TestBanner", ms(400))
	add("m/core", "TestShutdown", ms(150))
	add("m/mw", "TestProxyRetry", ms(1000))
	for i := range 40 {
		add("m/core", fmt.Sprintf("TestC%02d", i), ms(13))
		add("m/mw", fmt.Sprintf("TestM%02d", i), ms(13))
	}
	return in
}

func TestAssignDoesNotCutWhenTheInvocationCostMakesTheSlowestShardWorse(t *testing.T) {
	for _, k := range []int{2, 4, 8} {
		in := invocationBound()
		in.Count = k
		whole := in
		whole.Tests = nil
		base, err := gotest.Assign(whole)
		if err != nil {
			t.Fatal(err)
		}
		a, err := gotest.Assign(in)
		if err != nil {
			t.Fatal(err)
		}
		if a.Max > base.Max {
			t.Fatalf("k=%d: cutting gives a slowest shard of %s, over the %s of whole packages, under a 360ms invocation cost", k, a.Max, base.Max)
		}
		if k == 2 && len(a.Cut) != 0 {
			t.Fatalf("k=2: cut %v; m/mw's 1s test plus one more 360ms invocation beats nothing over the whole packages", a.Cut)
		}
		everyUnitOnce(t, in, a)
	}
}

func TestMergesLeavesTheShardCountAndTheCutAsTheSearchForTheBestPackingDoes(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	cutSeen, wholeSeen := 0, 0
	for round := range 300 {
		in := gotest.AssignInput{Count: 2 + rng.IntN(6), Overhead: ms(1 + rng.IntN(400)), Tests: map[string][]string{},
			Times: gotest.Times{Packages: map[string]time.Duration{}, Tests: map[string]map[string]time.Duration{}}}
		for p := range 1 + rng.IntN(12) {
			pkg := fmt.Sprintf("m/p%02d", p)
			in.Packages = append(in.Packages, pkg)
			in.Times.Tests[pkg] = map[string]time.Duration{}
			var sum time.Duration
			for i := range rng.IntN(8) {
				name, d := fmt.Sprintf("Test%d", i), ms(rng.IntN(1500))
				in.Tests[pkg] = append(in.Tests[pkg], name)
				in.Times.Tests[pkg][name] = d
				sum += d
			}
			in.Times.Packages[pkg] = sum + ms(rng.IntN(50))
		}
		best, err := gotest.Assign(in)
		if err != nil {
			t.Fatal(err)
		}
		if round%3 == 0 {
			in.Previous = nil
			for _, b := range best.Bins {
				if len(b.Units) > 0 {
					in.Previous = append(in.Previous, b.Units)
				}
			}
			for name := range in.Times.Tests[in.Packages[0]] {
				in.Times.Tests[in.Packages[0]][name] /= 2
			}
			if best, err = gotest.Assign(in); err != nil {
				t.Fatal(err)
			}
		}
		in.Merges = true
		quick, err := gotest.Assign(in)
		if err != nil {
			t.Fatal(err)
		}
		if len(best.Cut) > 0 {
			cutSeen++
			if !reflect.DeepEqual(quick, best) {
				t.Fatalf("round %d: a plan that cuts %v changed:\n%+v\n%+v", round, best.Cut, best, quick)
			}
			continue
		}
		wholeSeen++
		if len(quick.Cut) != 0 || full(quick) != full(best) {
			t.Fatalf("round %d: %d shards cutting %v, want %d shards and no cut", round, full(quick), quick.Cut, full(best))
		}
	}
	if cutSeen < 30 || wholeSeen < 30 {
		t.Fatalf("%d plans with a cut and %d without: the inputs do not cover both", cutSeen, wholeSeen)
	}
}

func full(a gotest.Assignment) int {
	n := 0
	for _, b := range a.Bins {
		if len(b.Units) > 0 {
			n++
		}
	}
	return n
}

func TestMergesDoesNotSearchForTheBestPacking(t *testing.T) {
	in := gotest.AssignInput{Count: 4, Times: gotest.Times{Packages: map[string]time.Duration{}}}
	for i := range 30 {
		pkg := fmt.Sprintf("m/p%02d", i)
		in.Packages = append(in.Packages, pkg)
		in.Times.Packages[pkg] = ms(100 + i*i*7)
	}
	best, err := gotest.Assign(in)
	if err != nil {
		t.Fatal(err)
	}
	in.Merges = true
	quick, err := gotest.Assign(in)
	if err != nil {
		t.Fatal(err)
	}
	if best.Method == "lpt" || quick.Method != "lpt" {
		t.Fatalf("methods %q and %q, want the search only when the shards are kept", best.Method, quick.Method)
	}
}
