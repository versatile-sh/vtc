package app_test

import (
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/app"
)

const renamedPkg = "example.com/ren/big"

func renamedRepo(t *testing.T, names, body string) string {
	t.Helper()
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"go.mod": "module example.com/ren\n\ngo 1.21\n",
		"vtc.yml":         "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n        split: {by: gotest, target: 1m, tests: true}\n",
		"big/big_test.go": "package big\n\nimport \"testing\"\n\nfunc TestBig(t *testing.T) {\n\tfor _, n := range []string{" + names + "} {\n\t\tt.Run(n, func(t *testing.T) {" + body + "})\n\t}\n}\n",
	})
	commitAll(t, dir, ".vtc/\n")
	units := map[string]int64{renamedPkg: 60000, renamedPkg + " TestBig": 60000, renamedPkg + " TestBig/": 10}
	for _, n := range []string{"a", "b", "c"} {
		units[renamedPkg+" TestBig/"+n] = 20000
	}
	seedLaneTimes(t, dir, units)
	return dir
}

func TestSubtestsRenamedSinceTheirTimesWereLearnedPassAsGoTestDoes(t *testing.T) {
	env := newEnv(t, renamedRepo(t, `"x", "y", "z"`, ""))
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "3")
	if subs := readPlan(t, env.Dir).Subtests[renamedPkg]["TestBig"]; strings.Join(subs, " ") != "a b c" {
		t.Fatalf("the plan cuts TestBig into %v, want the three old names", subs)
	}
	confirmed := 0
	for _, shard := range []string{"0", "1", "2"} {
		if r := mustCLI(t, env, app.ExitOK, "test", "--shard", shard); strings.Contains(r.stderr, "renamed or removed") {
			confirmed++
		}
	}
	check := mustCLI(t, env, app.ExitOK, append([]string{"check", ".vtc/plan.json"}, ciShardDirs(3)...)...)
	if confirmed == 0 || !strings.Contains(check.stdout, "gone     3 subtests") {
		t.Fatalf("%d shards confirmed that their subtests are gone; the check says:\n%s", confirmed, check.stdout)
	}
}

func TestARenamedSubtestThatFailsStillFails(t *testing.T) {
	env := newEnv(t, renamedRepo(t, `"x", "y", "z"`, `if n == "y" { t.Fatal("broken") }`))
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "3")
	for _, shard := range []string{"0", "1", "2"} {
		cli(t, env, "test", "--shard", shard)
	}
	mustCLI(t, env, app.ExitFail, append([]string{"check", ".vtc/plan.json"}, ciShardDirs(3)...)...)
}
