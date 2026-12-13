package app_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/app"
	"github.com/versatile-sh/vtc/internal/report/cover"
	"github.com/versatile-sh/vtc/internal/split/ci"
	"github.com/versatile-sh/vtc/internal/timing"
)

const laneMod = "example.com/lane"

func laneProject(flags string) string {
	return "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test " + flags + " ./...\n        split: {by: gotest, local: shards, target: 1m, tests: true, overhead: 300ms, flags: \"" + flags + "\"}\n"
}

func heavyNames() []string {
	out := make([]string, 8)
	for i := range out {
		out[i] = "Test" + string(rune('A'+i))
	}
	return out
}

func heavyTests(sleep bool, fail string) string {
	var b strings.Builder
	b.WriteString("package heavy\n\nimport (\n\t\"testing\"\n")
	if sleep {
		b.WriteString("\t\"time\"\n")
	}
	b.WriteString(")\n\n")
	for _, name := range heavyNames() {
		fmt.Fprintf(&b, "func %s(t *testing.T) {\n", name)
		if sleep {
			b.WriteString("\ttime.Sleep(time.Second)\n")
		}
		if name == fail {
			b.WriteString("\tt.Fatal(\"nope\")\n")
		}
		b.WriteString("\tif Abs(1) != 1 || Abs(-1) != 1 {\n\t\tt.Fatal(Abs(1))\n\t}\n}\n\n")
	}
	return b.String()
}

func laneFiles(heavy string) map[string]string {
	return map[string]string{
		"heavy/heavy.go":        heavySrc,
		"heavy/heavy_test.go":   heavy,
		"serial/serial.go":      serialSrc,
		"serial/serial_test.go": serialTest,
		"setup/setup.go":        setupSrc,
		"setup/setup_test.go":   setupTest,
		"shared/shared.go":      sharedSrc,
		"shared/shared_test.go": sharedTest,
	}
}

const heavySrc = `package heavy

func Abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
`

const serialSrc = `package serial

func Touch() int { return 1 }
`

const serialTest = `package serial

import (
	"os"
	"testing"
)

func hold(t *testing.T) {
	t.Helper()
	if Touch() != 1 {
		t.Fatal(Touch())
	}
	f, err := os.OpenFile(os.Getenv("LANE_LOCK"), os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	t.Cleanup(func() { os.Remove(os.Getenv("LANE_LOCK")) })
}

func TestOne(t *testing.T) { hold(t) }

func TestTwo(t *testing.T) { hold(t) }
`

const setupSrc = `package setup

var Ready string

func Mark() { Ready = "up" }
`

const setupTest = `package setup

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	Mark()
	os.Exit(m.Run())
}

func TestSeesSetup(t *testing.T) {
	if Ready != "up" {
		t.Fatal(Ready)
	}
}

func TestSeesSetupToo(t *testing.T) {
	if Ready != "up" {
		t.Fatal(Ready)
	}
}
`

const sharedSrc = `package shared

var n int

func Add() int {
	n++
	return n
}
`

const sharedTest = `package shared

import "testing"

func TestAdds(t *testing.T) {
	if Add() < 1 {
		t.Fatal(n)
	}
}

func TestAddsToo(t *testing.T) {
	if Add() < 1 {
		t.Fatal(n)
	}
}
`

const boomTest = `package boom

import "testing"

func TestBoom(t *testing.T) { panic("boom") }
`

func writeLaneRepo(t *testing.T, project string, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	all := map[string]string{"go.mod": "module " + laneMod + "\n\ngo 1.21\n", "shinsoku.yml": project}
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

func seedLaneTimes(t *testing.T, dir string, units map[string]int64) {
	t.Helper()
	times := timing.File{Schema: timing.Schema, Step: "test", Splitter: "gotest"}
	run := timing.Run{At: time.Unix(1, 0).UTC()}
	names := make([]string, 0, len(units))
	for name := range units {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		run.Units = append(run.Units, timing.Result{Unit: name, Milliseconds: units[name], Pass: true})
	}
	if err := times.Record(run); err != nil {
		t.Fatal(err)
	}
	if err := timing.Write(filepath.Join(dir, ".shinsoku", "times.json"), times); err != nil {
		t.Fatal(err)
	}
}

func laneUnits(heavyMS int64, extra map[string]int64) map[string]int64 {
	units := map[string]int64{}
	for _, name := range []string{"TestOne", "TestTwo"} {
		units[laneMod+"/serial "+name] = 20
	}
	for _, name := range []string{"TestSeesSetup", "TestSeesSetupToo"} {
		units[laneMod+"/setup "+name] = 20
	}
	for _, name := range []string{"TestAdds", "TestAddsToo"} {
		units[laneMod+"/shared "+name] = 20
	}
	for _, name := range heavyNames() {
		units[laneMod+"/heavy "+name] = heavyMS
	}
	for name, ms := range extra {
		units[name] = ms
	}
	return units
}

func readShard(t *testing.T, dir, out string) ci.Record {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, out, ci.RecordFile))
	if err != nil {
		t.Fatal(err)
	}
	r, err := ci.ParseRecord(data)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func packageRows(r ci.Record) []string {
	out := make([]string, len(r.Packages))
	for i, p := range r.Packages {
		out[i] = p.Name + " " + p.Result
	}
	slices.Sort(out)
	return out
}

func packageResults(r ci.Record, name string) []string {
	var out []string
	for _, p := range r.Packages {
		if p.Name == name {
			out = append(out, p.Result)
		}
	}
	return out
}

func lanesTouching(r ci.Record, pkg string) int {
	n := 0
	for _, lane := range r.Lanes {
		for _, u := range lane.Units {
			if u == pkg || strings.HasPrefix(u, pkg+" ") {
				n++
				break
			}
		}
	}
	return n
}

func wholePackage(r ci.Record, pkg string) bool {
	n := 0
	for _, lane := range r.Lanes {
		for _, u := range lane.Units {
			if u == pkg || strings.HasPrefix(u, pkg+" ") {
				if u != pkg {
					return false
				}
				n++
			}
		}
	}
	return n == 1
}

func mergedReport(t *testing.T, env app.Env, record, junitPath, coverPath string) {
	t.Helper()
	args := []string{"check", ".shinsoku/plan.json"}
	if junitPath != "" {
		args = append(args, "--junit", junitPath)
	}
	if coverPath != "" {
		args = append(args, "--cover", coverPath)
	}
	args = append(args, record)
	ok := mustCLI(t, env, app.ExitOK, args...)
	if !strings.Contains(ok.stdout, "PASS: every planned unit ran exactly once") {
		t.Fatalf("check:\n%s", ok.stdout)
	}
}

func coveredBlocks(t *testing.T, path string) []string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p, err := cover.Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, b := range p.Blocks {
		if b.Count > 0 {
			out = append(out, fmt.Sprintf("%s:%d.%d,%d.%d %d", b.File, b.StartLine, b.StartCol, b.EndLine, b.EndCol, b.NumStmt))
		}
	}
	slices.Sort(out)
	return out
}

func refusal(stdout string) string {
	const mark = "--flaky-pass refused"
	i := strings.Index(stdout, mark)
	if i < 0 {
		return ""
	}
	rest := stdout[i:]
	if j := strings.Index(rest, ")"); j >= 0 {
		return rest[:j]
	}
	return rest
}

func TestWorkersLanesMatchOneWorker(t *testing.T) {
	dir := writeLaneRepo(t, laneProject("-count=1 -covermode=set"), laneFiles(heavyTests(false, "")))
	seedLaneTimes(t, dir, laneUnits(1000, nil))
	env := newEnv(t, dir, "LANE_LOCK="+filepath.Join(t.TempDir(), "lock"))
	p := readPlanAfter(t, env)
	heavy := laneMod + "/heavy"
	if p.Even || len(p.TestEstimatesMS[heavy]) != 8 {
		t.Fatalf("even %v estimates %v", p.Even, p.TestEstimatesMS)
	}
	mustCLI(t, env, app.ExitOK, "test", "--shard", "0", "--workers", "4", "--out", ".shinsoku/w4", "--cover")
	wide := readShard(t, dir, ".shinsoku/w4")
	if len(wide.Lanes) < 2 {
		t.Fatalf("lanes %+v", wide.Lanes)
	}
	if lanesTouching(wide, heavy) < 2 || !slices.Equal(packageResults(wide, heavy), []string{"pass"}) {
		t.Fatalf("heavy lanes %d packages %v record %+v", lanesTouching(wide, heavy), packageResults(wide, heavy), wide.Packages)
	}
	if !wholePackage(wide, laneMod+"/serial") {
		t.Fatalf("serial package was cut across lanes: %+v", wide.Lanes)
	}
	mustCLI(t, env, app.ExitOK, "test", "--shard", "0", "--workers", "1", "--out", ".shinsoku/w1", "--cover")
	one := readShard(t, dir, ".shinsoku/w1")
	if len(one.Lanes) != 1 || !one.Passed || !wide.Passed || !slices.Equal(packageRows(wide), packageRows(one)) {
		t.Fatalf("workers 4 passed %v packages %v\nworkers 1 lanes %d passed %v packages %v", wide.Passed, packageRows(wide), len(one.Lanes), one.Passed, packageRows(one))
	}
	out := t.TempDir()
	wideJUnit, oneJUnit := filepath.Join(out, "w4.xml"), filepath.Join(out, "w1.xml")
	wideCover, oneCover := filepath.Join(out, "w4.out"), filepath.Join(out, "w1.out")
	mergedReport(t, env, ".shinsoku/w4", wideJUnit, wideCover)
	mergedReport(t, env, ".shinsoku/w1", oneJUnit, oneCover)
	got, err := os.ReadFile(wideJUnit)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(oneJUnit)
	if err != nil {
		t.Fatal(err)
	}
	if normalJUnit(t, got) != normalJUnit(t, want) {
		t.Fatalf("junit:\n%s\nwant:\n%s", normalJUnit(t, got), normalJUnit(t, want))
	}
	if normalCover(t, wideCover) != normalCover(t, oneCover) {
		t.Fatalf("cover set:\n%s\nwant:\n%s", normalCover(t, wideCover), normalCover(t, oneCover))
	}
}

func TestWorkersAtomicCoverMatchesTheCoveredSet(t *testing.T) {
	dir := writeLaneRepo(t, laneProject("-count=1 -covermode=atomic"), laneFiles(heavyTests(false, "")))
	seedLaneTimes(t, dir, laneUnits(1000, nil))
	env := newEnv(t, dir, "LANE_LOCK="+filepath.Join(t.TempDir(), "lock"))
	readPlanAfter(t, env)
	mustCLI(t, env, app.ExitOK, "test", "--shard", "0", "--workers", "4", "--out", ".shinsoku/w4", "--cover")
	mustCLI(t, env, app.ExitOK, "test", "--shard", "0", "--workers", "1", "--out", ".shinsoku/w1", "--cover")
	out := t.TempDir()
	wideCover, oneCover := filepath.Join(out, "w4.out"), filepath.Join(out, "w1.out")
	mergedReport(t, env, ".shinsoku/w4", "", wideCover)
	mergedReport(t, env, ".shinsoku/w1", "", oneCover)
	if got, want := coveredBlocks(t, wideCover), coveredBlocks(t, oneCover); !slices.Equal(got, want) || len(got) == 0 {
		t.Fatalf("covered blocks %v\nwant %v", got, want)
	}
}

func TestWorkersCollapseASplitPackageToItsWorstResult(t *testing.T) {
	dir := writeLaneRepo(t, laneProject("-count=1"), laneFiles(heavyTests(false, "TestH")))
	seedLaneTimes(t, dir, laneUnits(1000, nil))
	env := newEnv(t, dir, "LANE_LOCK="+filepath.Join(t.TempDir(), "lock"))
	readPlanAfter(t, env)
	mustCLI(t, env, app.ExitFail, "test", "--shard", "0", "--workers", "4", "--out", ".shinsoku/w4")
	r := readShard(t, dir, ".shinsoku/w4")
	heavy := laneMod + "/heavy"
	if lanesTouching(r, heavy) < 2 || !slices.Equal(packageResults(r, heavy), []string{"fail"}) {
		t.Fatalf("lanes %d packages %v\n%+v", lanesTouching(r, heavy), packageResults(r, heavy), r.Lanes)
	}
}

func TestWorkersFlakyPassRefusesAPanic(t *testing.T) {
	files := laneFiles(heavyTests(false, ""))
	files["boom/boom_test.go"] = boomTest
	dir := writeLaneRepo(t, laneProject("-count=1"), files)
	seedLaneTimes(t, dir, laneUnits(1000, map[string]int64{laneMod + "/boom TestBoom": 20}))
	env := newEnv(t, dir, "LANE_LOCK="+filepath.Join(t.TempDir(), "lock"))
	readPlanAfter(t, env)
	wide := mustCLI(t, env, app.ExitFail, "test", "--shard", "0", "--workers", "4", "--flaky", "1", "--flaky-pass", "--out", ".shinsoku/w4")
	one := mustCLI(t, env, app.ExitFail, "test", "--shard", "0", "--workers", "1", "--flaky", "1", "--flaky-pass", "--out", ".shinsoku/w1")
	if refusal(wide.stdout) == "" || refusal(wide.stdout) != refusal(one.stdout) {
		t.Fatalf("workers 4:\n%s\nworkers 1:\n%s", wide.stdout, one.stdout)
	}
	boom := laneMod + "/boom"
	wrec, orec := readShard(t, dir, ".shinsoku/w4"), readShard(t, dir, ".shinsoku/w1")
	if !slices.Contains(wrec.Died, boom) || !slices.Contains(orec.Died, boom) {
		t.Fatalf("died workers 4 %v workers 1 %v", wrec.Died, orec.Died)
	}
}

func TestWorkersZeroIsUsage(t *testing.T) {
	r := mustCLI(t, newEnv(t, t.TempDir()), app.ExitUsage, "test", "--shard", "0", "--workers", "0")
	if !strings.Contains(r.stderr, "--workers takes a count of at least 1") {
		t.Fatalf("stderr:\n%s", r.stderr)
	}
}

func TestWorkersBudgetUsesFourLanes(t *testing.T) {
	files := map[string]string{"heavy/heavy.go": heavySrc, "heavy/heavy_test.go": heavyTests(false, "")}
	dir := writeLaneRepo(t, laneProject("-count=1"), files)
	units := map[string]int64{}
	for _, name := range heavyNames() {
		units[laneMod+"/heavy "+name] = 1000
	}
	seedLaneTimes(t, dir, units)
	env := newEnv(t, dir)
	readPlanAfter(t, env)
	mustCLI(t, env, app.ExitOK, "test", "--shard", "0", "--workers", "4", "--out", ".shinsoku/w4")
	r := readShard(t, dir, ".shinsoku/w4")
	plan := readPlan(t, dir)
	pkg := laneMod + "/heavy"
	var longest, total int64
	tests := 0
	for _, lane := range r.Lanes {
		var planned int64
		for _, u := range lane.Units {
			if test, ok := strings.CutPrefix(u, pkg+" "); ok {
				planned += plan.TestEstimatesMS[pkg][test]
				tests++
			}
		}
		total += planned
		longest = max(longest, planned)
	}
	if len(r.Lanes) != 4 || tests != 8 || longest != 2000 || total != 8000 {
		t.Fatalf("lanes %d tests %d longest planned %dms total %dms %+v", len(r.Lanes), tests, longest, total, r.Lanes)
	}
}

func readPlanAfter(t *testing.T, env app.Env) ci.Plan {
	t.Helper()
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "1")
	return readPlan(t, env.Dir)
}

func TestWorkersDefaultIsOneLane(t *testing.T) {
	dir := writeLaneRepo(t, laneProject("-count=1"), laneFiles(heavyTests(false, "")))
	seedLaneTimes(t, dir, laneUnits(1000, nil))
	env := newEnv(t, dir, "LANE_LOCK="+filepath.Join(t.TempDir(), "lock"))
	readPlanAfter(t, env)
	mustCLI(t, env, app.ExitOK, "test", "--shard", "0", "--out", ".shinsoku/def")
	if r := readShard(t, dir, ".shinsoku/def"); len(r.Lanes) != 1 {
		t.Fatalf("default lanes %d: %+v", len(r.Lanes), r.Lanes)
	}
}
