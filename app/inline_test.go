//go:build linux

package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/shinsoku/exec/local"
	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
	gotestsplit "github.com/versatile-sh/shinsoku/splitter/gotest"
)

const fakeExe = "/opt/shinsoku"

func shardModule(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	files["go.mod"] = "module m\n\ngo 1.24\n"
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func shardEnv(t *testing.T) []string {
	t.Helper()
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GOCACHE=" + t.TempDir(), "XDG_CACHE_HOME=" + t.TempDir(), "GOWORK=off", "GOTOOLCHAIN=local"}
}

func shardCall(t *testing.T, dir, command string, env []string) (local.Call, *bytes.Buffer, string) {
	t.Helper()
	log := &bytes.Buffer{}
	results := filepath.Join(t.TempDir(), "results.json")
	return local.Call{Dir: dir, Env: env, Command: command, Log: log, Results: results}, log, results
}

func suiteFiles() map[string]string {
	return map[string]string{
		"a/a_test.go": "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n",
		"b/b_test.go": "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) { t.Fatal(\"broken\") }\n",
	}
}

func TestTheInlinerRunsAShardInProcessAndSendsTheStreamToTheResultsFile(t *testing.T) {
	dir := shardModule(t, suiteFiles())
	for _, c := range []struct {
		pkg  string
		code int
	}{{"m/a", 0}, {"m/b", 1}} {
		call, log, results := shardCall(t, dir, fakeExe+" go-test -engine=vxtest -json -count=1 "+c.pkg+` > "$SHINSOKU_RESULTS"`, shardEnv(t))
		code, handled := inlineGoTest(fakeExe)(t.Context(), call)
		stream, err := os.ReadFile(results)
		if err != nil {
			t.Fatal(err)
		}
		if !handled || code != c.code || !strings.Contains(string(stream), `"Package":"`+c.pkg+`"`) || strings.Contains(log.String(), `"Action"`) {
			t.Fatalf("%s: handled %v code %d, want %d\nstream %s\nlog %s", c.pkg, handled, code, c.code, stream, log.String())
		}
	}
}

func TestTheInlinerLeavesEveryOtherCommandToTheShell(t *testing.T) {
	env := shardEnv(t)
	cases := map[string]struct {
		command string
		env     []string
	}{
		"another binary":          {"/other go-test -engine=vxtest -json m/a", env},
		"a reused-binaries shard": {fakeExe + " go-test -engine=vxtest " + gotestsplit.ReuseWord + " -json m/a", env},
		"a plain go-test":         {fakeExe + " go-test -json m/a", env},
		"a compound command":      {fakeExe + " go-test -engine=vxtest -json m/a && true", env},
		"a variable":              {fakeExe + " go-test -engine=vxtest -json $PKG", env},
		"the engine switched off": {fakeExe + " go-test -engine=vxtest -json m/a", append(slicesClone(env), "SHINSOKU_VXTEST=off")},
		"a vxtest binary":         {fakeExe + " go-test -engine=vxtest -json m/a", append(slicesClone(env), "SHINSOKU_VXTEST=/bin/true")},
	}
	for name, c := range cases {
		call, _, _ := shardCall(t, t.TempDir(), c.command, c.env)
		if code, handled := inlineGoTest(fakeExe)(t.Context(), call); handled {
			t.Errorf("%s: the inliner took the command and returned %d", name, code)
		}
	}
}

func slicesClone(s []string) []string { return append([]string(nil), s...) }

func TestCancellingAnInlinedShardStopsTheTestBinaries(t *testing.T) {
	dir := shardModule(t, map[string]string{
		"s/s_test.go": "package s\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\nfunc TestSleepsForever(t *testing.T) { time.Sleep(10 * time.Minute) }\n",
	})
	call, _, _ := shardCall(t, dir, fakeExe+" go-test -engine=vxtest -json -count=1 m/s", shardEnv(t))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan int, 1)
	go func() {
		code, _ := inlineGoTest(fakeExe)(ctx, call)
		finished <- code
	}()
	waitFor(t, 60*time.Second, func() bool { return processWithArg(dir) })
	cancel()
	select {
	case <-finished:
	case <-time.After(30 * time.Second):
		t.Fatal("the inlined shard did not stop after its context was cancelled")
	}
	waitFor(t, 10*time.Second, func() bool { return !processWithArg(dir) })
}

func waitFor(t *testing.T, limit time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached in time")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func processWithArg(marker string) bool {
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		raw, err := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		if err == nil && strings.Contains(string(raw), "s.test") {
			if cwd, err := os.Readlink("/proc/" + e.Name() + "/cwd"); err == nil && strings.HasPrefix(cwd, marker) {
				return true
			}
		}
	}
	return false
}

const rssBudgetKiB = 256 << 10

func TestAWarmShardInTheParentStartsNoShellAndStaysUnderTheRSSBudget(t *testing.T) {
	dir := shardModule(t, suiteFiles())
	env := shardEnv(t)
	logs := t.TempDir()
	step := port.Step{ID: "warm", Run: []string{fakeExe + " go-test -engine=vxtest -json -count=1 m/a" + gotestsplit.ResultsRedirect}}
	var out port.Outcome
	for range 2 {
		inv := port.Invocation{Step: step, Dir: dir, Log: filepath.Join(logs, "step.log"), TmpDir: filepath.Join(logs, "tmp"), Results: filepath.Join(logs, "results.json")}
		out = local.Executor{Environ: env, Shell: "/nonexistent/sh", Inline: inlineGoTest(fakeExe)}.Execute(t.Context(), inv)
	}
	if out.Status != schema.StatusPassed || out.PeakRSSKiB <= 0 || out.PeakRSSKiB > rssBudgetKiB || out.UserCPU+out.SystemCPU <= 0 {
		t.Fatalf("outcome %+v: want a pass without a shell, CPU recorded and the largest process under %d KiB", out, rssBudgetKiB)
	}
}
