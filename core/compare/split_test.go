package compare_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/core/compare"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

func part(id string, status schema.Status) schema.StepRun {
	return schema.StepRun{ID: id, Run: []string{"go test " + id}, Status: status, SplitOf: "test", Splitter: "gotest", Results: "steps/" + id + ".json", Whole: []string{"go test ./..."}}
}

func tests(results ...string) []port.TestResult {
	var out []port.TestResult
	for _, r := range results {
		name, result, _ := strings.Cut(r, "=")
		out = append(out, port.TestResult{Name: name, Result: result})
	}
	return out
}

var all = tests("a.TestOne=pass", "a.TestTwo=pass", "b.TestThree=skip")

func unsplit(status schema.Status) schema.Report {
	return run("serial", passed("lint"), part("test", status))
}

func sharded(statuses ...schema.Status) schema.Report {
	r := run("parallel", passed("lint"))
	for i, s := range statuses {
		r.Steps = append(r.Steps, part("test#0"+string(rune('1'+i)), s))
	}
	return r
}

func row(t *testing.T, c port.Comparison) port.Row {
	t.Helper()
	for _, r := range c.Rows {
		if r.ID == "test" {
			return r
		}
	}
	t.Fatalf("no row for test in %+v", c.Rows)
	return port.Row{}
}

func TestSplitStepComparesWholeAgainstShards(t *testing.T) {
	cases := []struct {
		name   string
		a, b   schema.Report
		ta, tb []port.TestResult
		same   bool
		reason string
	}{
		{"same tests, both pass", unsplit(schema.StatusPassed), sharded(schema.StatusPassed, schema.StatusPassed), all, all, true, ""},
		{"both fail", unsplit(schema.StatusFailed), sharded(schema.StatusPassed, schema.StatusFailed), tests("a.TestOne=fail"), tests("a.TestOne=fail"), true, ""},
		{"unsplit fails, every shard passes", unsplit(schema.StatusFailed), sharded(schema.StatusPassed, schema.StatusPassed), all, all, false, "failed vs passed"},
		{"a shard fails, unsplit passes", unsplit(schema.StatusPassed), sharded(schema.StatusPassed, schema.StatusFailed), all, all, false, "passed vs failed (test#02 did not pass)"},
		{"a dropped test", unsplit(schema.StatusPassed), sharded(schema.StatusPassed, schema.StatusPassed), all, tests("a.TestOne=pass", "b.TestThree=skip"), false, "only in serial: a.TestTwo"},
		{"a doubled test", unsplit(schema.StatusPassed), sharded(schema.StatusPassed, schema.StatusPassed), all, tests("a.TestOne=pass", "a.TestTwo=pass", "a.TestTwo=pass", "b.TestThree=skip"), false, "ran a different number of times: a.TestTwo 1 vs 2"},
		{"count=2 on both sides", unsplit(schema.StatusPassed), sharded(schema.StatusPassed), tests("a.TestOne=pass", "a.TestOne=pass"), tests("a.TestOne=pass", "a.TestOne=pass"), true, ""},
		{"a test failing on one side", unsplit(schema.StatusFailed), sharded(schema.StatusPassed, schema.StatusFailed), tests("a.TestOne=fail", "a.TestTwo=pass"), tests("a.TestOne=pass", "a.TestTwo=fail"), false, "result differs: a.TestOne fail vs pass, a.TestTwo pass vs fail"},
		{"another verdict names the tests that differ", unsplit(schema.StatusFailed), sharded(schema.StatusPassed, schema.StatusPassed), tests("a.TestOne=fail"), tests("a.TestOne=pass"), false, "failed vs passed; result differs: a.TestOne fail vs pass"},
		{"a test only the shards ran", unsplit(schema.StatusPassed), sharded(schema.StatusPassed), all, append(tests("c.TestNew=pass"), all...), false, "only in parallel: c.TestNew"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cmp := compare.Runs(c.a, c.b, compare.Tests{A: map[string]compare.Group{"test": {Tests: c.ta}}, B: map[string]compare.Group{"test": {Tests: c.tb}}})
			r := row(t, cmp)
			if r.Same != c.same || (c.reason != "" && !strings.Contains(r.Reason, c.reason)) {
				t.Fatalf("row %+v, want same %v and reason %q", r, c.same, c.reason)
			}
			if len(cmp.Rows) != 2 || !cmp.Rows[0].Same {
				t.Fatalf("rows %+v: lint must compare as before and the shards as one row", cmp.Rows)
			}
		})
	}
}

func TestSplitStepWithoutResultsIsDiff(t *testing.T) {
	cmp := compare.Runs(unsplit(schema.StatusPassed), sharded(schema.StatusPassed, schema.StatusPassed), compare.Tests{
		A: map[string]compare.Group{"test": {Tests: all}},
		B: map[string]compare.Group{"test": {Tests: all, Missing: []string{"test#02"}}},
	})
	if r := row(t, cmp); r.Same || !strings.Contains(r.Reason, "no test results for test#02 in parallel") {
		t.Fatalf("row %+v", r)
	}
}

func TestASplitStepRefusedWhenReadyIsSameOnBothSides(t *testing.T) {
	refused := func(id string) schema.StepRun {
		p := part(id, schema.StatusFailed)
		p.ExitCode, p.Results, p.Reason = schema.NoExit, "", "plan: refused"
		return p
	}
	a := run("serial", passed("lint"), refused("test"))
	b := run("parallel", passed("lint"), refused("test"))
	missing := compare.Tests{A: map[string]compare.Group{"test": {Missing: []string{"test"}}}, B: map[string]compare.Group{"test": {Missing: []string{"test"}}}}
	if r := row(t, compare.Runs(a, b, missing)); !r.Same {
		t.Fatalf("row %+v: a part that never started has no results to miss", r)
	}
}

func TestSplitStepSkippedOnBothSidesIsSame(t *testing.T) {
	cmp := compare.Runs(unsplit(schema.StatusSkipped), sharded(schema.StatusSkipped, schema.StatusSkipped), compare.Tests{})
	if r := row(t, cmp); !r.Same {
		t.Fatalf("row %+v", r)
	}
}

func TestSameSplitRowSaysWhatAgreed(t *testing.T) {
	cmp := compare.Runs(unsplit(schema.StatusPassed), sharded(schema.StatusPassed, schema.StatusPassed, schema.StatusPassed), compare.Tests{A: map[string]compare.Group{"test": {Tests: all}}, B: map[string]compare.Group{"test": {Tests: all}}})
	if r := row(t, cmp); r.Detail != "passed, 1 part vs 3 parts, 3 tests agree" {
		t.Fatalf("detail %q", r.Detail)
	}
}

func pkgs(results ...string) []port.TestResult {
	out := tests(results...)
	for i := range out {
		out[i].Package = out[i].Name
	}
	return out
}

func TestPackageResultsMustAgreeOnBothSides(t *testing.T) {
	cases := []struct {
		name   string
		pa, pb []port.TestResult
		same   bool
		reason string
	}{
		{"TestMain fails only in the serial run", pkgs("a=fail", "b=pass"), pkgs("a=pass", "a=pass", "b=pass"), false, "package result differs: a fail vs pass"},
		{"a bucket fails in a split package", pkgs("a=fail"), pkgs("a=pass", "a=fail", "a=pass"), true, ""},
		{"a build failure in one shard", pkgs("a=pass"), pkgs("a=build-failed", "a=pass"), false, "a pass vs build-failed"},
		{"a package only one side reported", pkgs("a=pass", "c=no-tests"), pkgs("a=pass"), false, "packages only in serial: c"},
		{"split buckets aggregate to one result", pkgs("a=pass", "c=no-tests"), pkgs("a=pass", "a=pass", "a=pass", "c=no-tests"), true, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status := schema.StatusPassed
			if !c.same || strings.Contains(c.name, "fails") {
				status = schema.StatusFailed
			}
			cmp := compare.Runs(unsplit(status), sharded(schema.StatusPassed, status), compare.Tests{
				A: map[string]compare.Group{"test": {Tests: all, Packages: c.pa}},
				B: map[string]compare.Group{"test": {Tests: all, Packages: c.pb}},
			})
			r := row(t, cmp)
			if r.Same != c.same || !strings.Contains(r.Reason, c.reason) {
				t.Fatalf("row %+v, want same %v and reason %q", r, c.same, c.reason)
			}
		})
	}
}

func TestStoppedCancelledAndTimedOutStepsAreNotComparable(t *testing.T) {
	stopped := part("test#02", schema.StatusSkipped)
	stopped.Stopped = true
	for name, b := range map[string]schema.Report{
		"cancelled shard": sharded(schema.StatusPassed, schema.StatusCancelled),
		"timed-out shard": sharded(schema.StatusTimedOut, schema.StatusTimedOut),
		"stopped shard":   run("parallel", passed("lint"), part("test#01", schema.StatusPassed), stopped),
	} {
		t.Run(name, func(t *testing.T) {
			r := row(t, compare.Runs(unsplit(schema.StatusPassed), b, compare.Tests{}))
			if r.Same || !strings.Contains(r.Reason, "not comparable") {
				t.Fatalf("row %+v", r)
			}
		})
	}
	a := unsplit(schema.StatusTimedOut)
	if r := row(t, compare.Runs(a, a, compare.Tests{})); r.Same {
		t.Fatalf("two timed-out runs proved parity: %+v", r)
	}
}

func TestPartlySkippedShardsDifferFromAPassingUnsplitStep(t *testing.T) {
	cmp := compare.Runs(unsplit(schema.StatusPassed), sharded(schema.StatusPassed, schema.StatusSkipped), compare.Tests{
		A: map[string]compare.Group{"test": {Tests: all}},
		B: map[string]compare.Group{"test": {Tests: all}},
	})
	if r := row(t, cmp); r.Same || !strings.Contains(r.Reason, "some shards skipped") {
		t.Fatalf("row %+v", r)
	}
}

func TestAShardThatNeverRanIsNotMissingItsResults(t *testing.T) {
	cmp := compare.Runs(unsplit(schema.StatusSkipped), sharded(schema.StatusSkipped, schema.StatusSkipped), compare.Tests{
		A: map[string]compare.Group{"test": {Missing: []string{"test"}}},
		B: map[string]compare.Group{"test": {Missing: []string{"test#01", "test#02"}}},
	})
	if r := row(t, cmp); !r.Same {
		t.Fatalf("row %+v: skipped parts write no results and that is not a difference", r)
	}
	both := func() schema.Report {
		r := sharded(schema.StatusFailed, schema.StatusSkipped)
		r.Name = "other"
		return r
	}
	cmp = compare.Runs(sharded(schema.StatusFailed, schema.StatusSkipped), both(), compare.Tests{
		A: map[string]compare.Group{"test": {Tests: all, Missing: []string{"test#02"}}},
		B: map[string]compare.Group{"test": {Tests: all, Missing: []string{"test#02"}}},
	})
	if r := row(t, cmp); !r.Same || strings.Contains(r.Reason, "no test results") {
		t.Fatalf("row %+v: a part skipped on both sides is not missing its results", r)
	}
}

func TestRunsOfAnotherGateHeadOrTreeDiffer(t *testing.T) {
	base := func() schema.Report {
		r := unsplit(schema.StatusPassed)
		r.Git = &schema.Git{Head: "abc", Tree: "t1"}
		return r
	}
	for name, edit := range map[string]func(*schema.Report){
		"gate":       func(r *schema.Report) { r.Gate = "ci" },
		"head":       func(r *schema.Report) { r.Git.Head = "def" },
		"tree":       func(r *schema.Report) { r.Git.Tree = "t2" },
		"no git":     func(r *schema.Report) { r.Git = nil },
		"no tree":    func(r *schema.Report) { r.Git.Tree = "" },
		"dirty":      func(r *schema.Report) { r.Git.Dirty = true },
		"incomplete": func(r *schema.Report) { r.Status = "" },
		"cancelled":  func(r *schema.Report) { r.Status = schema.StatusCancelled },
	} {
		t.Run(name, func(t *testing.T) {
			b := base()
			edit(&b)
			if c := compare.Runs(base(), b, compare.Tests{}); compare.Same(c) || c.Rows[0].ID != "run" {
				t.Fatalf("rows %+v", c.Rows)
			}
		})
	}
	b := base()
	b.Git.Tree = "t2"
	c := compare.RunsWith(base(), b, compare.Tests{}, compare.Options{AllowDifferentTree: true})
	if !compare.Same(c) || len(c.Notes) != 1 || !strings.Contains(c.Notes[0], "head abc tree t1 dirty false vs head abc tree t2 dirty false") {
		t.Fatalf("allowed: rows %+v notes %v", c.Rows, c.Notes)
	}
}

func TestRunsOutsideGitAreNeverProvedTheSame(t *testing.T) {
	a, b := unsplit(schema.StatusPassed), unsplit(schema.StatusPassed)
	a.Git, b.Git = nil, nil
	if c := compare.Runs(a, b, compare.Tests{}); compare.Same(c) || c.Rows[0].ID != "run" {
		t.Fatalf("rows %+v", c.Rows)
	}
	for _, empty := range []*schema.Git{nil, {}} {
		a.Git, b.Git = empty, empty
		if empty != nil {
			a.Git, b.Git = &schema.Git{}, &schema.Git{}
		}
		if c := compare.Runs(a, b, compare.Tests{}); compare.Same(c) {
			t.Fatalf("git %+v: rows %+v", empty, c.Rows)
		}
	}
	a.Git, b.Git = nil, nil
	c := compare.RunsWith(a, b, compare.Tests{}, compare.Options{AllowDifferentTree: true})
	if !compare.Same(c) || len(c.Notes) != 1 {
		t.Fatalf("allowed: rows %+v notes %v", c.Rows, c.Notes)
	}
}

func TestATimedOutStepIsNotComparableAndSaysTimeIsOutsideTheClaim(t *testing.T) {
	cmp := compare.Runs(unsplit(schema.StatusTimedOut), sharded(schema.StatusPassed, schema.StatusPassed), compare.Tests{})
	if r := row(t, cmp); r.Same || !strings.Contains(r.Reason, "not comparable") || !slices.Contains(cmp.Notes, compare.TimeNote) {
		t.Fatalf("row %+v notes %v", r, cmp.Notes)
	}
}

func TestTheTimeNoteSaysBothDirections(t *testing.T) {
	for _, want := range []string{"pass where the serial one timed out", "time out where the serial one passed"} {
		if !strings.Contains(compare.TimeNote, want) {
			t.Fatalf("note %q lacks %q", compare.TimeNote, want)
		}
	}
}

func TestATreeChangedDuringARunIsADiffEvenWithAllowDifferentTree(t *testing.T) {
	a, b := unsplit(schema.StatusPassed), unsplit(schema.StatusPassed)
	a.Name, b.Name = "ref", "par"
	a.Git, b.Git = &schema.Git{Head: "h", Tree: "t"}, &schema.Git{Head: "h", Tree: "t", EndTree: "u"}
	c := compare.RunsWith(a, b, compare.Tests{}, compare.Options{AllowDifferentTree: true})
	if compare.Same(c) || c.Rows[0].ID != "run" || !strings.Contains(c.Rows[0].Reason, "the tree changed during run par") {
		t.Fatalf("rows %+v: a tree that changed inside one run proves nothing", c.Rows)
	}
	b.Git.EndTree = "t"
	if c := compare.Runs(a, b, compare.Tests{}); !compare.Same(c) {
		t.Fatalf("rows %+v: an end tree equal to the start tree is SAME", c.Rows)
	}
}

func TestAnUnhashableEndTreeIsADiffEvenWithAllowDifferentTree(t *testing.T) {
	a, b := unsplit(schema.StatusPassed), unsplit(schema.StatusPassed)
	a.Name, b.Name = "ref", "par"
	a.Git, b.Git = &schema.Git{Head: "h", Tree: "t"}, &schema.Git{Head: "h", Tree: "t", EndTree: schema.Unhashable + "a symlink leaves the repository"}
	c := compare.RunsWith(a, b, compare.Tests{}, compare.Options{AllowDifferentTree: true})
	if compare.Same(c) || c.Rows[0].ID != "run" || !strings.Contains(c.Rows[0].Reason, "the tree of run par could not be hashed when its steps ended") {
		t.Fatalf("rows %+v: an end tree that could not be hashed proves nothing", c.Rows)
	}
}

func TestASameRowNamesThePackagesReplayedFromTheCache(t *testing.T) {
	pkgs := func(cached ...bool) []port.TestResult {
		return []port.TestResult{{Name: "a", Result: "pass", Package: "a", Cached: cached[0]}, {Name: "b", Result: "pass", Package: "b", Cached: cached[1]}}
	}
	a, b := unsplit(schema.StatusPassed), sharded(schema.StatusPassed, schema.StatusPassed)
	ran := compare.Runs(a, b, compare.Tests{A: map[string]compare.Group{"test": {Tests: all, Packages: pkgs(false, false)}}, B: map[string]compare.Group{"test": {Tests: all, Packages: pkgs(false, true)}}})
	if r := row(t, ran); !r.Same || !strings.Contains(r.Detail, "1 package replayed from go's test cache in parallel (b)") || !strings.Contains(r.Detail, "not a run, so prove with -count=1") {
		t.Fatalf("row %+v: a replayed package agrees, and the row says the proof for it is a replay", r)
	}
	plain := compare.Runs(a, b, compare.Tests{A: map[string]compare.Group{"test": {Tests: all, Packages: pkgs(false, false)}}, B: map[string]compare.Group{"test": {Tests: all, Packages: pkgs(false, false)}}})
	if r := row(t, plain); !r.Same || strings.Contains(r.Detail, "replayed") {
		t.Fatalf("row %+v: nothing replayed, nothing said", r)
	}
}
