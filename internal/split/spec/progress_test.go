package spec_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/split/spec"
)

func TestTheProgressFileHoldsTheDocumentedLines(t *testing.T) {
	at := time.Date(2026, 12, 21, 12, 0, 31, 0, time.UTC)
	ms, took := int64(812), int64(30120)
	path := filepath.Join(t.TempDir(), "progress.ndjson")
	if err := spec.Tell(path, spec.ProgressStart(at, spec.Cypress, 0, 3, 14), spec.ProgressRunning(at, "a.cy.ts")); err != nil {
		t.Fatal(err)
	}
	ended := spec.SpecResult{Path: "a.cy.ts", MS: &took, Tests: []spec.TestResult{
		{Name: "Login › rejects", Title: []string{"Login", "rejects"}, Result: spec.Fail, State: "failed", MS: &ms, Attempts: []string{"failed", "failed", "failed"}},
		{Name: "b", Result: spec.Pass, Attempts: []string{"failed", "passed"}},
		{Name: "c", Result: spec.Skip, State: "pending"}, {Name: "d", Result: spec.Skip, State: "skipped"}, {Name: "e", Result: spec.Pass},
	}}
	if err := spec.Tell(path, ended.Progress(at), spec.SpecResult{Path: "b.cy.ts", FromAttempt: 1}.Progress(at), spec.ProgressEnd(at, false)); err != nil {
		t.Fatal(err)
	}
	want := `{"schema":"vtc.spec.progress/1","type":"start","at":"2026-12-21T12:00:31Z","runner":"cypress","shard":1,"shards":3,"specs":14}
{"type":"spec","at":"2026-12-21T12:00:31Z","spec":"a.cy.ts","status":"running"}
{"type":"spec","at":"2026-12-21T12:00:31Z","spec":"a.cy.ts","status":"failed","duration_ms":30120,"tests":[{"title":["Login","rejects"],"status":"failed","duration_ms":812,"retries":2},{"title":["b"],"status":"flaky","retries":1},{"title":["c"],"status":"skipped"},{"title":["d"],"status":"not_run"},{"title":["e"],"status":"passed"}]}
{"type":"spec","at":"2026-12-21T12:00:31Z","spec":"b.cy.ts","status":"passed","tests":[],"from_attempt":1}
{"type":"end","at":"2026-12-21T12:00:31Z","status":"failed"}
`
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Errorf("%v, got\n%s\nwant\n%s", err, got, want)
	}
}

func TestALineThatAReaderWouldSkipGoesWithoutItsTests(t *testing.T) {
	path := filepath.Join(t.TempDir(), "progress.ndjson")
	long := spec.SpecResult{Path: "a.py", Tests: []spec.TestResult{{Name: strings.Repeat("x", 1<<20), Result: spec.Fail}}}
	if err := spec.Tell(path, long.Progress(time.Time{})); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || len(got) > 200 || !strings.Contains(string(got), `"spec":"a.py","status":"failed"}`) {
		t.Errorf("%v, got %d bytes: %.300s", err, len(got), got)
	}
}

func TestASpecWithNoLastLineGetsOneWhenItsShardEnds(t *testing.T) {
	at := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "progress.ndjson")
	done := spec.SpecResult{Path: "done.py"}
	if err := spec.Tell(path, spec.ProgressRunning(at, "done.py"), done.Progress(at), spec.ProgressRunning(at, "cut.py")); err != nil {
		t.Fatal(err)
	}
	told, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := spec.Results{Specs: []spec.SpecResult{done, {Path: "late.py", Error: "broke"}}}.Untold(append(told, `{"type":"spec","spec":"never.py","sta`...), at, []string{"done.py", "cut.py", "late.py", "never.py"})
	var lines []string
	for _, l := range got {
		raw, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(raw))
	}
	want := []string{
		`{"type":"spec","at":"2026-12-21T12:00:00Z","spec":"cut.py","status":"failed"}`,
		`{"type":"spec","at":"2026-12-21T12:00:00Z","spec":"late.py","status":"failed"}`,
		`{"type":"spec","at":"2026-12-21T12:00:00Z","spec":"never.py","status":"not_run"}`,
	}
	if !slices.Equal(lines, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	idle := spec.Results{Specs: []spec.SpecResult{done}, NotRun: spec.Cancelled([]string{"cut.py", "never.py"})}.Untold(told, at, []string{"done.py", "cut.py", "never.py"})
	if len(idle) != 2 || idle[0].Spec != "cut.py" || idle[0].Status != "not_run" || idle[1].Status != "not_run" {
		t.Errorf("a spec that was running when its shard was cancelled did not fail: %+v", idle)
	}
}

func TestASpecThatRanAloneOwnsTheFailureOfItsCommand(t *testing.T) {
	o := parse(t, spec.Name, generic(func(m map[string][]string) { m["process"] = []string{"spec"} }))
	pass, fail := `<testsuite><testcase classname="a" name="t"/></testsuite>`, `<testsuite><testcase classname="a" name="t"><failure message="no"/></testcase></testsuite>`
	for name, c := range map[string]struct {
		doc, failure, err, problem string
	}{
		"passed":                         {doc: pass},
		"a failed test":                  {doc: fail, failure: "exit status 1"},
		"an exit that no test explains":  {doc: pass, failure: "exit status 3", err: "the command ended with exit status 3 and names no failed test (fix: "},
		"no file and a failure":          {failure: "signal: killed", err: "the command ended with signal: killed and names no failed test (fix: "},
		"no test and a failure":          {doc: `<testsuites/>`, failure: "exit status 1", err: "the command ended with exit status 1 and names no failed test (fix: "},
		"no file":                        {problem: "the command wrote no JUnit file (fix: "},
		"no test":                        {doc: `<testsuites/>`, problem: "no result of a.py (fix: "},
		"a file cut short and a failure": {doc: `<testsuite`, failure: "exit status 1", problem: "which is no JUnit file"},
		"a test of nobody and a failure": {doc: `<testsuite><testcase classname="z" name="t"/></testsuite>`, failure: "exit status 1", problem: "names no listed spec"},
		"a spec that it was not given":   {doc: `<testsuite><testcase classname="a" name="t"/><testcase classname="b" name="t"/></testsuite>`, problem: "ran b.py, which it was not given (fix: "},
		"only one that it was not given": {doc: `<testsuite><testcase classname="b" name="t"/></testsuite>`, failure: "exit status 1", problem: "ran b.py, which it was not given (fix: "},
	} {
		results := t.TempDir()
		if c.doc != "" {
			write(t, results, map[string]string{"r.xml": c.doc})
		}
		got, err := o.CollectOne(t.TempDir(), results, "a.py", c.failure, o.Index([]string{"a.py", "b.py"}))
		if err != nil {
			t.Fatal(err)
		}
		all := strings.Join(got.Problems, "\n")
		if (c.problem == "") != (all == "") || !strings.Contains(all, c.problem) {
			t.Errorf("%s: want the problem %q, got %q", name, c.problem, got.Problems)
		}
		if c.problem == "" && (len(got.Specs) != 1 || got.Specs[0].Path != "a.py" || (c.err == "") != (got.Specs[0].Error == "") || !strings.HasPrefix(got.Specs[0].Error, c.err) || got.Failed() != (c.failure != "")) {
			t.Errorf("%s: want a.py with the error %q, got %+v", name, c.err, got.Specs)
		}
		if slices.Contains(got.Paths(), "b.py") {
			t.Errorf("%s: a spec that another process runs must not be counted here: %+v", name, got.Specs)
		}
	}
}

func TestReadingTheResultOfOneSpecCostsTheSameHoweverManyAreListed(t *testing.T) {
	o := parse(t, spec.Name, generic(func(m map[string][]string) { m["process"] = []string{"spec"} }))
	results := t.TempDir()
	write(t, results, map[string]string{"r.xml": `<testsuite><testcase classname="a" name="t"/></testsuite>`})
	allocations := func(others int) float64 {
		all := []string{"a.py"}
		for i := range others {
			all = append(all, fmt.Sprintf("b%d.py", i))
		}
		index := o.Index(all)
		return testing.AllocsPerRun(5, func() {
			if got, err := o.CollectOne(results, results, "a.py", "", index); err != nil || len(got.Problems) > 0 {
				t.Errorf("got %+v, %v", got, err)
			}
		})
	}
	if few, many := allocations(1), allocations(2000); many > few+100 {
		t.Errorf("%v allocations for one spec of 2, and %v for one of 2001", few, many)
	}
}

func TestACommandPerSpecIsGivenOneSpec(t *testing.T) {
	o := parse(t, spec.Name, map[string][]string{"files": {"*.py"}, "each": {"--only {}"}, "command": {"run {specs} --to={results}/a.xml"}, "process": {"spec"}, "max-failures": {"2"}})
	line, err := o.ShardCommand("/opt/it's/vtc", []string{"a b.py", "c.py"}, []string{"PACKED"})
	if err != nil {
		t.Fatal(err)
	}
	const options = `{"unit":"file","command":"run {specs} --to={results}/a.xml","each":"--only {}","join":"space","max_failures":2}`
	want := `'/opt/it'\''s/vtc' spec each spec '` + options + `' 'a b.py' c.py -- PACKED > "$VTC_RESULTS"`
	if line != want {
		t.Errorf("got  %s\nwant %s", line, want)
	}
	each, err := spec.Collector(spec.Name, options)
	if got := each.SpecCommand("/tmp/r 1", "a b.py"); err != nil || got != `run --only 'a b.py' --to='/tmp/r 1'/a.xml` || each.MaxFailures != 2 {
		t.Errorf("got %s, stopping after %d, %v", got, each.MaxFailures, err)
	}
	cypress, err := parse(t, spec.Cypress, map[string][]string{"args": {"--browser", "chrome"}, "max-failures": {"2"}}).StopAfter(3)
	if err != nil {
		t.Fatal(err)
	}
	if line, err = cypress.ShardCommand("vtc", []string{"a.cy.js"}, nil); err != nil || !strings.Contains(line, `node "$vtc_d/vtc.cjs" '{"args":["--browser","chrome"],"max":3}' "$@"`) {
		t.Errorf("the driver must be told when to stop: %v\n%s", err, line)
	}
}
