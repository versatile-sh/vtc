package ci_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/flaky"
	"github.com/versatile-sh/shinsoku/split/ci"
	"github.com/versatile-sh/shinsoku/timing"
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
		"tool":  func(id *ci.Identity) { id.Tool = "shinsoku other" },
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

func elapsed(t *testing.T, limit time.Duration, f func()) time.Duration {
	t.Helper()
	start := time.Now()
	f()
	d := time.Since(start)
	if d > limit {
		t.Fatalf("took %v, the budget is %v", d, limit)
	}
	return d
}

func TestBuildStaysFastOnAHardExactInstance(t *testing.T) {
	ms := map[string]int64{"m/p00": 1370, "m/p01": 447, "m/p02": 1690, "m/p03": 1516, "m/p04": 1303, "m/p05": 858, "m/p06": 734,
		"m/p07": 2262, "m/p08": 1356, "m/p09": 641, "m/p10": 1535, "m/p11": 1249, "m/p12": 850, "m/p13": 1150, "m/p14": 882,
		"m/p15": 939, "m/p16": 1453, "m/p17": 842, "m/p18": 829, "m/p19": 1268}
	var pkgs []string
	for p := range ms {
		pkgs = append(pkgs, p)
	}
	in := ci.Input{Task: "test", Identity: identity, Packages: pkgs, Times: times(t, ms), Shards: 8, Now: time.Now}
	var p ci.Plan
	d := elapsed(t, 300*time.Millisecond, func() {
		var err error
		if p, err = ci.Build(in); err != nil {
			t.Fatal(err)
		}
	})
	t.Logf("20 packages into 8 shards in %v by %s, predicted %dms, ideal %dms", d, p.Method, p.PredictedMS, p.IdealMS)
	if float64(p.PredictedMS) > 1.10*float64(p.IdealMS) {
		t.Fatalf("predicted %d against ideal %d", p.PredictedMS, p.IdealMS)
	}
}

func TestBuildStaysFastWith20000UntimedTests(t *testing.T) {
	var names []string
	for i := range 20000 {
		names = append(names, fmt.Sprintf("Test%d", i))
	}
	in := ci.Input{Task: "test", Identity: identity, Packages: []string{"m/big", "m/a", "m/b", "m/c"}, Shards: 4, CutTests: true, Now: time.Now,
		Declared: decl(map[string][]string{"m/big": names, "m/a": {"TestX"}, "m/b": {"TestX"}, "m/c": {"TestX"}}),
		Times:    times(t, map[string]int64{"m/a": 100, "m/b": 100, "m/c": 100, "m/a TestX": 100, "m/big Test0": 5, "m/big Test1": 7})}
	d := elapsed(t, 300*time.Millisecond, func() {
		if _, err := ci.Build(in); err != nil {
			t.Fatal(err)
		}
	})
	t.Logf("20,000 untimed tests planned in %v", d)
}

func TestScanFindsTestsFuzzExamplesAndTestMain(t *testing.T) {
	dir := t.TempDir()
	src := "package p\n\nimport (\n\t\"fmt\"\n\t\"testing\"\n)\n\nfunc TestMain(m *testing.M) { m.Run() }\n\nfunc TestA(t *testing.T) {}\n\n" +
		"func Testlower(t *testing.T) {}\n\nfunc FuzzF(f *testing.F) {}\n\nfunc ExampleE() {\n\tfmt.Println(1)\n\t// Output: 1\n}\n\nfunc ExampleNoOutput() {}\n"
	if err := os.WriteFile(filepath.Join(dir, "p_test.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ci.Scan([]ci.TestFiles{{ImportPath: "m/p", Dir: dir, TestGoFiles: []string{"p_test.go"}}, {ImportPath: "m/none", Dir: dir}})
	if err != nil {
		t.Fatal(err)
	}
	if d := got["m/p"]; !d.TestMain || !slices.Equal(d.Tests, []string{"ExampleE", "FuzzF", "TestA"}) || d.Bytes != int64(len(src)) {
		t.Fatalf("declared %+v", d)
	}
	if d, ok := got["m/none"]; !ok || len(d.Tests) != 0 {
		t.Fatalf("a package without test files: %+v %v", d, ok)
	}
}
