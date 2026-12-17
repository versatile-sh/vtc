package app_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/app"
	gotestsplit "github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

const oneSplitStep = "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        split: {by: gotest, local: shards, shards: 2, flags: \"-count=1\"}\n"

func serialThenParallel(t *testing.T, env app.Env) (serial, parallel runJSON, cmp result) {
	t.Helper()
	serial = runReport(t, cli(t, env, "run", "--serial", "--json"))
	parallel = runReport(t, cli(t, env, "run", "--jobs", "2", "--json"))
	return serial, parallel, cli(t, env, "compare", serial.Name, parallel.Name)
}

func TestAPatternMatchingNoPackageFailsInBothModes(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"a module without a package":           {},
		"a directory without a Go package":     {"empty/README": "nothing\n"},
		"every package excluded by build tags": {"p/p.go": "//go:build never\n\npackage p\n", "p/p_test.go": "//go:build never\n\npackage p\n"},
	} {
		t.Run(name, func(t *testing.T) {
			files["vtc.yml"] = oneSplitStep
			dir, env := goModule(t, files)
			commitAll(t, dir, ".vtc/\n")
			serial, parallel, cmp := serialThenParallel(t, env)
			if serial.Status != schema.StatusFailed || parallel.Status != schema.StatusFailed || cmp.code != app.ExitOK {
				t.Fatalf("serial %s, parallel %s, compare %d: both must fail as go test does\n%s", serial.Status, parallel.Status, cmp.code, cmp.stdout)
			}
		})
	}
}

func TestQuotedGOFLAGSAreRefusedBeforeAnythingRuns(t *testing.T) {
	for name, edit := range map[string]func(string, *app.Env) string{
		"in the step env": func(yml string, _ *app.Env) string {
			return strings.Replace(yml, "        split:", "        env: {GOFLAGS: \"\\\"-coverprofile=c.out\\\"\"}\n        split:", 1)
		},
		"in the process env": func(yml string, env *app.Env) string {
			*env = newEnv(t, env.Dir, "GOTOOLCHAIN=local", "GOWORK=off", "GOFLAGS='-run=TestOK'")
			return yml
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir, env := goModule(t, map[string]string{"a/a_test.go": passing})
			writeTree(t, dir, map[string]string{"vtc.yml": edit(oneSplitStep, &env)})
			for _, mode := range [][]string{{"run", "--serial"}, {"run"}} {
				if r := cli(t, env, mode...); r.code != app.ExitUsage || !strings.Contains(r.stderr, "GOFLAGS") {
					t.Fatalf("%v: %d, want a refusal naming GOFLAGS\n%s%s", mode, r.code, r.stdout, r.stderr)
				}
			}
		})
	}
}

func TestASplitStepInADirectoryMadeByANeedRuns(t *testing.T) {
	dir, env := goModule(t, map[string]string{
		"a/a_test.go": passing,
		"vtc.yml":     "version: 1\ngates:\n  check:\n    steps:\n      - id: gen\n        run: mkdir -p gen && cp -r a gen/ && printf 'module example.com/gen\\n\\ngo 1.21\\n' > gen/go.mod\n      - id: test\n        needs: [gen]\n        dir: gen\n        run: go test -count=1 ./...\n        split: {by: gotest, local: shards, shards: 2, flags: \"-count=1\"}\n",
	})
	commitAll(t, dir, ".vtc/\ngen/\n")
	serial, parallel, cmp := serialThenParallel(t, env)
	if serial.Status != schema.StatusPassed || parallel.Status != schema.StatusPassed || cmp.code != app.ExitOK {
		t.Fatalf("serial %s, parallel %s, compare %d\n%s", serial.Status, parallel.Status, cmp.code, cmp.stdout)
	}
}

type fixedSplitter struct {
	gotestsplit.Splitter
	shards []string
}

func (f fixedSplitter) Plan(context.Context, port.SplitRequest) (port.SplitPlan, error) {
	var p port.SplitPlan
	for _, s := range f.shards {
		p.Shards = append(p.Shards, port.Shard{Run: []string{s}})
	}
	return p, nil
}

func (fixedSplitter) Check(context.Context, port.SplitRequest, []port.ShardResults) error {
	return nil
}

func fixedEnv(t *testing.T, dir, yml string, shards ...string) app.Env {
	t.Helper()
	writeTree(t, dir, map[string]string{"vtc.yml": yml})
	commitAll(t, dir, ".vtc/\n")
	env := newEnv(t, dir)
	env.Registry.Splitters[gotestsplit.Name] = fixedSplitter{gotestsplit.Splitter{Runner: listRunner{}}, shards}
	return env
}

func TestTheTimeoutOfASplitStepBindsAllItsShardsTogether(t *testing.T) {
	ran := filepath.Join(t.TempDir(), "ran")
	quick, slow := `: > "$VTC_RESULTS"`, `while :; do :; done`
	yml := "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        timeout: 4s\n        split: {by: gotest, local: shards, shards: 3, flags: \"-count=1\"}\n      - id: after\n        needs: [test]\n        run: \"true\"\n"
	env := fixedEnv(t, t.TempDir(), yml, quick, slow, ": > '"+ran+"'; "+slow)
	rep := runReport(t, cli(t, env, "run", "--jobs", "1", "--json"))
	got := map[string]schema.StepRun{}
	for _, s := range rep.Steps {
		got[s.ID] = s
	}
	if got["test#01"].Status != schema.StatusPassed || got["test#02"].Status != schema.StatusTimedOut || got["test#03"].Status != schema.StatusTimedOut {
		t.Fatalf("shards %+v: the second shard must be killed at 4s and the third never run", rep.Steps)
	}
	if _, err := os.Stat(ran); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the third shard ran after the deadline of all shards (%v)", err)
	}
	if !strings.Contains(got["test#03"].Reason, "the timeout of 4s for all shards of test expired") || !strings.Contains(got["after"].Reason, "needs test, which timed out") {
		t.Fatalf("reasons %q, %q", got["test#03"].Reason, got["after"].Reason)
	}
}

type failingShard struct {
	streamExecutor
	id string
}

func (f failingShard) Execute(ctx context.Context, inv port.Invocation) port.Outcome {
	out := f.streamExecutor.Execute(ctx, inv)
	if inv.Step.ID == f.id {
		out.Status, out.ExitCode = schema.StatusFailed, 1
	}
	return out
}

func TestTimesAreNotRecordedWhenAShardFails(t *testing.T) {
	env := splitEnv(t, "")
	env.Registry.Executors["stream"] = failingShard{id: "test#02"}
	if r := cli(t, env, "run", "--executor", "stream", "--jobs", "2"); r.code != app.ExitFail {
		t.Fatalf("run: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if _, err := os.Stat(filepath.Join(env.Dir, ".vtc", "times", "test.json")); !os.IsNotExist(err) {
		t.Fatalf("a split with a failed shard recorded times: %v", err)
	}
}

func TestReportAndCompareSayARunInProgressDidNotFinish(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"vtc.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: wait\n        run: while [ -n \"$HOLD\" ] && [ ! -f release ]; do sleep 0.05; done\n"})
	commitAll(t, dir, ".vtc/\nrelease\n")
	done := cli(t, newEnv(t, dir), "run", "--json")
	var wg sync.WaitGroup
	wg.Go(func() { cli(t, newEnv(t, dir, "HOLD=1"), "run", "--label", "slow") })
	defer wg.Wait()
	defer writeTree(t, dir, map[string]string{"release": ""})
	var slow string
	for deadline := time.Now().Add(10 * time.Second); slow == "" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		matches, _ := filepath.Glob(filepath.Join(dir, ".vtc", "runs", "*-slow", "report.json"))
		if len(matches) == 1 {
			slow = filepath.Base(filepath.Dir(matches[0]))
		}
	}
	if slow == "" {
		t.Fatal("the running vtc wrote no report.json")
	}
	if r := cli(t, newEnv(t, dir), "report"); r.code == app.ExitOK || !strings.Contains(r.stderr, "run "+slow+" did not finish") {
		t.Fatalf("report: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if r := cli(t, newEnv(t, dir), "compare", runReport(t, done).Name, slow); r.code != app.ExitFail || !strings.Contains(r.stdout, "run "+slow+" did not finish") {
		t.Fatalf("compare: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestCompareSeesAnotherGoEnvironment(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"vtc.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: \"true\"\n"})
	commitAll(t, dir, ".vtc/\n")
	first := runReport(t, cli(t, newEnv(t, dir, "GOFLAGS="), "run", "--serial", "--json"))
	second := runReport(t, cli(t, newEnv(t, dir, "GOFLAGS=-mod=mod"), "run", "--json"))
	if first.Inputs == "" || first.Inputs == second.Inputs {
		t.Fatalf("inputs %q and %q", first.Inputs, second.Inputs)
	}
	if cmp := cli(t, newEnv(t, dir), "compare", first.Name, second.Name); cmp.code != app.ExitFail || !strings.Contains(cmp.stdout, "another toolchain or environment") {
		t.Fatalf("compare: %d\n%s", cmp.code, cmp.stdout)
	}
}

func treeOf(t *testing.T, dir string) string {
	t.Helper()
	rep := runReport(t, cli(t, newEnv(t, dir), "run", "--json"))
	if rep.Git == nil {
		t.Fatal("no git state recorded")
	}
	return rep.Git.Tree
}

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return string(out)
}

func TestTheTreeSeesFilesTheIndexMarksUnchanged(t *testing.T) {
	for flag, tag := range map[string]string{"--skip-worktree": "S data", "--assume-unchanged": "h data"} {
		t.Run(flag, func(t *testing.T) {
			dir := t.TempDir()
			writeTree(t, dir, map[string]string{"data": "one\n", "vtc.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: cat data\n"})
			commitAll(t, dir, ".vtc/\n")
			git(t, dir, "update-index", flag, "data")
			first := treeOf(t, dir)
			writeTree(t, dir, map[string]string{"data": "two\n"})
			if second := treeOf(t, dir); first == "" || first == second {
				t.Fatalf("tree %q then %q: an edit to a %s file must change the tree", first, second, flag)
			}
			if !strings.Contains(gitOutput(t, dir, "ls-files", "-v", "data"), tag) {
				t.Fatalf("the run cleared %s in the real index", flag)
			}
		})
	}
}

func TestTheTreeCoversSymlinkTargetsOutsideTheRepository(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "repo")
	writeTree(t, root, map[string]string{"ext/target": "one\n", "repo/vtc.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: cat link\n"})
	if err := os.Symlink("../ext/target", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	commitAll(t, dir, ".vtc/\n")
	first := treeOf(t, dir)
	writeTree(t, root, map[string]string{"ext/target": "two\n"})
	if second := treeOf(t, dir); first == "" || first == second {
		t.Fatalf("tree %q then %q: an edit to the target of a symlink must change the tree", first, second)
	}
	if err := os.Symlink("../ext", filepath.Join(dir, "dirlink")); err != nil {
		t.Fatal(err)
	}
	if tree := treeOf(t, dir); tree != "" {
		t.Fatalf("tree %q: a symlink to a directory outside the repository cannot be proved", tree)
	}
}

func objectFiles(t *testing.T, dir string) []string {
	t.Helper()
	var names []string
	root := filepath.Join(dir, ".git", "objects")
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, relErr := filepath.Rel(root, p)
			if relErr != nil {
				return relErr
			}
			names = append(names, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(names)
	return names
}

func TestHashingTheTreeWritesNoObject(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"vtc.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: \"true\"\n"})
	commitAll(t, dir, ".vtc/\n")
	writeTree(t, dir, map[string]string{"untracked/big": strings.Repeat("x", 1<<20), "untracked/new": "new\n"})
	before := objectFiles(t, dir)
	if tree := treeOf(t, dir); tree == "" {
		t.Fatal("no tree hash")
	}
	if after := objectFiles(t, dir); !slices.Equal(before, after) {
		t.Fatalf("hashing the tree changed .git/objects: before %v, after %v", before, after)
	}
}

func TestADirtyNestedRepositoryCountsEveryEdit(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"vtc.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: a\n        run: \"true\"\n", "nested/file": "one\n"})
	nested := filepath.Join(dir, "nested")
	git(t, nested, "init", "-q")
	git(t, nested, "add", ".")
	git(t, nested, "commit", "-q", "-m", "nested")
	commitAll(t, dir, ".vtc/\n")
	writeTree(t, dir, map[string]string{"nested/file": "two\n"})
	first := treeOf(t, dir)
	writeTree(t, dir, map[string]string{"nested/file": "three\n"})
	if second := treeOf(t, dir); first == "" || first == second {
		t.Fatalf("tree %q then %q: a second edit inside a dirty nested repository must change the tree", first, second)
	}
}

func TestLongShardCommandsRunFromARunFolderWithASpaceAndAQuote(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a b'c")
	long := ": " + strings.Repeat("x", 40<<10) + ` && echo long-ran && : > "$VTC_RESULTS"`
	env := fixedEnv(t, dir, oneSplitStep, long)
	rep := runReport(t, cli(t, env, "run", "--json"))
	if rep.Status != schema.StatusPassed || len(rep.Steps) != 1 || !strings.HasPrefix(rep.Steps[0].Run[0], "sh '") {
		t.Fatalf("run %+v", rep.Steps)
	}
	log, err := os.ReadFile(filepath.Join(rep.Dir, rep.Steps[0].Log))
	if err != nil || !strings.Contains(string(log), "long-ran") {
		t.Fatalf("log %s (%v)", log, err)
	}
}

func TestIsolationRefusesARepositoryWithoutACommit(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"vtc.yml": isolatedProject})
	git(t, dir, "init", "-q")
	r := cli(t, newEnv(t, dir), "run")
	if r.code != app.ExitUsage || !strings.Contains(r.stderr, "needs a git repository with a commit") {
		t.Fatalf("%d\n%s", r.code, r.stderr)
	}
}

func TestAWrapperThatNarrowsRunsUnsplitInBothModes(t *testing.T) {
	wrapper := "#!/bin/sh\nset -e\nfirst=\n[ \"$1\" = --only-first ] && { first=1; shift; }\npkgs=\nwhile [ \"$1\" != -- ]; do if [ -z \"$first\" ] || [ -z \"$pkgs\" ]; then pkgs=\"$pkgs $1\"; fi; shift; done\nshift\nexec go test \"$@\" $pkgs\n"
	_, env := goModule(t, map[string]string{
		".bin/vxtest": wrapper,
		"a/a_test.go": passing,
		"b/b_test.go": "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n",
		"c/c_test.go": "package c\n\nimport \"testing\"\n\nfunc TestC(t *testing.T) {}\n",
		"vtc.yml":     "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: .bin/vxtest --only-first ./... -- -count=1\n        split: {by: gotest, local: shards, shards: 2, flags: \"-count=1\", command: \".bin/vxtest --only-first {packages} -- {flags}\"}\n",
	})
	commitAll(t, env.Dir, ".vtc/\n")
	serial := runReport(t, cli(t, env, "run", "--serial", "--json"))
	run := cli(t, env, "run", "--jobs", "2")
	parallel := runReport(t, cli(t, env, "run", "--jobs", "2", "--json"))
	cmp := cli(t, env, "compare", serial.Name, parallel.Name)
	var parts []string
	for _, s := range parallel.Steps {
		parts = append(parts, s.ID)
	}
	if serial.Status != schema.StatusPassed || parallel.Status != schema.StatusPassed || !slices.Equal(parts, []string{"test#01"}) || cmp.code != app.ExitOK || !strings.Contains(cmp.stdout, "1 part vs 1 part, 3 tests agree") {
		t.Fatalf("serial %s, parallel %s %v, compare %d: a wrapper that narrows runs unsplit, so both modes test what it selects\n%s", serial.Status, parallel.Status, parts, cmp.code, cmp.stdout)
	}
	if !strings.Contains(run.stdout, "a wrapper command runs unsplit") {
		t.Fatalf("the parallel run must say why the wrapper runs unsplit:\n%s", run.stdout)
	}
	if r := cli(t, env, "verify", "--prove", "test"); r.code != app.ExitUsage || !strings.Contains(r.stderr, "not implemented yet") {
		t.Fatalf("verify --prove: %d %s: refused until the proof record exists", r.code, r.stderr)
	}
}

func TestTheTimeoutOfASplitStepHoldsWhenFilterNarrowsIt(t *testing.T) {
	ran := filepath.Join(t.TempDir(), "ran")
	quick, slow := `: > "$VTC_RESULTS"`, `while :; do sleep 0.1; done`
	dir, env := goModule(t, map[string]string{
		"a/a_test.go": passing,
		"b/b_test.go": "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n",
		"vtc.yml":     "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        timeout: 4s\n        split: {by: gotest, local: shards, shards: 3, flags: \"-count=1\"}\n",
	})
	commitAll(t, dir, ".vtc/\n")
	env.Registry.Splitters[gotestsplit.Name] = fixedSplitter{gotestsplit.Splitter{Runner: listRunner{}}, []string{quick, slow, ": > '" + ran + "'; " + slow}}
	rep := runReport(t, cli(t, env, "run", "--filter", "./a", "--jobs", "1", "--json"))
	got := map[string]schema.StepRun{}
	for _, s := range rep.Steps {
		got[s.ID] = s
	}
	if got["test#01"].Status != schema.StatusPassed || got["test#02"].Status != schema.StatusTimedOut || got["test#03"].Status != schema.StatusTimedOut {
		t.Fatalf("shards %+v: a narrowed split keeps one deadline for all its shards", rep.Steps)
	}
	if _, err := os.Stat(ran); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the third shard ran after the deadline of all shards (%v)", err)
	}
}

func TestARefusedSplitFlagFailsFilterAndPackageListingBeforeAnyListing(t *testing.T) {
	dir, env := goModule(t, map[string]string{
		"a/a_test.go": passing,
		"vtc.yml":     "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 -newflag ./...\n        split: {by: gotest, local: shards, shards: 2, flags: \"-count=1 -newflag\"}\n",
	})
	commitAll(t, dir, ".vtc/\n")
	for _, args := range [][]string{{"run", "--filter", "./a"}, {"plan", "--filter", "./a"}, {"ls", "--packages"}} {
		if r := cli(t, env, args...); r.code != app.ExitUsage || !strings.Contains(r.stderr, "-newflag") {
			t.Fatalf("%v: %d, want a refusal naming -newflag\n%s%s", args, r.code, r.stdout, r.stderr)
		}
	}
}
