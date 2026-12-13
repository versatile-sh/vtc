package jest_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/jest"
	"github.com/versatile-sh/vtc/internal/timing"
)

type fakeRunner struct {
	out  []byte
	err  error
	args []string
}

func (f *fakeRunner) Run(_ context.Context, _, name string, args ...string) ([]byte, error) {
	f.args = append([]string{name}, args...)
	return f.out, f.err
}

func writeFiles(t *testing.T, sizes map[string]int) (string, []string) {
	t.Helper()
	dir := t.TempDir()
	var paths []string
	for name, size := range sizes {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	return dir, paths
}

func TestListReturnsSortedRelativeFilesWithSizes(t *testing.T) {
	dir, paths := writeFiles(t, map[string]int{"b/two.test.js": 20, "a.test.js": 10})
	raw, _ := json.Marshal(paths)
	run := &fakeRunner{out: append([]byte("noise\n"), raw...)}
	tests, err := jest.New(run)
	if err != nil {
		t.Fatal(err)
	}
	got, err := tests.List(t.Context(), dir, []string{"--config=jest.config.js"})
	if err != nil {
		t.Fatal(err)
	}
	want := []jest.File{{Path: "a.test.js", Size: 10}, {Path: "b/two.test.js", Size: 20}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("files %v want %v", got, want)
	}
	if strings.Join(run.args, " ") != "npx jest --listTests --json --config=jest.config.js" {
		t.Fatalf("argv %v", run.args)
	}
}

func TestListRefusesFlagsShinsokuOwnsAndPositionals(t *testing.T) {
	tests, _ := jest.New(&fakeRunner{})
	for _, arg := range []string{"--shard=1/2", "-t", "--runTestsByPath", "--json", "src/a", "--outputFile=x"} {
		if _, err := tests.List(t.Context(), t.TempDir(), []string{arg}); !errors.Is(err, jest.ErrInvalidInput) {
			t.Fatalf("%q: %v", arg, err)
		}
	}
}

func files(sizes map[string]int64) []jest.File {
	var out []jest.File
	for p, s := range sizes {
		out = append(out, jest.File{Path: p, Size: s})
	}
	return out
}

func recorded(t *testing.T, ms map[string]int64) timing.File {
	t.Helper()
	var f timing.File
	var units []timing.Result
	for unit, d := range ms {
		units = append(units, timing.Result{Unit: unit, Milliseconds: d, Pass: true})
	}
	if err := f.Record(timing.Run{At: time.Unix(1, 0), Units: units}); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestBuildMakesExactlyKDeterministicShardsCoveringEveryFileOnce(t *testing.T) {
	in := map[string]int64{}
	ms := map[string]int64{}
	for i := range 12 {
		name := fmt.Sprintf("t%02d.test.js", i)
		in[name] = int64(100 + i)
		ms[name] = int64(50 * (i + 1))
	}
	for _, k := range []int{1, 2, 4, 7, 20} {
		opts := jest.Options{Files: files(in), Times: recorded(t, ms), Count: k}
		a, err := jest.Build(opts)
		if err != nil {
			t.Fatal(err)
		}
		opts.Files = slices.Clone(opts.Files)
		slices.Reverse(opts.Files)
		b, err := jest.Build(opts)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("k=%d: plan depends on listing order", k)
		}
		if len(a.Shards) != k {
			t.Fatalf("k=%d: %d shards", k, len(a.Shards))
		}
		seen := map[string]int{}
		for _, s := range a.Shards {
			for _, u := range s.Units {
				seen[u.File]++
			}
		}
		if len(seen) != 12 {
			t.Fatalf("k=%d: %d files planned", k, len(seen))
		}
		for f, n := range seen {
			if n != 1 {
				t.Fatalf("k=%d: %s planned %d times", k, f, n)
			}
		}
		if a.Predicted < a.Ideal {
			t.Fatalf("k=%d: predicted %v below ideal %v", k, a.Predicted, a.Ideal)
		}
	}
}

func TestBuildCostsAFileWithNoTimingFromItsSize(t *testing.T) {
	opts := jest.Options{
		Files:    files(map[string]int64{"known.test.js": 1000, "big.test.js": 4000, "small.test.js": 100}),
		Times:    recorded(t, map[string]int64{"known.test.js": 100}),
		Count:    2,
		Overhead: time.Millisecond,
	}
	plan, err := jest.Build(opts)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plan.Unknown, []string{"big.test.js", "small.test.js"}) {
		t.Fatalf("unknown %v", plan.Unknown)
	}
	cost := map[string]time.Duration{}
	for _, s := range plan.Shards {
		for _, u := range s.Units {
			cost[u.File] = u.Cost
		}
	}
	if cost["known.test.js"] != 101*time.Millisecond || cost["big.test.js"] != 401*time.Millisecond || cost["small.test.js"] != 11*time.Millisecond {
		t.Fatalf("costs %v", cost)
	}
	if len(plan.Shards[0].Units) != 1 || plan.Shards[0].Units[0].File != "big.test.js" {
		t.Fatalf("the big file should sit alone: %+v", plan.Shards)
	}
}

func TestBuildWithNothingRecordedFallsBackToSizeAtTheDefaultRate(t *testing.T) {
	plan, err := jest.Build(jest.Options{Files: files(map[string]int64{"a.test.js": 1000, "b.test.js": 1000}), Count: 2})
	if err != nil {
		t.Fatal(err)
	}
	want := jest.DefaultOverhead + 1000*jest.DefaultRate
	if plan.Shards[0].Cost != want || plan.Shards[1].Cost != want {
		t.Fatalf("costs %v %v want %v", plan.Shards[0].Cost, plan.Shards[1].Cost, want)
	}
}

func TestBuildRejectsBadOptions(t *testing.T) {
	good := files(map[string]int64{"a.test.js": 1})
	for name, opts := range map[string]jest.Options{
		"no count":   {Files: good},
		"bad level":  {Files: good, Count: 2, Level: "line"},
		"dup file":   {Files: append(slices.Clone(good), good...), Count: 2},
		"empty path": {Files: []jest.File{{}}, Count: 2},
		"bad flag":   {Files: good, Count: 2, Args: []string{"--shard=1/2"}},
	} {
		if _, err := jest.Build(opts); !errors.Is(err, jest.ErrInvalidInput) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func dominating(t *testing.T) jest.Plan {
	t.Helper()
	ms := map[string]int64{"big.test.js": 1000, "a.test.js": 100, "b.test.js": 100}
	for i := range 10 {
		ms[jest.TestID("big.test.js", fmt.Sprintf("big case %d (x)", i))] = 95
	}
	plan, err := jest.Build(jest.Options{
		Files: files(map[string]int64{"big.test.js": 10, "a.test.js": 10, "b.test.js": 10}),
		Times: recorded(t, ms), Count: 3, Level: jest.LevelTest, Overhead: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestBuildCutsOnlyTheFileThatOutweighsAFairShard(t *testing.T) {
	plan := dominating(t)
	names, cut := plan.Cut["big.test.js"]
	if !cut || len(names) != 10 || len(plan.Cut) != 1 {
		t.Fatalf("cut %v", plan.Cut)
	}
	pieces := 0
	for _, s := range plan.Shards {
		for _, u := range s.Units {
			if u.File == "big.test.js" {
				pieces++
				if u.Pattern == "" || len(u.Tests) == 0 {
					t.Fatalf("piece %+v", u)
				}
			}
		}
	}
	if pieces < 2 {
		t.Fatalf("pieces %d", pieces)
	}
	flat, err := jest.Build(jest.Options{
		Files: files(map[string]int64{"big.test.js": 10, "a.test.js": 10, "b.test.js": 10}),
		Times: recorded(t, map[string]int64{"big.test.js": 1000, "a.test.js": 100, "b.test.js": 100}), Count: 3, Overhead: time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Predicted >= flat.Predicted {
		t.Fatalf("cutting predicted %v, whole files %v", plan.Predicted, flat.Predicted)
	}
}

func floored(t *testing.T, start time.Duration) jest.Plan {
	t.Helper()
	ms := map[string]int64{"big.test.js": 2000, "a.test.js": 100, "b.test.js": 100, "c.test.js": 100}
	ms[jest.TestID("big.test.js", "the one slow test")] = 1700
	for i := range 6 {
		ms[jest.TestID("big.test.js", fmt.Sprintf("quick %d", i))] = 50
	}
	plan, err := jest.Build(jest.Options{
		Files: files(map[string]int64{"big.test.js": 10, "a.test.js": 10, "b.test.js": 10, "c.test.js": 10}),
		Times: recorded(t, ms), Count: 4, Level: jest.LevelTest, Overhead: time.Millisecond, Start: start,
	})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestBuildNeverCutsAFileIntoMoreGroupsThanItsSlowestTestAllows(t *testing.T) {
	plan := floored(t, 0)
	groups := 0
	for _, s := range plan.Shards {
		for _, u := range s.Units {
			if u.File == "big.test.js" {
				groups++
			}
		}
	}
	if groups != 2 {
		t.Fatalf("big.test.js, whose slowest test is 1.7 of its 2 s, runs as %d groups, want 2", groups)
	}
	if plan.Predicted < 1700*time.Millisecond {
		t.Fatalf("predicted %v is under the slowest single test", plan.Predicted)
	}
}

func TestBuildKeepsAFileWholeWhenCuttingSavesLessThanAJestStart(t *testing.T) {
	plan := floored(t, time.Second)
	if len(plan.Cut) != 0 {
		t.Fatalf("cut %v: a 300 ms saving does not pay a 1 s Jest start", plan.Cut)
	}
	if len(plan.Notes) != 1 || !strings.Contains(plan.Notes[0], "big.test.js runs whole: cutting it saves") {
		t.Fatalf("notes %q", plan.Notes)
	}
	if cut := floored(t, 200*time.Millisecond); len(cut.Cut) != 1 {
		t.Fatalf("cut %v: a 300 ms saving pays a 200 ms start", cut.Cut)
	}
}

func TestBuildDoesNotCutWhenTestNamesCollideIgnoringCase(t *testing.T) {
	ms := map[string]int64{"big.test.js": 1000, "a.test.js": 10}
	ms[jest.TestID("big.test.js", "Works")] = 400
	ms[jest.TestID("big.test.js", "works")] = 400
	plan, err := jest.Build(jest.Options{
		Files: files(map[string]int64{"big.test.js": 10, "a.test.js": 10}),
		Times: recorded(t, ms), Count: 2, Level: jest.LevelTest,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Cut) != 0 {
		t.Fatalf("cut %v", plan.Cut)
	}
}

func TestInvocationsSeparateWholeFilesFromEachCutGroupAndEscapeNames(t *testing.T) {
	plan := dominating(t)
	var withCut jest.Shard
	for _, s := range plan.Shards {
		for _, u := range s.Units {
			if u.File == "big.test.js" {
				withCut = s
			}
		}
	}
	invs := withCut.Invocations()
	for _, inv := range invs {
		argv, err := inv.Command("out.json", []string{"--ci"})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.Index(argv, "--runTestsByPath")
		if i < 0 || !slices.Equal(argv[i+1:], inv.Files) {
			t.Fatalf("files are not last: %v", argv)
		}
		if argv[0] != "npx" || !slices.Contains(argv, "--outputFile=out.json") || !slices.Contains(argv, "--ci") {
			t.Fatalf("argv %v", argv)
		}
		if inv.Pattern != "" && !slices.Contains(argv, "--testNamePattern="+inv.Pattern) {
			t.Fatalf("pattern missing: %v", argv)
		}
	}
	var explicit string
	for _, u := range withCut.Units {
		if u.File == "big.test.js" && !strings.HasPrefix(u.Pattern, "^(?!") {
			explicit = u.Pattern
		}
	}
	if explicit != "" && !strings.Contains(explicit, `\(x\)`) {
		t.Fatalf("pattern is not escaped: %s", explicit)
	}
	if _, err := plan.Command(1, 99, "x"); !errors.Is(err, jest.ErrInvalidInput) {
		t.Fatalf("out of range: %v", err)
	}
}

func report(path, status string, tests ...jest.TestResult) jest.FileResult {
	return jest.FileResult{Path: path, Status: status, Start: 0, End: 10, Tests: tests}
}

func ran(name string) jest.TestResult { return jest.TestResult{Name: name, Status: jest.StatusPassed} }
func skip(name string) jest.TestResult {
	return jest.TestResult{Name: name, Status: jest.StatusPending}
}

func TestCheckPassesWhenEveryFileAndTestRanOnce(t *testing.T) {
	plan := dominating(t)
	var reports []jest.Results
	for _, s := range plan.Shards {
		var rep jest.Results
		for _, u := range s.Units {
			var tests []jest.TestResult
			for _, name := range plan.Cut[u.File] {
				if slices.Contains(u.Tests, name) || u.Pattern == "" {
					tests = append(tests, ran(name))
				} else {
					tests = append(tests, skip(name))
				}
			}
			rep.Files = append(rep.Files, report(u.File, jest.StatusPassed, tests...))
		}
		reports = append(reports, rep)
	}
	if err := plan.Check(reports, plan.Files); err != nil {
		t.Fatal(err)
	}
}

func TestCheckAcceptsATestThatEveryGroupReportsAsSkipped(t *testing.T) {
	plan := dominating(t)
	names := plan.Cut["big.test.js"]
	var reports []jest.Results
	for _, s := range plan.Shards {
		var rep jest.Results
		for _, u := range s.Units {
			var tests []jest.TestResult
			for _, name := range names {
				if slices.Contains(u.Tests, name) && name != names[0] {
					tests = append(tests, ran(name))
				} else {
					tests = append(tests, skip(name))
				}
			}
			if u.Pattern == "" {
				tests = nil
			}
			rep.Files = append(rep.Files, report(u.File, jest.StatusPassed, tests...))
		}
		reports = append(reports, rep)
	}
	if err := plan.Check(reports, nil); err != nil {
		t.Fatal(err)
	}
}

func TestCheckNamesMissingDoubledAndUnexpectedUnits(t *testing.T) {
	plan, err := jest.Build(jest.Options{Files: files(map[string]int64{"a.test.js": 1, "b.test.js": 1, "c.test.js": 1}), Count: 2})
	if err != nil {
		t.Fatal(err)
	}
	reports := []jest.Results{
		{Files: []jest.FileResult{report("a.test.js", jest.StatusPassed), report("b.test.js", jest.StatusFailed)}},
		{Files: []jest.FileResult{report("a.test.js", jest.StatusPassed), report("x.test.js", jest.StatusPassed)}},
	}
	err = plan.Check(reports, []string{"a.test.js", "b.test.js", "c.test.js", "new.test.js"})
	if !errors.Is(err, jest.ErrIncomplete) {
		t.Fatalf("err %v", err)
	}
	for _, want := range []string{"missing c.test.js", "doubled a.test.js", "unexpected new.test.js, x.test.js"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("%q not in %v", want, err)
		}
	}
}

func cutReports(plan jest.Plan, gone string, renamed map[string]string, dup string) []jest.Results {
	names := plan.Cut["big.test.js"]
	others := map[string]bool{}
	for _, s := range plan.Shards {
		for _, u := range s.Units {
			if u.File == "big.test.js" && !strings.HasPrefix(u.Pattern, "^(?!") {
				for _, n := range u.Tests {
					others[n] = true
				}
			}
		}
	}
	var reports []jest.Results
	for _, s := range plan.Shards {
		var rep jest.Results
		for _, u := range s.Units {
			var tests []jest.TestResult
			if u.Pattern != "" {
				rest := strings.HasPrefix(u.Pattern, "^(?!")
				for _, name := range names {
					if name == gone {
						continue
					}
					if to, ok := renamed[name]; ok {
						name = to
					}
					mine := slices.Contains(u.Tests, name) && !rest
					if rest {
						mine = !others[name] || name == dup
					}
					if mine || name == dup {
						tests = append(tests, ran(name))
					} else {
						tests = append(tests, skip(name))
					}
				}
			}
			rep.Files = append(rep.Files, report(u.File, jest.StatusPassed, tests...))
		}
		reports = append(reports, rep)
	}
	return reports
}

func TestCheckPassesWhenACutFileLostARenamedOrDeletedTestAndGainedANewOne(t *testing.T) {
	plan := dominating(t)
	names := plan.Cut["big.test.js"]
	reports := cutReports(plan, names[0], map[string]string{names[1]: "a renamed test"}, "")
	if err := plan.Check(reports, nil); err != nil {
		t.Fatal(err)
	}
}

func TestCheckFlagsATestThatTwoGroupsRanAndAGroupThatNeverReported(t *testing.T) {
	plan := dominating(t)
	names := plan.Cut["big.test.js"]
	err := plan.Check(cutReports(plan, "", nil, names[0]), nil)
	if err == nil || !strings.Contains(err.Error(), "doubled "+jest.TestID("big.test.js", names[0])) {
		t.Fatalf("doubled: %v", err)
	}
	reports := cutReports(plan, "", nil, "")
	for i := range reports {
		reports[i].Files = slices.DeleteFunc(reports[i].Files, func(f jest.FileResult) bool { return f.Path == "big.test.js" })
	}
	if err := plan.Check(reports, nil); err == nil || !strings.Contains(err.Error(), "missing big.test.js") {
		t.Fatalf("missing: %v", err)
	}
}

func TestMergeJUnitKeepsPropertiesAndSystemOutputOfEverySuiteInOrder(t *testing.T) {
	a := []byte(`<testsuites><testsuite name="x.test.js" time="1"><properties><property name="k" value="v"/></properties><testcase name="x" time="1"/><system-out>out a</system-out></testsuite></testsuites>`)
	b := []byte(`<testsuites><testsuite name="x.test.js" time="1"><properties><property name="k" value="v"/></properties><testcase name="y" time="1"/><system-out>out b</system-out><system-err>err b</system-err></testsuite></testsuites>`)
	ab, err := jest.MergeJUnit(a, b)
	if err != nil {
		t.Fatal(err)
	}
	ba, _ := jest.MergeJUnit(b, a)
	if string(ab) != string(ba) {
		t.Fatalf("order changes the bytes:\n%s\n%s", ab, ba)
	}
	got := string(ab)
	if strings.Count(got, "<properties>") != 1 || strings.Count(got, "<system-out>") != 1 || strings.Count(got, "<system-err>") != 1 ||
		!strings.Contains(got, "out a\nout b</system-out>") || !strings.Contains(got, "<system-err>err b</system-err>") {
		t.Fatalf("extras lost:\n%s", got)
	}
	again, err := jest.MergeJUnit(ab)
	if err != nil || string(again) != got {
		t.Fatalf("a merged document changes when merged again: %v\n%s", err, again)
	}
}

func TestParseResultsReadsFilesTestsAndDurations(t *testing.T) {
	dir := t.TempDir()
	raw := fmt.Sprintf(`{"startTime":5,"testResults":[{"name":%q,"status":"failed","message":"boom","startTime":1000,"endTime":1250,
	"assertionResults":[{"fullName":"a works","status":"passed","duration":12.4},{"fullName":"a skipped","status":"pending","duration":null}]},
	{"name":"/elsewhere/b.test.js","status":"passed","startTime":1,"endTime":3,"perfStats":{"start":10,"end":50},"assertionResults":[]}]}`,
		filepath.Join(dir, "src", "a.test.js"))
	res, err := jest.ParseResults(dir, []byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	a, b := res.Files[0], res.Files[1]
	if a.Path != "src/a.test.js" || a.Duration() != 250*time.Millisecond || a.Tests[0].Duration != 12400*time.Microsecond || a.Tests[1].Timed {
		t.Fatalf("a %+v", a)
	}
	if b.Path != "/elsewhere/b.test.js" || b.Duration() != 40*time.Millisecond {
		t.Fatalf("b %+v", b)
	}
	for _, bad := range []string{"", "[]", `{"startTime":1}`, `{"testResults":[{"name":"x","startTime":5,"endTime":1}]}`} {
		if _, err := jest.ParseResults(dir, []byte(bad)); !errors.Is(err, jest.ErrInvalidInput) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
}

func TestTimingsSumACutFileAndSkipDuplicateTestNames(t *testing.T) {
	first := jest.Results{Files: []jest.FileResult{{Path: "a.test.js", Status: jest.StatusPassed, End: 100,
		Tests: []jest.TestResult{{Name: "one", Status: jest.StatusPassed, Duration: 10 * time.Millisecond, Timed: true}, skip("two")}}}}
	second := jest.Results{Files: []jest.FileResult{{Path: "a.test.js", Status: jest.StatusPassed, End: 60,
		Tests: []jest.TestResult{skip("one"), {Name: "two", Status: jest.StatusPassed, Duration: 20 * time.Millisecond, Timed: true}}}}}
	run := jest.Timings(time.Unix(5, 0), true, first, second)
	got := map[string]int64{}
	for _, u := range run.Units {
		got[u.Unit] = u.Milliseconds
	}
	want := map[string]int64{"a.test.js": 160, jest.TestID("a.test.js", "one"): 10, jest.TestID("a.test.js", "two"): 20}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("units %v want %v", got, want)
	}
	dup := jest.Results{Files: []jest.FileResult{{Path: "d.test.js", Status: jest.StatusPassed, End: 5,
		Tests: []jest.TestResult{{Name: "same", Status: jest.StatusPassed, Timed: true}, {Name: "same", Status: jest.StatusPassed, Timed: true}}}}}
	if n := len(jest.Timings(time.Unix(5, 0), true, dup).Units); n != 1 {
		t.Fatalf("duplicate names kept: %d units", n)
	}
	var f timing.File
	if err := f.Record(run); err != nil {
		t.Fatal(err)
	}
}

const junitA = `<?xml version="1.0" encoding="UTF-8"?>
<testsuites name="jest tests" tests="2" failures="1" errors="0" time="0.150">
  <testsuite name="tests/b.test.js" errors="0" failures="1" skipped="0" timestamp="2026-01-01T00:00:00" time="0.100" tests="2">
    <testcase classname="b one" name="b one" time="0.040"><failure>boom</failure></testcase>
    <testcase classname="b two" name="b two" time="0.010"></testcase>
  </testsuite>
</testsuites>`

const junitB = `<?xml version="1.0" encoding="UTF-8"?>
<testsuites name="jest tests" tests="1" failures="0" errors="0" time="0.050">
  <testsuite name="a" errors="0" failures="0" skipped="1" time="0.050" tests="1">
    <testcase classname="a one" name="a one" time="0" file="tests/a.test.js"><skipped/></testcase>
  </testsuite>
</testsuites>`

func TestParseJUnitMapsSuitesToFilesByNameOrFileAttribute(t *testing.T) {
	dir := t.TempDir()
	a, err := jest.ParseJUnit(dir, []byte(junitA))
	if err != nil {
		t.Fatal(err)
	}
	if f := a.Files[0]; f.Path != "tests/b.test.js" || f.Status != jest.StatusFailed || f.Duration() != 100*time.Millisecond || f.Tests[0].Status != jest.StatusFailed {
		t.Fatalf("a %+v", a.Files)
	}
	b, err := jest.ParseJUnit(dir, []byte(junitB))
	if err != nil {
		t.Fatal(err)
	}
	if f := b.Files[0]; f.Path != "tests/a.test.js" || f.Tests[0].Status != jest.StatusPending {
		t.Fatalf("b %+v", b.Files)
	}
	anon := strings.Replace(junitA, `name="tests/b.test.js"`, `name="describe block"`, 1)
	if _, err := jest.ParseJUnit(dir, []byte(anon)); !errors.Is(err, jest.ErrInvalidInput) {
		t.Fatalf("suite with no file: %v", err)
	}
}

func TestMergeJUnitSumsTotalsAndIsOrderIndependent(t *testing.T) {
	ab, err := jest.MergeJUnit([]byte(junitA), []byte(junitB))
	if err != nil {
		t.Fatal(err)
	}
	ba, err := jest.MergeJUnit([]byte(junitB), []byte(junitA))
	if err != nil {
		t.Fatal(err)
	}
	if string(ab) != string(ba) {
		t.Fatal("merge depends on the order of the parts")
	}
	for _, want := range []string{`tests="3" failures="1" errors="0" time="0.150"`, `<failure>boom</failure>`, `<skipped/>`} {
		if !strings.Contains(string(ab), want) {
			t.Fatalf("%q not in\n%s", want, ab)
		}
	}
	if strings.Index(string(ab), "tests/a.test.js") > strings.Index(string(ab), "tests/b.test.js") {
		t.Fatalf("suites not in path order:\n%s", ab)
	}
	if _, err := jest.MergeJUnit([]byte("<nope/>")); !errors.Is(err, jest.ErrInvalidInput) {
		t.Fatalf("root: %v", err)
	}
}

const covA = `{"/p/m.js":{"path":"/p/m.js","statementMap":{"0":{"start":{"line":1,"column":0}}},"fnMap":{"0":{"name":"f"}},"branchMap":{"0":{"type":"if"}},"s":{"0":1},"f":{"0":0},"b":{"0":[1,0]}},
"/p/only-a.js":{"path":"/p/only-a.js","s":{"0":2},"f":{},"b":{}}}`

const covB = `{"/p/only-b.js":{"path":"/p/only-b.js","s":{"0":3},"f":{},"b":{}},
"/p/m.js":{"path":"/p/m.js","statementMap":{"0":{"start":{"line":1,"column":0}}},"fnMap":{"0":{"name":"f"}},"branchMap":{"0":{"type":"if"}},"s":{"0":4},"f":{"0":2},"b":{"0":[0,5]}}}`

func TestMergeCoverageUnionsFilesAndSumsCounts(t *testing.T) {
	got, err := jest.MergeCoverage([]byte(covA), []byte(covB))
	if err != nil {
		t.Fatal(err)
	}
	var cov map[string]struct {
		S map[string]int
		F map[string]int
		B map[string][]int
	}
	if err := json.Unmarshal(got, &cov); err != nil {
		t.Fatal(err)
	}
	m := cov["/p/m.js"]
	if len(cov) != 3 || m.S["0"] != 5 || m.F["0"] != 2 || !slices.Equal(m.B["0"], []int{1, 5}) || cov["/p/only-b.js"].S["0"] != 3 {
		t.Fatalf("merged %s", got)
	}
	back, err := jest.MergeCoverage([]byte(covB), []byte(covA))
	if err != nil || string(back) != string(got) {
		t.Fatalf("merge depends on order: %v", err)
	}
	one, err := jest.MergeCoverage([]byte(covA))
	norm, err2 := jest.NormalizeCoverage([]byte(covA))
	if err != nil || err2 != nil || string(one) != string(norm) {
		t.Fatalf("a single part differs from its normal form: %v %v", err, err2)
	}
}

func TestMergeCoverageRefusesPartsThatDisagreeOnAFilesShape(t *testing.T) {
	other := strings.Replace(covB, `"type":"if"`, `"type":"switch"`, 1)
	if _, err := jest.MergeCoverage([]byte(covA), []byte(other)); !errors.Is(err, jest.ErrInvalidInput) {
		t.Fatalf("branchMap: %v", err)
	}
	short := strings.Replace(covB, `[0,5]`, `[0]`, 1)
	if _, err := jest.MergeCoverage([]byte(covA), []byte(short)); !errors.Is(err, jest.ErrInvalidInput) {
		t.Fatalf("branch length: %v", err)
	}
	if _, err := jest.MergeCoverage([]byte("[]")); !errors.Is(err, jest.ErrInvalidInput) {
		t.Fatalf("not an object: %v", err)
	}
}

func TestSummaryCountsTestsListsFailuresAndTheSlowestFiles(t *testing.T) {
	one := jest.Results{Files: []jest.FileResult{
		{Path: "a.test.js", Status: jest.StatusPassed, Start: 0, End: 300, Tests: []jest.TestResult{ran("x"), skip("y")}},
		{Path: "b.test.js", Status: jest.StatusFailed, Start: 0, End: 100, Message: "Cannot find module", Tests: nil},
	}}
	two := jest.Results{Files: []jest.FileResult{
		{Path: "c.test.js", Status: jest.StatusFailed, Start: 0, End: 50, Tests: []jest.TestResult{{Name: "bad | name", Status: jest.StatusFailed}}},
	}}
	got := jest.Summary(one, two)
	for _, want := range []string{
		"Jest failed: 3 files, 3 tests, 1 passed, 1 failed, 1 skipped.",
		"| 1 | 2 | 2 | 0 | 300ms |",
		"| 2 | 1 | 1 | 1 | 50ms |",
		"- `b.test.js`: Cannot find module",
		"- `c.test.js`: failed: bad \\| name",
		"- `a.test.js`: 300ms",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q not in\n%s", want, got)
		}
	}
}

func TestExecRejectsAMissingProgram(t *testing.T) {
	_, err := jest.Exec().Run(t.Context(), t.TempDir(), "shinsoku-jest-missing")
	if !errors.Is(err, jest.ErrInvalidInput) {
		t.Fatalf("program: %v", err)
	}
}

const cutA = `<testsuites><testsuite name="big.test.js" time="0.4" tests="3" skipped="1">
<testcase classname="big one" name="big one" time="0.1"></testcase>
<testcase classname="big two" name="big two" time="0"><skipped/></testcase>
<testcase classname="big real" name="big real" time="0"><skipped/></testcase></testsuite></testsuites>`

const cutB = `<testsuites><testsuite name="big.test.js" time="0.3" tests="3" skipped="2">
<testcase classname="big one" name="big one" time="0"><skipped/></testcase>
<testcase classname="big two" name="big two" time="0.2"><failure>boom</failure></testcase>
<testcase classname="big real" name="big real" time="0"><skipped/></testcase></testsuite></testsuites>`

func TestMergeJUnitCountsATestOnceWhenGroupsReportItsFileAndARunBeatsASkip(t *testing.T) {
	ab, err := jest.MergeJUnit([]byte(cutA), []byte(cutB))
	if err != nil {
		t.Fatal(err)
	}
	ba, err := jest.MergeJUnit([]byte(cutB), []byte(cutA))
	if err != nil {
		t.Fatal(err)
	}
	if string(ab) != string(ba) {
		t.Fatalf("order changes the bytes:\n%s\n%s", ab, ba)
	}
	got := string(ab)
	for _, want := range []string{`<testsuites name="jest tests" tests="3" failures="1" errors="0" time="0.700">`, `errors="0" failures="1" skipped="1" time="0.700" tests="3"`, `<failure>boom</failure>`} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q not in\n%s", want, got)
		}
	}
	if strings.Count(got, "<testcase") != 3 {
		t.Fatalf("cases:\n%s", got)
	}
	again, err := jest.MergeJUnit(ab)
	if err != nil || strings.Count(string(again), "<testcase") != 3 {
		t.Fatalf("a merged document does not merge into itself: %v", err)
	}
}

func TestMergeJUnitIsIndependentOfPartOrderForSeparateSuites(t *testing.T) {
	a := []byte(`<testsuites><testsuite name="x.test.js" time="1"><testcase name="x" time="1"/></testsuite></testsuites>`)
	b := []byte(`<testsuites><testsuite name="x.test.js" time="1"><testcase name="y" time="1"/></testsuite></testsuites>`)
	ab, _ := jest.MergeJUnit(a, b)
	ba, _ := jest.MergeJUnit(b, a)
	if string(ab) != string(ba) || strings.Count(string(ab), "<testcase") != 2 {
		t.Fatalf("%s\n%s", ab, ba)
	}
}

func TestBuildDropsATestThatItsFilesLatestRunLacked(t *testing.T) {
	var times timing.File
	units := []timing.Result{{Unit: "big.test.js", Milliseconds: 1000, Pass: true}, {Unit: "a.test.js", Milliseconds: 100, Pass: true}}
	for i := range 10 {
		units = append(units, timing.Result{Unit: jest.TestID("big.test.js", fmt.Sprintf("big case %d", i)), Milliseconds: 95, Pass: true})
	}
	if err := times.Record(timing.Run{At: time.Unix(10, 0), Units: units}); err != nil {
		t.Fatal(err)
	}
	later := jest.Results{Files: []jest.FileResult{{Path: "big.test.js", Status: jest.StatusPassed, End: 1000}}}
	for i := 1; i < 10; i++ {
		later.Files[0].Tests = append(later.Files[0].Tests, jest.TestResult{Name: fmt.Sprintf("big case %d", i), Status: jest.StatusPassed, Duration: 95 * time.Millisecond, Timed: true})
	}
	if err := times.Record(jest.Timings(time.Unix(20, 0), true, later)); err != nil {
		t.Fatal(err)
	}
	plan, err := jest.Build(jest.Options{
		Files: files(map[string]int64{"big.test.js": 10, "a.test.js": 10}),
		Times: times, Count: 3, Level: jest.LevelTest,
	})
	if err != nil {
		t.Fatal(err)
	}
	names := plan.Cut["big.test.js"]
	if len(names) != 9 || slices.Contains(names, "big case 0") {
		t.Fatalf("planned %v", names)
	}
}

func TestMergeJUnitKeepsOneOfEachExtraAndTheSmallestSuiteAttributeInAnyOrder(t *testing.T) {
	a := []byte(`<testsuites><testsuite name="big.test.js" x="2" time="1"><properties><property name="p" value="1"/></properties><testcase name="x" time="1"/><system-out>out a</system-out><system-err>err a</system-err></testsuite></testsuites>`)
	b := []byte(`<testsuites><testsuite name="big.test.js" x="1" time="1"><properties><property name="p" value="2"/></properties><testcase name="y" time="1"/><system-out>out b</system-out></testsuite></testsuites>`)
	c := []byte(`<testsuites><testsuite name="big.test.js" x="3" time="1"><testcase name="z" time="1"/></testsuite></testsuites>`)
	var first []byte
	for i, order := range [][][]byte{{a, b, c}, {a, c, b}, {b, a, c}, {b, c, a}, {c, a, b}, {c, b, a}} {
		out, err := jest.MergeJUnit(order...)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = out
			continue
		}
		if string(out) != string(first) {
			t.Fatalf("order %d differs:\n%s\n%s", i, out, first)
		}
	}
	got := string(first)
	for _, want := range []string{` x="1"`, "<property name=\"p\" value=\"1\"/><property name=\"p\" value=\"2\"/>"} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q not in\n%s", want, got)
		}
	}
	if strings.Count(got, "<properties>") != 1 || strings.Count(got, "<system-out>") != 1 || strings.Count(got, "<system-err>") != 1 {
		t.Fatalf("one of each expected:\n%s", got)
	}
}

func TestBuildGroupsNamesThatJavaScriptFoldsTogetherAndKeepsThemInOneGroup(t *testing.T) {
	ms := map[string]int64{"big.test.js": 1000, "a.test.js": 10}
	for _, n := range []string{"σ sigma", "ς sigma", "β beta", "ϐ beta", "plain one", "plain two", "plain three"} {
		ms[jest.TestID("big.test.js", n)] = 140
	}
	plan, err := jest.Build(jest.Options{Files: files(map[string]int64{"big.test.js": 10, "a.test.js": 10}), Times: recorded(t, ms), Count: 5, Level: jest.LevelTest})
	if err != nil {
		t.Fatal(err)
	}
	group := map[string]int{}
	for i, s := range plan.Shards {
		for _, u := range s.Units {
			for _, n := range u.Tests {
				if u.File == "big.test.js" {
					group[n] = i*100 + len(u.Pattern)
				}
			}
		}
	}
	if group["σ sigma"] != group["ς sigma"] || group["β beta"] != group["ϐ beta"] || len(plan.Cut["big.test.js"]) != 7 {
		t.Fatalf("folded names are split: %v cut %v", group, plan.Cut)
	}
}

func TestCheckCountsADuplicatedNameOncePerRunAndCallsACrashedGroupMissing(t *testing.T) {
	plan := dominating(t)
	names := plan.Cut["big.test.js"]
	var reports []jest.Results
	for _, s := range plan.Shards {
		var rep jest.Results
		for _, u := range s.Units {
			var tests []jest.TestResult
			if u.Pattern != "" {
				rest := strings.HasPrefix(u.Pattern, "^(?!")
				for _, n := range names {
					if rest && n == names[0] || slices.Contains(u.Tests, n) && n != names[0] {
						tests = append(tests, ran(n))
					} else {
						tests = append(tests, skip(n))
					}
				}
				tests = append(tests, skip("dup"), skip("dup"))
				if rest {
					tests = append(tests[:len(tests)-2], ran("dup"), ran("dup"))
				}
			}
			rep.Files = append(rep.Files, report(u.File, jest.StatusPassed, tests...))
		}
		reports = append(reports, rep)
	}
	if err := plan.Check(reports, nil); err != nil {
		t.Fatalf("the same name twice in one group: %v", err)
	}
	crashed := slices.Clone(reports)
	for i := range crashed {
		crashed[i].Files = slices.DeleteFunc(slices.Clone(crashed[i].Files), func(f jest.FileResult) bool { return f.Path == "big.test.js" })
		break
	}
	if err := plan.Check(crashed, nil); err == nil {
		t.Fatal("a shard that reported nothing for a cut file passed")
	}
}

func TestParseResultsRelativizesPathsOfARootReachedThroughASymlink(t *testing.T) {
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	raw := fmt.Sprintf(`{"startTime":5,"testResults":[{"name":%q,"status":"passed","startTime":1,"endTime":3,"assertionResults":[]}]}`, filepath.Join(real, "src", "a.test.js"))
	res, err := jest.ParseResults(link, []byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Files[0].Path; got != "src/a.test.js" {
		t.Fatalf("path %q, want src/a.test.js", got)
	}
}

func TestParseJUnitResolvesAFileRelativeToAnAliasOfTheProjectFolder(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(root, "real")
	if err := os.MkdirAll(filepath.Join(real, "tests"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "tests", "a.test.js"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	if runtime.GOOS == "windows" {
		t.Skip("creating a symbolic link needs a privilege on Windows")
	}
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	xml := strings.Replace(junitB, `file="tests/a.test.js"`, `file="../real/tests/a.test.js"`, 1)
	got, err := jest.ParseJUnit(alias, []byte(xml))
	if err != nil {
		t.Fatal(err)
	}
	if f := got.Files[0]; f.Path != "tests/a.test.js" {
		t.Fatalf("path %q, want tests/a.test.js", f.Path)
	}
}
