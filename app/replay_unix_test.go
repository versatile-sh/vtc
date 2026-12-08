//go:build unix

package app_test

import (
	"encoding/json"
	"os"
	"path/filepath"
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

func tmpdirRepo(t *testing.T, project string) string {
	t.Helper()
	logged := func(name string) string {
		return "func " + name + "(t *testing.T) { t.Log(\"tmpdir=\" + os.TempDir()) }\n"
	}
	head := "import (\n\t\"os\"\n\t\"testing\"\n)\n\n"
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod":       "module example.com/gocache\n\ngo 1.21\n",
		"shinsoku.yml": project,
		"a/a.go":       "package a\n",
		"a/a_test.go":  "package a\n\n" + head + logged("TestA1") + logged("TestA2") + logged("TestA3"),
		"b/b.go":       "package b\n",
		"b/b_test.go":  "package b\n\n" + head + logged("TestB"),
	})
	commitAll(t, dir, ".shinsoku/\n")
	return dir
}

func tmpdirsByShard(t *testing.T, rep runJSON) map[string]map[string]bool {
	t.Helper()
	out := map[string]map[string]bool{}
	for _, s := range rep.Steps {
		data, err := os.ReadFile(filepath.Join(rep.Dir, s.Results))
		if err != nil {
			t.Fatalf("step %s: %v", s.ID, err)
		}
		for line := range strings.Lines(string(data)) {
			var e struct{ Package, Output string }
			if json.Unmarshal([]byte(line), &e) != nil {
				continue
			}
			if _, dir, ok := strings.Cut(strings.TrimSpace(e.Output), "tmpdir="); ok {
				if out[s.ID] == nil {
					out[s.ID] = map[string]bool{}
				}
				out[s.ID][e.Package+" "+dir] = true
			}
		}
	}
	return out
}

func TestShardsOfWholePackagesShareTheStepTMPDIRAndBucketsOfACutPackageDoNot(t *testing.T) {
	for _, c := range []struct {
		name  string
		split string
		same  bool
	}{
		{"whole packages", "{by: gotest, shards: 2, overhead: 1ms, flags: \"-count=1\"}", true},
		{"a cut package", "{by: gotest, shards: 2, tests: true, overhead: 1ms, flags: \"-count=1\"}", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := tmpdirRepo(t, "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 ./...\n        split: "+c.split+"\n")
			seedTimes(t, dir)
			rep := runJSONCLI(t, goCacheEnv(t, dir), "run", "--json")
			shards := tmpdirsByShard(t, rep)
			if len(shards) != 2 {
				t.Fatalf("%d shards logged a TMPDIR, want 2: %v", len(shards), shards)
			}
			var dirs []string
			for id, seen := range shards {
				var got []string
				for k := range seen {
					if pkg, d, _ := strings.Cut(k, " "); c.same || pkg == cachePackages[0] {
						got = append(got, d)
					}
				}
				if got = slices.Compact(slices.Sorted(slices.Values(got))); len(got) != 1 {
					t.Fatalf("%s saw %q, want one TMPDIR", id, got)
				}
				dirs = append(dirs, got[0])
			}
			if (dirs[0] == dirs[1]) != c.same {
				t.Fatalf("TMPDIRs %q, want equal %v: shards of whole packages share the step's TMPDIR as go test ./... does, buckets of one package keep their own", dirs, c.same)
			}
		})
	}
}
