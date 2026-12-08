package app_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/schema"
	"github.com/versatile-sh/shinsoku/split/ci"
	"github.com/versatile-sh/shinsoku/store/fs"
)

var inspectNow = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

type fixtureRun struct {
	start   time.Time
	head    string
	dirty   bool
	status  schema.Status
	wallMS  int64
	pkgA    float64
	tests   []string
	failure bool
}

func (f fixtureRun) stream() string {
	var b strings.Builder
	for _, name := range f.tests {
		fmt.Fprintf(&b, `{"Action":"pass","Package":"p/a","Test":%q,"Elapsed":3}`+"\n", name)
	}
	if f.failure {
		b.WriteString(`{"Action":"fail","Package":"p/a","Test":"TestBad","Elapsed":0.5}` + "\n")
	}
	fmt.Fprintf(&b, `{"Action":"pass","Package":"p/a","Elapsed":%v}`+"\n", f.pkgA)
	b.WriteString(`{"Action":"pass","Package":"p/b","Elapsed":6}` + "\n")
	return b.String()
}

func writeInspectRun(t *testing.T, dir string, f fixtureRun) {
	t.Helper()
	store := fs.Store{Root: filepath.Join(dir, ".shinsoku", "runs")}
	name := f.start.Format("20060102T150405Z") + "-" + f.head + "-parallel"
	rd, err := store.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rd.Path, "steps", "unit#01.json"), []byte(f.stream()), 0o644); err != nil {
		t.Fatal(err)
	}
	status := schema.StatusPassed
	if f.status != "" {
		status = f.status
	}
	report := schema.Report{
		Schema: schema.Version, Tool: "shinsoku", Version: app.Version, Name: rd.Name, Gate: "check", Mode: schema.ModeParallel, Jobs: 4,
		Git: &schema.Git{Head: f.head, Dirty: f.dirty}, Start: f.start, WallMS: f.wallMS, Status: status,
		Steps: []schema.StepRun{
			{ID: "build", Status: schema.StatusPassed, WallMS: 3000, UserCPUMS: 2000, SystemCPUMS: 500, PeakRSSKiB: 120 * 1024},
			{ID: "unit#01", SplitOf: "unit", Splitter: "gotest", Results: "steps/unit#01.json", Status: status, WallMS: f.wallMS - 4000, UserCPUMS: f.wallMS, SystemCPUMS: 1000, PeakRSSKiB: 300 * 1024},
		},
	}
	if err := store.Save(rd, report); err != nil {
		t.Fatal(err)
	}
}

func inspectProject(t *testing.T) app.Env {
	t.Helper()
	dir := setup(t)
	writeInspectRun(t, dir, fixtureRun{start: inspectNow.Add(-72 * time.Hour), head: "a1b2c3d", wallMS: 20000, pkgA: 4, tests: []string{"TestSlow"}})
	writeInspectRun(t, dir, fixtureRun{start: inspectNow.Add(-48 * time.Hour), head: "b2c3d4e", wallMS: 21000, pkgA: 5, tests: []string{"TestSlow"}})
	writeInspectRun(t, dir, fixtureRun{start: inspectNow.Add(-3 * time.Hour), head: "c3d4e5f", dirty: true, status: schema.StatusFailed, wallMS: 26000, pkgA: 8, tests: []string{"TestSlow", "TestFast"}, failure: true})
	env := newEnv(t, dir, "NO_COLOR=1")
	env.Now = func() time.Time { return inspectNow }
	env.Build = &app.BuildInfo{Version: "1.2.3", Commit: "0123456789ab", Date: "2026-12-01T10:00:00Z", Go: "go1.27.3", Platform: "linux/amd64"}
	return env
}

func TestVersionPrintsTheBuildAndKeepsTheShortFlag(t *testing.T) {
	env := inspectProject(t)
	want := "shinsoku 1.2.3\ncommit    0123456789ab\nbuilt     2026-12-01T10:00:00Z\ngo        go1.27.3\nplatform  linux/amd64\n"
	if r := cli(t, env, "version"); r.code != app.ExitOK || r.stdout != want {
		t.Fatalf("version: %d\n%s", r.code, r.stdout)
	}
	var b app.BuildInfo
	if err := json.Unmarshal([]byte(cli(t, env, "version", "--json").stdout), &b); err != nil || b != *env.Build {
		t.Fatalf("json: %v %+v", err, b)
	}
	if r := cli(t, env, "-v"); r.stdout != "shinsoku "+app.Version+"\n" {
		t.Fatalf("-v stays one line: %q", r.stdout)
	}
}

func TestHistoryListsRunsNewestFirst(t *testing.T) {
	env := inspectProject(t)
	want := `WHEN    REF       MODE      SHARDS   WALL    CPU  MAX RSS  VERDICT  TESTS  FAILED TESTS
3h ago  c3d4e5f+  parallel       1  26.0s  29.5s   300 MB  failed       3             1
2d ago  b2c3d4e   parallel       1  21.0s  24.5s   300 MB  passed       1             0
3d ago  a1b2c3d   parallel       1  20.0s  23.5s   300 MB  passed       1             0
`
	if r := cli(t, env, "history"); r.code != app.ExitOK || r.stdout != want {
		t.Fatalf("history: %d\n%s", r.code, r.stdout)
	}
	if r := cli(t, env, "history", "-n", "1"); strings.Count(r.stdout, "\n") != 2 {
		t.Fatalf("-n 1:\n%s", r.stdout)
	}
	var out struct {
		History []struct {
			Name    string `json:"name"`
			Verdict string `json:"verdict"`
			Tests   int    `json:"tests"`
			Failed  int    `json:"failed"`
		} `json:"history"`
	}
	if err := json.Unmarshal([]byte(cli(t, env, "history", "--json").stdout), &out); err != nil || len(out.History) != 3 || out.History[0].Failed != 1 || out.History[0].Verdict != "failed" {
		t.Fatalf("json: %v %+v", err, out)
	}
}

func TestHistoryWithoutRunsSaysHowToStart(t *testing.T) {
	env := newEnv(t, setup(t))
	if r := cli(t, env, "history"); r.code != app.ExitOK || !strings.Contains(r.stdout, "no runs recorded") {
		t.Fatalf("%d %s", r.code, r.stdout)
	}
	if r := cli(t, env, "history", "-n", "0"); r.code != app.ExitUsage {
		t.Fatalf("-n 0: %d", r.code)
	}
}

func TestTimesShowsSlowestUnitsWithTheirTrend(t *testing.T) {
	env := inspectProject(t)
	want := `KIND  NAME          WALL  PREV  TREND  LAST RUNS
pkg   p/a           8.0s  4.0s  +100%  ▁▂█
pkg   p/b           6.0s  6.0s      =  ▁▁▁
test  p/a TestFast  3.0s     -      -  ▁
`
	r := cli(t, env, "times", "--top", "3")
	if r.code != app.ExitOK || r.stdout != want {
		t.Fatalf("times: %d\n%s\n%s", r.code, r.stdout, r.stderr)
	}
	if r := cli(t, env, "times", "TestFast", "--tests"); !strings.Contains(r.stdout, "p/a TestFast") || strings.Contains(r.stdout, "TestSlow") {
		t.Fatalf("filter:\n%s", r.stdout)
	}
}

func TestTimesStepsSortByCPU(t *testing.T) {
	env := inspectProject(t)
	want := `STEP    WALL    CPU   PREV  TREND  LAST RUNS
unit   22.0s  27.0s  21.0s   +28%  ▁▂█
build   3.0s   2.5s   2.5s      =  ▁▁▁
`
	r := cli(t, env, "times", "--steps", "--sort", "cpu")
	if r.code != app.ExitOK || r.stdout != want {
		t.Fatalf("steps: %d\n%s\n%s", r.code, r.stdout, r.stderr)
	}
	var out struct {
		Times []struct {
			Name   string  `json:"name"`
			Series []int64 `json:"series_ms"`
		} `json:"times"`
	}
	if err := json.Unmarshal([]byte(cli(t, env, "times", "--steps", "--json").stdout), &out); err != nil || len(out.Times) != 2 || len(out.Times[0].Series) != 3 {
		t.Fatalf("json: %v %+v", err, out)
	}
}

func TestTimesKeepsTheMergeForm(t *testing.T) {
	env := inspectProject(t)
	for _, args := range [][]string{{"times", "merge"}, {"times", "--out", "x.json"}, {"times", "--task", "unit"}} {
		r := cli(t, env, args...)
		if r.code != app.ExitUsage || !strings.Contains(r.stderr, "needs at least one timing file") {
			t.Fatalf("%v: %d %s", args, r.code, r.stderr)
		}
	}
	if r := cli(t, env, "times", "--sort", "cpu"); r.code != app.ExitUsage || !strings.Contains(r.stderr, "--steps") {
		t.Fatalf("sort cpu: %d %s", r.code, r.stderr)
	}
}

func TestEveryCommandHelpCarriesAnExample(t *testing.T) {
	env := inspectProject(t)
	for _, name := range []string{"init", "run", "plan", "ls", "verify", "report", "compare", "shadow", "test", "times", "check", "deps", "inputs", "go-test", "playwright", "history", "version", "flaky", "explain", "doctor"} {
		r := cli(t, env, "help", name)
		if r.code != app.ExitOK || !strings.Contains(r.stdout, "\nexample:\n  $ shinsoku "+name) {
			t.Fatalf("help %s:\n%s", name, r.stdout)
		}
	}
	if h := cli(t, env, "history", "--help").stdout; !strings.Contains(h, "-n <count>") {
		t.Fatalf("a one-letter flag takes one dash:\n%s", h)
	}
}

func TestHistoryListsCIShardRecords(t *testing.T) {
	dir := setup(t)
	rec := ci.Record{Schema: ci.Schema, Task: "unit", Shard: 1, Of: 4, Identity: ci.Identity{Commit: "feedfacecafe"}, Passed: false, WallMS: 90000,
		Tests: map[string][]ci.Result{"p/a": {{Name: "TestA", Result: "pass"}, {Name: "TestB", Result: "fail"}}}, Failed: []string{"p/a.TestB"}}
	data, err := rec.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	shard := filepath.Join(dir, ".shinsoku", "shards", "1")
	if err := os.MkdirAll(shard, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(shard, ci.RecordFile)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	when := inspectNow.Add(-2 * time.Hour)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatal(err)
	}
	env := newEnv(t, dir, "NO_COLOR=1")
	env.Now = func() time.Time { return inspectNow }
	want := `WHEN    REF      MODE       SHARDS   WALL  CPU  MAX RSS  VERDICT  TESTS  FAILED TESTS
2h ago  feedfac  shard 2/4       1  1m30s    -        -  failed       2             1
`
	if r := cli(t, env, "history"); r.stdout != want {
		t.Fatalf("history:\n%s", r.stdout)
	}
}
