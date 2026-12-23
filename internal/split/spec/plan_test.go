package spec_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/balance"
	"github.com/versatile-sh/vtc/internal/split/spec"
	"github.com/versatile-sh/vtc/internal/timing"
)

func files(n int) []spec.File {
	out := make([]spec.File, n)
	for i := range out {
		out[i] = spec.File{Path: fmt.Sprintf("s%02d.py", i), Size: int64(100 * (i + 1))}
	}
	return out
}

func build(t *testing.T, in spec.Input) spec.Layout {
	t.Helper()
	l, err := spec.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	if err := spec.CheckShards(in.Specs, l.Shards); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestBuildBalancesByTimeThenBySize(t *testing.T) {
	four := files(4)
	bySize := build(t, spec.Input{Specs: four, Count: 2})
	if bySize.Balanced || !strings.Contains(strings.Join(bySize.Notes, " "), "balanced by file size") {
		t.Errorf("a plan with no time must say it is a guess: %+v", bySize)
	}
	if got := bySize.Shards[0].Specs; !slices.Equal(got, []string{"s00.py", "s03.py"}) {
		t.Errorf("sizes 100 to 400 pack as 100+400 and 200+300, got %v", got)
	}
	times := map[string]time.Duration{"s00.py": 9 * time.Second, "s01.py": time.Second, "s02.py": time.Second, "s03.py": time.Second}
	byTime := build(t, spec.Input{Specs: four, Count: 2, Times: times, Start: 5 * time.Second})
	if !byTime.Balanced || !slices.Equal(byTime.Shards[0].Specs, []string{"s00.py"}) || byTime.Shards[0].EstimateMS != 14000 || byTime.Shards[1].EstimateMS != 8000 {
		t.Errorf("got %+v", byTime.Shards)
	}
	if !strings.Contains(strings.Join(byTime.Notes, " "), "s00.py takes 9s, over an even share of 6s") {
		t.Errorf("a spec over an even share must be named: %v", byTime.Notes)
	}
}

func TestAnUnknownSpecCostsItsSizeAtTheMedianRate(t *testing.T) {
	l := build(t, spec.Input{Specs: files(3), Count: 1, Times: map[string]time.Duration{"s00.py": time.Second, "s01.py": 2 * time.Second}})
	if got := l.Specs[2]; got.Known || got.EstimateMS != 3000 {
		t.Errorf("300 bytes at 10 ms a byte is 3 s, got %+v", got)
	}
	if !strings.Contains(strings.Join(l.Notes, " "), "1 of 3 specs have no recorded time") {
		t.Errorf("notes: %v", l.Notes)
	}
	blank := build(t, spec.Input{Specs: []spec.File{{Path: "a"}, {Path: "b"}}, Count: 1, Default: 7 * time.Second})
	if blank.Specs[0].EstimateMS != 7000 {
		t.Errorf("a spec with no size takes the default, got %+v", blank.Specs[0])
	}
}

func TestSpecsThatTookNoTimeAreSpreadOut(t *testing.T) {
	times := map[string]time.Duration{}
	for _, f := range files(4) {
		times[f.Path] = 0
	}
	l := build(t, spec.Input{Specs: files(4), Count: 2, Times: times})
	if len(l.Shards[0].Specs) != 2 || len(l.Shards[1].Specs) != 2 {
		t.Errorf("four specs of no time are two shards of two, got %+v", l.Shards)
	}
}

func TestAnEstimateIsNeverCalledATime(t *testing.T) {
	l := build(t, spec.Input{Specs: []spec.File{{Path: "a.py", Size: 10}, {Path: "b.py", Size: 1 << 20}}, Count: 2})
	if notes := strings.Join(l.Notes, " "); strings.Contains(notes, "takes") {
		t.Errorf("no time is recorded, and the plan says one: %v", notes)
	}
}

func TestNamesWeighTheSameUntilTheyHaveATime(t *testing.T) {
	in := spec.Input{Unit: spec.UnitName, Specs: []spec.File{{Path: "a"}, {Path: "b"}, {Path: "c"}, {Path: "d"}}, Count: 2, Default: 7 * time.Second}
	first := build(t, in)
	if notes := strings.Join(first.Notes, " "); first.Balanced || !strings.Contains(notes, "every name weighs the same") || strings.Contains(notes, "size") || first.Shards[0].EstimateMS != 14000 {
		t.Errorf("a first plan of names knows no size and must say so: %+v", first)
	}
	in.Times = map[string]time.Duration{"a": time.Second}
	if notes := strings.Join(build(t, in).Notes, " "); !strings.Contains(notes, "3 of 4 names have no recorded time and are estimated at 7s each") {
		t.Errorf("notes: %v", notes)
	}
}

func TestBuildIsTheSameWhateverTheOrder(t *testing.T) {
	in := spec.Input{Specs: files(23), Count: 5}
	want := build(t, in)
	slices.Reverse(in.Specs)
	if got := build(t, in); !reflect.DeepEqual(got, want) {
		t.Errorf("another order gave another plan:\n%+v\n%+v", got, want)
	}
}

func TestSpecsThatFailedGoFirstAndNoSpecChangesShard(t *testing.T) {
	in := spec.Input{Specs: files(23), Count: 4, Times: map[string]time.Duration{}}
	for i, f := range in.Specs {
		in.Times[f.Path] = time.Duration(1+i*7%11) * time.Second
	}
	plain := build(t, in)
	in.Ended = map[string]string{"s05.py": timing.Flaky, "s07.py": timing.Failed, "s12.py": timing.Failed, "s18.py": timing.Failed, "s21.py": timing.Flaky, "gone.py": timing.Failed}
	first := build(t, in)
	moved := false
	for i, shard := range first.Shards {
		was := plain.Shards[i]
		if !slices.Equal(slices.Sorted(slices.Values(shard.Specs)), was.Specs) || shard.EstimateMS != was.EstimateMS {
			t.Errorf("shard %d holds %v, and %v without the order", i, shard.Specs, was.Specs)
		}
		var want []string
		for _, ended := range []string{timing.Failed, timing.Flaky, ""} {
			for _, p := range was.Specs {
				if in.Ended[p] == ended {
					want = append(want, p)
				}
			}
		}
		if !slices.Equal(shard.Specs, want) {
			t.Errorf("shard %d runs %v, want %v", i, shard.Specs, want)
		}
		moved = moved || !slices.Equal(want, was.Specs)
	}
	if !moved {
		t.Error("no shard changed its order, so this proves nothing")
	}
	if first.Method != plain.Method || !strings.Contains(strings.Join(first.Notes, " "), "5 of 23 specs failed or were flaky in their last recorded run") {
		t.Errorf("got %s, %v", first.Method, first.Notes)
	}
	for _, s := range first.Specs {
		if s.Last != in.Ended[s.Path] {
			t.Errorf("%s: last %q, want %q", s.Path, s.Last, in.Ended[s.Path])
		}
	}
}

func TestATargetChoosesTheShardCount(t *testing.T) {
	times := map[string]time.Duration{}
	for _, f := range files(6) {
		times[f.Path] = 10 * time.Second
	}
	if got := len(build(t, spec.Input{Specs: files(6), Times: times, Target: 25 * time.Second, Start: 5 * time.Second}).Shards); got != 3 {
		t.Errorf("60 s in shards of 25 s with 5 s to start is 3 shards, got %d", got)
	}
	if got := len(build(t, spec.Input{Specs: files(6), Times: times, Target: time.Second, Start: 5 * time.Second}).Shards); got != 6 {
		t.Errorf("a target under the start gives a shard per spec, got %d", got)
	}
}

func planOf(t *testing.T, count int) (spec.Plan, string) {
	t.Helper()
	listing := files(4)
	l := build(t, spec.Input{Specs: listing, Count: count})
	p := spec.Plan{Splitter: spec.Name, Task: "api", Run: "one", ListingDigest: spec.Digest(listing), Specs: l.Specs, Shards: l.Shards, Method: l.Method}
	data, err := p.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if p, err = spec.ParsePlan(data); err != nil {
		t.Fatal(err)
	}
	return p, spec.PlanID(data)
}

func TestAPlanFileThatDropsOrDoublesASpecIsRefused(t *testing.T) {
	for name, change := range map[string]func(*spec.Plan){
		"dropped":    func(p *spec.Plan) { p.Shards[0].Specs = p.Shards[0].Specs[1:] },
		"doubled":    func(p *spec.Plan) { p.Shards[0].Specs = append(p.Shards[0].Specs, p.Shards[1].Specs[0]) },
		"unlisted":   func(p *spec.Plan) { p.Shards[0].Specs = append(p.Shards[0].Specs, "other.py") },
		"renumbered": func(p *spec.Plan) { p.Shards[1].Index = 5 },
		"relisted":   func(p *spec.Plan) { p.Specs = p.Specs[1:] },
		"splitter":   func(p *spec.Plan) { p.Splitter = "gotest" },
		"no run":     func(p *spec.Plan) { p.Run = "" },
	} {
		p, _ := planOf(t, 2)
		change(&p)
		data, err := p.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := spec.ParsePlan(data); err == nil || !strings.Contains(err.Error(), "(fix: ") {
			t.Errorf("%s: want an error with a fix, got %v", name, err)
		}
	}
}

func inputs(t *testing.T, p spec.Plan, id string) []spec.ShardInput {
	t.Helper()
	out := make([]spec.ShardInput, len(p.Shards))
	for i, s := range p.Shards {
		r := spec.Results{Runner: spec.Name, Specs: []spec.SpecResult{}}
		for _, path := range s.Specs {
			r.Specs = append(r.Specs, spec.SpecResult{Path: path, Tests: []spec.TestResult{{Name: "works", Result: spec.Pass}}})
		}
		out[i] = spec.ShardInput{Name: fmt.Sprintf("shard-%d", i), Record: spec.Record{Schema: spec.RecordSchema, Plan: id, Run: p.Run, Task: p.Task, Splitter: p.Splitter,
			Shard: i, Of: len(p.Shards), ListingDigest: p.ListingDigest, Empty: len(s.Specs) == 0}}
		out[i] = with(t, out[i], r)
	}
	return out
}

func with(t *testing.T, in spec.ShardInput, r spec.Results) spec.ShardInput {
	t.Helper()
	data, err := r.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	in.Results, in.Record.ResultsSHA256 = data, spec.SHA256(data)
	return in
}

func resultsOf(t *testing.T, in spec.ShardInput) spec.Results {
	t.Helper()
	r, err := spec.ReadResults(in.Results)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCheckPassesOnlyAWholeRun(t *testing.T) {
	p, id := planOf(t, 6)
	v := p.Check(id, inputs(t, p, id))
	if !v.OK() || v.Passed != 4 || len(v.Specs) != 4 {
		t.Fatalf("four specs over six shards, two of them empty, is a whole run: %+v", v)
	}
	if md := v.Markdown(); !strings.Contains(md, "every planned spec ran exactly once") {
		t.Errorf("summary:\n%s", md)
	}
}

func TestCheckNeverCallsABrokenRunComplete(t *testing.T) {
	edit := func(shard int, change func(*spec.Results)) func(*testing.T, []spec.ShardInput) []spec.ShardInput {
		return func(t *testing.T, in []spec.ShardInput) []spec.ShardInput {
			t.Helper()
			r := resultsOf(t, in[shard])
			change(&r)
			in[shard] = with(t, in[shard], r)
			return in
		}
	}
	for want, change := range map[string]func(*testing.T, []spec.ShardInput) []spec.ShardInput{
		"shard 1 has no record":    func(_ *testing.T, in []spec.ShardInput) []spec.ShardInput { return in[:1] },
		"second record of shard 0": func(_ *testing.T, in []spec.ShardInput) []spec.ShardInput { return append(in, in[0]) },
		"missing":                  edit(0, func(r *spec.Results) { r.Specs = r.Specs[1:] }),
		"doubled":                  edit(0, func(r *spec.Results) { r.Specs = append(r.Specs, spec.SpecResult{Path: "s01.py"}) }),
		"which it was not given":   edit(0, func(r *spec.Results) { r.Specs[0].Path = "s01.py" }),
		"unexpected new.py":        edit(1, func(r *spec.Results) { r.Specs = append(r.Specs, spec.SpecResult{Path: "new.py"}) }),
		"cannot tell":              edit(1, func(r *spec.Results) { r.Problems = []string{"cannot tell which spec"} }),
		"twice":                    edit(1, func(r *spec.Results) { r.Specs = append(r.Specs, r.Specs[0]) }),
		"another plan":             func(_ *testing.T, in []spec.ShardInput) []spec.ShardInput { in[0].Record.Plan = "x"; return in },
		"ran another plan":         func(_ *testing.T, in []spec.ShardInput) []spec.ShardInput { in[0].Record.Run = "two"; return in },
		"saw other specs": func(_ *testing.T, in []spec.ShardInput) []spec.ShardInput {
			in[0].Record.ListingDigest = "x"
			return in
		},
		"disagree on whether":            func(_ *testing.T, in []spec.ShardInput) []spec.ShardInput { in[0].Record.Empty = true; return in },
		"not the ones its record names":  func(_ *testing.T, in []spec.ShardInput) []spec.ShardInput { in[0].Results = in[1].Results; return in },
		"wrote no results":               func(_ *testing.T, in []spec.ShardInput) []spec.ShardInput { in[0].Results = nil; return in },
		"holds no readable record: gone": func(_ *testing.T, in []spec.ShardInput) []spec.ShardInput { in[0].Err = errors.New("gone"); return in },
		"ran version 2": func(_ *testing.T, in []spec.ShardInput) []spec.ShardInput {
			in[0].Record.RunnerVersion, in[1].Record.RunnerVersion = "1", "2"
			return in
		},
	} {
		p, id := planOf(t, 2)
		v := p.Check(id, change(t, inputs(t, p, id)))
		if all := strings.Join(v.Incomplete, "\n"); v.OK() || !strings.Contains(all, want) || !strings.Contains(all, "(fix: ") && !strings.Contains(want, "cannot tell") {
			t.Errorf("want an incomplete run that says %q with a fix, got %+v", want, v.Incomplete)
		}
		if md := v.Markdown(); strings.Contains(md, "exactly once") && !strings.Contains(md, "INCOMPLETE") {
			t.Errorf("%s: the summary calls it whole:\n%s", want, md)
		}
	}
}

func TestCheckFailsAFailedShardAndAFailedTest(t *testing.T) {
	p, id := planOf(t, 2)
	in := inputs(t, p, id)
	in[0].Record.ExitCode = 3
	r := resultsOf(t, in[1])
	r.Specs[0].Tests[0] = spec.TestResult{Name: "a|b", Result: spec.Fail, Message: "boom <b>\nmore"}
	r.Specs[1].Tests[0].Attempts = []string{"failed", "passed"}
	in[1] = with(t, in[1], r)
	v := p.Check(id, in)
	if v.OK() || len(v.Incomplete) != 0 || !slices.Equal(v.Failures, []string{"shard 0 exited 3 and names no failed test (fix: read its log)", "shard 1 exited 0 with failed tests (fix: run the shard again with vtc)"}) || v.Failed != 1 || v.Flaky != 1 {
		t.Fatalf("got %+v", v)
	}
	md := v.Markdown()
	if !strings.Contains(md, `a\|b: boom &lt;b&gt;`) || !strings.Contains(md, "Flaky (failed, then passed on retry):") {
		t.Errorf("summary:\n%s", md)
	}
	told := resultsOf(t, in[0])
	told.Problems = []string{"ran c, which it was not given (fix: loosen nothing)"}
	in[0] = with(t, in[0], told)
	if v := p.Check(id, in); len(v.Incomplete) != 1 || v.Failures[0] != "shard 0 exited 3" {
		t.Errorf("a shard that tells its problem sends nobody to its log: %+v", v)
	}
}

func TestAShardThatStoppedIsIncompleteAndMissesNothing(t *testing.T) {
	p, id := planOf(t, 1)
	p.Options = map[string][]string{"max-failed": {"9"}}
	in := inputs(t, p, id)
	r := resultsOf(t, in[0])
	order := r.Paths()
	r.Specs[0].Tests = append(r.Specs[0].Tests, spec.TestResult{Name: "bad", Result: spec.Fail})
	stopped := func(ran int, idle ...string) spec.Verdict {
		one := r
		one.Specs, one.NotRun = r.Specs[:ran], spec.StoppedAfter(1, idle)
		in[0] = with(t, in[0], one)
		in[0].Record.ExitCode = 1
		return p.Check(id, in)
	}
	v := stopped(2, order[2:]...)
	want := []string{"shard 0 stopped after 1 failed spec, as max-failures says, and did not run 2 specs (" + order[2] + ", " + order[3] + ") (fix: make the failed specs pass, or run them all with vtc spec test --max-failures 0)"}
	if v.OK() || !slices.Equal(v.Incomplete, want) || len(v.Failures) != 0 || len(v.Within) != 1 {
		t.Errorf("want only %q, got %q, %q, %q", want, v.Incomplete, v.Failures, v.Within)
	}
	if md := v.Markdown(); !strings.Contains(md, "INCOMPLETE") || strings.Contains(md, "exactly once") || strings.Contains(md, "missing") {
		t.Errorf("summary:\n%s", md)
	}
	if v := stopped(1, order[2:]...); !strings.Contains(strings.Join(v.Incomplete, "\n"), "missing "+order[1]) {
		t.Errorf("a spec that neither ran nor waited is missing: %q", v.Incomplete)
	}
	if v := stopped(2, append([]string{"other.py"}, order[2:]...)...); !strings.Contains(strings.Join(v.Incomplete, "\n"), "shard 0 says it did not run other.py, which it was not given (fix: ") {
		t.Errorf("a spec of nobody cannot wait: %q", v.Incomplete)
	}
	if v := stopped(2, order[1:]...); !strings.Contains(strings.Join(v.Incomplete, "\n"), "names the spec \""+order[1]+"\" twice") {
		t.Errorf("a spec that ran cannot wait: %q", v.Incomplete)
	}
	if !(spec.Results{NotRun: spec.StoppedAfter(1, order)}).Failed() {
		t.Error("a shard that did not run a spec did not pass")
	}
}

func TestACancelledShardIsIncompleteAndSaysWhatToDo(t *testing.T) {
	p, id := planOf(t, 1)
	saved := int64(12000)
	for name, c := range map[string]struct {
		idle func(specs []string) *spec.NotRun
		want string
	}{
		"cancelled":   {spec.Cancelled, "shard 0 was cancelled, and did not run 2 specs (%s): 12s of recorded time not spent (fix: run its job again, with --earlier to run only what did not pass; if the job ran out of time, raise its limit or plan more shards)"},
		"out of time": {func(specs []string) *spec.NotRun { return spec.OutOfTime(90*time.Second, specs) }, "shard 0 ran out of its timeout of 1m30s, and did not run 2 specs (%s): 12s of recorded time not spent (fix: raise timeout of the step or plan more shards, and run its job again, with --earlier to run only what did not pass)"},
	} {
		in := inputs(t, p, id)
		r := resultsOf(t, in[0])
		order := r.Paths()
		r.Specs, r.NotRun = r.Specs[:2], c.idle(order[2:])
		r.NotRun.SavedMS = &saved
		in[0] = with(t, in[0], r)
		in[0].Record.ExitCode = 1
		v := p.Check(id, in)
		want := fmt.Sprintf(c.want, strings.Join(order[2:], ", "))
		if v.OK() || !slices.Equal(v.Incomplete, []string{want}) || len(v.Failures) != 0 {
			t.Errorf("%s: want only %q, got %q and %q", name, want, v.Incomplete, v.Failures)
		}
		if md := v.Markdown(); !strings.Contains(md, "INCOMPLETE") || !strings.Contains(md, "did not run 2 specs") || !strings.Contains(md, "12s of recorded time not spent") {
			t.Errorf("%s: summary:\n%s", name, md)
		}
		r.Specs[0].Tests = append(r.Specs[0].Tests, spec.TestResult{Name: "bad", Result: spec.Fail})
		in[0] = with(t, in[0], r)
		in[0].Record.ExitCode = 1
		if v := p.Check(id, in); !slices.Equal(v.Incomplete, []string{want}) || !slices.Equal(v.Failures, []string{"shard 0 exited 1"}) {
			t.Errorf("%s: a test that failed before the cancel still counts: %q and %q", name, v.Incomplete, v.Failures)
		}
	}
	if one := spec.Cancelled([]string{"a.py"}).String(); one != "was cancelled, and did not run 1 spec (a.py)" {
		t.Errorf("got %s", one)
	}
}

func TestTheTimeSavedIsTheRecordedOne(t *testing.T) {
	listing := files(4)
	l := build(t, spec.Input{Specs: listing, Count: 1, Times: map[string]time.Duration{"s01.py": 80 * time.Second, "s02.py": 5 * time.Second}})
	p := spec.Plan{Specs: l.Specs}
	idle := spec.StoppedAfter(2, []string{"s01.py", "s02.py", "s03.py"})
	if idle.SavedMS = p.Recorded(idle.Specs); idle.String() != "stopped after 2 failed specs, as max-failures says, and did not run 3 specs (s01.py, s02.py, s03.py): 1m25s of recorded time not spent" {
		t.Errorf("got %s", idle)
	}
	if got := p.Recorded([]string{"s00.py", "s03.py"}); got != nil {
		t.Errorf("a guess is no recorded time, got %d", *got)
	}
}

func TestLimitsAllowFailedAndFlakyTestsAndNothingElse(t *testing.T) {
	fail := func(r *spec.Results, spc, tests int) {
		for i := range tests {
			r.Specs[spc].Tests = append(r.Specs[spc].Tests, spec.TestResult{Name: fmt.Sprintf("bad %d", i), Result: spec.Fail})
		}
	}
	retry := func(r *spec.Results, spc int) { r.Specs[spc].Tests[0].Attempts = []string{"failed", "passed"} }
	for name, c := range map[string]struct {
		failed, flaky string
		exit          int
		change        func(*spec.Results)
		ok            bool
		over, within  string
		failures      []string
	}{
		"no limit":                     {exit: 1, change: func(r *spec.Results) { fail(r, 0, 1) }, failures: []string{"shard 1 exited 1"}},
		"flaky without a limit":        {change: func(r *spec.Results) { retry(r, 0); retry(r, 1) }, ok: true},
		"failed at the limit":          {failed: "2", exit: 1, change: func(r *spec.Results) { fail(r, 0, 1); fail(r, 1, 1) }, ok: true, within: "2 failed tests, within the limit of 2 that max-failed sets"},
		"failed over the limit":        {failed: "2", exit: 1, change: func(r *spec.Results) { fail(r, 0, 3) }, over: "3 failed tests, over the limit of 2 that max-failed sets (fix: ", failures: []string{"shard 1 exited 1"}},
		"no failed test is allowed":    {failed: "0", exit: 1, change: func(r *spec.Results) { fail(r, 0, 1) }, over: "1 failed test, over the limit of 0 that max-failed sets (fix: ", failures: []string{"shard 1 exited 1"}},
		"a limit with nothing to say":  {failed: "0", flaky: "0", change: func(*spec.Results) {}, ok: true},
		"flaky at the limit":           {flaky: "2", change: func(r *spec.Results) { retry(r, 0); retry(r, 1) }, ok: true, within: "2 flaky tests, within the limit of 2 that max-flaky sets"},
		"flaky over the limit":         {flaky: "1", change: func(r *spec.Results) { retry(r, 0); retry(r, 1) }, over: "2 flaky tests, over the limit of 1 that max-flaky sets (fix: "},
		"flaky over, failed within":    {failed: "1", flaky: "0", exit: 1, change: func(r *spec.Results) { fail(r, 0, 1); retry(r, 1) }, over: "1 flaky test, over the limit of 0", within: "1 failed test, within the limit of 1"},
		"a spec that broke":            {failed: "9", exit: 1, change: func(r *spec.Results) { r.Specs[0].Error = "does not compile" }, failures: []string{"shard 1 exited 1"}},
		"a spec that broke and a test": {failed: "9", exit: 1, change: func(r *spec.Results) { fail(r, 1, 1); r.Specs[0].Error = "does not compile" }, within: "1 failed test, within the limit of 9", failures: []string{"shard 1 exited 1"}},
		"an exit nobody explains":      {failed: "9", exit: 3, change: func(*spec.Results) {}, failures: []string{"shard 1 exited 3 and names no failed test (fix: read its log)"}},
		"an exit that hides a failure": {failed: "9", change: func(r *spec.Results) { fail(r, 0, 1) }, within: "1 failed test, within the limit of 9", failures: []string{"shard 1 exited 0 with failed tests (fix: run the shard again with vtc)"}},
	} {
		t.Run(name, func(t *testing.T) {
			p, id := planOf(t, 2)
			p.Options = map[string][]string{}
			for key, most := range map[string]string{"max-failed": c.failed, "max-flaky": c.flaky} {
				if most != "" {
					p.Options[key] = []string{most}
				}
			}
			in := inputs(t, p, id)
			r := resultsOf(t, in[1])
			c.change(&r)
			in[1] = with(t, in[1], r)
			in[1].Record.ExitCode = c.exit
			v := p.Check(id, in)
			if v.OK() != c.ok || len(v.Incomplete) != 0 || !slices.Equal(v.Failures, c.failures) || !strings.Contains(strings.Join(v.Over, "\n"), c.over) || (c.over == "") != (len(v.Over) == 0) ||
				!strings.Contains(strings.Join(v.Within, "\n"), c.within) || (c.within == "") != (len(v.Within) == 0) {
				t.Errorf("got ok %t, failures %q, over %q, within %q", v.OK(), v.Failures, v.Over, v.Within)
			}
			if md := v.Markdown(); strings.Contains(strings.SplitN(md, "\n", 2)[0], "passed") != c.ok {
				t.Errorf("summary:\n%s", md)
			}
		})
	}
	p, id := planOf(t, 2)
	p.Options = map[string][]string{"max-failed": {"9"}, "max-flaky": {"9"}}
	if v := p.Check(id, inputs(t, p, id)[:1]); v.OK() {
		t.Errorf("no limit allows a shard with no record: %+v", v)
	}
}

func TestResultsKeepOnlyWhatTheRunnerTold(t *testing.T) {
	data, err := spec.Results{Runner: spec.Name, Specs: []spec.SpecResult{{Path: "a", Tests: []spec.TestResult{{Name: "t", Result: spec.Pass}}}}}.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"schema": 1.0, "runner": "spec", "specs": []any{map[string]any{"path": "a", "tests": []any{map[string]any{"name": "t", "result": "pass"}}}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("a field nobody told must be absent, not zero: %s", data)
	}
	if err := spec.CheckRan([]string{"a"}, [][]string{nil}); !errors.Is(err, balance.ErrIncomplete) {
		t.Errorf("a spec that did not run is ErrIncomplete, got %v", err)
	}
}
