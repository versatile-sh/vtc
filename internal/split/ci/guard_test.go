package ci_test

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/flaky"
	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/split/gotest"
	"github.com/versatile-sh/vtc/internal/timing"
)

func wholePlan(t *testing.T, tests map[string][]string, testMain ...string) ci.Plan {
	t.Helper()
	d := decl(tests)
	for _, p := range testMain {
		x := d[p]
		x.TestMain = true
		d[p] = x
	}
	var pkgs []string
	for p := range tests {
		pkgs = append(pkgs, p)
	}
	ms := map[string]int64{}
	for _, p := range pkgs {
		ms[p] = 100
	}
	p, err := ci.Build(ci.Input{Task: "test", Identity: identity, Packages: pkgs, Declared: d, Times: times(t, ms), Shards: 1})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func ranRecord(p ci.Plan, pkgs map[string]string, tests map[string][]string) ci.Record {
	r := ci.Record{Schema: ci.Schema, Plan: "id", Task: p.Task, Shard: 0, Of: len(p.Shards), Identity: p.Identity, Passed: true, Tests: map[string][]ci.Result{}}
	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for k := range pkgs {
			if !yield(k) {
				return
			}
		}
	}) {
		r.Packages = append(r.Packages, ci.Result{Name: name, Result: pkgs[name]})
		if pkgs[name] != "pass" && pkgs[name] != "skip" {
			r.Passed = false
			r.Failed = append(r.Failed, name)
		}
	}
	for pkg, names := range tests {
		for _, n := range names {
			res := "pass"
			if strings.HasPrefix(n, "!") {
				n, res = n[1:], "fail"
				r.Failed = append(r.Failed, pkg+"."+n)
				r.Passed = false
			}
			r.Tests[pkg] = append(r.Tests[pkg], ci.Result{Name: n, Result: res})
		}
	}
	return r
}

func TestCoverageDemandsEveryTestOfAWholePackage(t *testing.T) {
	p := wholePlan(t, map[string][]string{"m/cgo": {"TestCgo", "TestPure"}, "m/q": {"TestQ"}})
	for name, c := range map[string]struct {
		pkgs  map[string]string
		tests map[string][]string
		want  string
	}{
		"a test that did not run":        {map[string]string{"m/cgo": "pass", "m/q": "pass"}, map[string][]string{"m/cgo": {"TestPure"}, "m/q": {"TestQ"}}, "missing m/cgo.TestCgo"},
		"no test files for listed tests": {map[string]string{"m/cgo": "skip", "m/q": "pass"}, map[string][]string{"m/q": {"TestQ"}}, "m/cgo.TestPure"},
		"a test the plan does not list":  {map[string]string{"m/cgo": "pass", "m/q": "pass"}, map[string][]string{"m/cgo": {"TestCgo", "TestPure"}, "m/q": {"TestQ", "TestNew"}}, "unexpected m/q.TestNew"},
		"a package that did not report":  {map[string]string{"m/cgo": "pass"}, map[string][]string{"m/cgo": {"TestCgo", "TestPure"}}, "missing m/q"},
	} {
		t.Run(name, func(t *testing.T) {
			v := ci.Check(p, "id", []ci.Record{ranRecord(p, c.pkgs, c.tests)})
			if v.Complete || !strings.Contains(strings.Join(v.Problems, "\n"), c.want) {
				t.Fatalf("problems %q, want %q", v.Problems, c.want)
			}
		})
	}
	ok := ranRecord(p, map[string]string{"m/cgo": "pass", "m/q": "pass"}, map[string][]string{"m/cgo": {"TestCgo", "TestPure"}, "m/q": {"TestQ"}})
	if v := ci.Check(p, "id", []ci.Record{ok}); !v.OK() {
		t.Fatalf("a complete run: %v", v.Problems)
	}
}

func TestCoverageCountsATestMainThatRanNoTestAsSkipped(t *testing.T) {
	p := wholePlan(t, map[string][]string{"m/db": {"TestA", "TestB"}, "m/plain": {"TestP"}}, "m/db")
	r := ranRecord(p, map[string]string{"m/db": "pass", "m/plain": "pass"}, map[string][]string{"m/plain": {"TestP"}})
	if v := ci.Check(p, "id", []ci.Record{r}); !v.OK() {
		t.Fatalf("a TestMain that skipped m.Run: %v", v.Problems)
	}
	r = ranRecord(p, map[string]string{"m/db": "pass", "m/plain": "pass"}, map[string][]string{"m/db": {"TestA", "TestB"}})
	if v := ci.Check(p, "id", []ci.Record{r}); v.Complete {
		t.Fatal("a package without TestMain that ran no test passed the check")
	}

	in := ci.Input{Task: "test", Identity: identity, Shards: 3, CutTests: true, Packages: []string{"m/db", "m/x"},
		Declared: map[string]ci.Declared{"m/db": {Tests: []string{"TestA", "TestB", "TestC"}, TestMain: true}, "m/x": {Tests: []string{"TestX"}}},
		Times:    times(t, map[string]int64{"m/db TestA": 3000, "m/db TestB": 3000, "m/db TestC": 3000, "m/x": 100})}
	cut, err := ci.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cut.Cut, []string{"m/db"}) {
		t.Fatalf("cut %v", cut.Cut)
	}
	var recs []ci.Record
	for i := range cut.Shards {
		pkgs := map[string]string{}
		tests := map[string][]string{}
		for pkg, names := range cut.Expected(i) {
			pkgs[pkg] = "pass"
			if pkg != "m/db" {
				tests[pkg] = names
			}
		}
		r := ranRecord(cut, pkgs, tests)
		r.Shard = i
		recs = append(recs, r)
	}
	if v := ci.Check(cut, "id", recs); !v.OK() {
		t.Fatalf("a cut package whose TestMain skipped m.Run in every shard: %v", v.Problems)
	}
}

func TestAcceptedRefusesFlakyPassWhenTheBinaryDiedOrTestMainFailed(t *testing.T) {
	p := wholePlan(t, map[string][]string{"m/p": {"TestPanicOnce", "TestLater"}, "m/q": {"TestQ"}})
	labelled := &flaky.Report{Verdict: flaky.VerdictFail, Tests: []flaky.Item{{Package: "m/p", Name: "TestPanicOnce", Label: flaky.LabelPassesAlone}}}
	died := ranRecord(p, map[string]string{"m/p": "fail", "m/q": "pass"}, map[string][]string{"m/p": {"!TestPanicOnce"}, "m/q": {"TestQ"}})
	died.Flaky, died.FlakyPass = labelled, true
	if ok, why := ci.Accepted(p, died); ok || !strings.Contains(why, "died before TestLater") {
		t.Fatalf("a shard whose binary died before TestLater: accepted %v (%s)", ok, why)
	}
	if v := ci.Check(p, "id", []ci.Record{died}); v.OK() {
		t.Fatal("check passed a shard whose binary died")
	}
	main := ranRecord(p, map[string]string{"m/p": "fail", "m/q": "pass"}, map[string][]string{"m/p": {"TestPanicOnce", "TestLater"}, "m/q": {"TestQ"}})
	main.Flaky, main.FlakyPass = &flaky.Report{Verdict: flaky.VerdictFail, Tests: []flaky.Item{{Package: "m/p", Name: "TestLater", Label: flaky.LabelFlaky}}}, true
	if ok, why := ci.Accepted(p, main); ok || !strings.Contains(why, "no failing test") {
		t.Fatalf("a package failed by its TestMain: accepted %v (%s)", ok, why)
	}
	whole := ranRecord(p, map[string]string{"m/p": "fail", "m/q": "pass"}, map[string][]string{"m/p": {"!TestPanicOnce", "TestLater"}, "m/q": {"TestQ"}})
	whole.Flaky, whole.FlakyPass = labelled, true
	if ok, why := ci.Accepted(p, whole); !ok {
		t.Fatalf("every test reported and the only failure passes alone: refused (%s)", why)
	}
}

func TestCheckRefusesAnotherBuildEnvironmentOrTool(t *testing.T) {
	p := wholePlan(t, map[string][]string{"m/q": {"TestQ"}})
	for field, edit := range map[string]func(*ci.Identity){
		"build": func(id *ci.Identity) { id.Build = "CGO_ENABLED=0" },
		"tool":  func(id *ci.Identity) { id.Tool = "vtc other" },
	} {
		r := ranRecord(p, map[string]string{"m/q": "pass"}, map[string][]string{"m/q": {"TestQ"}})
		edit(&r.Identity)
		if v := ci.Check(p, "id", []ci.Record{r}); v.Complete || !strings.Contains(strings.Join(v.Problems, "\n"), field+":") {
			t.Fatalf("%s: %v", field, v.Problems)
		}
	}
}

func TestBuildCutsOnlyWhenItLowersThePredictedSlowestShard(t *testing.T) {
	ms := map[string]int64{}
	d := map[string]ci.Declared{}
	var pkgs []string
	f := timing.File{Schema: timing.Schema, Overhead: []timing.Sample{{Milliseconds: 600, At: time.Unix(1, 0).UTC(), Pass: true}}}
	for i := 1; i <= 8; i++ {
		pkg := fmt.Sprintf("m/e%d", i)
		pkgs = append(pkgs, pkg)
		n := 50
		if i == 8 {
			n = 60
		}
		var names []string
		for j := 1; j <= n; j++ {
			name := fmt.Sprintf("TestT%d", j)
			names = append(names, name)
			ms[pkg+" "+name] = 1
		}
		ms[pkg] = int64(n) + 20
		d[pkg] = ci.Declared{Tests: names}
	}
	tf := times(t, ms)
	tf.Overhead = f.Overhead
	in := ci.Input{Task: "test", Identity: identity, Packages: pkgs, Declared: d, Times: tf, Shards: 8, CutTests: true}
	cut, err := ci.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	in.CutTests = false
	whole, err := ci.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(cut.Cut) != 0 || cut.PredictedMS > whole.PredictedMS {
		t.Fatalf("cut %v predicted %d, whole packages predict %d: cutting 1ms tests only adds overhead", cut.Cut, cut.PredictedMS, whole.PredictedMS)
	}
}

func mallocsOf(f func()) uint64 {
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.Mallocs - before.Mallocs
}

func TestBuildIsByteIdenticalForTheSameInputOnEveryShardCount(t *testing.T) {
	ms := map[string]int64{"m/p00": 1370, "m/p01": 447, "m/p02": 1690, "m/p03": 1516, "m/p04": 1303, "m/p05": 858, "m/p06": 734,
		"m/p07": 2262, "m/p08": 1356, "m/p09": 641, "m/p10": 1535, "m/p11": 1249, "m/p12": 850, "m/p13": 1150, "m/p14": 882,
		"m/p15": 939, "m/p16": 1453, "m/p17": 842, "m/p18": 829, "m/p19": 1268}
	var pkgs []string
	for p := range ms {
		pkgs = append(pkgs, p)
	}
	var stop atomic.Bool
	defer stop.Store(true)
	for range 4 {
		go func() {
			for !stop.Load() {
				runtime.Gosched()
			}
		}()
	}
	for k := 2; k <= 8; k++ {
		in := ci.Input{Task: "test", Identity: identity, Packages: pkgs, Times: times(t, ms), Shards: k}
		var first []byte
		for run := range 3 {
			start := time.Now()
			p, err := ci.Build(in)
			if err != nil {
				t.Fatal(err)
			}
			data, err := p.Bytes()
			if err != nil {
				t.Fatal(err)
			}
			if run == 0 {
				first = data
				t.Logf("k=%d: %v by %s, predicted %dms, ideal %dms", k, time.Since(start), p.Method, p.PredictedMS, p.IdealMS)
				if float64(p.PredictedMS) > 1.10*float64(p.IdealMS) {
					t.Fatalf("k=%d: predicted %d against ideal %d", k, p.PredictedMS, p.IdealMS)
				}
			} else if string(data) != string(first) {
				t.Fatalf("k=%d: the same input gave another plan on run %d", k, run)
			}
		}
	}
}

func buildMallocs(t *testing.T, untimed int) uint64 {
	t.Helper()
	var names []string
	for i := range untimed {
		names = append(names, fmt.Sprintf("Test%d", i))
	}
	in := ci.Input{Task: "test", Identity: identity, Packages: []string{"m/big", "m/a", "m/b", "m/c"}, Shards: 4, CutTests: true,
		Declared: decl(map[string][]string{"m/big": names, "m/a": {"TestX"}, "m/b": {"TestX"}, "m/c": {"TestX"}}),
		Times:    times(t, map[string]int64{"m/a": 100, "m/b": 100, "m/c": 100, "m/a TestX": 100, "m/big Test0": 5, "m/big Test1": 7})}
	return mallocsOf(func() {
		if _, err := ci.Build(in); err != nil {
			t.Fatal(err)
		}
	})
}

func TestBuildOf20000UntimedTestsAllocatesLinearlyWithinBudget(t *testing.T) {
	small, large := buildMallocs(t, 2000), buildMallocs(t, 20000)
	t.Logf("2000 untimed tests: %d mallocs; 20000: %d mallocs", small, large)
	if limit := uint64(200_000); large > limit {
		t.Fatalf("planning 20,000 untimed tests made %d allocations, the budget is %d", large, limit)
	}
	if large > 12*small {
		t.Fatalf("10x the tests cost %.1fx the allocations, want at most 12x", float64(large)/float64(small))
	}
}

func TestScanFindsTestsFuzzExamplesAndTestMain(t *testing.T) {
	dir := t.TempDir()
	src := "package p\n\nimport (\n\t\"fmt\"\n\t\"testing\"\n)\n\nfunc TestMain(m *testing.M) { m.Run() }\n\nfunc TestA(t *testing.T) {}\n\n" +
		"func Testlower(t *testing.T) {}\n\nfunc FuzzF(f *testing.F) {}\n\nfunc ExampleE() {\n\tfmt.Println(1)\n\t// Output: 1\n}\n\nfunc ExampleNoOutput() {}\n"
	if err := os.WriteFile(filepath.Join(dir, "p_test.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	dot := "package d\n\nimport . \"testing\"\n\nfunc TestMain(m *M) { m.Run() }\n\nfunc TestA(t *T) {}\n"
	if err := os.WriteFile(filepath.Join(dir, "d_test.go"), []byte(dot), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ci.Scan([]ci.TestFiles{{ImportPath: "m/p", Dir: dir, TestGoFiles: []string{"p_test.go"}}, {ImportPath: "m/none", Dir: dir},
		{ImportPath: "m/dot", Dir: dir, TestGoFiles: []string{"d_test.go"}}})
	if err != nil {
		t.Fatal(err)
	}
	if d := got["m/p"]; !d.TestMain || !slices.Equal(d.Tests, []string{"ExampleE", "FuzzF", "TestA"}) || d.Bytes != int64(len(src)) {
		t.Fatalf("declared %+v", d)
	}
	if d := got["m/dot"]; !d.TestMain || !slices.Equal(d.Tests, []string{"TestA"}) {
		t.Fatalf("a dot import of testing: %+v", d)
	}
	if d, ok := got["m/none"]; !ok || len(d.Tests) != 0 {
		t.Fatalf("a package without test files: %+v %v", d, ok)
	}
}

func TestAcceptedRefusesADeadBinaryAndAnUnconfirmedTestMainFailure(t *testing.T) {
	p := wholePlan(t, map[string][]string{"m/p": {"TestA", "TestZ"}, "m/q": {"TestQ"}}, "m/q")
	died := ranRecord(p, map[string]string{"m/p": "fail", "m/q": "pass"}, map[string][]string{"m/p": {"TestA", "!TestZ"}, "m/q": {"TestQ"}})
	died.Flaky = &flaky.Report{Verdict: flaky.VerdictFail, Tests: []flaky.Item{{Package: "m/p", Name: "TestZ", Label: flaky.LabelPassesAlone}}}
	died.FlakyPass, died.Died = true, []string{"m/p"}
	if ok, why := ci.Accepted(p, died); ok || !strings.Contains(why, "died") {
		t.Fatalf("a panic in the last test: accepted %v (%s)", ok, why)
	}
	main := ranRecord(p, map[string]string{"m/p": "pass", "m/q": "fail"}, map[string][]string{"m/p": {"TestA", "TestZ"}, "m/q": {"!TestQ"}})
	main.Flaky = &flaky.Report{Verdict: flaky.VerdictFail, Tests: []flaky.Item{{Package: "m/q", Name: "TestQ", Label: flaky.LabelFlaky}}}
	main.FlakyPass = true
	for reran, want := range map[string]bool{"": false, "fail": false, "pass": true} {
		main.Reran = map[string]string{"m/q": reran}
		if ok, why := ci.Accepted(p, main); ok != want {
			t.Fatalf("a TestMain package whose whole rerun gave %q: accepted %v (%s)", reran, ok, why)
		}
	}
}

func TestReadStreamMarksAPackageWhoseBinaryDied(t *testing.T) {
	ev := func(action, pkg, test, out string) string {
		return fmt.Sprintf(`{"Action":%q,"Package":%q,"Test":%q,"Output":%q}`, action, pkg, test, out) + "\n"
	}
	stream := ev("run", "m/a", "TestZ", "") + ev("output", "m/a", "TestZ", "panic: boom [recovered]\n") + ev("fail", "m/a", "TestZ", "") +
		ev("fail", "m/a", "", "") + ev("run", "m/b", "TestZ", "") + ev("output", "m/b", "", "FAIL\tm/b\t0.01s\n") + ev("fail", "m/b", "", "") +
		ev("run", "m/c", "TestA", "") + ev("fail", "m/c", "TestA", "") + ev("fail", "m/c", "", "")
	s, err := ci.ReadStream([]byte(stream))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.Died, []string{"m/a", "m/b"}) {
		t.Fatalf("died %v, want m/a (panic) and m/b (a test that never ended)", s.Died)
	}
}

func TestCoverageRefusesACutPackageThatSkippedInOneShardAndRanInAnother(t *testing.T) {
	in := ci.Input{Task: "test", Identity: identity, Shards: 2, CutTests: true, Packages: []string{"m/db"},
		Declared: map[string]ci.Declared{"m/db": {Tests: []string{"TestA", "TestB"}, TestMain: true}},
		Times:    times(t, map[string]int64{"m/db TestA": 3000, "m/db TestB": 3000})}
	p, err := ci.Build(in)
	if err != nil || len(p.Cut) != 1 {
		t.Fatalf("cut %v, err %v", p.Cut, err)
	}
	var recs []ci.Record
	for i := range p.Shards {
		tests := map[string][]string{}
		if i == 0 {
			tests["m/db"] = p.Expected(i)["m/db"]
		}
		r := ranRecord(p, map[string]string{"m/db": "pass"}, tests)
		r.Shard = i
		recs = append(recs, r)
	}
	if v := ci.Check(p, "id", recs); v.Complete {
		t.Fatal("a cut package that skipped m.Run in one shard and ran tests in another passed the check")
	}
}

func TestBuildFinalPlanIsNeverSlowerThanTheUncutPlan(t *testing.T) {
	for seed := range 3000 {
		r := rand.New(rand.NewPCG(uint64(seed), 7))
		k := 2 + r.IntN(5)
		ms := map[string]int64{}
		d := map[string]ci.Declared{}
		var pkgs []string
		for i := range 2 + r.IntN(6) {
			pkg := fmt.Sprintf("m/p%02d", i)
			pkgs = append(pkgs, pkg)
			var names []string
			var sum int64
			for j := range 1 + r.IntN(10) {
				name := fmt.Sprintf("Test%02d", j)
				names = append(names, name)
				v := int64(1 + r.IntN(3000))
				ms[pkg+" "+name] = v
				sum += v
			}
			ms[pkg] = sum
			d[pkg] = ci.Declared{Tests: names}
		}
		tf := times(t, ms)
		tf.Overhead = []timing.Sample{{Milliseconds: int64(100 + r.IntN(3000)), At: time.Unix(1, 0).UTC(), Pass: true}}
		in := ci.Input{Task: "test", Identity: identity, Packages: pkgs, Declared: d, Times: tf, Shards: k, CutTests: true}
		cut, err := ci.Build(in)
		if err != nil {
			t.Fatal(err)
		}
		in.CutTests = false
		whole, err := ci.Build(in)
		if err != nil {
			t.Fatal(err)
		}
		if cut.PredictedMS > whole.PredictedMS {
			t.Fatalf("seed %d: the final plan with cuts %v predicts %dms, the uncut plan %dms", seed, cut.Cut, cut.PredictedMS, whole.PredictedMS)
		}
	}
}

func TestBuildTakesThePinnedOverheadThenTheShardRecordsThenLocalRunsThenTheDefault(t *testing.T) {
	recorded := times(t, map[string]int64{"m/a": 1000, "m/b": 2000})
	recorded.Overhead = []timing.Sample{{Milliseconds: 600, At: time.Unix(1, 0).UTC(), Pass: true}}
	bare := times(t, map[string]int64{"m/a": 1000, "m/b": 2000})
	cases := []struct {
		name           string
		times          timing.File
		pinned, local  time.Duration
		wantOverheadMS int64
	}{
		{"pinned wins", recorded, 900 * time.Millisecond, 700 * time.Millisecond, 900},
		{"shard records", recorded, 0, 700 * time.Millisecond, 600},
		{"local runs", bare, 0, 700 * time.Millisecond, 700},
		{"default", bare, 0, 0, gotest.DefaultOverhead.Milliseconds()},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, err := ci.Build(ci.Input{Task: "test", Identity: identity, Packages: []string{"m/a", "m/b"}, Times: c.times, Shards: 2,
				Overhead: c.pinned, Local: c.local})
			if err != nil {
				t.Fatal(err)
			}
			if p.OverheadMS != c.wantOverheadMS {
				t.Fatalf("overhead_ms %d, want %d", p.OverheadMS, c.wantOverheadMS)
			}
		})
	}
}

func TestBuildRunsACutPackageInNoMoreShardsThanItsTestsNeed(t *testing.T) {
	ms := map[string]int64{"m/root": 1000, "m/small": 50, "m/cut TestSlow": 1350}
	names := []string{"TestSlow"}
	for j := range 270 {
		name := fmt.Sprintf("TestFast%03d", j)
		names = append(names, name)
		ms["m/cut "+name] = 1
	}
	ms["m/cut"] = 1620
	tf := times(t, ms)
	tf.Overhead = []timing.Sample{{Milliseconds: 600, At: time.Unix(1, 0).UTC(), Pass: true}}
	d := map[string]ci.Declared{"m/root": {Tests: []string{"TestRoot"}}, "m/small": {Tests: []string{"TestSmall"}}, "m/cut": {Tests: names}}
	for _, k := range []int{4, 8} {
		p, err := ci.Build(ci.Input{Task: "test", Identity: identity, Packages: []string{"m/cut", "m/root", "m/small"}, Declared: d, Times: tf, Shards: k, CutTests: true})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(p.Cut, []string{"m/cut"}) || p.PredictedMS >= 2220 {
			t.Fatalf("k=%d: cut %v predicts %dms, want m/cut cut below the 2220ms of the whole package", k, p.Cut, p.PredictedMS)
		}
		invocations := 0
		for i := range p.Shards {
			invs, err := p.Invocations(i)
			if err != nil {
				t.Fatal(err)
			}
			invocations += len(invs)
		}
		if invocations != 4 {
			t.Fatalf("k=%d: %d go test runs, want 4: the 1ms tests of m/cut belong beside a shard that already runs it", k, invocations)
		}
	}
}

func TestBuildLeavesNoCutPackageInAShardItCouldLeave(t *testing.T) {
	for seed := range 2000 {
		r := rand.New(rand.NewPCG(uint64(seed), 11))
		ms := map[string]int64{}
		d := map[string]ci.Declared{}
		var pkgs []string
		for i := range 1 + r.IntN(5) {
			pkg := fmt.Sprintf("m/p%02d", i)
			pkgs = append(pkgs, pkg)
			var names []string
			var sum int64
			for j := range 1 + r.IntN(30) {
				name := fmt.Sprintf("Test%02d", j)
				names = append(names, name)
				v := int64(1 + r.IntN(40))
				if r.IntN(8) == 0 {
					v += int64(r.IntN(3000))
				}
				ms[pkg+" "+name] = v
				sum += v
			}
			ms[pkg] = sum
			d[pkg] = ci.Declared{Tests: names}
		}
		tf := times(t, ms)
		tf.Overhead = []timing.Sample{{Milliseconds: int64(50 + r.IntN(1000)), At: time.Unix(1, 0).UTC(), Pass: true}}
		p, err := ci.Build(ci.Input{Task: "test", Identity: identity, Packages: pkgs, Declared: d, Times: tf, Shards: 2 + r.IntN(7), CutTests: true})
		if err != nil {
			t.Fatal(err)
		}
		holders := map[string][]int{}
		for i, s := range p.Shards {
			seen := map[string]bool{}
			for _, u := range s.Units {
				if pkg, _, ok := strings.Cut(u, " "); ok && !seen[pkg] {
					seen[pkg] = true
					holders[pkg] = append(holders[pkg], i)
				}
			}
		}
		var cutPeak int64
		for _, in := range holders {
			for _, a := range in {
				cutPeak = max(cutPeak, p.Shards[a].EstimateMS)
			}
		}
		for pkg, in := range holders {
			for _, a := range in {
				var sum int64
				for _, u := range p.Shards[a].Units {
					if strings.HasPrefix(u, pkg+" ") {
						sum += p.EstimatesMS[u]
					}
				}
				for _, b := range in {
					if b != a && p.Shards[b].EstimateMS+sum <= cutPeak {
						t.Fatalf("seed %d: %s runs in shard %d for %dms of tests that fit in shard %d (%dms of %dms)", seed, pkg, a, sum, b, p.Shards[b].EstimateMS, cutPeak)
					}
				}
			}
		}
	}
}

func TestBuildCutsOnlyWhenTheGainIsWorthAnotherColdBuild(t *testing.T) {
	plan := func(testMS int64) ci.Plan {
		ms := map[string]int64{"m/b": 500}
		var names []string
		for j := 1; j <= 20; j++ {
			name := fmt.Sprintf("TestT%d", j)
			names = append(names, name)
			ms["m/a "+name] = testMS
		}
		ms["m/a"] = 20 * testMS
		tf := times(t, ms)
		tf.Overhead = []timing.Sample{{Milliseconds: 10000, At: time.Unix(1, 0).UTC(), Pass: true}}
		d := map[string]ci.Declared{"m/a": {Tests: names}, "m/b": {}}
		p, err := ci.Build(ci.Input{Task: "test", Identity: identity, Packages: []string{"m/a", "m/b"}, Declared: d, Times: tf, Shards: 3, CutTests: true})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := plan(100); len(p.Cut) != 0 {
		t.Fatalf("cut %v, predicted %d ms: 2s of tests beside a 10s build gain under 10%%, not worth one more cold build", p.Cut, p.PredictedMS)
	}
	if p := plan(1000); len(p.Cut) != 1 {
		t.Fatalf("cut %v, predicted %d ms: 20s of tests beside a 10s build must be cut", p.Cut, p.PredictedMS)
	}
}

func TestBuildNeverCutsTheSmallCorporaWhereAColdBuildDominates(t *testing.T) {
	type pkg struct {
		heavy []int64
		light int
	}
	cases := map[string]struct {
		overhead int64
		pkgs     map[string]pkg
	}{
		"cobra": {4300, map[string]pkg{"m/cobra": {[]int64{850, 200}, 70}, "m/cobra/doc": {[]int64{5}, 1}}},
		"echo":  {5400, map[string]pkg{"m/echo": {[]int64{400, 150}, 38}, "m/echo/middleware": {[]int64{850, 100, 60}, 259}, "m/echo/echotest": {[]int64{5}, 2}}},
	}
	for name, c := range cases {
		ms := map[string]int64{}
		d := map[string]ci.Declared{}
		var names []string
		for path, k := range c.pkgs {
			var tests []string
			var sum int64
			add := func(test string, v int64) {
				tests = append(tests, test)
				ms[path+" "+test] = v
				sum += v
			}
			for j, v := range k.heavy {
				add(fmt.Sprintf("TestHeavy%d", j), v)
			}
			for j := range k.light {
				add(fmt.Sprintf("TestLight%03d", j), 1)
			}
			ms[path] = sum
			d[path] = ci.Declared{Tests: tests}
			names = append(names, path)
		}
		tf := times(t, ms)
		tf.Overhead = []timing.Sample{{Milliseconds: c.overhead, At: time.Unix(1, 0).UTC(), Pass: true}}
		p, err := ci.Build(ci.Input{Task: "test", Identity: identity, Packages: names, Declared: d, Times: tf, Shards: 4, CutTests: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Cut) != 0 {
			t.Fatalf("%s: cut %v, predicted %d ms: a build of %d ms dominates every package, so each stays whole", name, p.Cut, p.PredictedMS, c.overhead)
		}
	}
}

func TestUnrunNamesWhatTheShardOwedAndDidNotReport(t *testing.T) {
	p := wholePlan(t, map[string][]string{"m/a": {"TestA1", "TestA2"}, "m/b": {"TestB"}, "m/db": {"TestD"}, "m/f": {"TestF"}}, "m/db")
	r := ranRecord(p, map[string]string{"m/a": "pass", "m/db": "pass", "m/f": "fail"}, map[string][]string{"m/a": {"TestA1"}})
	pkgs, tests := ci.Unrun(p, r)
	if !slices.Equal(pkgs, []string{"m/b"}) || !slices.Equal(tests, []string{"m/a.TestA2"}) {
		t.Fatalf("packages %v tests %v: a package that did not report and a test that did not run are owed, a failed package and a skipping TestMain are not", pkgs, tests)
	}
	whole := ranRecord(p, map[string]string{"m/a": "pass", "m/b": "pass", "m/db": "pass", "m/f": "pass"}, map[string][]string{"m/a": {"TestA1", "TestA2"}, "m/b": {"TestB"}, "m/f": {"TestF"}})
	if pkgs, tests := ci.Unrun(p, whole); len(pkgs) != 0 || len(tests) != 0 {
		t.Fatalf("a complete shard owes %v %v", pkgs, tests)
	}
}

func TestScanReadsEveryFileOfAPackageAndOnlyKeepsExamplesWhoseOutputIsStated(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"a_test.go": "package p\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n\nfunc ExampleUnordered() {\n\t// Unordered Output:\n}\n",
		"b_test.go": "package p\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n\nfunc ExampleSilent() {}\n",
		"c_test.go": "package p_test\n\nimport \"testing\"\n\nfunc TestC(t *testing.T) {}\n",
	}
	var want int64
	for name, src := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		want += int64(len(src))
	}
	got, err := ci.Scan([]ci.TestFiles{{ImportPath: "m/p", Dir: dir, TestGoFiles: []string{"a_test.go", "b_test.go"}, XTestGoFiles: []string{"c_test.go"}}})
	if err != nil {
		t.Fatal(err)
	}
	if d := got["m/p"]; !slices.Equal(d.Tests, []string{"ExampleUnordered", "TestA", "TestB", "TestC"}) || d.Bytes != want || d.TestMain {
		t.Fatalf("declared %+v, want the tests of all three files and %d bytes", d, want)
	}
	if _, err := ci.Scan([]ci.TestFiles{{ImportPath: "m/p", Dir: dir, TestGoFiles: []string{"missing_test.go"}}}); err == nil {
		t.Fatal("a test file that cannot be read must fail the scan")
	}
}

func TestBuildKeepsTheSameLayoutWhenTheRecordedTimingsJitter(t *testing.T) {
	plan := func(r *rand.Rand, perTestMS, overheadMS int64, jitter bool) ci.Plan {
		scale := func(v int64) int64 {
			if !jitter {
				return v
			}
			return int64(float64(v) * (0.7 + 0.6*r.Float64()))
		}
		ms := map[string]int64{"m/doc": scale(2000), "m/x": scale(60), "m/y": scale(60)}
		var names []string
		var total int64
		for j := 1; j <= 110; j++ {
			name := fmt.Sprintf("TestT%d", j)
			names = append(names, name)
			d := scale(perTestMS)
			ms["m/cobra "+name] = d
			total += d
		}
		ms["m/cobra"] = total
		tf := times(t, ms)
		tf.Overhead = []timing.Sample{{Milliseconds: scale(overheadMS), At: time.Unix(1, 0).UTC(), Pass: true}}
		d := map[string]ci.Declared{"m/cobra": {Tests: names}, "m/doc": {}, "m/x": {}, "m/y": {}}
		p, err := ci.Build(ci.Input{Task: "test", Identity: identity, Packages: []string{"m/cobra", "m/doc", "m/x", "m/y"}, Declared: d, Times: tf, Shards: 4, CutTests: true})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, c := range []struct {
		name        string
		perTest, oh int64
		wantCut     bool
	}{{"small gain beside a long build is never cut", 15, 5000, false}, {"large gain beside a short build is always cut", 600, 1000, true}} {
		t.Run(c.name, func(t *testing.T) {
			r := rand.New(rand.NewPCG(7, 11))
			base := plan(r, c.perTest, c.oh, false)
			if (len(base.Cut) > 0) != c.wantCut {
				t.Fatalf("cut %v, want cut %v", base.Cut, c.wantCut)
			}
			for i := 0; i < 200; i++ {
				got := plan(r, c.perTest, c.oh, true)
				if !slices.Equal(got.Cut, base.Cut) {
					t.Fatalf("jittered run %d cut %v, unjittered %v", i, got.Cut, base.Cut)
				}
			}
		})
	}
}
