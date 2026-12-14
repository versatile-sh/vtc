package ci_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/split/gotest"
	"github.com/versatile-sh/vtc/internal/timing"
)

const parentSource = `package fx

import (
	"fmt"
	"testing"
)

func TestParent(t *testing.T) {
	ran := 0
	for i := 0; i < 6; i++ {
		t.Run(fmt.Sprintf("case%d", i), func(t *testing.T) { ran++ })
	}
	if ran != 6 {
		t.Fatalf("compared %d of 6 cases", ran)
	}
}

func TestOther(t *testing.T) {}
`

func parentTimes(t *testing.T) timing.File {
	t.Helper()
	ms := map[string]int64{fixturePkg + " TestParent": 60000, fixturePkg + " TestParent/": 100, fixturePkg + " TestOther": 10}
	for i := range 6 {
		ms[fmt.Sprintf("%s TestParent/case%d", fixturePkg, i)] = 10000
	}
	return times(t, ms)
}

func parentPlan(t *testing.T, tf timing.File, nocut ...string) ci.Plan {
	t.Helper()
	p, err := ci.Build(ci.Input{Task: "test", Patterns: []string{"./..."}, Identity: identity, Packages: []string{fixturePkg},
		Declared: decl(map[string][]string{fixturePkg: {"TestParent", "TestOther"}}), CutTests: true, Subtests: true, NoCut: nocut, Times: tf, Shards: 3})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func writeParentModule(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{"go.mod": "module " + fixturePkg + "\n\ngo 1.22\n", "fx_test.go": parentSource} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func packageResult(s ci.Stream, pkg string) string {
	for _, r := range s.Packages {
		if r.Name == pkg {
			return r.Result
		}
	}
	return ""
}

func TestACutParentThatAssertsOverAllItsSubtestsIsRerunWholeAndNeverCutAgain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the shard commands are sh words")
	}
	unit := fixturePkg + " TestParent"
	dir := writeParentModule(t)
	uncut, err := ci.ReadStream(runGo(t, dir, "go test -json -count=1 "+fixturePkg))
	if err != nil {
		t.Fatal(err)
	}
	if got := packageResult(uncut, fixturePkg); got != "pass" {
		t.Fatalf("the uncut run is %q, want pass", got)
	}
	base := parentTimes(t)
	plan := parentPlan(t, base)
	if len(plan.Subtests[fixturePkg]["TestParent"]) < 2 {
		t.Fatalf("the plan froze %v", plan.Subtests)
	}
	streams := make([][]byte, len(plan.Shards))
	var hit []int
	for i := range plan.Shards {
		invs, err := plan.Invocations(i)
		if err != nil {
			t.Fatal(err)
		}
		for _, inv := range invs {
			streams[i] = append(streams[i], runGo(t, dir, inv.Command("-count=1"))...)
		}
		st, err := ci.ReadStream(streams[i])
		if err != nil {
			t.Fatal(err)
		}
		for name, results := range leaves(t, streams[i]) {
			if strings.Contains(name, "/") && slices.Contains(results, "fail") {
				t.Errorf("shard %d: subtest %s failed", i, name)
			}
		}
		failed := slices.ContainsFunc(st.Tests[fixturePkg], func(r ci.Result) bool { return r.Name == "TestParent" && r.Result == "fail" })
		if got := slices.Contains(st.ParentOnlyFailures(plan), unit); got != failed {
			t.Errorf("shard %d: parent failed %v, detected %v", i, failed, got)
		}
		if failed {
			hit = append(hit, i)
		}
	}
	if len(hit) == 0 {
		t.Fatal("no shard of the cut run failed the parent")
	}
	whole, err := ci.ReadStream(runGo(t, dir, ci.Invocation{Packages: []string{fixturePkg}, Run: gotest.RunPattern([]string{"TestParent"})}.Command("-count=1")))
	if err != nil {
		t.Fatal(err)
	}
	if got := packageResult(whole, fixturePkg); got != "pass" || len(whole.Failed) != 0 {
		t.Fatalf("the whole rerun is %q with %v failed", got, whole.Failed)
	}
	var marked timing.File
	for _, i := range hit {
		st, err := ci.ReadStream(streams[i])
		if err != nil {
			t.Fatal(err)
		}
		if len(st.Failed) == 0 || packageResult(st, fixturePkg) != "fail" {
			t.Fatalf("shard %d: before the rerun the shard is %q with %v failed", i, packageResult(st, fixturePkg), st.Failed)
		}
		untouched, err := st.ShardTimes(plan, i, time.Unix(200, 0).UTC(), true, time.Minute, nil)
		if err != nil {
			t.Fatal(err)
		}
		if untouched.Units[unit].NoCut {
			t.Errorf("shard %d: a parent whose whole run was not seen to pass is marked nocut", i)
		}
		st.Resolve([]string{unit})
		if len(st.Failed) != 0 || packageResult(st, fixturePkg) != "pass" || slices.ContainsFunc(st.Tests[fixturePkg], func(r ci.Result) bool { return r.Result == "fail" }) {
			t.Errorf("shard %d: after the rerun the shard is %q with %v failed, as the uncut run is %q", i, packageResult(st, fixturePkg), st.Failed, packageResult(uncut, fixturePkg))
		}
		f, err := st.ShardTimes(plan, i, time.Unix(200, 0).UTC(), true, time.Minute, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !f.Units[unit].NoCut {
			t.Fatalf("shard %d: the timing file does not mark %s nocut", i, unit)
		}
		marked = f
	}
	var m timing.Merger
	if err := m.Add(parentTimes(t)); err != nil {
		t.Fatal(err)
	}
	if err := m.Add(marked); err != nil {
		t.Fatal(err)
	}
	merged := m.File()
	if !merged.Units[unit].NoCut {
		t.Fatalf("the merged timings lost nocut of %s", unit)
	}
	next := parentPlan(t, merged)
	if len(next.Subtests) != 0 {
		t.Errorf("the next plan still cuts %v", next.Subtests)
	}
	for _, s := range next.Shards {
		for _, u := range s.Units {
			if strings.HasPrefix(u, unit+"/") {
				t.Errorf("the next plan holds the subtest unit %s", u)
			}
		}
	}
}

func TestSplitNoCutPatternsKeepATestWholeByNameOrByPackageAndName(t *testing.T) {
	base := parentTimes(t)
	if got := parentPlan(t, base).Subtests[fixturePkg]["TestParent"]; len(got) < 2 {
		t.Fatalf("without a pattern the plan froze %v", got)
	}
	for _, pat := range []string{"TestParent", "TestPar*", fixturePkg + " TestParent", "example.com/f? TestP*"} {
		if got := parentPlan(t, base, pat).Subtests; len(got) != 0 {
			t.Errorf("nocut %q: the plan froze %v", pat, got)
		}
	}
	for _, pat := range []string{"TestOther", "TestParen", "example.com/other TestParent"} {
		if got := parentPlan(t, base, pat).Subtests[fixturePkg]["TestParent"]; len(got) < 2 {
			t.Errorf("nocut %q: the plan froze %v", pat, got)
		}
	}
	_, err := ci.Build(ci.Input{Task: "test", Identity: identity, Packages: []string{fixturePkg}, Declared: decl(map[string][]string{fixturePkg: {"TestParent"}}),
		CutTests: true, Subtests: true, NoCut: []string{"["}, Times: base, Shards: 3})
	if !errors.Is(err, ci.ErrInvalid) {
		t.Errorf("a malformed pattern gave %v, want ErrInvalid", err)
	}
}

func syntheticStream(events ...[2]string) []byte {
	var b strings.Builder
	for _, e := range events {
		fmt.Fprintf(&b, `{"Time":"2026-01-01T00:00:00Z","Action":%q,"Package":"m/p","Test":%q,"Elapsed":1}`+"\n", e[0], e[1])
	}
	b.WriteString(`{"Time":"2026-01-01T00:00:01Z","Action":"fail","Package":"m/p","Elapsed":2}` + "\n")
	return []byte(b.String())
}

func TestAParentFailingTogetherWithASubtestIsARealFailureAndNotDetected(t *testing.T) {
	ms := map[string]int64{"m/p TestBig": 60000, "m/p TestTiny": 10, "m/p TestBig/": 100}
	for _, s := range []string{"a", "b", "c", "d", "e", "f"} {
		ms["m/p TestBig/"+s] = 10000
	}
	plan, err := ci.Build(ci.Input{Task: "test", Patterns: []string{"./..."}, Identity: identity, Packages: []string{"m/p"},
		Declared: decl(map[string][]string{"m/p": {"TestBig", "TestTiny"}}), CutTests: true, Subtests: true, Times: times(t, ms), Shards: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Subtests["m/p"]["TestBig"]) < 2 {
		t.Fatalf("the plan froze %v", plan.Subtests)
	}
	read := func(events ...[2]string) ci.Stream {
		st, err := ci.ReadStream(syntheticStream(events...))
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	alone := read([2]string{"pass", "TestBig/a"}, [2]string{"fail", "TestBig"})
	if got := alone.ParentOnlyFailures(plan); !slices.Equal(got, []string{"m/p TestBig"}) {
		t.Errorf("a parent failing over passing subtests: detected %v", got)
	}
	noSubs := read([2]string{"fail", "TestBig"})
	if got := noSubs.ParentOnlyFailures(plan); !slices.Equal(got, []string{"m/p TestBig"}) {
		t.Errorf("a parent failing with no subtest run: detected %v", got)
	}
	together := read([2]string{"fail", "TestBig/a"}, [2]string{"pass", "TestBig/b"}, [2]string{"fail", "TestBig"})
	if got := together.ParentOnlyFailures(plan); len(got) != 0 {
		t.Errorf("a parent failing with a failing subtest: detected %v", got)
	}
	deep := read([2]string{"fail", "TestBig/a/x"}, [2]string{"pass", "TestBig/a"}, [2]string{"fail", "TestBig"})
	if got := deep.ParentOnlyFailures(plan); len(got) != 0 {
		t.Errorf("a parent failing with a failing leaf: detected %v", got)
	}
	uncutTest := read([2]string{"fail", "TestTiny"})
	if got := uncutTest.ParentOnlyFailures(plan); len(got) != 0 {
		t.Errorf("a failing test the plan did not cut: detected %v", got)
	}
	both := read([2]string{"fail", "TestBig"}, [2]string{"fail", "TestTiny"})
	both.Resolve([]string{"m/p TestBig"})
	if packageResult(both, "m/p") != "fail" || !slices.Contains(both.Failed, "m/p.TestTiny") || !slices.Contains(both.Failed, "m/p") || slices.Contains(both.Failed, "m/p.TestBig") {
		t.Errorf("clearing the parent left the package %q with %v failed, want it failed with TestTiny", packageResult(both, "m/p"), both.Failed)
	}
}
