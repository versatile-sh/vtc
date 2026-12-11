package app_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
)

const pFlagProject = "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: go test -count=1 -p 1 ./...\n        split: {by: gotest, shards: 2, flags: \"-count=1 -p 1\"}\n"

func pFlagRepo(t *testing.T) (string, app.Env, string) {
	t.Helper()
	real, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "go.log")
	shim := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$GO_LOG\"\nexec " + real + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	dir, _ := goModule(t, map[string]string{
		"a/a_test.go":  passing,
		"b/b_test.go":  "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n",
		"shinsoku.yml": pFlagProject,
	})
	commitAll(t, dir, ".shinsoku/\n")
	env := newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off", "GO_LOG="+log, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir, env, log
}

func TestCIShardsKeepThePackageLimitOfTheStep(t *testing.T) {
	dir, env, log := pFlagRepo(t)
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
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	ran := 0
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.HasPrefix(line, "test ") && strings.Contains(line, " -json ") {
			ran++
			if !strings.Contains(line, " -p 1 ") {
				t.Fatalf("a shard ran go %q without -p 1", line)
			}
		}
	}
	if ran != 2 {
		t.Fatalf("%d go test commands ran, want one per shard:\n%s", ran, data)
	}
}

func TestSingleMachineRunStillRefusesThePackageLimit(t *testing.T) {
	_, env, _ := pFlagRepo(t)
	r := cli(t, env, "run")
	if r.code != app.ExitUsage || !strings.Contains(r.stderr, "-p") {
		t.Fatalf("exit %d, want the -p refusal:\n%s%s", r.code, r.stdout, r.stderr)
	}
}
