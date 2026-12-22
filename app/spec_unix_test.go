//go:build unix

package app_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/app"
	"github.com/versatile-sh/vtc/internal/split/spec"
	"github.com/versatile-sh/vtc/internal/timing"
)

const specYML = `version: 1
gates:
  check:
    steps:
      - id: api
        run: sh runner.sh .
        split:
          by: spec
          shards: 3
          files: ["tests/**/*.spec"]
          command: sh runner.sh {results} {specs}
      - id: unit
        run: "true"
        split: {by: gotest, shards: 2}
      - id: named
        run: sh runner.sh .
        split:
          by: spec
          shards: 2
          list: "find tests -name '*.spec'"
          command: "sh runner.sh {results} {specs}"
      - id: classes
        run: sh classes.sh .
        split:
          by: spec
          unit: name
          shards: 2
          list: cat classes.txt
          each: --tests {}
          command: sh classes.sh {results} {specs}
      - id: filter
        run: sh filter.sh .
        split:
          by: spec
          unit: name
          shards: 2
          list: cat classes.txt
          each: Name~{}.
          join: "|"
          command: sh filter.sh {results} {specs}
`

const specRunner = `out=$1; shift
echo "$@" >> "$RUNNER_LOG"
code=0
{
  echo '<testsuites>'
  for f in "$@"; do
    [ "$f" = "$SKIPS" ] && continue
    printf '<testsuite file="%s">' "$f"
    if [ "$f" = "$FAILS" ]; then code=1; echo '<testcase name="t1"><failure message="down"/></testcase>'; else cat "$f"; fi
    echo '</testsuite>'
    if grep -q '<failure' "$f"; then code=1; fi
  done
  [ -n "$EXTRA" ] && printf '<testsuite file="%s"><testcase name="t"/></testsuite>' "$EXTRA"
  echo '</testsuites>'
} > "$out/junit.xml"
[ -n "$HIDES" ] && exit 0
exit $code
`

const classRunner = `out=$1; shift
{
  echo '<testsuites>'
  while [ $# -gt 0 ]; do
    [ "$1" = --tests ] || { echo "no selector: $1" >&2; exit 3; }
    printf '<testsuite name="%s"><testcase classname="%s" name="works" time="0.5"/></testsuite>' "$2" "$2"
    shift 2
  done
  [ -n "$EXTRA" ] && printf '<testsuite name="x"><testcase classname="%s" name="works"/></testsuite>' "$EXTRA"
  echo '</testsuites>'
} > "$out/junit.xml"
`

const filterRunner = `out=$1
[ $# -eq 2 ] || { echo "not one filter" >&2; exit 3; }
{
  echo '<testsuites><testsuite name="all">'
  printf '%s\n' "$2" | tr '|' '\n' | while IFS= read -r one; do
    one=${one#Name~}
    printf '<testcase classname="%s" name="works" time="0.5"/>' "${one%.}"
  done
  echo '</testsuite></testsuites>'
} > "$out/junit.xml"
`

const oddSpec = "tests/it's $(touch pwned) `touch pwned2`;.spec"

const classList = "shop.CartTest\nshop.CartTest$Inner\nshop.CartTestExtra\nshop.It's $(touch pwned) `touch pwned2`;\n"

func specProject(t *testing.T, more map[string]string) (string, app.Env) {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{"vtc.yml": specYML, "runner.sh": specRunner, "classes.sh": classRunner, "filter.sh": filterRunner, "classes.txt": classList,
		oddSpec: `<testcase name="odd" time="0.01"/>`}
	for i := range 5 {
		files["tests/s"+strconv.Itoa(i)+".spec"] = `<testcase name="t1" time="` + strconv.Itoa(i+1) + `"/><testcase name="t2" time="0.5"/>`
	}
	for name, body := range more {
		files[name] = body
	}
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir, newEnv(t, dir, "RUNNER_LOG="+filepath.Join(t.TempDir(), "log"), "SKIPS=", "EXTRA=", "HIDES=", "FAILS=", "GITHUB_RUN_ATTEMPT=")
}

func shards(t *testing.T, env app.Env, n int, wantCode int) []string {
	t.Helper()
	dirs := make([]string, n)
	for i := range n {
		dirs[i] = filepath.Join(".vtc", "spec", strconv.Itoa(i))
		if r := cli(t, env, "spec", "test", "--shard", strconv.Itoa(i)); r.code != wantCode && wantCode >= 0 {
			t.Fatalf("shard %d: exit %d\n%s%s", i, r.code, r.stdout, r.stderr)
		}
	}
	return dirs
}

func TestSpecShardsAcrossMachinesRunEverySpecOnce(t *testing.T) {
	dir, env := specProject(t, nil)
	if r := cli(t, env, "spec", "plan", "api", "--shards", "8"); r.code != app.ExitOK || !strings.Contains(r.stdout, "balanced by file size") || !strings.Contains(r.stdout, "no spec: the other shards hold them all") {
		t.Fatalf("plan: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	dirs := shards(t, env, 8, app.ExitOK)
	junit, summary := filepath.Join(dir, "all.xml"), filepath.Join(dir, "summary.md")
	r := cli(t, env, append([]string{"spec", "check", "--junit", junit, "--summary", summary, ".vtc/spec-plan.json"}, dirs...)...)
	if r.code != app.ExitOK || !strings.Contains(r.stdout, "every one of the 6 specs ran exactly once") || !strings.Contains(r.stdout, "11 passed") {
		t.Fatalf("check: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	for _, name := range []string{"pwned", "pwned2"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			t.Errorf("the name of a spec ran as a command and made %s", name)
		}
	}
	for path, want := range map[string]string{junit: `tests="11"`, summary: "every planned spec ran exactly once"} {
		if data, err := os.ReadFile(path); err != nil || !strings.Contains(string(data), want) {
			t.Errorf("%s: want %q in it: %v\n%s", path, want, err, data)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, dirs[0], "results.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil || got["shard"] != 0.0 || got["of"] != 8.0 {
		t.Errorf("the results must name their shard: %v\n%s", err, data)
	}
	if r := cli(t, env, append([]string{"spec", "times", "merge"}, dirs...)...); r.code != app.ExitOK {
		t.Fatalf("times: %s%s", r.stdout, r.stderr)
	}
	r = cli(t, env, "spec", "plan", "api", "--shards", "2", "--json")
	plan, err := spec.ParsePlan([]byte(r.stdout))
	if err != nil || !plan.Balanced || !slices.ContainsFunc(plan.Specs, func(s spec.PlannedSpec) bool {
		return s.Path == "tests/s4.spec" && s.Known && s.EstimateMS == 5500
	}) {
		t.Errorf("the second plan must use the recorded times: %v\n%s%s", err, r.stdout, r.stderr)
	}
}

func TestASpecThatFailedLastGoesFirstInItsShard(t *testing.T) {
	broken := `<testcase name="t1" time="1"><failure message="no"/></testcase>`
	dir, env := specProject(t, map[string]string{"tests/s4.spec": broken})
	if r := cli(t, env, "spec", "plan", "api", "--shards", "1"); r.code != app.ExitOK {
		t.Fatalf("plan: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	dirs := shards(t, env, 1, app.ExitFail)
	if r := cli(t, env, append([]string{"spec", "times", "merge"}, dirs...)...); r.code != app.ExitOK {
		t.Fatalf("times: %s%s", r.stdout, r.stderr)
	}
	planned := func(args ...string) (specs [][]string, plan spec.Plan) {
		t.Helper()
		r := cli(t, env, append([]string{"spec", "plan", "api", "--shards", "2", "--json"}, args...)...)
		plan, err := spec.ParsePlan([]byte(r.stdout))
		if err != nil {
			t.Fatalf("%v\n%s%s", err, r.stdout, r.stderr)
		}
		for _, s := range plan.Shards {
			specs = append(specs, s.Specs)
		}
		return specs, plan
	}
	inOrder, _ := planned("--failure-first=false")
	first, plan := planned()
	at := slices.IndexFunc(first, func(s []string) bool { return slices.Contains(s, "tests/s4.spec") })
	if len(first[at]) < 2 || first[at][0] != "tests/s4.spec" || inOrder[at][0] == "tests/s4.spec" || !strings.Contains(strings.Join(plan.Notes, " "), "1 of 6 specs failed or were flaky in their last recorded run") {
		t.Errorf("the spec that failed must go first: %v, in path order %v\n%v", first, inOrder, plan.Notes)
	}
	for i, specs := range first {
		if !slices.Equal(slices.Sorted(slices.Values(specs)), inOrder[i]) {
			t.Errorf("shard %d changed its specs: %v and %v", i, specs, inOrder[i])
		}
	}
	log := filepath.Join(t.TempDir(), "given")
	shards(t, withEnv(env, "RUNNER_LOG="+log), 2, -1)
	if given, err := os.ReadFile(log); err != nil || strings.Split(string(given), "\n")[at] != strings.Join(first[at], " ") {
		t.Errorf("the runner must get the specs in the order of the plan: %v\n%s", err, given)
	}
	if err := os.WriteFile(filepath.Join(dir, "vtc.yml"), []byte(strings.Replace(specYML, "version: 1\n", "version: 1\nfailure-first: false\n", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if off, _ := planned(); !slices.EqualFunc(off, inOrder, slices.Equal) {
		t.Errorf("failure-first: false in vtc.yml must keep path order: %v", off)
	}
}

func TestNamesReachTheRunnerAsListed(t *testing.T) {
	for _, task := range []string{"classes", "filter"} {
		t.Run(task, func(t *testing.T) {
			dir, env := specProject(t, nil)
			if r := cli(t, env, "spec", "plan", task, "--shards", "2"); r.code != app.ExitOK || !strings.Contains(r.stdout, "every name weighs the same") {
				t.Fatalf("plan: %d\n%s%s", r.code, r.stdout, r.stderr)
			}
			junit := filepath.Join(dir, "all.xml")
			r := cli(t, env, append([]string{"spec", "check", "--junit", junit, ".vtc/spec-plan.json"}, shards(t, env, 2, app.ExitOK)...)...)
			if r.code != app.ExitOK || !strings.Contains(r.stdout, "every one of the 4 specs ran exactly once") {
				t.Errorf("check: %d\n%s%s", r.code, r.stdout, r.stderr)
			}
			if data, err := os.ReadFile(junit); err != nil || !strings.Contains(string(data), `classname="shop.CartTest$Inner"`) || strings.Contains(string(data), "file=") {
				t.Errorf("a name is no file: %v\n%s", err, data)
			}
			for _, name := range []string{"pwned", "pwned2"} {
				if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
					t.Errorf("a name ran as a command and made %s", name)
				}
			}
		})
	}
}

func TestSpecCheckFailsWhenARunnerRunsAnotherName(t *testing.T) {
	_, env := specProject(t, nil)
	env = withEnv(env, "EXTRA=shop.CartTestExtra")
	if r := cli(t, env, "spec", "plan", "classes", "--shards", "4"); r.code != app.ExitOK {
		t.Fatalf("%s%s", r.stdout, r.stderr)
	}
	r := cli(t, env, append([]string{"spec", "check", ".vtc/spec-plan.json"}, shards(t, env, 4, -1)...)...)
	if r.code != app.ExitFail || !strings.Contains(r.stdout, "ran shop.CartTestExtra, which it was not given") {
		t.Errorf("a class that also runs in the shards of the others must fail the check, got %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestSpecCheckFailsWhenAShardHidesOrDropsWork(t *testing.T) {
	for name, c := range map[string]struct {
		env  string
		more map[string]string
		want string
	}{
		"a spec that did not run":     {"SKIPS=tests/s3.spec", nil, "missing tests/s3.spec"},
		"a spec nobody planned":       {"EXTRA=tests/other.spec", nil, "names no listed spec"},
		"a failure with exit 0":       {"HIDES=1", map[string]string{"tests/s1.spec": `<testcase name="t"><failure message="boom"/></testcase>`}, "tests/s1.spec › t: boom"},
		"a spec with no test":         {"HIDES=1", map[string]string{"tests/none.spec": ""}, "missing tests/none.spec"},
		"a file the runner cut short": {"HIDES=1", map[string]string{"tests/s1.spec": "<testcase"}, "which is no JUnit file"},
	} {
		t.Run(name, func(t *testing.T) {
			_, env := specProject(t, c.more)
			env = withEnv(env, c.env)
			if r := cli(t, env, "spec", "plan", "api", "--shards", "2"); r.code != app.ExitOK {
				t.Fatalf("%s%s", r.stdout, r.stderr)
			}
			r := cli(t, env, append([]string{"spec", "check", ".vtc/spec-plan.json"}, shards(t, env, 2, -1)...)...)
			if r.code != app.ExitFail || !strings.Contains(r.stdout, c.want) {
				t.Errorf("want exit 1 and %q, got %d\n%s%s", c.want, r.code, r.stdout, r.stderr)
			}
		})
	}
}

func progressOf(t *testing.T, dir string) (lines []spec.ProgressLine, short []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "progress.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(raw)) {
		var one spec.ProgressLine
		if err := json.Unmarshal([]byte(line), &one); err != nil || one.At.IsZero() {
			t.Fatalf("%v in %q", err, line)
		}
		lines, short = append(lines, one), append(short, strings.Join(strings.Fields(one.Type+" "+one.Status+" "+one.Spec), " "))
	}
	return lines, short
}

func TestTheProgressFileIsWrittenWhileTheSpecsRun(t *testing.T) {
	yml := strings.Replace(specYML, "          command: sh runner.sh {results} {specs}\n", "          command: wc -l < \"$VTC_SPEC_PROGRESS\" >> lines; sh dies.sh {results} {specs}\n          process: spec\n", 1)
	dir, env := specProject(t, map[string]string{"vtc.yml": yml, "dies.sh": "[ \"$2\" = tests/s2.spec ] && exit 3\n" + specRunner,
		"tests/s1.spec": `<testcase name="t"><failure message="boom"/></testcase>`})
	if r := cli(t, env, "spec", "plan", "api", "--shards", "1"); r.code != app.ExitOK {
		t.Fatalf("plan: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	dirs := shards(t, env, 1, app.ExitFail)
	lines, short := progressOf(t, filepath.Join(dir, dirs[0]))
	want := []string{"start"}
	for _, s := range []struct{ path, status string }{{oddSpec, "passed"}, {"tests/s0.spec", "passed"}, {"tests/s1.spec", "failed"}, {"tests/s2.spec", "failed"}, {"tests/s3.spec", "passed"}, {"tests/s4.spec", "passed"}} {
		path := strings.Join(strings.Fields(s.path), " ")
		want = append(want, "spec running "+path, "spec "+s.status+" "+path)
	}
	if want = append(want, "end failed"); !slices.Equal(short, want) {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(short, "\n"), strings.Join(want, "\n"))
	}
	if first := lines[0]; first.Schema != "vtc.spec.progress/1" || first.Runner != "spec" || first.Shard != 1 || first.Shards != 1 || *first.Specs != 6 {
		t.Errorf("got %+v", first)
	}
	if seen, err := os.ReadFile(filepath.Join(dir, "lines")); err != nil || !slices.Equal(strings.Fields(string(seen)), []string{"2", "4", "6", "8", "10", "12"}) {
		t.Errorf("each spec must find the lines of those before it and its own start: %v, got %q", err, seen)
	}
	r := cli(t, env, append([]string{"spec", "check", ".vtc/spec-plan.json"}, dirs...)...)
	for _, want := range []string{"every one of the 6 specs ran exactly once", "fail     tests/s1.spec › t: boom", "fail     tests/s2.spec: the command ended with exit status 3 and names no failed test"} {
		if r.code != app.ExitFail || !strings.Contains(r.stdout, want) {
			t.Errorf("want exit 1 and %q, got %d\n%s%s", want, r.code, r.stdout, r.stderr)
		}
	}
	for i, s := range shardResults(t, filepath.Join(dir, dirs[0])).Specs {
		if s.MS == nil || s.StartedAt == nil || s.EndedAt == nil || max(*s.MS-s.EndedAt.Sub(*s.StartedAt).Milliseconds(), s.EndedAt.Sub(*s.StartedAt).Milliseconds()-*s.MS) > 1 {
			t.Errorf("spec %d must be timed by its process, not by its report: %+v", i, s)
		}
	}
	log, err := os.ReadFile(filepath.Join(dir, dirs[0], "log.txt"))
	if err != nil || !strings.Contains(string(log), "vtc: spec 2 of 6: tests/s0.spec\n") {
		t.Errorf("the log must say which spec runs: %v\n%s", err, log)
	}
}

func TestAProcessForAllSpecsTellsThemTogetherAtTheEnd(t *testing.T) {
	dir, env := specProject(t, nil)
	if r := cli(t, env, "spec", "plan", "api", "--shards", "7"); r.code != app.ExitOK {
		t.Fatalf("plan: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	ended := 0
	for i, shard := range shards(t, env, 7, app.ExitOK) {
		lines, short := progressOf(t, filepath.Join(dir, shard))
		if len(short) != *lines[0].Specs+2 || lines[0].Shard != i+1 || lines[0].Shards != 7 || short[len(short)-1] != "end passed" {
			t.Errorf("shard %d: got\n%s", i, strings.Join(short, "\n"))
		}
		for _, l := range lines[1 : len(lines)-1] {
			ended++
			if l.Status != "passed" || len(l.Tests) == 0 {
				t.Errorf("shard %d: got %+v", i, l)
			}
		}
	}
	if ended != 6 {
		t.Errorf("want one line for each of 6 specs over the shards, one of which has none, got %d", ended)
	}
}

func shardResults(t *testing.T, dir string) spec.Results {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "results.json"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := spec.ReadResults(data)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestNoOtherSpecStartsOnceEnoughFailed(t *testing.T) {
	yml := strings.Replace(specYML, "          command: sh runner.sh {results} {specs}\n", "          command: sh runner.sh {results} {specs}\n          process: spec\n          max-failures: 2\n", 1)
	dir, env := specProject(t, map[string]string{"vtc.yml": yml})
	log := filepath.Join(t.TempDir(), "given")
	env = withEnv(env, "RUNNER_LOG="+log)
	if r := cli(t, env, "spec", "plan", "api", "--shards", "1"); r.code != app.ExitOK {
		t.Fatalf("plan: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	record := shards(t, env, 1, app.ExitOK)[0]
	if r := cli(t, env, "spec", "times", "merge", record); r.code != app.ExitOK {
		t.Fatalf("times: %s%s", r.stdout, r.stderr)
	}
	for _, name := range []string{"s0", "s1"} {
		if err := os.WriteFile(filepath.Join(dir, "tests", name+".spec"), []byte(`<testcase name="t"><failure message="boom"/></testcase>`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := cli(t, env, "spec", "plan", "api", "--shards", "1", "--json")
	plan, err := spec.ParsePlan([]byte(r.stdout))
	if err != nil {
		t.Fatalf("%v\n%s%s", err, r.stdout, r.stderr)
	}
	for _, c := range []struct {
		args []string
		ran  int
	}{{[]string{"spec", "test", "--shard", "0"}, 3}, {[]string{"spec", "test", "--shard", "0", "--max-failures", "1"}, 2}, {[]string{"spec", "test", "--shard", "0", "--max-failures", "0"}, 6}} {
		if err := os.Remove(log); err != nil {
			t.Fatal(err)
		}
		r := cli(t, env, c.args...)
		given, err := os.ReadFile(log)
		if err != nil || r.code != app.ExitFail || strings.Count(string(given), "\n") != c.ran {
			t.Fatalf("%v: want exit 1 after %d specs, got %d, %v\n%s\n%s%s", c.args, c.ran, r.code, err, given, r.stdout, r.stderr)
		}
		got, idle := shardResults(t, filepath.Join(dir, record)), plan.Shards[0].Specs[c.ran:]
		_, told := progressOf(t, filepath.Join(dir, record))
		check := cli(t, env, "spec", "check", ".vtc/spec-plan.json", record)
		if len(idle) == 0 {
			if got.NotRun != nil || !strings.Contains(check.stdout, "every one of the 6 specs ran exactly once") {
				t.Errorf("%v: got %+v\n%s", c.args, got.NotRun, check.stdout)
			}
			continue
		}
		if got.NotRun == nil || !slices.Equal(got.NotRun.Specs, idle) || got.NotRun.SavedMS == nil || *got.NotRun.SavedMS != *plan.Recorded(idle) || !strings.Contains(r.stdout, "of recorded time not spent") {
			t.Errorf("%v: got %+v\n%s", c.args, got.NotRun, r.stdout)
		}
		if want := "FAIL     shard 0 " + got.NotRun.String() + " (fix: "; check.code != app.ExitFail || !strings.Contains(check.stdout, want) || strings.Contains(check.stdout, "missing") || strings.Contains(check.stdout, "exactly once") {
			t.Errorf("%v: want exit 1 and %q, got %d\n%s", c.args, want, check.code, check.stdout)
		}
		if want := "spec not_run " + idle[0]; len(told) != 2+2*c.ran+len(idle) || told[1+2*c.ran] != want {
			t.Errorf("%v: want %q in\n%s", c.args, want, strings.Join(told, "\n"))
		}
	}
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	if r := cli(t, env, "run", "api", "--serial"); r.code != app.ExitFail {
		t.Errorf("vtc run: exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if given, err := os.ReadFile(log); err != nil || strings.Count(string(given), "\n") != 3 {
		t.Errorf("vtc run must stop as well: %v\n%s", err, given)
	}
}

type rerun struct {
	t     *testing.T
	dir   string
	env   app.Env
	plan  spec.Plan
	shard int
	log   string
}

func shardToRerun(t *testing.T) rerun {
	t.Helper()
	dir, env := specProject(t, nil)
	commitAll(t, dir, ".vtc/\n")
	again := rerun{t: t, dir: dir, log: filepath.Join(t.TempDir(), "given")}
	again.env = withEnv(env, "RUNNER_LOG="+again.log)
	r := cli(t, again.env, "spec", "plan", "api", "--shards", "2", "--json")
	var err error
	if again.plan, err = spec.ParsePlan([]byte(r.stdout)); err != nil {
		t.Fatalf("%v\n%s%s", err, r.stdout, r.stderr)
	}
	again.shard = slices.IndexFunc(again.plan.Shards, func(s spec.PlannedShard) bool { return slices.Contains(s.Specs, "tests/s1.spec") })
	return again
}

func (a rerun) record(shard int) string { return filepath.Join(".vtc", "spec", strconv.Itoa(shard)) }

func (a rerun) attempt(fails, attempt string) (r result, ran string) {
	a.t.Helper()
	if err := os.RemoveAll(a.log); err != nil {
		a.t.Fatal(err)
	}
	r = cli(a.t, withEnv(a.env, "FAILS="+fails, "GITHUB_RUN_ATTEMPT="+attempt), "spec", "test", "--shard", strconv.Itoa(a.shard), "--earlier", ".vtc/earlier")
	if want := map[bool]int{true: app.ExitOK, false: app.ExitFail}[fails == ""]; r.code != want {
		a.t.Fatalf("attempt %s: want exit %d, got %d\n%s%s", attempt, want, r.code, r.stdout, r.stderr)
	}
	given, err := os.ReadFile(a.log)
	if err != nil && !os.IsNotExist(err) {
		a.t.Fatal(err)
	}
	return r, strings.TrimSpace(string(given))
}

func (a rerun) keep(shard int) {
	a.t.Helper()
	earlier := filepath.Join(a.dir, ".vtc", "earlier")
	if err := os.RemoveAll(earlier); err != nil {
		a.t.Fatal(err)
	}
	if err := os.CopyFS(earlier, os.DirFS(filepath.Join(a.dir, a.record(shard)))); err != nil {
		a.t.Fatal(err)
	}
}

func TestARerunRunsOnlyWhatDidNotPass(t *testing.T) {
	again := shardToRerun(t)
	again.put("notes.txt", "not committed")
	specs, record := again.plan.Shards[again.shard].Specs, filepath.Join(again.dir, again.record(again.shard))
	r, ran := again.attempt("tests/s1.spec", "")
	if ran != strings.Join(specs, " ") || !strings.Contains(r.stdout, "earlier  no record in .vtc/earlier, so the whole shard runs\n") {
		t.Fatalf("a first attempt runs the whole shard and says why: %s\n%s", ran, r.stdout)
	}
	first, err := timing.Read(filepath.Join(record, "times.json"))
	if err != nil {
		t.Fatal(err)
	}
	attempts := func() map[string]int {
		out := map[string]int{}
		for _, s := range shardResults(t, record).Specs {
			out[s.Path] = s.FromAttempt
		}
		return out
	}
	want := map[string]int{}
	for _, p := range specs {
		want[p] = 1
	}
	want["tests/s1.spec"] = 0
	again.keep(again.shard)
	if r, ran = again.attempt("", "4"); ran != "tests/s1.spec" || !maps.Equal(attempts(), want) || !strings.Contains(r.stdout, fmt.Sprintf("earlier  %d of %d specs passed in an earlier attempt and will not run again\n", len(specs)-1, len(specs))) {
		t.Errorf("only the failed spec runs again: ran %s, got %v, want %v\n%s", ran, attempts(), want, r.stdout)
	}
	raw, err := os.ReadFile(filepath.Join(record, "record.json"))
	if err != nil {
		t.Fatal(err)
	}
	if rec, err := spec.ParseRecord(raw); err != nil || rec.Attempt != 4 || len(rec.Commit) != 40 || rec.Tree == "" || rec.ExitCode != 0 {
		t.Errorf("got %+v, %v", rec, err)
	}
	lines, told := progressOf(t, record)
	if *lines[0].Specs != len(specs) || len(told) != 1+len(specs)+1 || told[len(specs)] != "spec passed tests/s1.spec" || lines[1].FromAttempt != 1 || lines[len(specs)].FromAttempt != 0 || told[len(specs)+1] != "end passed" {
		t.Errorf("got %+v", lines)
	}
	times, err := timing.Read(filepath.Join(record, "times.json"))
	if err != nil || len(times.Units) != len(specs) || times.Ended("tests/s1.spec") != timing.Flaky {
		t.Errorf("a spec that failed and then passed is flaky: %+v, %v", times, err)
	}
	for _, p := range specs {
		if p != "tests/s1.spec" && !reflect.DeepEqual(times.Units[p], first.Units[p]) {
			t.Errorf("%s: a spec that did not run has no new time: %+v, first %+v", p, times.Units[p], first.Units[p])
		}
	}
	again.must("spec", "test", "--shard", strconv.Itoa(1-again.shard))
	junit := filepath.Join(t.TempDir(), "all.xml")
	r = cli(t, again.env, "spec", "check", ".vtc/spec-plan.json", again.record(0), again.record(1), "--junit", junit)
	if data, err := os.ReadFile(junit); err != nil || r.code != app.ExitOK || !strings.Contains(string(data), `tests="11"`) || !strings.Contains(r.stdout, "every one of the 6 specs ran exactly once") ||
		!strings.Contains(r.stdout, fmt.Sprintf("earlier  %d spec", len(specs)-1)) {
		t.Errorf("the check sees the whole shard: %d, %v\n%s\n%s", r.code, err, r.stdout, data)
	}
	again.keep(again.shard)
	want["tests/s1.spec"] = 4
	if r, ran = again.attempt("", ""); ran != "" || !maps.Equal(attempts(), want) {
		t.Errorf("with nothing left nothing runs, and each spec keeps the attempt that it passed in: ran %q, got %v, want %v\n%s", ran, attempts(), want, r.stdout)
	}
}

func (a rerun) put(name, body string) {
	a.t.Helper()
	path := filepath.Join(a.dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		a.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		a.t.Fatal(err)
	}
}

func (a rerun) remove(name string) {
	a.t.Helper()
	if err := os.RemoveAll(filepath.Join(a.dir, filepath.FromSlash(name))); err != nil {
		a.t.Fatal(err)
	}
}

func (a rerun) must(args ...string) {
	a.t.Helper()
	if r := cli(a.t, a.env, args...); r.code != app.ExitOK {
		a.t.Fatalf("vtc %v: exit %d\n%s%s", args, r.code, r.stdout, r.stderr)
	}
}

func TestAnEarlierRecordThatDoesNotFitRunsTheWholeShard(t *testing.T) {
	for want, change := range map[string]func(rerun){
		"ran another plan": func(a rerun) { a.must("spec", "plan", "api", "--shards", "2") },
		"and this is shard": func(a rerun) {
			a.must("spec", "test", "--shard", strconv.Itoa(1-a.shard), "--earlier", ".vtc/none")
			a.keep(1 - a.shard)
		},
		"it ran the commit":                 func(a rerun) { git(a.t, a.dir, "commit", "-q", "--allow-empty", "-m", "next") },
		"other uncommitted changes":         func(a rerun) { a.put("tests/s4.spec", `<testcase name="t1" time="9"/>`) },
		"is not known":                      func(a rerun) { a.remove(".git") },
		"are not the ones its record names": func(a rerun) { a.put(".vtc/earlier/results.json", "{}") },
		"its times cannot be read":          func(a rerun) { a.remove(".vtc/earlier/times.json") },
		"record that is not JSON":           func(a rerun) { a.put(".vtc/earlier/record.json", "{") },
	} {
		t.Run(want, func(t *testing.T) {
			again := shardToRerun(t)
			again.attempt("tests/s1.spec", "1")
			again.keep(again.shard)
			change(again)
			r, ran := again.attempt("", "2")
			raw, err := os.ReadFile(filepath.Join(again.dir, ".vtc", "spec-plan.json"))
			if err != nil {
				t.Fatal(err)
			}
			plan, err := spec.ParsePlan(raw)
			if err != nil {
				t.Fatal(err)
			}
			_, why, _ := strings.Cut(r.stdout, "earlier  .vtc/earlier is not used, so the whole shard runs: ")
			why, _, _ = strings.Cut(why, "\n")
			if !strings.Contains(why, want) || ran != strings.Join(plan.Shards[again.shard].Specs, " ") {
				t.Errorf("want the whole shard because %q, ran %s\n%s", want, ran, r.stdout)
			}
		})
	}
}

func TestEachAttemptKeepsAFolderOfItsOwn(t *testing.T) {
	again := shardToRerun(t)
	folder := func(shard int, attempt string) string {
		return filepath.Join(".vtc", "all", fmt.Sprintf("shard-%d-attempt-%s", shard, attempt))
	}
	upload := func(shard int, attempt string) {
		t.Helper()
		if err := os.CopyFS(filepath.Join(again.dir, folder(shard, attempt)), os.DirFS(filepath.Join(again.dir, again.record(shard)))); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want int, says string) {
		t.Helper()
		dirs, err := filepath.Glob(filepath.Join(again.dir, ".vtc", "all", "*"))
		if err != nil {
			t.Fatal(err)
		}
		if r := cli(t, again.env, append([]string{"spec", "check", ".vtc/spec-plan.json"}, dirs...)...); r.code != want || !strings.Contains(r.stdout, says) {
			t.Errorf("want exit %d and %q, got %d\n%s%s", want, says, r.code, r.stdout, r.stderr)
		}
	}
	first := again.env
	again.env = withEnv(first, "GITHUB_RUN_ATTEMPT=1")
	again.must("spec", "test", "--shard", strconv.Itoa(1-again.shard))
	upload(1-again.shard, "1")
	again.env = first
	r, _ := again.attempt("tests/s1.spec", "1")
	upload(again.shard, "1")
	check(app.ExitFail, "shard "+strconv.Itoa(again.shard)+" exited 1\n")
	if strings.Contains(r.stdout, "is not used") {
		t.Errorf("got\n%s", r.stdout)
	}
	again.put(".vtc/all/a-shard-that-died/log.txt", "")
	again.keepAll()
	if r, ran := again.attempt("tests/s1.spec", "2"); ran != "tests/s1.spec" {
		t.Errorf("the second attempt runs what failed in the first: ran %s\n%s", ran, r.stdout)
	}
	upload(again.shard, "2")
	again.keepAll()
	if r, ran := again.attempt("", "3"); ran != "tests/s1.spec" {
		t.Errorf("the third attempt runs what failed in the second: ran %s\n%s", ran, r.stdout)
	}
	upload(again.shard, "3")
	check(app.ExitOK, "earlier  3 folders of earlier attempts do not count, because later ones replaced them\n")
	dirs := []string{"spec", "times", "merge", ".vtc/all/a-shard-that-died"}
	if r := cli(t, again.env, dirs...); r.code == app.ExitOK || !strings.Contains(r.stderr, "no folder holds a times.json (fix: ") {
		t.Errorf("times of nobody: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if r := cli(t, again.env, append(dirs, folder(0, "1"), folder(1, "1"), folder(again.shard, "3"))...); r.code != app.ExitOK || !strings.Contains(r.stdout, "a-shard-that-died holds no times.json") || !strings.Contains(r.stdout, "6 specs merged") {
		t.Errorf("times: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func (a rerun) keepAll() {
	a.t.Helper()
	earlier := filepath.Join(a.dir, ".vtc", "earlier")
	if err := os.RemoveAll(earlier); err != nil {
		a.t.Fatal(err)
	}
	if err := os.CopyFS(earlier, os.DirFS(filepath.Join(a.dir, ".vtc", "all"))); err != nil {
		a.t.Fatal(err)
	}
}

func TestAnAttemptDoesNotReadTheFolderItWrites(t *testing.T) {
	again := shardToRerun(t)
	again.attempt("tests/s1.spec", "1")
	for _, earlier := range []string{again.record(again.shard), ".vtc/spec"} {
		r := cli(t, again.env, "spec", "test", "--shard", strconv.Itoa(again.shard), "--earlier", earlier)
		if r.code != app.ExitUsage || !strings.Contains(r.stderr, "is the folder that this attempt writes to (fix: ") {
			t.Errorf("--earlier %s: want exit 2 and a fix, got %d %s", earlier, r.code, r.stderr)
		}
	}
	if got := shardResults(t, filepath.Join(again.dir, again.record(again.shard))); len(got.Specs) == 0 {
		t.Error("what the attempt left must still be there")
	}
}

func TestMaxFailuresThatCannotBeKeptIsRefused(t *testing.T) {
	_, env := specProject(t, nil)
	if r := cli(t, env, "spec", "plan", "api", "--shards", "1"); r.code != app.ExitOK {
		t.Fatalf("%s%s", r.stdout, r.stderr)
	}
	for most, want := range map[string]string{"-1": "--max-failures takes a number of specs (fix: ", "one": "--max-failures takes a number of specs (fix: ", "1": "(fix: set process: spec, "} {
		if r := cli(t, env, "spec", "test", "--shard", "0", "--max-failures", most); r.code != app.ExitUsage || !strings.Contains(r.stderr, want) {
			t.Errorf("--max-failures %s: want exit 2 and %q, got %d %s", most, want, r.code, r.stderr)
		}
	}
	if r := cli(t, env, "spec", "test", "--shard", "0", "--max-failures", "0"); r.code != app.ExitOK {
		t.Errorf("--max-failures 0 asks for nothing: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestSpecCheckKeepsToTheLimitsOfTheConfiguration(t *testing.T) {
	broken := map[string]string{"tests/s1.spec": `<testcase name="t"><failure message="boom"/></testcase>`}
	for limits, c := range map[string]struct {
		code int
		want string
	}{
		"":                                      {app.ExitFail, "FAIL     shard 0 exited 1\n"},
		"max-failed: 0":                         {app.ExitFail, "FAIL     1 failed test, over the limit of 0 that max-failed sets (fix: "},
		"max-failed: 1\n          max-flaky: 0": {app.ExitOK, "allowed  1 failed test, within the limit of 1 that max-failed sets\n"},
	} {
		t.Run(limits, func(t *testing.T) {
			_, env := specProject(t, broken)
			yml := strings.Replace(specYML, "          command: sh runner.sh {results} {specs}\n", "          command: sh runner.sh {results} {specs}\n          "+limits+"\n", 1)
			if err := os.WriteFile(filepath.Join(env.Dir, "vtc.yml"), []byte(yml), 0o644); err != nil {
				t.Fatal(err)
			}
			if r := cli(t, env, "spec", "plan", "api", "--shards", "1"); r.code != app.ExitOK {
				t.Fatalf("plan: %d\n%s%s", r.code, r.stdout, r.stderr)
			}
			r := cli(t, env, append([]string{"spec", "check", ".vtc/spec-plan.json"}, shards(t, env, 1, app.ExitFail)...)...)
			if r.code != c.code || !strings.Contains(r.stdout, c.want) || !strings.Contains(r.stdout, "fail     tests/s1.spec › t: boom") {
				t.Errorf("want exit %d and %q, got %d\n%s%s", c.code, c.want, r.code, r.stdout, r.stderr)
			}
		})
	}
}

func TestAShardThatIsKilledLeavesResultsThatSaySo(t *testing.T) {
	killed := strings.Replace(specYML, "command: sh runner.sh {results} {specs}", "command: \"rmdir {results}; kill -9 $$; exit; : {specs}\"", 1)
	dir, env := specProject(t, map[string]string{"vtc.yml": killed})
	if r := cli(t, env, "spec", "plan", "api", "--shards", "1"); r.code != app.ExitOK {
		t.Fatalf("%s%s", r.stdout, r.stderr)
	}
	r := cli(t, env, append([]string{"spec", "check", ".vtc/spec-plan.json"}, shards(t, env, 1, app.ExitFail)...)...)
	if want := "shard 0: no results: the shard stopped before vtc read what the runner wrote (fix: "; r.code != app.ExitFail || !strings.Contains(r.stdout, want) {
		t.Errorf("want exit 1 and %q, got %d\n%s%s", want, r.code, r.stdout, r.stderr)
	}
	if _, short := progressOf(t, filepath.Join(dir, ".vtc", "spec", "0")); len(short) != 8 || !strings.HasPrefix(short[1], "spec not_run ") || short[7] != "end failed" {
		t.Errorf("the progress file must end: %q", short)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".vtc", "spec", "0", "results.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := spec.ReadResults(data); err != nil || got.Runner != spec.Name || *got.Shard != 0 || *got.Of != 1 || len(got.Specs) != 0 || len(got.Problems) != 1 {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestASpecShardRefusesATreeThePlanDidNotSee(t *testing.T) {
	dir, env := specProject(t, nil)
	if r := cli(t, env, "spec", "plan", "api", "--shards", "2"); r.code != app.ExitOK {
		t.Fatalf("%s%s", r.stdout, r.stderr)
	}
	if err := os.WriteFile(filepath.Join(dir, "tests", "new.spec"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	r := cli(t, env, "spec", "test", "--shard", "0", "--json=false")
	if r.code != app.ExitUsage {
		t.Errorf("an unknown flag is a usage error, got %d", r.code)
	}
	r = cli(t, env, "spec", "test", "--shard", "0")
	if r.code != app.ExitUsage || !strings.Contains(r.stderr, "1 added (first: tests/new.spec), 0 gone") || !strings.Contains(r.stderr, "(fix: ") {
		t.Errorf("got %d %s", r.code, r.stderr)
	}
	r = cli(t, env, "spec", "check", ".vtc/spec-plan.json", ".vtc/spec/0", ".vtc/spec/1")
	if r.code != app.ExitFail || !strings.Contains(r.stdout, "shard 0 has no record") {
		t.Errorf("two refused shards must fail the check: %d\n%s", r.code, r.stdout)
	}
}

func TestVtcRunSplitsSpecsAndAgreesWithTheUnsplitRun(t *testing.T) {
	for _, task := range []string{"api", "named", "classes", "filter"} {
		t.Run(task, func(t *testing.T) {
			dir, env := specProject(t, nil)
			commitAll(t, dir, ".vtc/\n")
			if r := cli(t, env, "verify"); !strings.Contains(r.stdout, "ok    "+task+": ") {
				t.Fatalf("verify: %s%s", r.stdout, r.stderr)
			}
			for _, args := range [][]string{{"run", task, "--serial", "--label", "reference"}, {"run", task, "--concurrency", "2"}} {
				if r := cli(t, env, args...); r.code != app.ExitOK {
					t.Fatalf("%v: exit %d\n%s%s", args, r.code, r.stdout, r.stderr)
				}
			}
			if r := cli(t, env, "compare"); r.code != app.ExitOK || !strings.Contains(r.stdout, "SAME") {
				t.Errorf("compare: %d\n%s%s", r.code, r.stdout, r.stderr)
			}
		})
	}
}

func TestVtcRunFailsASplitThatLosesASpec(t *testing.T) {
	_, env := specProject(t, nil)
	env = withEnv(env, "SKIPS=tests/s2.spec")
	for _, args := range [][]string{{"run", "api"}, {"run", "api", "--serial"}} {
		if r := cli(t, env, args...); r.code != app.ExitFail {
			t.Errorf("%v must fail when a spec leaves no result, got %d\n%s", args, r.code, r.stdout)
		}
	}
}

func TestAFileThatCannotBeWrittenNamesAFix(t *testing.T) {
	_, env := specProject(t, nil)
	if r := cli(t, env, "spec", "plan", "api", "--shards", "2"); r.code != app.ExitOK {
		t.Fatalf("%s%s", r.stdout, r.stderr)
	}
	for _, args := range [][]string{
		{"spec", "plan", "api", "--shards", "2", "--out", "tests"},
		{"spec", "check", "--junit", "tests", ".vtc/spec-plan.json", ".vtc/spec/0"},
		{"spec", "check", "--summary", "tests", ".vtc/spec-plan.json", ".vtc/spec/0"},
	} {
		if r := cli(t, env, args...); r.code == app.ExitOK || !strings.Contains(r.stderr, "/tests: is a directory (fix: check the permissions of that path") {
			t.Errorf("%v: got %d %s", args, r.code, r.stderr)
		}
	}
}

func TestVtcPlanOfASpecTaskNamesTheRightCommand(t *testing.T) {
	_, env := specProject(t, nil)
	if r := cli(t, env, "plan", "api", "--shards", "2"); r.code != app.ExitUsage || !strings.Contains(r.stderr, "vtc spec plan api --shards n") {
		t.Errorf("got %d %s", r.code, r.stderr)
	}
	if r := cli(t, env, "spec", "plan", "unit", "--shards", "2"); r.code != app.ExitUsage || !strings.Contains(r.stderr, "not split by specs") {
		t.Errorf("got %d %s", r.code, r.stderr)
	}
}
