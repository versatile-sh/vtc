//go:build linux

package local_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/versatile-sh/gate-engine/exec/local"
	"github.com/versatile-sh/gate-engine/port"
	"github.com/versatile-sh/gate-engine/schema"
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
	inv := invocation(t, port.Step{ID: "slow", Run: []string{`sleep 300 & echo $! > child.pid; wait`}, Timeout: 300 * time.Millisecond})
	out := local.Executor{Environ: os.Environ()}.Execute(t.Context(), inv)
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
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	out := local.Executor{Environ: os.Environ()}.Execute(ctx, inv)
	if out.Status != schema.StatusCancelled || out.ExitCode != schema.NoExit {
		t.Fatalf("outcome %+v", out)
	}
	waitDead(t, childPID(t, inv))
}
