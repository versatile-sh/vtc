package ci_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/report/junit"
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
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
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
		untouched, err := st.ShardTimes(plan, i, time.Unix(200, 0).UTC(), true, time.Minute, nil, ci.Host{})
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
		rawXML, err := junit.JUnitWith(junit.Options{}, junit.Stream{Name: "s", Reader: bytes.NewReader(streams[i])})
		if err != nil {
			t.Fatal(err)
		}
		releasedXML, err := junit.JUnitWith(junit.Options{}, junit.Stream{Name: "s", Reader: bytes.NewReader(st.Released(streams[i]))})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(rawXML), "<failure") || strings.Contains(string(releasedXML), "<failure") {
			t.Errorf("shard %d: the raw report has a failure %v, the released report has one %v", i, strings.Contains(string(rawXML), "<failure"), strings.Contains(string(releasedXML), "<failure"))
		}
		if sum := junit.SummaryWith(junit.Options{}, junit.Stream{Reader: bytes.NewReader(st.Released(streams[i]))}); !strings.Contains(sum, ", 0 failed,") {
			t.Errorf("shard %d: the released summary is %q", i, sum)
		}
		f, err := st.ShardTimes(plan, i, time.Unix(200, 0).UTC(), true, time.Minute, nil, ci.Host{})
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

const mainSource = `package fx

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	m.Run()
	os.Exit(1)
}
`

func TestAFailingTestMainIsNeverReleasedWithACutParentWhoseSubtestsPass(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the shard commands are sh words")
	}
	unit := fixturePkg + " TestParent"
	dir := writeParentModule(t)
	if err := os.WriteFile(filepath.Join(dir, "main_test.go"), []byte(mainSource), 0o600); err != nil {
		t.Fatal(err)
	}
	uncut, err := ci.ReadStream(runGo(t, dir, "go test -json -count=1 "+fixturePkg))
	if err != nil {
		t.Fatal(err)
	}
	if got := packageResult(uncut, fixturePkg); got != "fail" {
		t.Fatalf("the uncut run is %q, want fail", got)
	}
	plan := parentPlan(t, parentTimes(t))
	whole, err := ci.ReadStream(runGo(t, dir, ci.Invocation{Packages: []string{fixturePkg}, Run: gotest.RunPattern([]string{"TestParent"})}.Command("-count=1")))
	if err != nil {
		t.Fatal(err)
	}
	if whole.WholePassed(fixturePkg, "TestParent") {
		t.Fatal("the whole run of a package whose TestMain exits 1 counts as passed")
	}
	checked := 0
	for i := range plan.Shards {
		invs, err := plan.Invocations(i)
		if err != nil {
			t.Fatal(err)
		}
		var raw []byte
		for _, inv := range invs {
			raw = append(raw, runGo(t, dir, inv.Command("-count=1"))...)
		}
		st, err := ci.ReadStream(raw)
		if err != nil {
			t.Fatal(err)
		}
		if packageResult(st, fixturePkg) != "fail" {
			continue
		}
		checked++
		before := slices.Clone(st.Failed)
		st.Resolve(nil)
		if !slices.Equal(st.Failed, before) || packageResult(st, fixturePkg) != "fail" {
			t.Errorf("shard %d: nothing was released and the shard is %q with %v failed, was %v", i, packageResult(st, fixturePkg), st.Failed, before)
		}
		if !bytes.Equal(st.Released(raw), raw) {
			t.Errorf("shard %d: the report stream changed with nothing released", i)
		}
		f, err := st.ShardTimes(plan, i, time.Unix(200, 0).UTC(), true, time.Minute, nil, ci.Host{})
		if err != nil {
			t.Fatal(err)
		}
		if f.Units[unit].NoCut {
			t.Errorf("shard %d: %s is marked nocut", i, unit)
		}
	}
	if checked == 0 {
		t.Fatal("no shard of the cut run failed")
	}
}

func lines(l ...string) []byte {
	return []byte(strings.Join(l, "\n") + "\n")
}

func TestAPackageLevelFailureIsNeverReleased(t *testing.T) {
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
	ev := func(action, test string) string {
		return fmt.Sprintf(`{"Time":"2026-01-01T00:00:00Z","Action":%q,"Package":"m/p","Test":%q,"Elapsed":1}`, action, test)
	}
	pkg := func(action string) string {
		return fmt.Sprintf(`{"Time":"2026-01-01T00:00:01Z","Action":%q,"Package":"m/p","Elapsed":2}`, action)
	}
	cases := map[string][]byte{
		"a panic outside any test":            lines(ev("pass", "TestBig/a"), ev("fail", "TestBig"), `{"Action":"output","Package":"m/p","Output":"panic: boom\n"}`, pkg("fail")),
		"a package fail with no failing test": lines(ev("pass", "TestBig/a"), ev("pass", "TestBig"), pkg("fail")),
		"another failing test":                lines(ev("pass", "TestBig/a"), ev("fail", "TestBig"), ev("fail", "TestTiny"), pkg("fail")),
		"a build failure":                     lines(ev("fail", "TestBig"), `{"Action":"fail","Package":"m/p","FailedBuild":"m/p"}`),
		"a package that never reported":       lines(ev("pass", "TestBig/a"), ev("fail", "TestBig")),
	}
	for name, raw := range cases {
		st, err := ci.ReadStream(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := st.ParentOnlyFailures(plan); len(got) != 0 {
			t.Errorf("%s: detected %v", name, got)
		}
		if st.WholePassed("m/p", "TestBig") {
			t.Errorf("%s: counts as a passing whole run", name)
		}
		before := slices.Clone(st.Failed)
		st.Resolve([]string{"m/p TestBig"})
		if len(before) > 0 && len(st.Failed) == 0 {
			t.Errorf("%s: Resolve cleared every failure of %v", name, before)
		}
	}
	clean, err := ci.ReadStream(lines(ev("pass", "TestBig/a"), ev("fail", "TestBig"), pkg("fail")))
	if err != nil {
		t.Fatal(err)
	}
	if got := clean.ParentOnlyFailures(plan); !slices.Equal(got, []string{"m/p TestBig"}) {
		t.Errorf("the control stream detected %v", got)
	}
}

func bigPlan(t *testing.T) ci.Plan {
	t.Helper()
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
	return plan
}

func synEvent(action, test string) string {
	return fmt.Sprintf(`{"Time":"2026-01-01T00:00:00Z","Action":%q,"Package":"m/p","Test":%q,"Elapsed":1}`, action, test)
}

func synPackage(pkg, action string) string {
	return fmt.Sprintf(`{"Time":"2026-01-01T00:00:01Z","Action":%q,"Package":%q,"Elapsed":2}`, action, pkg)
}

func TestOnlyAStepWhoseOwnStreamShowsTheParentAloneAndExitedOneIsOwned(t *testing.T) {
	plan := bigPlan(t)
	parentFail := lines(synEvent("pass", "TestBig/a"), synEvent("fail", "TestBig"), synPackage("m/p", "fail"))
	cleanStep := lines(synEvent("pass", "TestTiny"), synPackage("m/p", "pass"))
	unit := "m/p TestBig"

	owned, ok := ci.OwnedSteps(plan, [][]byte{parentFail, cleanStep}, []int{1, 0})
	if !ok || !slices.Equal(owned[0], []string{unit}) || len(owned) != 1 {
		t.Fatalf("owned %v ok %v", owned, ok)
	}
	exits := []int{1, 0}
	ci.Forgive(owned, nil, exits)
	if !slices.Equal(exits, []int{1, 0}) {
		t.Errorf("nothing was released and the exits became %v", exits)
	}
	ci.Forgive(owned, []string{unit}, exits)
	if !slices.Equal(exits, []int{0, 0}) {
		t.Errorf("the released step kept exit codes %v", exits)
	}
	if got := ci.OwnedUnits(owned); !slices.Equal(got, []string{unit}) {
		t.Errorf("owned units %v", got)
	}

	other := `{"Action":"fail","Package":"m/q","Elapsed":1}`
	panicked := lines(synEvent("pass", "TestBig/a"), synEvent("fail", "TestBig"), `{"Action":"output","Package":"m/p","Output":"panic: boom\n"}`, synPackage("m/p", "fail"))
	for name, c := range map[string]struct {
		streams [][]byte
		exits   []int
	}{
		"another process exits 1 with no failing test":    {[][]byte{parentFail, lines(synPackage("m/p", "fail"))}, []int{1, 1}},
		"another process exits 1 and printed nothing":     {[][]byte{parentFail, nil}, []int{1, 1}},
		"a timeout in another process":                    {[][]byte{parentFail, lines(synEvent("pass", "TestTiny"))}, []int{1, -1}},
		"the process of the parent timed out":             {[][]byte{parentFail}, []int{-1}},
		"the process of the parent was killed":            {[][]byte{parentFail}, []int{137}},
		"an exit code of 2":                               {[][]byte{parentFail}, []int{2}},
		"a panic outside a test":                          {[][]byte{panicked}, []int{1}},
		"another package failing in the same process":     {[][]byte{lines(synEvent("fail", "TestBig"), synPackage("m/p", "fail"), other)}, []int{1}},
		"another failing test":                            {[][]byte{lines(synEvent("fail", "TestBig"), synEvent("fail", "TestTiny"), synPackage("m/p", "fail"))}, []int{1}},
		"a failing subtest":                               {[][]byte{lines(synEvent("fail", "TestBig/a"), synEvent("fail", "TestBig"), synPackage("m/p", "fail"))}, []int{1}},
		"no exit code at all":                             {[][]byte{parentFail}, []int{0}},
		"streams and exit codes of different lengths":     {[][]byte{parentFail}, []int{1, 0}},
		"a package fail with no failing test in a stream": {[][]byte{lines(synEvent("pass", "TestBig"), synPackage("m/p", "fail"))}, []int{1}},
	} {
		if got, ok := ci.OwnedSteps(plan, c.streams, c.exits); ok || len(got) != 0 {
			t.Errorf("%s: owned %v ok %v", name, got, ok)
		}
	}

	exits = []int{1}
	owned, ok = ci.OwnedSteps(plan, [][]byte{parentFail}, exits)
	if !ok {
		t.Fatal("a TestMain exit in the process of the parent cannot be told from its stream, so the step is owned")
	}
	ci.Forgive(owned, nil, exits)
	if exits[0] != 1 {
		t.Errorf("the whole rerun exited 1 as well, nothing was released, and the exit became %d", exits[0])
	}
}

func TestCheckReportsReadTheReleasedVerdictOfAShardRecord(t *testing.T) {
	raw := lines(synEvent("pass", "TestBig/a"), synEvent("fail", "TestBig"), synPackage("m/p", "fail"))
	panicked := lines(synEvent("pass", "TestBig/a"), synEvent("fail", "TestBig"), `{"Action":"output","Package":"m/p","Output":"panic: boom\n"}`, synPackage("m/p", "fail"))
	report := func(data []byte) string {
		x, err := junit.JUnitWith(junit.Options{}, junit.Stream{Name: "shard 0", Reader: bytes.NewReader(data)})
		if err != nil {
			t.Fatal(err)
		}
		return string(x)
	}
	if !strings.Contains(report(raw), "<failure") {
		t.Fatal("the raw stream has no failure")
	}
	if !strings.Contains(report(ci.ReleasedEvents(raw, nil)), "<failure") {
		t.Error("a record that released nothing changed the report")
	}
	if strings.Contains(report(ci.ReleasedEvents(raw, []string{"m/p TestBig"})), "<failure") {
		t.Error("a released parent is still a failure in the report")
	}
	if !strings.Contains(report(ci.ReleasedEvents(panicked, []string{"m/p TestBig"})), "<failure") {
		t.Error("a package that died was released in the report")
	}
	rec := ci.Record{Schema: ci.Schema, Released: []string{"m/p TestBig"}, StepStreams: [][]byte{raw}}
	data, err := rec.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	back, err := ci.ParseRecord(data)
	if err != nil || !slices.Equal(back.Released, rec.Released) || back.StepStreams != nil {
		t.Errorf("the record round trip gave %v %v %v", back.Released, back.StepStreams, err)
	}
}
