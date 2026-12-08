package app_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/app"
	gotestsplit "github.com/versatile-sh/shinsoku/splitter/gotest"
)

const sharedState = "package p\n\nimport \"testing\"\n\nvar touched bool\n\nfunc TestA(t *testing.T) { touched = true }\n\nfunc TestB(t *testing.T) {\n\tif touched {\n\t\tt.Fatal(\"TestA ran first in this process\")\n\t}\n}\n"

const twoSlow = "package p\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\nfunc TestA(t *testing.T) { time.Sleep(700 * time.Millisecond) }\n\nfunc TestB(t *testing.T) { time.Sleep(700 * time.Millisecond) }\n"

func overTarget(t *testing.T, dir string) {
	t.Helper()
	writeTree(t, dir, map[string]string{".shinsoku/times/test.json": `{"schema":1,"step":"test","splitter":"gotest","units_ms":{"example.com/m/p":20000,"example.com/m/p TestA":10000,"example.com/m/p TestB":10000,"example.com/m/q":100}}`})
}

func TestAPackageOverTheTargetStaysWholeSoParallelFailsLikeSerial(t *testing.T) {
	for name, c := range map[string]struct{ test, flags string }{
		"process state shared by its tests": {sharedState, "-count=1"},
		"one package timeout":               {twoSlow, "-count=1 -timeout 1s"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, env := goModule(t, map[string]string{
				"p/p_test.go":  c.test,
				"q/q_test.go":  "package q\n\nimport \"testing\"\n\nfunc TestQ(t *testing.T) {}\n",
				"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test " + c.flags + " ./...\n        split: {by: gotest, local: shards, target: 6s, min: 0s, flags: \"" + c.flags + "\"}\n",
			})
			commitAll(t, dir, ".shinsoku/\n")
			overTarget(t, dir)
			serial := cli(t, env, "run", "--serial")
			overTarget(t, dir)
			parallel := cli(t, env, "run", "--jobs", "2")
			if serial.code != app.ExitFail || parallel.code != app.ExitFail {
				t.Fatalf("serial %d, parallel %d: both must fail\n%s", serial.code, parallel.code, parallel.stdout)
			}
			plan := cli(t, env, "plan")
			if plan.code != app.ExitOK || !strings.Contains(plan.stdout, "example.com/m/p over target, whole (est 20s)") {
				t.Fatalf("plan: %d\n%s%s", plan.code, plan.stdout, plan.stderr)
			}
			if strings.Contains(plan.stdout, "to each shard") {
				t.Fatalf("a package kept whole runs under one -timeout in both modes, so the plan must not say it is per shard:\n%s", plan.stdout)
			}
		})
	}
}

func TestCuttingByTestIsOptInAndSaysWhatItAssumes(t *testing.T) {
	dir, env := goModule(t, map[string]string{
		"p/p_test.go":  "package p\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n\nfunc TestB(t *testing.T) {}\n",
		"q/q_test.go":  "package q\n\nimport \"testing\"\n\nfunc TestQ(t *testing.T) {}\n",
		"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        split: {by: gotest, local: shards, target: 6s, flags: \"-count=1\", tests: true}\n",
	})
	overTarget(t, dir)
	for _, cmd := range [][]string{{"plan"}, {"run", "--jobs", "2"}} {
		r := cli(t, env, cmd...)
		if r.code != app.ExitOK || strings.Count(r.stdout, "tests of a cut package run in separate processes") != 1 {
			t.Fatalf("%v: %d\n%s%s", cmd, r.code, r.stdout, r.stderr)
		}
	}
}

func TestAShellGOFLAGSThatASplitCannotHonourIsRefusedBeforeAnythingRuns(t *testing.T) {
	_, env := goModule(t, map[string]string{
		"a/a_test.go":  passing,
		"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        split: {by: gotest, local: shards, shards: 2, flags: \"-count=1\"}\n",
	})
	env = newEnv(t, env.Dir, "GOTOOLCHAIN=local", "GOWORK=off", "GOFLAGS=-run=TestOK")
	for _, mode := range [][]string{{"run", "--serial"}, {"run"}, {"plan"}} {
		r := cli(t, env, mode...)
		if r.code != app.ExitUsage || !strings.Contains(r.stderr, "the effective GOFLAGS") {
			t.Fatalf("%v: %d, want a refusal before anything runs\n%s%s", mode, r.code, r.stdout, r.stderr)
		}
	}
}

const fakeGo = `#!/bin/sh
case "$1" in
env) echo ;;
list)
  i=0
  while [ $i -lt 5000 ]; do
    printf 'example.com/organisation/monorepo/services/component%04d/internal\n' $i
    i=$((i+1))
  done ;;
test)
  for a in "$@"; do
    case "$a" in
    example.com/*) printf '{"Action":"pass","Package":"%s","Elapsed":0.01}\n' "$a" ;;
    ./...) "$0" list | while read -r p; do printf '{"Action":"pass","Package":"%s","Elapsed":0.01}\n' "$p"; done ;;
    esac
  done ;;
esac
`

func TestShardsOfThousandsOfPackagesStayUnderTheArgumentLimit(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, ".bin")
	writeTree(t, dir, map[string]string{
		".bin/go":      fakeGo,
		"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        split: {by: gotest, local: shards, shards: 2, flags: \"-count=1\"}\n",
	})
	if runtime.GOOS == "windows" {
		cmd := "@echo off\r\nsh \"%~dp0go\" %*\r\n"
		if err := os.WriteFile(filepath.Join(bin, "go.cmd"), []byte(cmd), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commitAll(t, dir, ".shinsoku/\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	env := newEnv(t, dir)
	serial := cli(t, env, "run", "--serial", "--json")
	parallel := cli(t, env, "run", "--json")
	if serial.code != app.ExitOK || parallel.code != app.ExitOK {
		t.Fatalf("serial %d, parallel %d: shards must run whatever the package count\n%s%s%s", serial.code, parallel.code, parallel.stdout, parallel.stderr, stepLogs(t, runReport(t, parallel)))
	}
	if steps := runReport(t, parallel).Steps; len(steps) != 2 || strings.Contains(parallel.stderr, "cannot be planned") {
		t.Fatalf("the step was not split into 2 shards and nothing else: %d steps\n%s", len(steps), parallel.stderr)
	}
	cmp := cli(t, env, "compare", runReport(t, serial).Name, runReport(t, parallel).Name)
	if cmp.code != app.ExitOK {
		t.Fatalf("compare: %d\n%s", cmp.code, cmp.stdout)
	}
}

func TestARepositoryWithoutACommitStillComparesItsFiles(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"data": "one\n", "shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: \"true\"\n"})
	git(t, dir, "init", "-q")
	first := runReport(t, cli(t, newEnv(t, dir), "run", "--serial", "--json"))
	writeTree(t, dir, map[string]string{"data": "two\n"})
	second := runReport(t, cli(t, newEnv(t, dir), "run", "--json"))
	if first.Git == nil || first.Git.Tree == "" || !strings.Contains(first.Name, "nocommit") {
		t.Fatalf("git %+v name %s: a repository without a commit still has a tree", first.Git, first.Name)
	}
	if cmp := cli(t, newEnv(t, dir), "compare", first.Name, second.Name); cmp.code != app.ExitFail {
		t.Fatalf("compare across an edit: %d\n%s", cmp.code, cmp.stdout)
	}
}

func TestNestedRepositoriesCountInTheTree(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: \"true\"\n", "nested/file": "one\n"})
	nested := filepath.Join(dir, "nested")
	git(t, nested, "init", "-q")
	git(t, nested, "add", ".")
	git(t, nested, "commit", "-q", "-m", "nested")
	commitAll(t, dir, ".shinsoku/\n")
	first := runReport(t, cli(t, newEnv(t, dir), "run", "--serial", "--json"))
	writeTree(t, dir, map[string]string{"nested/file": "two\n"})
	second := runReport(t, cli(t, newEnv(t, dir), "run", "--json"))
	if cmp := cli(t, newEnv(t, dir), "compare", first.Name, second.Name); cmp.code != app.ExitFail || !strings.Contains(cmp.stdout, "DIFF  run") {
		t.Fatalf("compare across an edit inside a nested repository: %d\n%s", cmp.code, cmp.stdout)
	}
	empty := filepath.Join(dir, "empty")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, empty, "init", "-q")
	third := runReport(t, cli(t, newEnv(t, dir), "run", "--json"))
	fourth := runReport(t, cli(t, newEnv(t, dir), "run", "--json"))
	if cmp := cli(t, newEnv(t, dir), "compare", third.Name, fourth.Name); cmp.code != app.ExitFail || !strings.Contains(cmp.stdout, "could not be hashed") {
		t.Fatalf("compare with a tree that cannot be hashed: %d\n%s", cmp.code, cmp.stdout)
	}
}

func TestRunsOutsideGitCompareDiffUnlessAllowed(t *testing.T) {
	dir := setup(t)
	a := runReport(t, cli(t, newEnv(t, dir), "run", "--serial", "--json"))
	b := runReport(t, cli(t, newEnv(t, dir), "run", "--json"))
	if cmp := cli(t, newEnv(t, dir), "compare", a.Name, b.Name); cmp.code != app.ExitFail {
		t.Fatalf("compare outside git: %d\n%s", cmp.code, cmp.stdout)
	}
	if cmp := cli(t, newEnv(t, dir), "compare", "--allow-different-tree", a.Name, b.Name); cmp.code != app.ExitOK || !strings.Contains(cmp.stdout, "note  accepted by --allow-different-tree") {
		t.Fatalf("compare --allow-different-tree: %d\n%s", cmp.code, cmp.stdout)
	}
}

func TestARunNeverRewritesTheProjectIndex(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"data": "one\n", "shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: \"true\"\n"})
	commitAll(t, dir, ".shinsoku/\n")
	cli(t, newEnv(t, dir), "run")
	if err := os.Chtimes(filepath.Join(dir, "data"), timeAgo(), timeAgo()); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	cli(t, newEnv(t, dir), "run")
	after, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("the run rewrote .git/index (%v)", err)
	}
}

func TestAnIsolatedStepOfASubdirectoryProjectRunsInTheSameSubdirectory(t *testing.T) {
	repo := t.TempDir()
	writeTree(t, repo, map[string]string{"rootfile": "x\n", "sub/shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: iso\n        run: test -f shinsoku.yml && test -f ../rootfile\n        isolate: worktree\n"})
	commitAll(t, repo, ".shinsoku/\n")
	r := cli(t, newEnv(t, filepath.Join(repo, "sub")), "run")
	if r.code != app.ExitOK {
		t.Fatalf("run: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestTimesAreNotRecordedWhenTheCompletenessCheckFails(t *testing.T) {
	env := splitEnv(t, "")
	env.Registry.Executors["stream"] = streamExecutor{dropPackage: "m/c"}
	r := cli(t, env, "run", "--executor", "stream", "--jobs", "2", "--json")
	if r.code != app.ExitFail {
		t.Fatalf("run: %d\n%s", r.code, r.stderr)
	}
	if _, err := os.Stat(filepath.Join(env.Dir, ".shinsoku", "times", "test.json")); !os.IsNotExist(err) {
		t.Fatalf("a split that failed its completeness check recorded times: %v", err)
	}
	rep := runReport(t, r)
	for _, s := range rep.Steps {
		if s.ID != "test#check" {
			continue
		}
		if _, err := os.Stat(filepath.Join(rep.Dir, s.Log)); s.Log == "" || err != nil {
			t.Fatalf("check record %+v: its log must exist (%v)", s, err)
		}
		return
	}
	t.Fatalf("no test#check record in %+v", rep.Steps)
}

type unsafeWriter struct {
	buf []byte
}

func (w *unsafeWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	return len(p), nil
}

func TestLiveLinesFromPlanningAndFromStepsNeverRace(t *testing.T) {
	env := splitEnv(t, "")
	writeTree(t, env.Dir, map[string]string{"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        split: {by: gotest, local: shards, shards: 2, flags: \"-count=1\"}\n      - id: quick\n        run: \"true\"\n"})
	env.Registry.Splitters[gotestsplit.Name] = gotestsplit.Splitter{Runner: listRunner{}}
	for range 20 {
		var out unsafeWriter
		var errOut strings.Builder
		app.Run(context.Background(), env, []string{"run", "--executor", "stream", "--jobs", "4"}, &out, &errOut)
		if !strings.Contains(string(out.buf), "split    test") {
			t.Fatalf("output %s%s", out.buf, errOut.String())
		}
	}
}

func TestThePlanningWorktreeIsRemoved(t *testing.T) {
	dir, env := goModule(t, map[string]string{
		"a/a_test.go":  passing,
		"shinsoku.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        isolate: worktree\n        split: {by: gotest, local: shards, shards: 2, flags: \"-count=1\"}\n",
	})
	commitAll(t, dir, ".shinsoku/\n")
	if r := cli(t, env, "run", "--jobs", "2"); r.code != app.ExitOK {
		t.Fatalf("run: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	out, err := exec.CommandContext(t.Context(), "git", "-C", dir, "worktree", "list", "--porcelain").Output()
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(out), "worktree "); n != 1 {
		t.Fatalf("%d worktrees left after the run:\n%s", n, out)
	}
}

func timeAgo() time.Time { return time.Now().Add(-time.Hour) }
