package app_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/flaky"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
	"github.com/versatile-sh/shinsoku/split/ci"
)

type listingSelector struct{ fakeSelector }

func (listingSelector) Packages(context.Context, port.Step, string, []string) ([]string, error) {
	return []string{"m/a", "m/b", "m/c", "m/d", "m/e"}, nil
}

func planEnv(t *testing.T) app.Env {
	t.Helper()
	env, _ := selectEnv(t, selectProject, []string{"a/a.go"}, []string{"m/a"})
	times := `{"schema":1,"step":"test","splitter":"gotest","units_ms":{"m/a":100000,"m/b":60000,"m/c":50000,"m/d":40000,"m/e":30000}}`
	if err := os.MkdirAll(filepath.Join(env.Dir, ".shinsoku", "times"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(env.Dir, ".shinsoku", "times", "test.json"), []byte(times), 0o644); err != nil {
		t.Fatal(err)
	}
	env.Environ = append(env.Environ, "NO_COLOR=1")
	return env
}

func TestPlanShowsEachShardWithItsSpread(t *testing.T) {
	env := planEnv(t)
	r := cli(t, env, "plan")
	if r.code != app.ExitOK {
		t.Fatalf("plan: %d %s", r.code, r.stderr)
	}
	want := `test: 3 shards, slowest 1m40s, fastest 1m30s, spread 10.0s (10%)
SHARD    UNITS    EST  VS MEAN  FIRST UNITS
test#01      1  1m40s      +7%  m/a
test#02      2  1m30s      -3%  m/b m/e
test#03      2  1m30s      -3%  m/c m/d
`
	if !strings.HasSuffix(r.stdout, "\n"+want) {
		t.Fatalf("plan:\n%s", r.stdout)
	}
	var out struct {
		Shards []struct {
			ID         string   `json:"id"`
			SplitOf    string   `json:"split_of"`
			EstimateMS int64    `json:"estimate_ms"`
			Units      []string `json:"units"`
		} `json:"shards"`
	}
	if err := json.Unmarshal([]byte(cli(t, env, "plan", "--json").stdout), &out); err != nil || len(out.Shards) != 3 || out.Shards[0].EstimateMS != 100000 || len(out.Shards[1].Units) != 2 {
		t.Fatalf("json: %v %+v", err, out)
	}
}

type gitRepo struct{ fakeRepo }

func (gitRepo) IsRepo(context.Context, string) bool { return true }

func doctorProbes(env app.Env) *app.Probes {
	return &app.Probes{
		GoVersion: func(context.Context) (string, error) { return "go version go1.27.3 linux/amd64", nil },
		GoEnv: func(_ context.Context, key string) (string, error) {
			return map[string]string{"GOFLAGS": "-mod=vendor", "GOCACHE": filepath.Join(env.Temp, "gocache")}[key], nil
		},
		ReadFile: func(path string) ([]byte, error) {
			if path == "/sys/fs/cgroup/cpu.max" {
				return []byte("200000 100000\n"), nil
			}
			return []byte("8589934592\n"), nil
		},
		FreeBytes: func(string) (uint64, bool) { return 40 << 30, true },
	}
}

func TestDoctorReportsEveryCheckAndAFixPerProblem(t *testing.T) {
	env := planEnv(t)
	env.Registry.Repo = gitRepo{}
	env.Probes = doctorProbes(env)
	r := cli(t, env, "doctor")
	got := filepath.ToSlash(strings.ReplaceAll(r.stdout, env.Temp, "TMP"))
	want := `CHECK    STATUS  DETAIL
go       ok      go1.27.3 linux/amd64
GOFLAGS  warn    -mod=vendor
GOCACHE  ok      TMP/gocache writable
TMPDIR   ok      TMP writable, 40.0 GB free
state    ok      .shinsoku/ writable
cgroup   warn    CPU 2.0 cores, memory 8.0 GB
cpus     ok      4 CPUs, default concurrency 2
config   ok      1 gate, 4 steps
git      ok      inside a repository
fix GOFLAGS: GOFLAGS changes every go command and is part of the plan identity: set it the same on every machine, or unset it
fix cgroup: the quota lets 2.0 of 4 CPUs run: pass --concurrency 2, or --cpus 2.0, so steps do not queue on throttled cores
`
	if r.code != app.ExitOK || got != want {
		t.Fatalf("doctor: %d\n%s%s", r.code, got, r.stderr)
	}
}

func TestDoctorFailsWhenTheCacheCannotBeWritten(t *testing.T) {
	env := planEnv(t)
	env.Registry.Repo = gitRepo{}
	blocker := filepath.Join(env.Temp, "file")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	p := doctorProbes(env)
	p.GoEnv = func(_ context.Context, key string) (string, error) {
		return map[string]string{"GOCACHE": filepath.Join(blocker, "cache")}[key], nil
	}
	env.Probes = p
	r := cli(t, env, "doctor", "--json")
	var out struct {
		OK     bool `json:"ok"`
		Checks []struct{ Name, Status, Fix string }
	}
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil || r.code != app.ExitFail || out.OK {
		t.Fatalf("doctor: %d %v\n%s", r.code, err, r.stdout)
	}
	for _, c := range out.Checks {
		if c.Name == "GOCACHE" && (c.Status != "fail" || c.Fix == "") {
			t.Fatalf("GOCACHE: %+v", c)
		}
	}
}

func TestExplainSaysWhyAPackageRunsOrIsLeftOut(t *testing.T) {
	env, _ := selectEnv(t, selectProject, []string{"a/a.go"}, []string{"m/a"})
	env.Registry.Selectors["gotest"] = listingSelector{fakeSelector{units: []string{"m/a"}}}
	env.Environ = append(env.Environ, "NO_COLOR=1")
	for args, want := range map[string]string{
		"explain m/a --since main --force-selection": "m/a\n  step      test\n  next run  runs (narrowed)\n  why       gotest: 1 of 5 packages reached\n  last pass none recorded on this machine\n  last run  never recorded\n",
		"explain b --since main --force-selection":   "m/b\n  step      test\n  next run  skipped (narrowed)\n  why       gotest: 1 of 5 packages reached; not run and not passed\n  last pass none recorded on this machine\n  last run  never recorded\n",
		"explain m/c.TestX":                          "m/c TestX\n  step      test\n  next run  runs (full)\n  why       no selection narrows it, so the step runs whole\n  last pass none recorded on this machine\n  note      a test is selected with its package\n  last run  never recorded\n",
	} {
		if r := cli(t, env, strings.Fields(args)...); r.code != app.ExitOK || r.stdout != want {
			t.Fatalf("%s: %d\n%s%s", args, r.code, r.stdout, r.stderr)
		}
	}
	for args, msg := range map[string]string{"explain nope": "no package of any step matches", "explain TestX": "names a test without its package", "explain": "takes one package or test"} {
		if r := cli(t, env, strings.Fields(args)...); r.code != app.ExitUsage || !strings.Contains(r.stderr, msg) {
			t.Fatalf("%s: %d %s", args, r.code, r.stderr)
		}
	}
	var out struct {
		Package string `json:"package"`
		Steps   []struct{ Step, Outcome string }
	}
	if err := json.Unmarshal([]byte(cli(t, env, "explain", "m/b", "--json").stdout), &out); err != nil || out.Package != "m/b" || out.Steps[0].Outcome != "runs" {
		t.Fatalf("json: %v %+v", err, out)
	}
}

func writeFlakyRun(t *testing.T, dir, head, tree string, start time.Time, fail bool) {
	t.Helper()
	f := fixtureRun{start: start, head: head, wallMS: 10000, pkgA: 1, tests: []string{"TestSlow"}, failure: fail}
	if !fail {
		f.tests = append(f.tests, "TestBad")
	}
	writeInspectRun(t, dir, f)
	store := filepath.Join(dir, ".shinsoku", "runs")
	entries, _ := os.ReadDir(store)
	for _, e := range entries {
		if !strings.Contains(e.Name(), head) {
			continue
		}
		path := filepath.Join(store, e.Name(), "report.json")
		data, _ := os.ReadFile(path)
		var rep schema.Report
		if err := json.Unmarshal(data, &rep); err != nil {
			t.Fatal(err)
		}
		rep.Git.Tree = tree
		out, _ := json.Marshal(rep)
		if err := os.WriteFile(path, out, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFlakyFindsTestsThatFailedThenPassedOnOneTree(t *testing.T) {
	dir := setup(t)
	writeFlakyRun(t, dir, "aaaaaaa", "tree1", inspectNow.Add(-5*time.Hour), true)
	writeFlakyRun(t, dir, "bbbbbbb", "tree1", inspectNow.Add(-4*time.Hour), false)
	writeFlakyRun(t, dir, "ccccccc", "tree2", inspectNow.Add(-3*time.Hour), true)
	rec := ci.Record{Schema: ci.Schema, Task: "unit", Of: 1, Flaky: &flaky.Report{Verdict: flaky.VerdictFail, Tests: []flaky.Item{
		{Package: "p/b", Name: "TestRace", Label: flaky.LabelFlaky, Passed: 2, Failed: 1, Runs: 3},
		{Package: "p/b", Name: "TestBroken", Label: flaky.LabelFailing, Failed: 3, Runs: 3},
	}}}
	data, err := rec.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	shard := filepath.Join(dir, ".shinsoku", "shards", "0")
	if err := os.MkdirAll(shard, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(shard, ci.RecordFile)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	when := inspectNow.Add(-1 * time.Hour)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
	env := newEnv(t, dir, "NO_COLOR=1")
	env.Now = func() time.Time { return inspectNow }
	want := `TEST          FAILED  SOURCE  LABEL  LAST
p/b.TestRace     1/4  rerun   flaky  1h ago
p/a.TestBad      1/2  runs    -      4h ago
`
	if r := cli(t, env, "flaky"); r.code != app.ExitOK || r.stdout != want {
		t.Fatalf("flaky: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if r := cli(t, env, "flaky", "--top", "1", "--json"); !strings.Contains(r.stdout, `"p/b.TestRace"`) || strings.Contains(r.stdout, "TestBad") {
		t.Fatalf("json top 1:\n%s", r.stdout)
	}
	if r := cli(t, newEnv(t, setup(t)), "flaky"); !strings.Contains(r.stdout, "no flaky test recorded") {
		t.Fatalf("empty: %s", r.stdout)
	}
}
