package app_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/app"
)

func generatedRepo(t *testing.T, patterns string) string {
	t.Helper()
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"go.mod": "module example.com/gen\n\ngo 1.21\n",
		"vtc.yml":           "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test " + patterns + "\n        split: {by: gotest, target: 1m, packages: [" + patterns + "]}\n",
		"kept/kept_test.go": "package kept\n\nimport \"testing\"\n\nfunc TestKept(t *testing.T) {}\n",
	})
	commitAll(t, dir, ".vtc/\n/out/\n")
	return dir
}

const generatedTest = "package api\n\nimport \"testing\"\n\nfunc TestGenerated(t *testing.T) { t.Fatal(\"a generated test fails\") }\n"

func TestAShardRefusesTestsGeneratedInAnIgnoredFolderAfterThePlan(t *testing.T) {
	dir := generatedRepo(t, "./...")
	env := newEnv(t, dir)
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2")
	writeTree(t, dir, map[string]string{"out/api/api_test.go": generatedTest})
	for _, shard := range []string{"0", "1"} {
		r := mustCLI(t, env, app.ExitUsage, "test", "--shard", shard)
		if !strings.Contains(r.stderr, "out/api/api_test.go (TestGenerated) here") {
			t.Fatalf("shard %s does not name the test that no shard would run:\n%s", shard, r.stderr)
		}
	}
	mustCLI(t, env, app.ExitFail, append([]string{"check", ".vtc/plan.json"}, ciShardDirs(2)...)...)

	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2")
	codes := 0
	for _, shard := range []string{"0", "1"} {
		codes += cli(t, env, "test", "--shard", shard).code
	}
	if codes != app.ExitFail {
		t.Fatalf("generated before the plan, the failing test must fail in one shard; exit codes add up to %d", codes)
	}
}

func TestIgnoredFoldersThatAddNoTestLeaveTheShardsAlone(t *testing.T) {
	for name, tc := range map[string]struct {
		patterns string
		files    map[string]string
	}{
		"generated code without tests":      {"./...", map[string]string{"out/api/api.go": "package api\n"}},
		"a module of its own":               {"./...", map[string]string{"out/mod/go.mod": "module other\n", "out/mod/api_test.go": generatedTest}},
		"testdata and folders go skips":     {"./...", map[string]string{"out/testdata/a_test.go": generatedTest, "out/_x/a_test.go": generatedTest, "out/.y/a_test.go": generatedTest}},
		"a folder the patterns leave out":   {"./kept/...", map[string]string{"out/api/api_test.go": generatedTest}},
		"a test file that declares no test": {"./...", map[string]string{"out/api/helper_test.go": "package api\n\nfunc helper() {}\n"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := generatedRepo(t, tc.patterns)
			env := newEnv(t, dir)
			mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "1")
			writeTree(t, dir, tc.files)
			mustCLI(t, env, app.ExitOK, "test", "--shard", "0")
			mustCLI(t, env, app.ExitOK, "check", ".vtc/plan.json", ciShardDirs(1)[0])
			if _, err := os.Stat(filepath.Join(dir, "out")); err != nil {
				t.Fatal(err)
			}
		})
	}
}
