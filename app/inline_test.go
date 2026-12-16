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

	"github.com/versatile-sh/vtc/internal/exec/local"
	gotestsplit "github.com/versatile-sh/vtc/internal/splitter/gotest"
	"github.com/versatile-sh/vtc/internal/vxengine"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

const fakeExe = "/opt/vtc"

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
		call, log, results := shardCall(t, dir, fakeExe+" go-test -engine=vxtest -json -count=1 "+c.pkg+` > "$VTC_RESULTS"`, shardEnv(t))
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
		"the engine switched off": {fakeExe + " go-test -engine=vxtest -json m/a", append(slicesClone(env), "VTC_VXTEST=off")},
		"a vxtest binary":         {fakeExe + " go-test -engine=vxtest -json m/a", append(slicesClone(env), "VTC_VXTEST=/bin/true")},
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

func leakingModule(t *testing.T, marker string, linger string, env string) string {
	t.Helper()
	return shardModule(t, map[string]string{
		"l/l_test.go": "package l\n\nimport (\n\t\"os/exec\"\n\t\"testing\"\n\t\"time\"\n)\n\nfunc TestLeaves(t *testing.T) {\n\tif err := (func() *exec.Cmd {\n\t\tc := exec.Command(\"sleep\", \"" + marker + "\")\n" + env + "\t\treturn c\n\t})().Start(); err != nil {\n\t\tt.Fatal(err)\n\t}\n\ttime.Sleep(" + linger + ")\n}\n",
	})
}

func sleeping(marker string) bool {
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		raw, err := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		if err == nil && string(raw) == "sleep\x00"+marker+"\x00" {
			return true
		}
	}
	return false
}

func leakInvocation(t *testing.T, dir string) (port.Invocation, local.Executor) {
	t.Helper()
	logs := t.TempDir()
	step := port.Step{ID: "leak", Run: []string{fakeExe + " go-test -engine=vxtest -json -count=1 m/l" + gotestsplit.ResultsRedirect}}
	inv := port.Invocation{Step: step, Dir: dir, Log: filepath.Join(logs, "step.log"), TmpDir: filepath.Join(logs, "tmp"), Results: filepath.Join(logs, "results.json")}
	return inv, local.Executor{Environ: shardEnv(t), Shell: "/nonexistent/sh", Inline: inlineGoTest(fakeExe)}
}

func TestABackgroundProcessATestLeavesDiesWithTheInlinedStep(t *testing.T) {
	const marker = "300111"
	inv, e := leakInvocation(t, leakingModule(t, marker, "100*time.Millisecond", ""))
	out := e.Execute(t.Context(), inv)
	if out.Status != schema.StatusPassed || sleeping(marker) {
		t.Fatalf("outcome %+v, background process alive %v after the step", out, sleeping(marker))
	}
}

func TestABackgroundProcessATestLeavesDiesWhenTheInlinedStepIsCancelled(t *testing.T) {
	const marker = "300222"
	inv, e := leakInvocation(t, leakingModule(t, marker, "10*time.Minute", ""))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		waitFor(t, 60*time.Second, func() bool { return sleeping(marker) })
		cancel()
	}()
	out := e.Execute(ctx, inv)
	if out.Status != schema.StatusCancelled || sleeping(marker) {
		t.Fatalf("outcome %+v, background process alive %v after the cancel", out, sleeping(marker))
	}
}

func TestTheStepCacheDirectoryComesFromTheStepEnvironment(t *testing.T) {
	cases := map[string]struct {
		environ []string
		want    string
	}{
		"an absolute XDG_CACHE_HOME": {[]string{"HOME=/h", "XDG_CACHE_HOME=/x"}, "/x"},
		"HOME alone":                 {[]string{"HOME=/h"}, "/h/.cache"},
		"the last assignment wins":   {[]string{"XDG_CACHE_HOME=/a", "XDG_CACHE_HOME=/b"}, "/b"},
	}
	for name, c := range cases {
		if got := vxengine.UserCacheDir(c.environ); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

const clearedEnv = "\t\tc.Env = []string{}\n"

func TestABackgroundProcessWithAClearedEnvironmentDiesWithTheInlinedStep(t *testing.T) {
	const marker = "300555"
	inv, e := leakInvocation(t, leakingModule(t, marker, "100*time.Millisecond", clearedEnv))
	out := e.Execute(t.Context(), inv)
	if out.Status != schema.StatusPassed || sleeping(marker) {
		t.Fatalf("outcome %+v, background process alive %v after the step", out, sleeping(marker))
	}
}

func TestABackgroundProcessWithAClearedEnvironmentDiesWhenTheInlinedStepIsCancelled(t *testing.T) {
	const marker = "300666"
	inv, e := leakInvocation(t, leakingModule(t, marker, "10*time.Minute", clearedEnv))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		waitFor(t, 60*time.Second, func() bool { return sleeping(marker) })
		cancel()
	}()
	out := e.Execute(ctx, inv)
	if out.Status != schema.StatusCancelled || sleeping(marker) {
		t.Fatalf("outcome %+v, background process alive %v after the cancel", out, sleeping(marker))
	}
}

func TestTheEngineIsToldTheFolderOfTheRecordsAndNothingElseChanges(t *testing.T) {
	env := []string{"PATH=" + t.TempDir()}
	faster := engineGoTest(fakeExe)
	for command, want := range map[string]string{
		"go test ./...":        fakeExe + " go-test -engine=vxtest -state=/p/.vtc ./...",
		"go test -run 'a b' .": fakeExe + " go-test -engine=vxtest -state=/p/.vtc -run 'a b' .",
		"go test -v ./...":     "go test -v ./...",
		"go test":              "go test",
		"go vet ./...":         "go vet ./...",
		"go test ./... && x":   "go test ./... && x",
		"{ s=0; " + fakeExe + " go-test -engine=vxtest -json m/a || s=$?; " + fakeExe + " go-test -engine=vxtest -json m/b || s=$?; exit $s; }": "{ s=0; " +
			fakeExe + " go-test -engine=vxtest -state=/p/.vtc -json m/a || s=$?; " + fakeExe + " go-test -engine=vxtest -state=/p/.vtc -json m/b || s=$?; exit $s; }",
	} {
		if got := faster(command, "/p/.vtc", env); got != want {
			t.Errorf("%q became %q, want %q", command, got, want)
		}
	}
	if got := faster("go test ./...", "/p/.vtc", append(slicesClone(env), "VTC_ENGINE=go")); got != "go test ./..." {
		t.Errorf("with VTC_ENGINE=go the command became %q", got)
	}
	o, rest := engineWords([]string{"-state=/p/.vtc", gotestsplit.ReuseWord, "-json", "m/a"})
	if !o.reuse || o.state != "/p/.vtc" || strings.Join(rest, " ") != "-json m/a" {
		t.Errorf("words %+v, rest %q", o, rest)
	}
}
