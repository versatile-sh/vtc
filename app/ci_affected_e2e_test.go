package app_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
	"github.com/versatile-sh/shinsoku/split/ci"
)

const affectedProject = "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        select: gotest\n        split: {by: gotest, target: 1m, flags: \"-count=1\"}\n"

func headSHA(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func affectedCycle(t *testing.T, env app.Env, base string) {
	t.Helper()
	plan := mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", strconv.Itoa(changeShards), "--affected", "--base", base, "--force-selection")
	if !strings.Contains(plan.stdout, "affected since "+base) {
		t.Fatalf("plan names no selection:\n%s", plan.stdout)
	}
	shards := ciShardDirs(changeShards)
	for i := range shards {
		mustCLI(t, env, app.ExitOK, "test", "--shard", strconv.Itoa(i))
	}
	mustCLI(t, env, app.ExitOK, append([]string{"check", ".shinsoku/plan.json"}, shards...)...)
}

func TestCIPlanAffectedPlansOnlyThePackagesTheChangeReaches(t *testing.T) {
	dir := changeRepo(t, false)
	if err := os.WriteFile(filepath.Join(dir, "shinsoku.yml"), []byte(affectedProject), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "select")
	base := headSHA(t, dir)
	env := newEnv(t, dir)

	affectedCycle(t, env, base)
	if units := planUnits(readPlan(t, dir)); len(units) != 0 {
		t.Fatalf("an unchanged tree must plan no unit: %v", units)
	}
	for i := range changeShards {
		stream, err := os.ReadFile(filepath.Join(dir, ciShardDirs(changeShards)[i], ci.StreamFile))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if len(stream) > 0 {
			t.Fatalf("empty shard %d ran go test:\n%s", i, stream)
		}
	}

	f := filepath.Join(dir, "beta", "beta_test.go")
	src, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, append(src, []byte("\nfunc TestB2(t *testing.T) {}\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "commit", "-q", "-am", "change beta")

	affectedCycle(t, env, base)
	if units := planUnits(readPlan(t, dir)); !slices.Equal(units, []string{chg + "beta"}) {
		t.Fatalf("a change to beta must plan beta alone: %v", units)
	}
}
