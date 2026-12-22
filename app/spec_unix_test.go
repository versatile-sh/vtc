//go:build unix

package app_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/app"
	"github.com/versatile-sh/vtc/internal/split/spec"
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
    cat "$f"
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
	return dir, newEnv(t, dir, "RUNNER_LOG="+filepath.Join(t.TempDir(), "log"), "SKIPS=", "EXTRA=", "HIDES=")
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
