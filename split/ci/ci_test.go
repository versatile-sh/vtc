package ci_test

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/flaky"
	"github.com/versatile-sh/shinsoku/split/ci"
	"github.com/versatile-sh/shinsoku/split/gotest"
	"github.com/versatile-sh/shinsoku/timing"
)

func times(t *testing.T, ms map[string]int64) timing.File {
	t.Helper()
	f := timing.File{Schema: timing.Schema, Step: "test", Splitter: ci.Splitter}
	run := timing.Run{At: time.Unix(100, 0).UTC()}
	for _, u := range slices.Sorted(maps.Keys(ms)) {
		run.Units = append(run.Units, timing.Result{Unit: u, Milliseconds: ms[u], Pass: true})
	}
	if err := f.Record(run); err != nil {
		t.Fatal(err)
	}
	return f
}

var identity = ci.Identity{Tree: "tree1", Flags: "-count=1", GOFLAGS: "", Toolchain: "go1.27 linux amd64"}

func input(t *testing.T, ms map[string]int64, shards int) ci.Input {
	t.Helper()
	return ci.Input{Task: "test", Patterns: []string{"./..."}, Identity: identity,
		Packages: []string{"m/slow", "m/mid", "m/a", "m/b", "m/c"}, Times: times(t, ms), Shards: shards}
}

func decl(tests map[string][]string) map[string]ci.Declared {
	out := map[string]ci.Declared{}
	for pkg, names := range tests {
		out[pkg] = ci.Declared{Tests: names}
	}
	return out
}

func shardOf(p ci.Plan, unit string) int {
	for _, s := range p.Shards {
		if slices.Contains(s.Units, unit) {
			return s.Index
		}
	}
	return -1
}

func TestBuildPutsTheSlowPackageAloneAndPredictsTheSlowestShard(t *testing.T) {
	ms := map[string]int64{"m/slow": 900, "m/mid": 500, "m/a": 200, "m/b": 150, "m/c": 100}
	p, err := ci.Build(input(t, ms, 3))
	if err != nil {
		t.Fatal(err)
	}
	slow := shardOf(p, "m/slow")
	if got := p.Shards[slow].Units; !slices.Equal(got, []string{"m/slow"}) {
		t.Fatalf("slow shard holds %v, want only m/slow", got)
	}
	if p.PredictedMS != 1200 || p.IdealMS != 1200 || p.OverheadMS != 300 || p.Even || len(p.Unknown) != 0 {
		t.Fatalf("predicted %d ideal %d even %v unknown %v", p.PredictedMS, p.IdealMS, p.Even, p.Unknown)
	}
	again, err := ci.Build(input(t, ms, 3))
	if err != nil {
		t.Fatal(err)
	}
	a, _ := p.Bytes()
	b, _ := again.Bytes()
	if !bytes.Equal(a, b) {
		t.Fatal("the same listing and timings planned twice gave different plans")
	}
}

func TestBuildEstimatesAnUnknownUnitAtTheMedian(t *testing.T) {
	p, err := ci.Build(input(t, map[string]int64{"m/slow": 900, "m/mid": 500, "m/a": 200, "m/b": 100}, 2))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Unknown, []string{"m/c"}) || p.EstimatesMS["m/c"] != 200 {
		t.Fatalf("unknown %v estimate %d, want [m/c] at 200", p.Unknown, p.EstimatesMS["m/c"])
	}
	if !strings.Contains(p.Summary(), "1 never timed, estimated from their package's tests or the median") {
		t.Fatalf("summary %q does not name the estimate", p.Summary())
	}
}

func TestBuildWithoutTimingsSpreadsEvenlyAndSaysSo(t *testing.T) {
	p, err := ci.Build(input(t, nil, 2))
	if err != nil {
		t.Fatal(err)
	}
	if !p.Even || len(p.Shards[0].Units)+len(p.Shards[1].Units) != 5 || max(len(p.Shards[0].Units), len(p.Shards[1].Units)) != 3 {
		t.Fatalf("even %v shards %v", p.Even, p.Shards)
	}
	if !strings.Contains(p.Summary(), "spread by the size of their test files") || p.PredictedMS != 0 || p.EstimatesMS != nil {
		t.Fatalf("summary %q predicted %d", p.Summary(), p.PredictedMS)
	}
	sized := input(t, nil, 2)
	sized.Declared = map[string]ci.Declared{"m/slow": {Bytes: 9000}, "m/mid": {Bytes: 2000}, "m/a": {Bytes: 2000}, "m/b": {Bytes: 2000}, "m/c": {Bytes: 2000}}
	p, err = ci.Build(sized)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Shards[shardOf(p, "m/slow")].Units; !p.Even || !slices.Equal(got, []string{"m/slow"}) {
		t.Fatalf("the package with the largest test files shares its shard: %v", got)
	}
}

func TestBuildCutsAPackageOverTheTargetByTest(t *testing.T) {
	in := input(t, map[string]int64{"m/slow TestA": 900, "m/slow TestB": 900, "m/slow TestC": 900, "m/mid": 300, "m/a": 100, "m/b": 100, "m/c": 100}, 3)
	in.CutTests = true
	in.Declared = decl(map[string][]string{"m/slow": {"TestA", "TestB", "TestC"}, "m/mid": {"TestM"}})
	p, err := ci.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Cut, []string{"m/slow"}) {
		t.Fatalf("cut %v, want [m/slow]", p.Cut)
	}
	seen := map[int]bool{}
	for _, name := range []string{"TestA", "TestB", "TestC"} {
		seen[shardOf(p, "m/slow "+name)] = true
	}
	if len(seen) != 3 {
		t.Fatalf("the three tests of m/slow landed in %d shards, want 3", len(seen))
	}
	invs, err := p.Invocations(shardOf(p, "m/slow TestA"))
	if err != nil {
		t.Fatal(err)
	}
	var runs []string
	for _, inv := range invs {
		runs = append(runs, inv.Run)
	}
	if !slices.Contains(runs, "^(TestA)$") {
		t.Fatalf("invocations %v carry no anchored -run for TestA", invs)
	}
	data, _ := p.Bytes()
	if _, err := ci.ParsePlan(data); err != nil {
		t.Fatalf("a cut plan does not parse back: %v", err)
	}
}

func TestParsePlanRefusesATamperedPlan(t *testing.T) {
	p, err := ci.Build(input(t, map[string]int64{"m/slow": 900}, 2))
	if err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*ci.Plan){
		"listing":      func(p *ci.Plan) { p.Listing.Packages = append(p.Listing.Packages, "m/extra") },
		"dropped unit": func(p *ci.Plan) { p.Shards[0].Units = nil },
		"doubled unit": func(p *ci.Plan) { p.Shards[1].Units = append(p.Shards[1].Units, p.Shards[0].Units[0]) },
	} {
		t.Run(name, func(t *testing.T) {
			bad := p
			bad.Listing.Packages = slices.Clone(p.Listing.Packages)
			bad.Shards = slices.Clone(p.Shards)
			for i := range bad.Shards {
				bad.Shards[i].Units = slices.Clone(p.Shards[i].Units)
			}
			edit(&bad)
			data, _ := bad.Bytes()
			if _, err := ci.ParsePlan(data); !errors.Is(err, ci.ErrInvalid) {
				t.Fatalf("ParsePlan = %v, want ErrInvalid", err)
			}
		})
	}
}

func records(p ci.Plan, id string) []ci.Record {
	out := make([]ci.Record, len(p.Shards))
	for i, s := range p.Shards {
		r := ci.Record{Schema: ci.Schema, Plan: id, Task: p.Task, Shard: i, Of: len(p.Shards), Identity: p.Identity, Passed: true, Tests: map[string][]ci.Result{}}
		for _, u := range s.Units {
			r.Packages = append(r.Packages, ci.Result{Name: u, Result: "pass"})
		}
		out[i] = r
	}
	return out
}

func TestCheckFailsOnEveryWayTheShardsCanMissThePlan(t *testing.T) {
	p, err := ci.Build(input(t, map[string]int64{"m/slow": 900, "m/mid": 500, "m/a": 200, "m/b": 150, "m/c": 100}, 3))
	if err != nil {
		t.Fatal(err)
	}
	if v := ci.Check(p, "id", records(p, "id")); !v.OK() || len(v.Problems) > 0 {
		t.Fatalf("complete records: %+v", v)
	}
	cases := map[string]struct {
		edit func([]ci.Record) []ci.Record
		want string
	}{
		"dropped": {func(r []ci.Record) []ci.Record { return r[:2] }, "shard 2: no record"},
		"retried with another result": {func(r []ci.Record) []ci.Record {
			again := r[2]
			again.WallMS++
			return append(r, again)
		}, "shard 2: 2 different records"},
		"commit":     {func(r []ci.Record) []ci.Record { r[1].Identity.Commit = "other"; return r }, "commit:"},
		"tree":       {func(r []ci.Record) []ci.Record { r[1].Identity.Tree = "tree2"; return r }, `tree: "tree1" in the plan, "tree2" here`},
		"flags":      {func(r []ci.Record) []ci.Record { r[0].Identity.Flags = "-count=1 -race"; return r }, "flags:"},
		"other plan": {func(r []ci.Record) []ci.Record { r[0].Plan = "other"; return r }, "made from another plan"},
		"unplanned": {func(r []ci.Record) []ci.Record {
			r[0].Packages = append(r[0].Packages, ci.Result{Name: "m/new", Result: "pass"})
			return r
		}, "m/new"},
		"index range": {func(r []ci.Record) []ci.Record { r[2].Shard = 7; return r }, "shard 7 of 3"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			v := ci.Check(p, "id", c.edit(records(p, "id")))
			if v.Complete || v.OK() || !strings.Contains(strings.Join(v.Problems, "\n"), c.want) {
				t.Fatalf("problems %q, want one with %q", v.Problems, c.want)
			}
		})
	}
}

func TestCheckNamesBothCausesWhenAShardIndexIsRepeated(t *testing.T) {
	p, err := ci.Build(input(t, map[string]int64{"m/slow": 900, "m/mid": 500, "m/a": 200, "m/b": 150, "m/c": 100}, 3))
	if err != nil {
		t.Fatal(err)
	}
	rs := records(p, "id")
	again := rs[2]
	again.WallMS++
	v := ci.Check(p, "id", append(rs, again))
	msg := strings.Join(v.Problems, "\n")
	for _, want := range []string{"a retried job uploaded another result", "two jobs were given the same index"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("problems %q, want %q", msg, want)
		}
	}
	if len(v.MissingShards) != 0 {
		t.Fatalf("a repeated index is not a missing shard: %v", v.MissingShards)
	}
}

func TestCheckRecordsTheMissingShardAndTheUnitsThatRanNowhere(t *testing.T) {
	p, err := ci.Build(input(t, map[string]int64{"m/slow": 900, "m/mid": 500, "m/a": 200, "m/b": 150, "m/c": 100}, 3))
	if err != nil {
		t.Fatal(err)
	}
	rs := records(p, "id")
	dropped := rs[2].Shard
	var gone []string
	gone = append(gone, p.Shards[dropped].Units...)
	v := ci.Check(p, "id", rs[:2])
	if !slices.Contains(v.MissingShards, dropped) {
		t.Fatalf("missing shards %v, want %d", v.MissingShards, dropped)
	}
	for _, u := range gone {
		id := strings.ReplaceAll(u, " ", ".")
		if !slices.Contains(v.Missing, u) && !slices.Contains(v.Missing, id) && !slices.Contains(v.Missing, strings.Split(u, " ")[0]) {
			t.Fatalf("missing %v, want %s", v.Missing, u)
		}
	}
}

func TestSummaryShowsIdealMSAndSaysWhenAShardIsEmptyOnPurpose(t *testing.T) {
	p, err := ci.Build(input(t, map[string]int64{"m/slow": 900, "m/mid": 500, "m/a": 200, "m/b": 150, "m/c": 100}, 8))
	if err != nil {
		t.Fatal(err)
	}
	empty := 0
	for _, s := range p.Shards {
		if len(s.Units) == 0 {
			empty++
		}
	}
	if len(p.Shards) != 8 || empty != 3 {
		t.Fatalf("shards %d empty %d, want 8 and 3", len(p.Shards), empty)
	}
	sum := p.Summary()
	if !strings.Contains(sum, "ideal_ms") || !strings.Contains(sum, "predicted slowest shard") || !strings.Contains(sum, "3 shards are empty on purpose") {
		t.Fatalf("summary %q", sum)
	}
	even, err := ci.Build(input(t, nil, 8))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(even.Summary(), "empty on purpose") || !strings.Contains(even.Summary(), "no timing is recorded") {
		t.Fatalf("even summary %q", even.Summary())
	}
}

func TestCheckFailsAFailedShardUnlessEveryFailureIsFlakyAndOptedIn(t *testing.T) {
	p, err := ci.Build(input(t, map[string]int64{"m/slow": 900, "m/mid": 500}, 2))
	if err != nil {
		t.Fatal(err)
	}
	flakyRep := &flaky.Report{Verdict: flaky.VerdictFail, Tests: []flaky.Item{{Package: "m/a", Name: "TestX", Label: flaky.LabelFlaky}}}
	failing := &flaky.Report{Verdict: flaky.VerdictFail, Tests: []flaky.Item{{Package: "m/a", Name: "TestX", Label: flaky.LabelFlaky}, {Package: "m/a", Name: "TestY", Label: flaky.LabelFailing}}}
	build := &flaky.Report{Verdict: flaky.VerdictFail, Tests: []flaky.Item{{Package: "m/a", Label: flaky.LabelPassesAlone}}}
	for name, c := range map[string]struct {
		rep    *flaky.Report
		optIn  bool
		passes bool
	}{
		"no rerun":           {nil, true, false},
		"flaky, no opt-in":   {flakyRep, false, false},
		"flaky, opted in":    {flakyRep, true, true},
		"one still failing":  {failing, true, false},
		"package not a test": {build, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			rs := records(p, "id")
			rs[1].Passed, rs[1].Flaky, rs[1].FlakyPass = false, c.rep, c.optIn
			v := ci.Check(p, "id", rs)
			if v.OK() != c.passes || !v.Complete {
				t.Fatalf("OK %v complete %v, want OK %v", v.OK(), v.Complete, c.passes)
			}
		})
	}
}

func TestReadStreamKeepsTopLevelTestsAndBuildFailures(t *testing.T) {
	stream := strings.Join([]string{
		`{"Action":"run","Package":"m/a","Test":"TestA"}`,
		`{"Action":"pass","Package":"m/a","Test":"TestA/sub","Elapsed":0.1}`,
		`{"Action":"fail","Package":"m/a","Test":"TestA","Elapsed":0.25}`,
		`{"Action":"fail","Package":"m/a","Elapsed":0.3}`,
		`{"Action":"fail","Package":"m/b","FailedBuild":"m/b"}`,
		`not json`,
		`{"Action":"skip","Package":"m/c","Elapsed":0}`,
	}, "\n")
	s, err := ci.ReadStream([]byte(stream))
	if err != nil {
		t.Fatal(err)
	}
	want := []ci.Result{{Name: "m/a", Result: "fail"}, {Name: "m/b", Result: "build-failed"}, {Name: "m/c", Result: "skip"}}
	if !slices.Equal(s.Packages, want) || len(s.Tests["m/a"]) != 1 || s.Tests["m/a"][0].Name != "TestA" {
		t.Fatalf("packages %v tests %v", s.Packages, s.Tests)
	}
	if !slices.Equal(s.Failed, []string{"m/a.TestA", "m/a", "m/b"}) {
		t.Fatalf("failed %v", s.Failed)
	}
	p := ci.Plan{Shards: []ci.Shard{{Units: []string{"m/a", "m/c"}}}}
	run := s.Timing(p, 0, time.Unix(1, 0), true)
	got := map[string]int64{}
	for _, u := range run.Units {
		got[u.Unit] = u.Milliseconds
	}
	if got["m/a"] != 300 || got["m/a TestA"] != 250 || len(got) != 3 {
		t.Fatalf("timing %v", got)
	}
}

func TestBuildKeepsAPackageWholeWhenItsRunPatternIsTooLong(t *testing.T) {
	var names []string
	ms := map[string]int64{"m/mid": 10, "m/a": 10, "m/b": 10, "m/c": 10}
	for i := range 3000 {
		name := fmt.Sprintf("TestAVeryLongGeneratedName%040d", i)
		names = append(names, name)
		ms["m/slow "+name] = 5
	}
	in := input(t, ms, 2)
	in.Gate, in.CutTests = "ci", true
	in.Declared = decl(map[string][]string{"m/slow": names})
	if n := len(gotest.RunPattern(names)); n <= gotest.PatternBudget {
		t.Fatalf("the pattern is %d bytes, not over the %d budget", n, gotest.PatternBudget)
	}
	p, err := ci.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Cut) != 0 || shardOf(p, "m/slow") < 0 || p.Gate != "ci" {
		t.Fatalf("cut %v, m/slow in shard %d, gate %q", p.Cut, shardOf(p, "m/slow"), p.Gate)
	}
}

func TestInvocationWordsAreTheCommandWithoutGoTest(t *testing.T) {
	inv := ci.Invocation{Packages: []string{"example.com/m/a"}, Run: "^(TestA|TestB)$"}
	words := inv.Words("-race -count=1", "-coverprofile=c.out")
	want := []string{"-json", "-race", "-count=1", "-run", "^(TestA|TestB)$", "-coverprofile=c.out", "example.com/m/a"}
	if !slices.Equal(words, want) {
		t.Fatalf("Words = %q, want %q", words, want)
	}
	if cmd := inv.Command("-race -count=1"); !strings.HasPrefix(cmd, "go test -json -race -count=1 -run '^(TestA|TestB)$' ") {
		t.Fatalf("Command = %q", cmd)
	}
}
