//go:build unix

package app_test

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
)

func goTestsSince(t *testing.T, log string, run func()) int {
	t.Helper()
	if err := os.Remove(log); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	run()
	data, err := os.ReadFile(log)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for line := range strings.Lines(string(data)) {
		if strings.HasPrefix(line, "test ") {
			n++
		}
	}
	return n
}

func replayRun(t *testing.T, env app.Env, log string) (int, map[string]bool, []string) {
	t.Helper()
	var verdicts map[string]bool
	var commands []string
	n := goTestsSince(t, log, func() { verdicts, commands = runVerdicts(t, runJSONCLI(t, env, "run", "--json")) })
	return n, verdicts, commands
}

func TestAStepGoReplayedWhollyLastRunStartsExactlyOneGoTest(t *testing.T) {
	yml := "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n        split: {by: gotest, shards: 2, overhead: 1ms}\n"
	dir := goCacheRepo(t, yml)
	seedTimes(t, dir)
	log := spawnLog(t)
	env := goCacheEnv(t, dir)
	if n, _, _ := replayRun(t, env, log); n != 2 {
		t.Fatalf("run 1 started %d go test processes, want one per shard", n)
	}
	if n, _, _ := replayRun(t, env, log); n != 2 {
		t.Fatalf("run 2 started %d go test processes, want one per shard: run 1 replayed nothing", n)
	}
	n, third, commands := replayRun(t, env, log)
	if n != 1 {
		t.Fatalf("run 3 started %d go test processes (%q), want exactly one: run 2 replayed every package from go's cache", n, commands)
	}
	assertReplayed(t, "one go test", map[string]bool{cachePackages[0]: false, cachePackages[1]: false}, third)
	writeFiles(t, dir, map[string]string{"a/a.go": "package a\n\nconst Nonce = 1\n"})
	if n, _, _ := replayRun(t, env, log); n != 2 {
		t.Fatalf("after a change run 4 started %d go test processes, want the split as before: the tree is not the one go replayed", n)
	}
}

func TestAPackageThatRanIsStillCutWhileTheReplayedOnesRunTogether(t *testing.T) {
	yml := "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n        split: {by: gotest, shards: 2, tests: true, overhead: 1ms}\n"
	dir := goCacheRepo(t, yml)
	seedTimes(t, dir)
	log := spawnLog(t)
	env := goCacheEnv(t, dir)
	replayRun(t, env, log)
	replayRun(t, env, log)
	_, _, commands := replayRun(t, env, log)
	cut := slices.DeleteFunc(slices.Clone(commands), func(c string) bool {
		return !strings.Contains(c, cachePackages[0]) || (!strings.Contains(c, "-run '") && !strings.Contains(c, "-skip '"))
	})
	if len(cut) != 2 {
		t.Fatalf("shards %q: want %s still cut over both shards, since it was cut, not replayed whole", commands, cachePackages[0])
	}
	with := slices.DeleteFunc(slices.Clone(commands), func(c string) bool { return !strings.Contains(c, cachePackages[1]) })
	if len(with) != 1 {
		t.Fatalf("shards %q: want %s in one shard", commands, cachePackages[1])
	}
}
