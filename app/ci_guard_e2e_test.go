package app_test

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/app"
	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/timing"
)

func guardRepo(t *testing.T, tests bool, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	all := map[string]string{"go.mod": "module example.com/guard\n\ngo 1.21\n", "shinsoku.yml": changeProject(tests),
		"q/q_test.go": "package q\n\nimport \"testing\"\n\nfunc TestQ(t *testing.T) {}\n"}
	for name, content := range files {
		all[name] = content
	}
	for name, content := range all {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commitAll(t, dir, ".shinsoku/\n")
	return dir
}

func TestCIRefusesAShardBuiltInAnotherEnvironment(t *testing.T) {
	dir := guardRepo(t, false, map[string]string{
		"p/cgo_test.go":  "//go:build cgo\n\npackage p\n\nimport \"testing\"\n\nfunc TestCgo(t *testing.T) {}\n",
		"p/pure_test.go": "package p\n\nimport \"testing\"\n\nfunc TestPure(t *testing.T) {}\n",
	})
	mustCLI(t, newEnv(t, dir, "CGO_ENABLED=1", "GOAMD64=v1", "GOARM64=v8.0"), app.ExitOK, "plan", "test", "--shards", "2")
	p := readPlan(t, dir)
	if len(p.Identity.Commit) != 40 {
		t.Fatalf("commit %q: the plan must hold the full hash, not an abbreviation whose length varies", p.Identity.Commit)
	}
	if !strings.Contains(p.Identity.Build, "CGO_ENABLED=1") || !strings.HasPrefix(p.Identity.Tool, "shinsoku ") {
		t.Fatalf("identity %+v", p.Identity)
	}
	if !strings.Contains(strings.Join(p.Listing.Tests["example.com/guard/p"], " "), "TestCgo") {
		t.Fatalf("the plan does not list the cgo test of a whole package: %v", p.Listing.Tests)
	}
	for name, env := range map[string][]string{
		"cgo off":    {"CGO_ENABLED=0", "GOAMD64=v1", "GOARM64=v8.0"},
		"arch level": {"CGO_ENABLED=1", "GOAMD64=v3", "GOARM64=v8.2"},
	} {
		t.Run(name, func(t *testing.T) {
			r := mustCLI(t, newEnv(t, dir, env...), app.ExitUsage, "test", "--shard", "0")
			if !strings.Contains(r.stderr, "build:") || !strings.Contains(r.stderr, "pin the same Go") {
				t.Fatalf("stderr:\n%s", r.stderr)
			}
		})
	}
}

const panicOnce = `package p

import (
	"os"
	"testing"
)

func TestPanicOnce(t *testing.T) {
	mark := os.Getenv("SKEW_MARK")
	if _, err := os.Stat(mark); err != nil {
		_ = os.WriteFile(mark, nil, 0o644)
		panic("boom the first time")
	}
}

func TestLater(t *testing.T) {
	t.Fatal("a real bug the crash hid")
}
`

const testMainFails = `package p

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	m.Run()
	os.Exit(1)
}

func TestFailOnce(t *testing.T) {
	mark := os.Getenv("SKEW_MARK")
	if _, err := os.Stat(mark); err != nil {
		_ = os.WriteFile(mark, nil, 0o644)
		t.Fatal("first run fails")
	}
}
`

func dieLast(call string) string {
	return "package p\n\nimport (\n\t\"log\"\n\t\"os\"\n\t\"testing\"\n)\n\nvar _ = log.Print\n\nfunc TestA(t *testing.T) {}\n\n" +
		"func TestZ(t *testing.T) {\n\tmark := os.Getenv(\"SKEW_MARK\")\n\tif _, err := os.Stat(mark); err != nil {\n\t\t_ = os.WriteFile(mark, nil, 0o644)\n\t\t" +
		call + "\n\t}\n}\n"
}

const testMainLeak = `package p

import (
	"os"
	"testing"
)

var leaked bool

func TestMain(m *testing.M) {
	code := m.Run()
	if leaked {
		os.Exit(1)
	}
	os.Exit(code)
}

func TestA(t *testing.T) {
	mark := os.Getenv("SKEW_MARK")
	if _, err := os.Stat(mark); err != nil {
		_ = os.WriteFile(mark, nil, 0o644)
		t.Fatal("flaky first run")
	}
}

func TestB(t *testing.T) { leaked = true }
`

const testMainFlaky = `package p

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) { os.Exit(m.Run()) }

func TestA(t *testing.T) {
	mark := os.Getenv("SKEW_MARK")
	if _, err := os.Stat(mark); err != nil {
		_ = os.WriteFile(mark, nil, 0o644)
		t.Fatal("flaky first run")
	}
}

func TestB(t *testing.T) {}
`

func TestCIFlakyPassAcceptsAFlakyTestInAPackageWithATestMainThatPassesWhole(t *testing.T) {
	dir := guardRepo(t, false, map[string]string{"p/p_test.go": testMainFlaky})
	env := newEnv(t, dir, "SKEW_MARK="+filepath.Join(t.TempDir(), "mark"))
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "1")
	r := mustCLI(t, env, app.ExitOK, "test", "--shard", "0", "--flaky", "2", "--flaky-pass")
	if !strings.Contains(r.stdout, "PASS by --flaky-pass") {
		t.Fatalf("stdout:\n%s", r.stdout)
	}
	mustCLI(t, env, app.ExitOK, "check", ".shinsoku/plan.json", ciShardDirs(1)[0])
}

func TestCIFlakyPassNeverHidesACrashOrAFailingTestMain(t *testing.T) {
	for name, src := range map[string]string{
		"a panic kills the binary": panicOnce, "TestMain exits 1": testMainFails, "TestMain fails after a flaky test": testMainLeak,
		"a panic in the last test": dieLast(`panic("boom")`), "os.Exit in the last test": dieLast("os.Exit(1)"),
		"log.Fatal in the last test": dieLast(`log.Fatal("boom")`),
	} {
		t.Run(name, func(t *testing.T) {
			dir := guardRepo(t, false, map[string]string{"p/p_test.go": src})
			env := newEnv(t, dir, "SKEW_MARK="+filepath.Join(t.TempDir(), "mark"))
			mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "1")
			r := mustCLI(t, env, app.ExitFail, "test", "--shard", "0", "--flaky", "2", "--flaky-pass")
			if strings.Contains(r.stdout, "PASS by --flaky-pass") || !strings.Contains(r.stdout, "--flaky-pass refused") {
				t.Fatalf("stdout:\n%s", r.stdout)
			}
			c := mustCLI(t, env, app.ExitFail, "check", ".shinsoku/plan.json", ciShardDirs(1)[0])
			if strings.Contains(c.stdout, "PASS") {
				t.Fatalf("check:\n%s", c.stdout)
			}
		})
	}
}

func TestCIPassesACutPackageWhoseTestMainSkipsTheRun(t *testing.T) {
	dir := guardRepo(t, true, map[string]string{
		"slow/main_test.go": "package slow\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestMain(m *testing.M) {\n\tif os.Getenv(\"SKEW_DB\") == \"\" {\n\t\tos.Exit(0)\n\t}\n\tos.Exit(m.Run())\n}\n",
		"slow/s_test.go":    "package slow\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n\nfunc TestB(t *testing.T) {}\n\nfunc TestC(t *testing.T) {}\n",
	})
	times := timing.File{Schema: timing.Schema, Step: "test", Splitter: "gotest"}
	run := timing.Run{At: time.Unix(1, 0).UTC()}
	for _, u := range []string{"example.com/guard/slow TestA", "example.com/guard/slow TestB", "example.com/guard/slow TestC"} {
		run.Units = append(run.Units, timing.Result{Unit: u, Milliseconds: 3000, Pass: true})
	}
	run.Units = append(run.Units, timing.Result{Unit: "example.com/guard/q", Milliseconds: 10, Pass: true})
	if err := times.Record(run); err != nil {
		t.Fatal(err)
	}
	if err := timing.Write(filepath.Join(dir, ".shinsoku", "times.json"), times); err != nil {
		t.Fatal(err)
	}
	env := newEnv(t, dir)
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "3")
	if p := readPlan(t, dir); len(p.Cut) != 1 {
		t.Fatalf("cut %v, want the slow package cut", p.Cut)
	}
	for i := range 3 {
		mustCLI(t, env, app.ExitOK, "test", "--shard", fmt.Sprint(i))
	}
	mustCLI(t, env, app.ExitOK, append([]string{"check", ".shinsoku/plan.json"}, ciShardDirs(3)...)...)

	p := readPlan(t, dir)
	skipped := shardOfUnit(p, "example.com/guard/slow TestC")
	for i := range 3 {
		e := newEnv(t, dir, "SKEW_DB=1")
		if i == skipped {
			e = env
		}
		mustCLI(t, e, app.ExitOK, "test", "--shard", fmt.Sprint(i))
	}
	c := mustCLI(t, env, app.ExitFail, append([]string{"check", ".shinsoku/plan.json"}, ciShardDirs(3)...)...)
	if !strings.Contains(c.stdout, "skipped m.Run in one shard and ran tests in another") {
		t.Fatalf("a cut package that ran its tests in some shards only passed the check:\n%s", c.stdout)
	}
}

func shardOfUnit(p ci.Plan, unit string) int {
	for _, s := range p.Shards {
		if slices.Contains(s.Units, unit) {
			return s.Index
		}
	}
	return -1
}

func TestCITimesMergeSkipsInputsItCannotUse(t *testing.T) {
	dir := guardRepo(t, false, nil)
	env := newEnv(t, dir)
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "1")
	mustCLI(t, env, app.ExitOK, "test", "--shard", "0")
	other := timing.File{Schema: timing.Schema, Step: "integration", Splitter: "gotest"}
	if err := other.Record(timing.Run{At: time.Unix(1, 0).UTC(), Units: []timing.Result{{Unit: "example.com/guard/zzz", Milliseconds: 5, Pass: true}}}); err != nil {
		t.Fatal(err)
	}
	if err := timing.Write(filepath.Join(dir, "other.json"), other); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "torn.json"), []byte(`{"schema": 2, "units": {`), 0o644); err != nil {
		t.Fatal(err)
	}
	r := mustCLI(t, env, app.ExitOK, "times", "merge", "missing.json", "torn.json", "other.json", ciShardDirs(1)[0])
	for _, want := range []string{"skipped missing.json", "skipped torn.json", `skipped other.json: timings of task "integration"`} {
		if !strings.Contains(r.stderr, want) {
			t.Fatalf("stderr lacks %q:\n%s", want, r.stderr)
		}
	}
	st := storedTimes(t, dir)
	if _, ok := st.Units["example.com/guard/zzz"]; ok || st.Step != "test" {
		t.Fatalf("merged the timings of another task: step %q units %v", st.Step, st.Units)
	}

	if err := os.WriteFile(filepath.Join(dir, ".shinsoku", "times.json"), []byte(`{"schema": 2, "units": {`), 0o644); err != nil {
		t.Fatal(err)
	}
	p := mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "1")
	if !strings.Contains(p.stderr, "cannot be read, planning without timings") {
		t.Fatalf("a truncated cache:\n%s", p.stderr)
	}
	if err := timing.Write(filepath.Join(dir, ".shinsoku", "times.json"), other); err != nil {
		t.Fatal(err)
	}
	p = mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "1")
	if !strings.Contains(p.stderr, `timings of task "integration"`) {
		t.Fatalf("the cache of another task:\n%s", p.stderr)
	}
}

func planMallocs(t *testing.T, packages int) (uint64, int) {
	t.Helper()
	files := map[string]string{}
	for i := range packages {
		pkg := fmt.Sprintf("p%02d/q%04d", i/100, i)
		name := filepath.Base(pkg)
		files[pkg+"/"+name+"_test.go"] = "package " + name + "\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n"
	}
	dir := guardRepo(t, true, files)
	env := newEnv(t, dir)
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "8")
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "8")
	runtime.ReadMemStats(&after)
	return after.Mallocs - before.Mallocs, len(readPlan(t, dir).Listing.Packages)
}

func TestCIPlansTwoThousandPackagesAllocatesLinearlyWithinBudget(t *testing.T) {
	small, listedSmall := planMallocs(t, 200)
	large, listed := planMallocs(t, 2000)
	t.Logf("201 packages: %d mallocs; 2,001 packages: %d mallocs", small, large)
	if listedSmall != 201 || listed != 2001 {
		t.Fatalf("listed %d and %d packages, want 201 and 2001", listedSmall, listed)
	}
	if limit := uint64(300_000); large > limit {
		t.Fatalf("planning 2,001 packages made %d allocations, the budget is %d", large, limit)
	}
	if large > 12*small {
		t.Fatalf("10x the packages cost %.1fx the allocations, want at most 12x", float64(large)/float64(small))
	}
}
