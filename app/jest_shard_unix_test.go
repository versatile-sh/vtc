//go:build unix

package app_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/split/jest"
	"github.com/versatile-sh/shinsoku/timing"
)

func countingNode(t *testing.T) (string, string) {
	t.Helper()
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	count := filepath.Join(t.TempDir(), "node-starts")
	script := "#!/bin/sh\necho start >> '" + count + "'\nexec '" + nodePath + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "node"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, count
}

func nodeStarts(t *testing.T, count string) int {
	t.Helper()
	raw, err := os.ReadFile(count)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	_ = os.Remove(count)
	return strings.Count(string(raw), "start")
}

func TestJestShardRunsInOneNodeProcessAndStillProvesExactlyOnce(t *testing.T) {
	_, dir := jestProject(t)
	bin, count := countingNode(t)
	env := newEnv(t, dir, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	env.Exe = builtShinsoku(t)

	whole := cli(t, env, "jest", "run")
	if whole.code != app.ExitFail {
		t.Fatalf("whole: %d\n%s%s", whole.code, whole.stdout, whole.stderr)
	}
	if n := nodeStarts(t, count); n != 1 {
		t.Fatalf("the whole run started node %d times, want 1 (no npx)", n)
	}
	for _, spec := range []string{"1/2", "2/2"} {
		r := cli(t, env, "jest", "run", "--shard", spec, "--level", "file")
		if r.code != app.ExitOK && r.code != app.ExitFail {
			t.Fatalf("shard %s: %d\n%s%s", spec, r.code, r.stdout, r.stderr)
		}
		if n := nodeStarts(t, count); n != 1 {
			t.Fatalf("shard %s started node %d times, want 1 (no listing pass, no npx)", spec, n)
		}
		shard := strings.SplitN(spec, "/", 2)[0]
		raw, err := os.ReadFile(filepath.Join(dir, ".shinsoku", "jest", shard, "record.json"))
		if err != nil {
			t.Fatal(err)
		}
		var rec struct {
			Invocations int `json:"invocations"`
		}
		if err := json.Unmarshal(raw, &rec); err != nil || rec.Invocations != 1 {
			t.Fatalf("shard %s record: %s %v", spec, raw, err)
		}
	}
	check := cli(t, env, "jest", "check", ".shinsoku/jest/1", ".shinsoku/jest/2")
	if check.code != app.ExitFail || !strings.Contains(check.stdout, "test files ran exactly once") {
		t.Fatalf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
	if jestLine(check.stdout, "check    ") != jestLine(whole.stdout, "check    ") {
		t.Fatalf("shards and the whole run disagree:\nwhole:\n%s\ncheck:\n%s", whole.stdout, check.stdout)
	}
}

func builtShinsoku(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "shinsoku")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", exe, "github.com/versatile-sh/shinsoku/cmd/shinsoku")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return exe
}

func TestJestShardKeepsEmptyShardsGreenButNotAnEmptySelectionOrAFailedAssign(t *testing.T) {
	env, dir := jestProject(t)
	env.Exe = builtShinsoku(t)
	empty := cli(t, env, "jest", "run", "--shard", "7/7", "--out", "out/seven")
	if empty.code != app.ExitOK {
		t.Fatalf("an empty shard of a 6-file plan: %d\n%s%s", empty.code, empty.stdout, empty.stderr)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "out", "seven", "7", "record.json"))
	if err != nil || !strings.Contains(string(raw), `"empty": true`) {
		t.Fatalf("empty shard record: %s %v", raw, err)
	}
	none := cli(t, env, "jest", "run", "--shard", "1/2", "--out", "out/none", "--", "--testPathPatterns=no-such-test")
	if none.code == app.ExitOK {
		t.Fatalf("a selection with no tests passed:\n%s%s", none.stdout, none.stderr)
	}
	failing := filepath.Join(t.TempDir(), "assign")
	if err := os.WriteFile(failing, []byte("#!/bin/sh\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	env.Exe = failing
	broken := cli(t, env, "jest", "run", "--shard", "1/2", "--out", "out/broken")
	if broken.code == app.ExitOK || !strings.Contains(broken.stdout+broken.stderr, "before it asked for the plan") {
		t.Fatalf("a failed assign: %d\n%s%s", broken.code, broken.stdout, broken.stderr)
	}
}

func TestJestShardKeepsTheListingPathWhenTheProjectConfiguresASequencer(t *testing.T) {
	_, dir := jestProject(t)
	manifest := filepath.Join(dir, "package.json")
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	configured := strings.Replace(string(raw), `"testEnvironment": "node",`, `"testEnvironment": "node", "testSequencer": "<rootDir>/seq.js",`, 1)
	if configured == string(raw) {
		t.Fatal("fixture package.json changed shape")
	}
	if err := os.WriteFile(manifest, []byte(configured), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "seq.js"), []byte("module.exports = require('@jest/test-sequencer').default;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := newEnv(t, dir)
	env.Exe = builtShinsoku(t)
	r := cli(t, env, "jest", "run", "--shard", "1/2")
	if r.code != app.ExitOK && r.code != app.ExitFail {
		t.Fatalf("shard: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if !strings.Contains(r.stdout, "files in 2 shards\n") || strings.Contains(r.stdout, "in 1 process") {
		t.Fatalf("one-process path ran with a configured sequencer:\n%s", r.stdout)
	}
}

func TestJestShardReportsEachTestOfACutFileOnceInItsJUnit(t *testing.T) {
	env, dir := jestProject(t)
	env.Exe = builtShinsoku(t)
	if whole := cli(t, env, "jest", "run", "--", "--maxWorkers=2"); whole.code != app.ExitFail {
		t.Fatalf("whole: %d\n%s%s", whole.code, whole.stdout, whole.stderr)
	}
	for _, spec := range []string{"1/2", "2/2"} {
		n := strings.SplitN(spec, "/", 2)[0]
		r := cli(t, env, "jest", "run", "--shard", spec, "--level", "test", "--cut-start", "0", "--junit", "out/shard-"+n+".xml", "--", "--maxWorkers=2")
		if r.code != app.ExitOK && r.code != app.ExitFail {
			t.Fatalf("shard %s: %d\n%s%s", spec, r.code, r.stdout, r.stderr)
		}
	}
	check := cli(t, env, "jest", "check", ".shinsoku/jest/1", ".shinsoku/jest/2", "--junit", "out/all.xml")
	if check.code != app.ExitFail {
		t.Fatalf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
	parts, err := filepath.Glob(filepath.Join(dir, ".shinsoku", "jest", "*", "junit-*.xml"))
	if err != nil || len(parts) < 3 {
		t.Fatalf("junit parts %q %v: slow.test.js was not cut", parts, err)
	}
	ran, skipped := 0, 0
	for _, part := range parts {
		r, s := slowCases(string(mustRead(t, part)))
		ran, skipped = ran+r, skipped+s
	}
	if ran != 6 || skipped != 0 {
		t.Fatalf("the 6 tests of the cut tests/slow.test.js appear %d times run and %d times skipped across the shards' JUnit", ran, skipped)
	}
	if r, s := slowCases(string(mustRead(t, filepath.Join(dir, "out", "all.xml")))); r != 6 || s != 0 {
		t.Fatalf("merged JUnit has %d run and %d skipped slow cases, want 6 and 0", r, s)
	}
}

func TestJestShardHoldingOnlyCutGroupsStillReportsEveryTestOnce(t *testing.T) {
	env, dir := jestProject(t)
	env.Exe = builtShinsoku(t)
	whole := cli(t, env, "jest", "run")
	if whole.code != app.ExitFail {
		t.Fatalf("whole: %d\n%s%s", whole.code, whole.stdout, whole.stderr)
	}
	units := []timing.Result{{Unit: "tests/slow.test.js", Milliseconds: 6000, Pass: true}}
	for i := range 6 {
		units = append(units, timing.Result{Unit: jest.TestID("tests/slow.test.js", fmt.Sprintf("slow spins %d (a+b)", i)), Milliseconds: 1000, Pass: true})
	}
	for _, f := range []string{"broken", "math", "mixed", "text", "tiny"} {
		units = append(units, timing.Result{Unit: "tests/" + f + ".test.js", Milliseconds: 10, Pass: true})
	}
	var times timing.File
	if err := times.Record(timing.Run{At: time.Unix(1, 0), Units: units}); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(times)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "times.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var records []string
	for i := 1; i <= 6; i++ {
		r := cli(t, env, "jest", "run", "--shard", fmt.Sprintf("%d/6", i), "--times", "times.json", "--level", "test", "--cut-start", "0", "--", "--maxWorkers=1")
		if r.code != app.ExitOK && r.code != app.ExitFail {
			t.Fatalf("shard %d: %d\n%s%s", i, r.code, r.stdout, r.stderr)
		}
		records = append(records, filepath.Join(".shinsoku", "jest", strconv.Itoa(i)))
	}
	var plan jest.Plan
	if err := json.Unmarshal(mustRead(t, filepath.Join(dir, ".shinsoku", "jest", "1", "plan.json")), &plan); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(plan.Shards, func(s jest.Shard) bool { return plan.EmptyShard(s.Index) && len(s.Units) > 0 }) {
		t.Fatalf("no shard holds only cut groups: %+v", plan.Shards)
	}
	check := cli(t, env, append([]string{"jest", "check"}, records...)...)
	if check.code != app.ExitFail || !strings.Contains(check.stdout, "test files ran exactly once") {
		t.Fatalf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
	if jestLine(check.stdout, "check    ") != jestLine(whole.stdout, "check    ") {
		t.Fatalf("shards and the whole run disagree:\nwhole:\n%s\ncheck:\n%s", whole.stdout, check.stdout)
	}
}

func slowCases(doc string) (ran, skipped int) {
	for _, c := range strings.Split(doc, "<testcase")[1:] {
		open, _, _ := strings.Cut(c, ">")
		if !strings.Contains(open, "spins ") {
			continue
		}
		if strings.HasSuffix(open, "/") {
			ran++
			continue
		}
		body, _, _ := strings.Cut(c, "</testcase>")
		if strings.Contains(body, "<skipped") {
			skipped++
		} else {
			ran++
		}
	}
	return ran, skipped
}

func mustGlob(t *testing.T, pattern string) []string {
	t.Helper()
	paths, err := filepath.Glob(pattern)
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

func replays(t *testing.T, stdout string) int {
	t.Helper()
	line := jestLine(stdout, "cache    ")
	if line == "" {
		return 0
	}
	var shard, n int
	if _, err := fmt.Sscanf(line, "cache    shard %d replays %d", &shard, &n); err != nil {
		t.Fatalf("cache line %q: %v", line, err)
	}
	return n
}

func TestJestShardReplaysPassingFilesAndRerunsWhatAChangedImportReaches(t *testing.T) {
	_, dir := jestProject(t)
	bin, count := countingNode(t)
	env := newEnv(t, dir, "CI=true", "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	env.Exe = builtShinsoku(t)
	run := func(label string) (int, string) {
		t.Helper()
		r := cli(t, env, "jest", "run", "--shard", "1/1", "--level", "file")
		if r.code != app.ExitFail {
			t.Fatalf("%s: %d\n%s%s", label, r.code, r.stdout, r.stderr)
		}
		if n := nodeStarts(t, count); n != 1 {
			t.Fatalf("%s started node %d times, want 1", label, n)
		}
		check := cli(t, env, "jest", "check", ".shinsoku/jest/1")
		if check.code != app.ExitFail || !strings.Contains(check.stdout, "test files ran exactly once") {
			t.Fatalf("%s check: %d\n%s%s", label, check.code, check.stdout, check.stderr)
		}
		return replays(t, r.stdout), jestLine(check.stdout, "check    ")
	}
	cold, want := run("cold")
	if cold != 0 {
		t.Fatalf("the cold run replayed %d files from an empty cache", cold)
	}
	warm, got := run("warm")
	if warm == 0 || got != want {
		t.Fatalf("warm run replayed %d files; check %q, want %q", warm, got, want)
	}
	text := filepath.Join(dir, "src", "text.js")
	f, err := os.OpenFile(text, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("\n// edited\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	edited, got := run("edited")
	if edited == 0 || edited >= warm || got != want {
		t.Fatalf("after editing src/text.js the run replayed %d files (warm %d); check %q, want %q", edited, warm, got, want)
	}
}

func TestJestAffectedRunsOnlyTheFilesAChangedModuleReachesAndPassesWhenNoneDo(t *testing.T) {
	env, dir := jestProject(t)
	env.Exe = builtShinsoku(t)
	commitAll(t, dir, "node_modules/\ncoverage/\n.shinsoku/\n")
	none := cli(t, env, "jest", "run", "--affected", "--base", "HEAD")
	if none.code != app.ExitOK || !strings.Contains(none.stdout, "affected 0 of 6 test files") {
		t.Fatalf("an unchanged tree: %d\n%s%s", none.code, none.stdout, none.stderr)
	}
	if err := os.WriteFile(filepath.Join(dir, "src", "text.js"), append(mustRead(t, filepath.Join(dir, "src", "text.js")), "\n// edited\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, spec := range []string{"1/2", "2/2"} {
		r := cli(t, env, "jest", "run", "--since", "HEAD", "--shard", spec, "--level", "file")
		if r.code != app.ExitOK || !strings.Contains(r.stdout, "affected 3 of 6 test files") {
			t.Fatalf("shard %s after editing src/text.js: %d\n%s%s", spec, r.code, r.stdout, r.stderr)
		}
	}
	check := cli(t, env, "jest", "check", ".shinsoku/jest/1", ".shinsoku/jest/2")
	if check.code != app.ExitOK || !strings.Contains(check.stdout, "test files ran exactly once") {
		t.Fatalf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
	var plan struct {
		Files []string `json:"Files"`
	}
	if err := json.Unmarshal(mustRead(t, filepath.Join(dir, ".shinsoku", "jest", "1", "plan.json")), &plan); err != nil {
		t.Fatal(err)
	}
	if want := []string{"tests/mixed.test.js", "tests/text.test.js", "tests/tiny.test.js"}; strings.Join(plan.Files, " ") != strings.Join(want, " ") {
		t.Fatalf("planned %q, want the three files that import src/text.js: %q", plan.Files, want)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestJestShardCutsTheFileThatOutweighsItsWorkersShareAndStillMatchesTheWholeRun(t *testing.T) {
	env, _ := jestProject(t)
	env.Exe = builtShinsoku(t)
	whole := cli(t, env, "jest", "run", "--", "--maxWorkers=2")
	if whole.code != app.ExitFail {
		t.Fatalf("whole: %d\n%s%s", whole.code, whole.stdout, whole.stderr)
	}
	var cut bool
	for _, spec := range []string{"1/2", "2/2"} {
		r := cli(t, env, "jest", "run", "--shard", spec, "--level", "test", "--cut-start", "0", "--", "--maxWorkers=2")
		if r.code != app.ExitOK && r.code != app.ExitFail {
			t.Fatalf("shard %s: %d\n%s%s", spec, r.code, r.stdout, r.stderr)
		}
		cut = cut || strings.Contains(r.stdout, "cut      shard")
		if strings.Contains(r.stdout, "cut      shard") && len(mustGlob(t, filepath.Join(env.Dir, ".shinsoku", "jest", strings.SplitN(spec, "/", 2)[0], "log-*.txt"))) == 0 {
			t.Fatalf("shard %s ran its groups without their own logs", spec)
		}
	}
	if !cut {
		t.Fatal("tests/slow.test.js, six times the rest, was not cut across the shards")
	}
	for _, spec := range []string{"1/2", "2/2"} {
		r := cli(t, env, "jest", "run", "--shard", spec, "--level", "test", "--cut-start", "1h", "--", "--maxWorkers=2")
		if strings.Contains(r.stdout, "cut      shard") {
			t.Fatalf("shard %s cut a file whose cut saves less than its --cut-start:\n%s", spec, r.stdout)
		}
		plan := string(mustRead(t, filepath.Join(env.Dir, ".shinsoku", "jest", strings.SplitN(spec, "/", 2)[0], "plan.json")))
		if !strings.Contains(plan, "tests/slow.test.js runs whole: cutting it saves") {
			t.Fatalf("shard %s plan has no note for the file it kept whole:\n%s", spec, plan)
		}
	}
	check := cli(t, env, "jest", "check", ".shinsoku/jest/1", ".shinsoku/jest/2")
	if check.code != app.ExitFail || !strings.Contains(check.stdout, "test files ran exactly once") {
		t.Fatalf("check: %d\n%s%s", check.code, check.stdout, check.stderr)
	}
	if jestLine(check.stdout, "check    ") != jestLine(whole.stdout, "check    ") {
		t.Fatalf("cut shards and the whole run disagree:\nwhole:\n%s\ncheck:\n%s", whole.stdout, check.stdout)
	}
}

func TestJestRunNarrowsToTheChangeByDefaultAndAllRunsEverything(t *testing.T) {
	env, dir := jestProject(t)
	env.Exe = builtShinsoku(t)
	commitAll(t, dir, "node_modules/\ncoverage/\n.shinsoku/\n")
	text := filepath.Join(dir, "src", "text.js")
	if err := os.WriteFile(text, append(mustRead(t, text), "\n// edited\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	changed := cli(t, env, "jest", "run")
	if changed.code != app.ExitOK || !strings.Contains(changed.stdout, "affected 3 of 6 test files") {
		t.Fatalf("the default run after editing src/text.js: %d\n%s%s", changed.code, changed.stdout, changed.stderr)
	}
	all := cli(t, env, "jest", "run", "--all")
	if all.code == app.ExitUsage || !strings.Contains(all.stdout, "scope    all: --all") || strings.Contains(all.stdout, "affected ") {
		t.Fatalf("--all: %d\n%s%s", all.code, all.stdout, all.stderr)
	}
	workers := cli(t, env, "jest", "run", "--workers", "1")
	if workers.code == app.ExitUsage || !strings.Contains(workers.stdout, "scope    all: --workers") || strings.Contains(workers.stdout, "affected ") {
		t.Fatalf("--workers: %d\n%s%s", workers.code, workers.stdout, workers.stderr)
	}
	env.Environ = append(env.Environ, "GITHUB_EVENT_NAME=schedule")
	scheduled := cli(t, env, "jest", "run")
	if scheduled.code == app.ExitUsage || !strings.Contains(scheduled.stdout, "scope    all: a scheduled run") || strings.Contains(scheduled.stdout, "affected ") {
		t.Fatalf("a scheduled run: %d\n%s%s", scheduled.code, scheduled.stdout, scheduled.stderr)
	}
}

func TestJestRunWithoutAGitBaseRunsEveryFileAndSaysWhy(t *testing.T) {
	env, _ := jestProject(t)
	env.Exe = builtShinsoku(t)
	r := cli(t, env, "jest", "run")
	if r.code == app.ExitUsage || !strings.Contains(r.stdout, "scope    all: no base revision") || strings.Contains(r.stdout, "affected ") {
		t.Fatalf("no repository: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	both := cli(t, env, "jest", "run", "--all", "--affected")
	if both.code != app.ExitUsage || !strings.Contains(both.stderr, "--all") {
		t.Fatalf("--all with --affected: %d\n%s", both.code, both.stderr)
	}
}
