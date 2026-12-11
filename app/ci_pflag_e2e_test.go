package app_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
)

const pFlagProject = "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 -p 1 ./...\n        split: {by: gotest, shards: 2, flags: \"-count=1 -p 1\"}\n"

func pFlagRepo(t *testing.T) (string, app.Env) {
	t.Helper()
	dir, env := goModule(t, map[string]string{
		"a/a_test.go":  passing,
		"b/b_test.go":  "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n",
		"shinsoku.yml": pFlagProject,
	})
	commitAll(t, dir, ".shinsoku/\n")
	return dir, env
}

func TestCIShardsKeepThePackageLimitOfTheStep(t *testing.T) {
	dir, env := pFlagRepo(t)
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2")
	if got := readPlan(t, dir).Identity.Flags; got != "-count=1 -p 1" {
		t.Fatalf("plan identity flags %q, want the -p recorded", got)
	}
	shards := ciShardDirs(2)
	for i := range shards {
		mustCLI(t, env, app.ExitOK, "test", "--shard", strconv.Itoa(i))
	}
	ok := mustCLI(t, env, app.ExitOK, append([]string{"check", ".shinsoku/plan.json"}, shards...)...)
	if !strings.Contains(ok.stdout, "PASS: every planned unit ran exactly once") {
		t.Fatalf("check output:\n%s", ok.stdout)
	}
}

func TestSingleMachineRunStillRefusesThePackageLimit(t *testing.T) {
	_, env := pFlagRepo(t)
	r := cli(t, env, "run")
	if r.code != app.ExitUsage || !strings.Contains(r.stderr, "-p") {
		t.Fatalf("exit %d, want the -p refusal:\n%s%s", r.code, r.stdout, r.stderr)
	}
}
