//go:build !windows

package app_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/versatile-sh/vtc/app"
)

func suitesRun(t *testing.T, log string) int {
	t.Helper()
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, "playwright test") && !strings.Contains(line, "--list") {
			n++
		}
	}
	return n
}

const marked = "pays [card]"

func TestATestOnlyRunsAloneOnADevelopersMachineAndIsRefusedWhereTheSuiteIsSplit(t *testing.T) {
	log := filepath.Join(t.TempDir(), "npx.log")
	env := playwrightEnv(t, "FAKE_NPX_LOG="+log, "CI=")
	if r := cli(t, env, "run"); r.code != app.ExitOK || strings.Contains(r.stdout, "test.only") {
		t.Fatalf("seed: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	before := suitesRun(t, log)
	only := withEnv(env, "FAKE_ONLY="+marked)
	local := cli(t, only, "run")
	if local.code != app.ExitOK || !strings.Contains(local.stdout, "only     e2e  test.only at serial.spec.ts:5 leaves out 18 of 20 tests, as in npx playwright test") {
		t.Fatalf("local run: %d\n%s%s", local.code, local.stdout, local.stderr)
	}
	if n := suitesRun(t, log) - before; n != 1 {
		t.Fatalf("the marked tests ran in %d processes, want the one a plain run has", n)
	}
	if r := cli(t, withEnv(only, "FAKE_FAIL="+marked), "run"); r.code != app.ExitFail {
		t.Fatalf("a marked test that fails: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	serial := cli(t, only, "run", "--serial")
	if serial.code != app.ExitOK || !strings.Contains(serial.stdout, "only     e2e  test.only at serial.spec.ts:5 leaves out 18 of 20 tests, as in npx playwright test") {
		t.Fatalf("local serial run: %d\n%s%s", serial.code, serial.stdout, serial.stderr)
	}
	if r := cli(t, env, "run", "--serial"); r.code != app.ExitOK || strings.Contains(r.stdout, "test.only") {
		t.Fatalf("serial run with no mark: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	for name, args := range map[string][]string{"vtc run in CI": {"run"}, "vtc run --serial in CI": {"run", "--serial"}, "a plan of shards": {"playwright", "plan", "e2e", "--shards", "2"}} {
		e := only
		if args[0] == "run" {
			e = withEnv(only, "CI=true")
		}
		r := cli(t, e, args...)
		if said := r.stdout + r.stderr; r.code == app.ExitOK || !strings.Contains(said, "test.only at serial.spec.ts:5 leaves out 18 of 20 tests") || !strings.Contains(said, "npx playwright test serial.spec.ts:5") {
			t.Errorf("%s: %d, want a failure that names the mark and the way to run it alone\n%s", name, r.code, said)
		}
	}
}

func TestARunWithATestOnlyStoresNothingForReplay(t *testing.T) {
	log := filepath.Join(t.TempDir(), "npx.log")
	env := cachedPlaywrightEnv(t, log)
	timedPlaywrightPlan(t, env)
	late := cli(t, withEnv(env, "FAKE_ONLY="+marked), "playwright", "test", "--shard", "0", "--cache")
	if said := late.stdout + late.stderr; late.code == app.ExitOK || !strings.Contains(said, "shard 0 refused") || !strings.Contains(said, "test.only at serial.spec.ts:5") {
		t.Fatalf("a mark made after the plan: %d\n%s", late.code, said)
	}
	all := cli(t, withEnv(env, "FAKE_ONLY=.spec.ts"), "playwright", "test", "--shard", "0", "--cache")
	if all.code != app.ExitOK || !strings.Contains(all.stdout, "cache    off: the suite has a test.only") {
		t.Fatalf("every test marked: %d\n%s%s", all.code, all.stdout, all.stderr)
	}
	plain := cli(t, env, "playwright", "test", "--shard", "0", "--cache")
	if plain.code != app.ExitOK || !strings.Contains(plain.stdout, "cache    0 files replayed, 3 files stored") {
		t.Fatalf("after them, want nothing to replay: %d\n%s%s", plain.code, plain.stdout, plain.stderr)
	}
}

func TestAShadowRunTakesNoSuiteWithATestOnlyAsProof(t *testing.T) {
	env := playwrightEnv(t, "CI=")
	if r := cli(t, env, "shadow", "--since", "HEAD"); r.code != app.ExitOK || !strings.Contains(r.stdout, "AGREE") {
		t.Fatalf("without a mark: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	r := cli(t, withEnv(env, "FAKE_ONLY="+marked), "shadow", "--since", "HEAD")
	if r.code == app.ExitOK || strings.Contains(r.stdout, "AGREE") {
		t.Fatalf("with a mark, want no agreement: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}
