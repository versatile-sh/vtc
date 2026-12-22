//go:build linux

package local_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/exec/local"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

func invocation(t *testing.T, step port.Step) port.Invocation {
	t.Helper()
	dir := t.TempDir()
	return port.Invocation{Step: step, Dir: dir, Log: filepath.Join(dir, "step.log"), TmpDir: filepath.Join(dir, "tmp", step.ID)}
}

func readLog(t *testing.T, inv port.Invocation) string {
	t.Helper()
	data, err := os.ReadFile(inv.Log)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestCommandsRunInOrderWithEnvAndTmpdir(t *testing.T) {
	inv := invocation(t, port.Step{ID: "a", Run: []string{"echo first", `echo "$FOO $BASE"`, `test -d "$TMPDIR" && echo "$TMPDIR"`}, Env: map[string]string{"FOO": "bar"}})
	out := local.Executor{Environ: []string{"BASE=inherited", "PATH=" + os.Getenv("PATH")}}.Execute(t.Context(), inv)
	if out.Status != schema.StatusPassed || out.ExitCode != 0 {
		t.Fatalf("outcome %+v", out)
	}
	log := readLog(t, inv)
	for _, want := range []string{"$ echo first\nfirst\n", "bar inherited\n", inv.TmpDir + "\n"} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	if _, err := os.Stat(inv.TmpDir); !os.IsNotExist(err) {
		t.Errorf("TMPDIR of a passed step kept: %v", err)
	}
}

func TestAStepReachedThroughASymlinkSeesThatPathAsItsWorkingDirectory(t *testing.T) {
	inv := invocation(t, port.Step{ID: "a", Run: []string{`echo "pwd=$(pwd)"`}})
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(inv.Dir, link); err != nil {
		t.Fatal(err)
	}
	inv.Dir = link
	out := local.Executor{Environ: os.Environ()}.Execute(t.Context(), inv)
	if out.Status != schema.StatusPassed {
		t.Fatalf("outcome %+v", out)
	}
	if log := readLog(t, inv); !strings.Contains(log, "pwd="+link+"\n") {
		t.Fatalf("the step's shell resolved the symlink, so go keys its cache on another path than vtc's:\n%s", log)
	}
}

func TestFirstFailureStopsTheStep(t *testing.T) {
	inv := invocation(t, port.Step{ID: "a", Run: []string{"echo one", "exit 3", "echo never"}})
	out := local.Executor{Environ: os.Environ()}.Execute(t.Context(), inv)
	if out.Status != schema.StatusFailed || out.ExitCode != 3 {
		t.Fatalf("outcome %+v", out)
	}
	if strings.Contains(readLog(t, inv), "never") {
		t.Fatal("a command after the failure ran")
	}
}

func TestRusageIsRecorded(t *testing.T) {
	inv := invocation(t, port.Step{ID: "a", Run: []string{"i=0; while [ $i -lt 20000 ]; do i=$((i+1)); done"}})
	out := local.Executor{Environ: os.Environ()}.Execute(t.Context(), inv)
	if out.Status != schema.StatusPassed || out.PeakRSSKiB <= 0 || out.UserCPU+out.SystemCPU <= 0 {
		t.Fatalf("outcome %+v", out)
	}
}

func alive(pid int) bool {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	fields := strings.Fields(string(data[strings.LastIndexByte(string(data), ')')+1:]))
	return len(fields) > 0 && fields[0] != "Z" && fields[0] != "X"
}

const startLimit = 30 * time.Second

func written(path string) bool {
	raw, err := os.ReadFile(path)
	return err == nil && strings.HasSuffix(string(raw), "\n")
}

func untilWritten(t *testing.T, path string) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), startLimit)
	t.Cleanup(cancel)
	go func() {
		defer cancel()
		for ctx.Err() == nil && !written(path) {
			time.Sleep(10 * time.Millisecond)
		}
	}()
	return ctx
}

func childPID(t *testing.T, inv port.Invocation) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(inv.Dir, "child.pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func waitDead(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for alive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("background child %d survived", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTimeoutKillsTheWholeProcessGroup(t *testing.T) {
	var inv port.Invocation
	var out port.Outcome
	for limit := 300 * time.Millisecond; limit < startLimit; limit *= 4 {
		inv = invocation(t, port.Step{ID: "slow", Run: []string{`sleep 300 & echo $! > child.pid; wait`}, Timeout: limit})
		out = local.Executor{Environ: os.Environ()}.Execute(t.Context(), inv)
		if written(filepath.Join(inv.Dir, "child.pid")) {
			break
		}
	}
	if out.Status != schema.StatusTimedOut || out.ExitCode != schema.NoExit {
		t.Fatalf("outcome %+v", out)
	}
	waitDead(t, childPID(t, inv))
	if !strings.Contains(readLog(t, inv), "timed out") {
		t.Error("log does not say the step timed out")
	}
}

func TestCancellationKillsTheWholeProcessGroup(t *testing.T) {
	inv := invocation(t, port.Step{ID: "slow", Run: []string{`sleep 300 & echo $! > child.pid; wait`}})
	out := local.Executor{Environ: os.Environ()}.Execute(untilWritten(t, filepath.Join(inv.Dir, "child.pid")), inv)
	if out.Status != schema.StatusCancelled || out.ExitCode != schema.NoExit {
		t.Fatalf("outcome %+v", out)
	}
	waitDead(t, childPID(t, inv))
}

func TestAGentleStepMayCloseWhatItStartedWhenItIsStopped(t *testing.T) {
	inv := invocation(t, port.Step{ID: "browsers", Run: []string{`trap 'echo closed > closed; exit 130' INT; echo up > up; while :; do sleep 0.05; done`}})
	inv.Gentle = true
	out := local.Executor{Environ: os.Environ()}.Execute(untilWritten(t, filepath.Join(inv.Dir, "up")), inv)
	if out.Status != schema.StatusCancelled {
		t.Fatalf("outcome %+v", out)
	}
	if _, err := os.Stat(filepath.Join(inv.Dir, "closed")); err != nil {
		t.Fatalf("the step was killed before it could close what it started: %v", err)
	}
}

func TestAGentleStepThatIgnoresTheInterruptDiesWhenKillCloses(t *testing.T) {
	inv := invocation(t, port.Step{ID: "deaf", Run: []string{`trap 'echo asked > asked' INT; sleep 300 & echo $! > child.pid; while :; do sleep 0.05; done`}})
	asked := filepath.Join(inv.Dir, "asked")
	inv.Gentle, inv.Kill = true, untilWritten(t, asked).Done()
	out := local.Executor{Environ: os.Environ()}.Execute(untilWritten(t, filepath.Join(inv.Dir, "child.pid")), inv)
	if out.Status != schema.StatusCancelled || out.ExitCode != schema.NoExit {
		t.Fatalf("outcome %+v", out)
	}
	info, err := os.Stat(asked)
	if err != nil {
		t.Fatalf("the step must be asked before it is killed: %v", err)
	}
	if waited := time.Since(info.ModTime()); waited > 6*time.Second {
		t.Errorf("the step was left alone for %s after Kill closed", waited)
	}
	waitDead(t, childPID(t, inv))
}

func TestTheSignalThatEndedACommandIsTold(t *testing.T) {
	for command, want := range map[string]int{"kill -SEGV $$": int(syscall.SIGSEGV), "kill -KILL $$": int(syscall.SIGKILL), "exit 3": 0, "true": 0} {
		if out := (local.Executor{Environ: os.Environ()}).Execute(t.Context(), invocation(t, port.Step{ID: "a", Run: []string{command}})); out.Signal != want {
			t.Errorf("%s: outcome %+v, want the signal %d", command, out, want)
		}
	}
}

func TestBackgroundProcessesDieWithTheirStep(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	inv := port.Invocation{Step: port.Step{ID: "bg", Run: []string{"sleep 30 & echo $! > " + pidFile}}, Dir: dir, Log: filepath.Join(dir, "bg.log"), TmpDir: filepath.Join(dir, "tmp")}
	if out := (local.Executor{Environ: os.Environ()}).Execute(t.Context(), inv); out.Status != schema.StatusPassed {
		t.Fatalf("outcome %+v", out)
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	waitDead(t, pid)
}

func TestAStepDiesWhenGateIsKilled(t *testing.T) {
	if dir := os.Getenv("VTC_TEST_KILLED"); dir != "" {
		inv := port.Invocation{Step: port.Step{ID: "orphan", Run: []string{"echo $$ > child.pid; exec sleep 300"}}, Dir: dir, Log: filepath.Join(dir, "orphan.log"), TmpDir: filepath.Join(dir, "tmp")}
		local.Executor{Environ: os.Environ()}.Execute(context.Background(), inv)
		return
	}
	dir := t.TempDir()
	helper := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestAStepDiesWhenGateIsKilled$")
	helper.Env = append(os.Environ(), "VTC_TEST_KILLED="+dir)
	if err := helper.Start(); err != nil {
		t.Fatal(err)
	}
	inv := port.Invocation{Dir: dir}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if written(filepath.Join(dir, "child.pid")) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the helper vtc never started its step")
		}
	}
	pid := childPID(t, inv)
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	if err := helper.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = helper.Wait()
	waitDead(t, pid)
}
