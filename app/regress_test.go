package app_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/schema"
)

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0o644)
		if strings.HasPrefix(content, "#!") {
			mode = 0o755
		}
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
}

func goModule(t *testing.T, files map[string]string) (string, app.Env) {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Fatalf("this test runs the go tool, which is not on PATH: %v", err)
	}
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"go.mod": "module example.com/m\n\ngo 1.21\n"})
	writeTree(t, dir, files)
	return dir, newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off")
}

func exitOf(t *testing.T, env app.Env, args ...string) result {
	t.Helper()
	return cli(t, env, args...)
}

const passing = "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n"

func TestSplitStepIsPlannedAfterItsNeedsSoGeneratedTestsRun(t *testing.T) {
	gen := `mkdir -p r && printf 'package r\n\nimport "testing"\n\nfunc TestGen(t *testing.T) { t.Fatal("generated code broken") }\n' > r/r_test.go`
	_, env := goModule(t, map[string]string{
		"a/a_test.go":  passing,
		"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: gen\n        run: " + quoteYAML(gen) + "\n      - id: test\n        run: go test -count=1 ./...\n        needs: [gen]\n        split: {by: gotest, local: shards, shards: 2, flags: \"-count=1\"}\n",
	})
	if r := exitOf(t, env, "run", "--jobs", "2"); r.code != app.ExitFail || !strings.Contains(r.stdout, "FAIL     test#") {
		t.Fatalf("parallel: exit %d, want 1 like the serial run: the shards must see the package gen made\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func quoteYAML(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

const tagged = "//go:build integration\n\npackage p\n\nimport \"testing\"\n\nfunc TestIntegration(t *testing.T) { t.Fatal(\"integration broken\") }\n"

const twoTests = "package p\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n\nfunc TestB(t *testing.T) {}\n"

func splitTimes(t *testing.T, dir string) {
	t.Helper()
	writeTree(t, dir, map[string]string{".shinsoku/times/test.json": `{"schema":1,"step":"test","splitter":"gotest","units_ms":{"example.com/m/p":10000,"example.com/m/p TestA":5000,"example.com/m/p TestB":5000,"example.com/m/q":100}}`})
}

func TestStepEnvReachesTheListingAndTheRemainderRunsWhatNobodyListed(t *testing.T) {
	for name, yml := range map[string]string{
		"step env": "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        env: {GOFLAGS: \"-tags=integration\"}\n        split: {by: gotest, local: shards, target: 6s, min: 0s, flags: \"-count=1\", tests: true}\n",
		"gate env": "version: 1\ngates:\n  check:\n    env: {GOFLAGS: \"-tags=integration\"}\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        split: {by: gotest, local: shards, target: 6s, min: 0s, flags: \"-count=1\", tests: true}\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir, env := goModule(t, map[string]string{"p/p_test.go": twoTests, "p/tag_test.go": tagged, "q/q_test.go": "package q\n\nimport \"testing\"\n\nfunc TestQ(t *testing.T) {}\n", "shinsoku.yml": yml})
			splitTimes(t, dir)
			plan := exitOf(t, env, "plan", "--json")
			if plan.code != app.ExitOK || !strings.Contains(plan.stdout, "TestIntegration") {
				t.Fatalf("plan: %d, want the tagged test listed with the env of the step\n%s%s", plan.code, plan.stdout, plan.stderr)
			}
			serial := exitOf(t, env, "run", "--serial")
			parallel := exitOf(t, env, "run", "--jobs", "2")
			if serial.code != app.ExitFail || parallel.code != app.ExitFail {
				t.Fatalf("serial %d, parallel %d: both must fail on TestIntegration\n%s", serial.code, parallel.code, parallel.stdout)
			}
		})
	}
}

func TestCompletenessCheckFailsASplitThatDroppedAPackage(t *testing.T) {
	env := splitEnv(t, "")
	env.Registry.Executors["stream"] = streamExecutor{dropPackage: "m/c"}
	r := cli(t, env, "run", "--executor", "stream", "--jobs", "2")
	if r.code != app.ExitFail || !strings.Contains(r.stdout, "test#check") || !strings.Contains(r.stdout, "missing m/c") {
		t.Fatalf("run: %d, want the completeness check to fail the split\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestIsolatedSplitWithAllowDirtyPlansTheTreeItRuns(t *testing.T) {
	dir, env := goModule(t, map[string]string{
		"a/a_test.go":  passing,
		".gitignore":   ".shinsoku/\n",
		"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        isolate: worktree\n        split: {by: gotest, local: shards, shards: 2, flags: \"-count=1\"}\n",
	})
	git(t, dir, "init", "-q")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "init")
	writeTree(t, dir, map[string]string{"b/b_test.go": "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n"})
	if r := exitOf(t, env, "run", "--allow-dirty", "--jobs", "2"); r.code != app.ExitOK {
		t.Fatalf("run --allow-dirty: %d, want 0: the plan must list HEAD, which the shards run\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestTwoCancelledRunsCompareDiff(t *testing.T) {
	dir := setup(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var names []string
	for range 2 {
		var out, errOut strings.Builder
		app.Run(ctx, newEnv(t, dir), []string{"run", "--json"}, &out, &errOut)
		names = append(names, runReport(t, result{stdout: out.String()}).Name)
	}
	cmp := cli(t, newEnv(t, dir), "compare", names[0], names[1])
	if cmp.code != app.ExitFail || !strings.Contains(cmp.stdout, "was cancelled") {
		t.Fatalf("compare of two cancelled runs: %d, want DIFF\n%s", cmp.code, cmp.stdout)
	}
}

func TestCompareRefusesRunsOfDifferentTrees(t *testing.T) {
	dir := isolatedRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "shinsoku.yml"), []byte("version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: test -f tracked.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "commit", "-q", "-am", "plain gate")
	first := runReport(t, cli(t, newEnv(t, dir), "run", "--serial", "--json"))
	writeTree(t, dir, map[string]string{"tracked.txt": "changed\n"})
	second := runReport(t, cli(t, newEnv(t, dir), "run", "--json"))
	cmp := cli(t, newEnv(t, dir), "compare", first.Name, second.Name)
	if cmp.code != app.ExitFail || !strings.Contains(cmp.stdout, "the runs saw different files") {
		t.Fatalf("compare across an edit: %d, want DIFF\n%s", cmp.code, cmp.stdout)
	}
	allowed := cli(t, newEnv(t, dir), "compare", "--allow-different-tree", first.Name, second.Name)
	if allowed.code != app.ExitOK || !strings.Contains(allowed.stdout, "note  accepted by --allow-different-tree: the runs saw different files") {
		t.Fatalf("--allow-different-tree: %d\n%s", allowed.code, allowed.stdout)
	}
}

func TestCompareRefusesASplitRunWithAnotherUnsplitCommand(t *testing.T) {
	gateWith := func(flags string) string {
		return "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test " + flags + " ./...\n        split: {by: gotest, local: shards, shards: 2, flags: \"" + flags + "\"}\n"
	}
	dir, env := goModule(t, map[string]string{"a/a_test.go": passing, "shinsoku.yml": gateWith("-count=1 -short")})
	serial := runReport(t, cli(t, env, "run", "--serial", "--json"))
	writeTree(t, dir, map[string]string{"shinsoku.yml": gateWith("-count=1")})
	parallel := runReport(t, cli(t, env, "run", "--json"))
	cmp := cli(t, env, "compare", serial.Name, parallel.Name)
	if cmp.code != app.ExitFail || !strings.Contains(cmp.stdout, "unsplit command") {
		t.Fatalf("compare with -short dropped: %d, want DIFF\n%s", cmp.code, cmp.stdout)
	}
}

func TestKeptWorktreesAndStepTempDirsLiveOutsideTheProject(t *testing.T) {
	dir := isolatedRepo(t)
	rep := runReport(t, cli(t, newEnv(t, dir), "run", "--json"))
	broken := rep.Steps[1]
	if broken.Worktree == "" || strings.HasPrefix(broken.Worktree, dir) {
		t.Fatalf("kept worktree %q must be outside the project %s", broken.Worktree, dir)
	}
	yml := "version: 1\ngates:\n  check:\n    steps:\n      - id: tmp\n        run: 'case \"$TMPDIR\" in \"$PWD\"*) exit 9;; esac; test -d \"$TMPDIR\" && touch \"$TMPDIR/x\" && (cd \"$TMPDIR\" && { pwd -W 2>/dev/null || pwd; }) > \"$PWD/tmpdir.txt\" && false'\n      - id: own\n        run: test \"$TMPDIR\" = /custom\n        env: {TMPDIR: /custom}\n"
	plain := t.TempDir()
	writeTree(t, plain, map[string]string{"shinsoku.yml": yml})
	r := cli(t, newEnv(t, plain), "run")
	if !strings.Contains(r.stdout, "FAIL     tmp") || strings.Contains(r.stdout, "exited 9") || !strings.Contains(r.stdout, "ok       own") {
		t.Fatalf("run: %s%s", r.stdout, r.stderr)
	}
	used, err := os.ReadFile(filepath.Join(plain, "tmpdir.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(strings.TrimSpace(string(used))); !os.IsNotExist(err) {
		t.Fatalf("the TMPDIR of a failed step must be removed without --keep-tmp: %v", err)
	}
	kept := cli(t, newEnv(t, plain), "run", "--keep-tmp")
	used, _ = os.ReadFile(filepath.Join(plain, "tmpdir.txt"))
	if _, err := os.Stat(hostPath(strings.TrimSpace(string(used)))); err != nil {
		t.Fatalf("--keep-tmp must keep it: %v\n%s", err, kept.stdout)
	}
}

func TestGateFilesNeverDirtyTheTree(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: \"true\"\n"})
	git(t, dir, "init", "-q")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "init")
	cli(t, newEnv(t, dir), "run")
	second := runReport(t, cli(t, newEnv(t, dir), "run", "--json"))
	if second.Git == nil || second.Git.Dirty || second.Git.Tree == "" {
		t.Fatalf("git %+v: .shinsoku must not dirty the tree, and the tree hash must be recorded", second.Git)
	}
}

func TestSplitRefusesFlagsItCannotHonour(t *testing.T) {
	for flags, want := range map[string]string{
		"-count=1 -bench=.":    "the flag -bench=.",
		"-count=1 -failfast":   "the flag -failfast",
		"-count=1 -fuzz=FuzzX": "the flag -fuzz=FuzzX",
		"-count=1 -skip=X":     "the flag -skip=X",
	} {
		t.Run(want, func(t *testing.T) {
			_, env := goModule(t, map[string]string{"a/a_test.go": passing, "shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test " + flags + " ./...\n        split: {by: gotest, local: shards, shards: 2, flags: \"" + flags + "\"}\n"})
			if r := cli(t, env, "run"); r.code != app.ExitUsage || !strings.Contains(r.stderr, want) {
				t.Fatalf("run: %d, want a configuration error naming %q\n%s%s", r.code, want, r.stdout, r.stderr)
			}
		})
	}
}

func TestCachedResultsNeverOverwriteARecordedTime(t *testing.T) {
	dir, env := goModule(t, map[string]string{
		"s/s_test.go":  "package s\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\nfunc TestSlow(t *testing.T) { time.Sleep(300 * time.Millisecond) }\n",
		"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n        split: {by: gotest, local: shards, shards: 1, allow-cached: true}\n",
	})
	for range 2 {
		if r := cli(t, env, "run", "--serial"); r.code != app.ExitOK {
			t.Fatalf("run: %d %s%s", r.code, r.stdout, r.stderr)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, ".shinsoku", "times", "test.json"))
	if err != nil {
		t.Fatal(err)
	}
	var times struct {
		Units map[string]int64 `json:"units_ms"`
	}
	if err := json.Unmarshal(data, &times); err != nil {
		t.Fatal(err)
	}
	if ms, ok := times.Units["example.com/m/s"]; !ok || ms < 300 {
		t.Fatalf("times %s: a cached replay replaced the measured time of the package", data)
	}
}

func TestTimesComeOnlyFromPassingStepsAndACorruptFileIsAWarning(t *testing.T) {
	dir, env := goModule(t, map[string]string{
		"a/a_test.go":  "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) { t.Fatal(\"no\") }\n",
		"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        split: {by: gotest, local: shards, shards: 1, flags: \"-count=1\"}\n",
	})
	if r := cli(t, env, "run", "--serial"); r.code != app.ExitFail {
		t.Fatalf("run: %d", r.code)
	}
	if _, err := os.Stat(filepath.Join(dir, ".shinsoku", "times", "test.json")); !os.IsNotExist(err) {
		t.Fatalf("a failed step recorded times: %v", err)
	}
	writeTree(t, dir, map[string]string{".shinsoku/times/test.json": "{not json"})
	if p := cli(t, env, "plan"); p.code != app.ExitOK || !strings.Contains(p.stdout+p.stderr, "corrupt times file") {
		t.Fatalf("plan with a corrupt times file: %d\n%s%s", p.code, p.stdout, p.stderr)
	}
}

func TestCommandNotFoundInAWorktreeNamesTheCleanCheckout(t *testing.T) {
	dir := isolatedRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "shinsoku.yml"), []byte("version: 1\ngates:\n  check:\n    steps:\n      - id: iso\n        run: .bin/tool\n        isolate: worktree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "commit", "-q", "-am", "tool")
	rep := runReport(t, cli(t, newEnv(t, dir), "run", "--json"))
	if s := rep.Steps[0]; s.ExitCode != 127 || !strings.Contains(s.Reason, "clean checkout of HEAD") {
		t.Fatalf("step %+v", s)
	}
}

func TestWrapperCommandTemplateSplitsAndComparesSame(t *testing.T) {
	wrapper := "#!/bin/sh\nset -e\n[ \"$1\" = --all ] && shift\npkgs=\nwhile [ \"$1\" != -- ]; do pkgs=\"$pkgs $1\"; shift; done\nshift\nexec go test \"$@\" $pkgs\n"
	_, env := goModule(t, map[string]string{
		".bin/vxtest":  wrapper,
		"a/a_test.go":  passing,
		"b/b_test.go":  "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n",
		"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: .bin/vxtest --all ./... -- -count=1\n        split: {by: gotest, local: shards, shards: 2, flags: \"-count=1\", command: \".bin/vxtest --all {packages} -- {flags}\"}\n",
	})
	commitAll(t, env.Dir, ".shinsoku/\n")
	serial := runReport(t, cli(t, env, "run", "--serial", "--json"))
	parallel := runReport(t, cli(t, env, "run", "--json"))
	if serial.Status != schema.StatusPassed || parallel.Status != schema.StatusPassed {
		t.Fatalf("serial %s, parallel %s", serial.Status, parallel.Status)
	}
	if cmp := cli(t, env, "compare", serial.Name, parallel.Name); cmp.code != app.ExitOK || !strings.Contains(cmp.stdout, "2 tests agree") {
		t.Fatalf("compare: %d\n%s", cmp.code, cmp.stdout)
	}
	bad := "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: .bin/vxtest ./...\n        split: {by: gotest, local: shards, shards: 2, flags: \"-count=1\", command: \".bin/vxtest {packages}\"}\n"
	writeTree(t, env.Dir, map[string]string{"shinsoku.yml": bad})
	if r := cli(t, env, "run"); r.code != app.ExitUsage || !strings.Contains(r.stderr, "without both {flags} and {packages}") {
		t.Fatalf("template without {flags}: %d %s", r.code, r.stderr)
	}
}

func TestCommittedTimesNeverChangeTheTreeHash(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"shinsoku.yml":              "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: \"true\"\n",
		".shinsoku/times/test.json": `{"schema":1,"step":"test","splitter":"gotest","units_ms":{}}`,
	})
	git(t, dir, "init", "-q")
	git(t, dir, "add", "--force", ".")
	git(t, dir, "commit", "-q", "-m", "init")
	first := runReport(t, cli(t, newEnv(t, dir), "run", "--serial", "--json"))
	writeTree(t, dir, map[string]string{".shinsoku/times/test.json": `{"schema":1,"step":"test","splitter":"gotest","units_ms":{"m":1}}`})
	second := runReport(t, cli(t, newEnv(t, dir), "run", "--json"))
	if first.Git == nil || second.Git == nil || first.Git.Tree != second.Git.Tree || second.Git.Dirty {
		t.Fatalf("git %+v vs %+v: a committed times file that shinsoku rewrote changed the tree", first.Git, second.Git)
	}
	if cmp := cli(t, newEnv(t, dir), "compare", first.Name, second.Name); cmp.code != app.ExitOK {
		t.Fatalf("compare: %d\n%s", cmp.code, cmp.stdout)
	}
}
