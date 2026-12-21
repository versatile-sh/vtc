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

const oddSpec = "tests/it's $(touch pwned) `touch pwned2`;.spec"

func specProject(t *testing.T, more map[string]string) (string, app.Env) {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{"vtc.yml": specYML, "runner.sh": specRunner, oddSpec: `<testcase name="odd" time="0.01"/>`}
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
	if r := cli(t, env, "spec", "plan", "api", "--shards", "8"); r.code != app.ExitOK || !strings.Contains(r.stdout, "balanced by file size") || !strings.Contains(r.stdout, "no spec: there are more shards than specs") {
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

func TestSpecCheckFailsWhenAShardHidesOrDropsWork(t *testing.T) {
	for name, c := range map[string]struct {
		env  string
		more map[string]string
		want string
	}{
		"a spec that did not run":     {"SKIPS=tests/s3.spec", nil, "missing tests/s3.spec"},
		"a spec nobody planned":       {"EXTRA=tests/other.spec", nil, "names no spec of this shard"},
		"a failure with exit 0":       {"HIDES=1", map[string]string{"tests/s1.spec": `<testcase name="t"><failure message="boom"/></testcase>`}, "tests/s1.spec › t: boom"},
		"a spec with no test":         {"HIDES=1", map[string]string{"tests/none.spec": ""}, "missing tests/none.spec"},
		"a file the runner cut short": {"HIDES=1", map[string]string{"tests/s1.spec": "<testcase"}, "wrote no results"},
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
	for _, task := range []string{"api", "named"} {
		t.Run(task, func(t *testing.T) {
			_, env := specProject(t, nil)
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

func TestVtcPlanOfASpecTaskNamesTheRightCommand(t *testing.T) {
	_, env := specProject(t, nil)
	if r := cli(t, env, "plan", "api", "--shards", "2"); r.code != app.ExitUsage || !strings.Contains(r.stderr, "vtc spec plan api --shards n") {
		t.Errorf("got %d %s", r.code, r.stderr)
	}
	if r := cli(t, env, "spec", "plan", "unit", "--shards", "2"); r.code != app.ExitUsage || !strings.Contains(r.stderr, "not split by spec files") {
		t.Errorf("got %d %s", r.code, r.stderr)
	}
}
