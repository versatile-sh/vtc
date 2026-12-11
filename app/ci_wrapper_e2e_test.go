package app_test

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/versatile-sh/shinsoku/app"
)

const recordingVxtest = "#!/bin/sh\nset -e\nprintf '%s\\n' \"$*\" >> \"$VXTEST_LOG\"\nall=\nif [ \"$1\" = --all ] || [ \"$1\" = -all ]; then all=1; shift; fi\n[ -n \"$all\" ] || exit 64\npkgs=\nwhile [ \"$1\" != -- ]; do pkgs=\"$pkgs $1\"; shift; done\nshift\nexec go test \"$@\" $pkgs\n"

func wrapperProject(command string) string {
	run := strings.NewReplacer("{packages}", "./...", "{flags}", "-count=1").Replace(command)
	return "version: 1\ngates:\n  check:\n    steps:\n      - id: test\n        run: " + run + "\n        split: {by: gotest, shards: 2, flags: \"-count=1\", command: \"" + command + "\"}\n"
}

func wrapperRepo(t *testing.T, command string) (string, app.Env, string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "vxtest.log")
	dir, _ := goModule(t, map[string]string{
		".bin/vxtest":  recordingVxtest,
		"a/a_test.go":  passing,
		"b/b_test.go":  "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {}\n",
		"c/c_test.go":  "package c\n\nimport \"testing\"\n\nfunc TestC1(t *testing.T) {}\n\nfunc TestC2(t *testing.T) {}\n",
		"shinsoku.yml": wrapperProject(command),
	})
	commitAll(t, dir, ".shinsoku/\n")
	return dir, newEnv(t, dir, "GOTOOLCHAIN=local", "GOFLAGS=", "GOWORK=off", "VXTEST_LOG="+log), log
}

func TestCIShardsRunThroughVxtestAllAndCheckCountsEveryUnitOnce(t *testing.T) {
	dir, env, log := wrapperRepo(t, ".bin/vxtest --all {packages} -- {flags}")
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2")
	if p := readPlan(t, dir); p.Identity.Runner != ".bin/vxtest --all" {
		t.Fatalf("plan runner %q, want the wrapper recorded in the identity", p.Identity.Runner)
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
		t.Fatalf("the wrapper never ran: %v", err)
	}
	var seen []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		before, after, found := strings.Cut(line, " -- ")
		if !found || !strings.HasPrefix(before, "--all ") || !strings.HasPrefix(after, "-json -count=1") {
			t.Fatalf("wrapper argv %q is not --all <packages> -- -json -count=1 ...", line)
		}
		seen = append(seen, strings.Fields(strings.TrimPrefix(before, "--all "))...)
	}
	slices.Sort(seen)
	if want := []string{"example.com/m/a", "example.com/m/b", "example.com/m/c"}; !slices.Equal(seen, want) {
		t.Fatalf("the wrapper was given packages %v, want each of %v exactly once", seen, want)
	}
}

func TestCIRefusesEveryWrapperThatIsNotVxtestAll(t *testing.T) {
	for command, want := range map[string]string{
		".bin/vxtest {packages} -- {flags}":                         "without exactly -all",
		".bin/vxtest --all -base main {packages} -- {flags}":        "without exactly -all",
		".bin/vxtest --all -granularity=test {packages} -- {flags}": "without exactly -all",
		".bin/vxtest --all -outside all {packages} -- {flags}":      "without exactly -all",
		".bin/narrow --all {packages} -- {flags}":                   "runs a wrapper command",
	} {
		t.Run(command, func(t *testing.T) {
			_, env, _ := wrapperRepo(t, command)
			for _, args := range [][]string{{"plan", "test", "--shards", "2"}} {
				r := cli(t, env, args...)
				if r.code != app.ExitUsage || !strings.Contains(r.stderr, want) || !strings.Contains(r.stderr, "vxtest -all {packages} -- {flags}") {
					t.Fatalf("%v: exit %d, stderr:\n%s", args, r.code, r.stderr)
				}
			}
		})
	}
}

func TestCIShardRefusesAPlanMadeWithAnotherRunner(t *testing.T) {
	dir, env, _ := wrapperRepo(t, ".bin/vxtest --all {packages} -- {flags}")
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2")
	writeTree(t, dir, map[string]string{"shinsoku.yml": wrapperProject("./.bin/vxtest -all {packages} -- {flags}")})
	git(t, dir, "commit", "-q", "-am", "other spelling")
	r := cli(t, env, "test", "--shard", "0")
	if r.code == app.ExitOK || !strings.Contains(r.stderr+r.stdout, "runner") {
		t.Fatalf("exit %d, want a refusal naming the runner:\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func TestCIShardsRunVxtestWithThePackageLimitOfTheStep(t *testing.T) {
	dir, env, log := wrapperRepo(t, ".bin/vxtest --all {packages} -- {flags}")
	project := strings.NewReplacer(`flags: "-count=1"`, `flags: "-count=1 -p 1"`, "-- -count=1", "-- -count=1 -p 1").Replace(wrapperProject(".bin/vxtest --all {packages} -- {flags}"))
	writeTree(t, dir, map[string]string{"shinsoku.yml": project})
	git(t, dir, "commit", "-q", "-am", "limit packages")
	mustCLI(t, env, app.ExitOK, "plan", "test", "--shards", "2")
	for i := range ciShardDirs(2) {
		mustCLI(t, env, app.ExitOK, "test", "--shard", strconv.Itoa(i))
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if !strings.Contains(line, " -- -json -count=1 -p 1") {
			t.Fatalf("wrapper argv %q lacks -p 1", line)
		}
	}
}
