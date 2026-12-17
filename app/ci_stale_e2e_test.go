package app_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/app"
)

var planRun = regexp.MustCompile(`"run": "[A-Z2-7]+",`)

func staleRepo(t *testing.T) (dir, lib string) {
	t.Helper()
	root := t.TempDir()
	dir, lib = filepath.Join(root, "repo"), filepath.Join(root, "lib")
	writeTree(t, lib, map[string]string{"go.mod": "module example.com/lib\n\ngo 1.21\n", "lib.go": "package lib\n\nfunc V() int { return 1 }\n"})
	writeTree(t, dir, map[string]string{
		"go.mod":      "module example.com/stale\n\ngo 1.21\n\nrequire example.com/lib v0.0.0\n\nreplace example.com/lib => ../lib\n",
		"vtc.yml":     "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./...\n        split: {by: gotest, target: 1m}\n",
		"a/a_test.go": "package a\n\nimport (\n\t\"testing\"\n\n\t\"example.com/lib\"\n)\n\nfunc TestLib(t *testing.T) {\n\tif lib.V() != 1 {\n\t\tt.Fatal(\"the module outside the repository changed\")\n\t}\n}\n",
		"b/b_test.go": "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n",
	})
	commitAll(t, dir, ".vtc/\n")
	return dir, lib
}

func TestTheRecordOfAnEarlierRunDoesNotStandForAShardThatNeverStarted(t *testing.T) {
	dir, lib := staleRepo(t)
	env := newEnv(t, dir)
	check := append([]string{"check", ".vtc/plan.json"}, ciShardDirs(2)...)
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2")
	for _, shard := range []string{"0", "1"} {
		mustCLI(t, env, app.ExitOK, "test", "--shard", shard)
	}
	mustCLI(t, env, app.ExitOK, check...)

	if err := os.WriteFile(filepath.Join(lib, "lib.go"), []byte("package lib\n\nfunc V() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2")
	starts := "0"
	if units := readPlan(t, dir).Shards[0].Units; len(units) > 0 && units[0] == "example.com/stale/a" {
		starts = "1"
	}
	mustCLI(t, env, app.ExitOK, "test", "--shard", starts)
	if r := mustCLI(t, env, app.ExitFail, check...); !strings.Contains(r.stdout, "made from another plan") {
		t.Fatalf("the check does not say why:\n%s", r.stdout)
	}
}

func TestAShardRunAgainWithTheSamePlanFileStillFits(t *testing.T) {
	dir, _ := staleRepo(t)
	env := newEnv(t, dir)
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2")
	for _, shard := range []string{"0", "1", "1"} {
		mustCLI(t, env, app.ExitOK, "test", "--shard", shard)
	}
	mustCLI(t, env, app.ExitOK, append([]string{"check", ".vtc/plan.json"}, ciShardDirs(2)...)...)
}
