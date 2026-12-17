package app_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/app"
)

func emptyProject(words string) string {
	return "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test " + words + "\n        select: gotest\n        split: {by: gotest, target: 1m, packages: [" + strings.Join(strings.Fields(words), ", ") + "]}\n"
}

func emptyRepo(t *testing.T, words string) string {
	t.Helper()
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"go.mod": "module example.com/none\n\ngo 1.21\n", "vtc.yml": emptyProject(words), "moved/readme.txt": "the tests moved\n", "moved/deeper/readme.txt": "these too\n",
		"kept/kept.go": "package kept\n", "kept/kept_test.go": "package kept\n\nimport \"testing\"\n\nfunc TestKept(t *testing.T) {}\n",
		"bare/bare.go": "package bare\n",
	})
	commitAll(t, dir, ".vtc/\n")
	return dir
}

func goTestExit(t *testing.T, dir, words string) int {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", append([]string{"test"}, strings.Fields(words)...)...)
	cmd.Dir = dir
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode()
}

func TestATaskWhosePatternsMatchNoPackageEndsAsGoTestDoes(t *testing.T) {
	for name, tc := range map[string]struct {
		words, warning string
	}{
		"one pattern that matches nothing":        {words: "./moved/..."},
		"two patterns that match nothing":         {words: "./moved/... ./moved/deeper/..."},
		"one of two patterns matches nothing":     {words: "./kept/... ./moved/...", warning: "./moved/... matched no packages"},
		"a pattern of packages without tests":     {words: "./bare/..."},
		"a pattern that matches a tested package": {words: "./kept/..."},
	} {
		t.Run(name, func(t *testing.T) {
			dir := emptyRepo(t, tc.words)
			want := goTestExit(t, dir, tc.words)
			for _, engine := range []string{"VTC_VXTEST=off", "VTC_VXTEST="} {
				env := newEnv(t, dir, engine)
				plan := mustCLI(t, env, want, "plan", "test", "--shards", "2")
				if tc.warning != "" && !strings.Contains(plan.stderr, tc.warning) {
					t.Fatalf("%s: the plan does not warn %q:\n%s", engine, tc.warning, plan.stderr)
				}
				mustCLI(t, env, want, "plan", "test", "--shards", "2", "--json")
				for _, shard := range []string{"0", "1"} {
					mustCLI(t, env, want, "test", "--shard", shard, "--junit", filepath.Join(".vtc", "shard.xml"))
				}
				check := mustCLI(t, env, want, append([]string{"check", ".vtc/plan.json", "--junit", filepath.Join(".vtc", "check.xml")}, ciShardDirs(2)...)...)
				mustCLI(t, env, want, "run", "--all")
				if want == app.ExitOK {
					continue
				}
				if !strings.Contains(check.stdout, "matched no packages") || strings.Contains(check.stdout, "PASS") {
					t.Fatalf("%s: the check does not say that nothing ran:\n%s", engine, check.stdout)
				}
				for _, file := range []string{"shard.xml", "check.xml"} {
					if xml, err := os.ReadFile(filepath.Join(dir, ".vtc", file)); err != nil || !strings.Contains(string(xml), "matched no packages") {
						t.Fatalf("%s: %s holds no failure (%v):\n%s", engine, file, err, xml)
					}
				}
			}
		})
	}
}

func TestATaskWhoseFolderIsGoneFailsBeforeAnyShard(t *testing.T) {
	dir := emptyRepo(t, "./gone/...")
	for _, engine := range []string{"VTC_VXTEST=off", "VTC_VXTEST="} {
		env := newEnv(t, dir, engine)
		if r := mustCLI(t, env, app.ExitUsage, "plan", "test", "--shards", "2"); !strings.Contains(r.stderr, "./gone/") {
			t.Fatalf("%s: the plan does not name the folder:\n%s", engine, r.stderr)
		}
		if r := cli(t, env, "run", "--all"); r.code == app.ExitOK {
			t.Fatalf("%s: vtc run passes without the folder of its tests:\n%s", engine, r.stdout)
		}
	}
}

func TestAnUnsplitGoTestStepWhosePatternMatchesNothingFailsInTheEngineToo(t *testing.T) {
	dir := emptyRepo(t, "./moved/...")
	writeTree(t, dir, map[string]string{"vtc.yml": "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test ./moved/...\n"})
	for _, engine := range []string{"VTC_VXTEST=off", "VTC_VXTEST="} {
		mustCLI(t, newEnv(t, dir, engine), app.ExitFail, "run", "--all")
	}
}

func TestAnAffectedPlanThatReachesNothingPassesAndSaysSo(t *testing.T) {
	dir := emptyRepo(t, "./kept/...")
	base := headSHA(t, dir)
	env := newEnv(t, dir)
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2", "--affected", "--base", base, "--force-selection")
	for _, shard := range []string{"0", "1"} {
		if r := mustCLI(t, env, app.ExitOK, "test", "--shard", shard); !strings.Contains(r.stdout, "nothing affected: since "+base) {
			t.Fatalf("shard %s does not say why it ran nothing:\n%s", shard, r.stdout)
		}
	}
	if r := mustCLI(t, env, app.ExitOK, append([]string{"check", ".vtc/plan.json"}, ciShardDirs(2)...)...); !strings.Contains(r.stdout, "NOTHING AFFECTED: since "+base) || strings.Contains(r.stdout, "every planned unit ran") {
		t.Fatalf("the check does not say that nothing was affected:\n%s", r.stdout)
	}

	gone := emptyRepo(t, "./moved/...")
	mustCLI(t, newEnv(t, gone), app.ExitFail, "plan", "test", "--shards", "2", "--affected", "--base", headSHA(t, gone), "--force-selection")
}
