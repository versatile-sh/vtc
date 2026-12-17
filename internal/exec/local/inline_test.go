//go:build linux

package local_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/versatile-sh/vtc/internal/exec/local"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

const noShell = "/nonexistent/sh"

func inlineExecutor(inline local.Inliner) local.Executor {
	return local.Executor{Environ: os.Environ(), Shell: noShell, Inline: inline}
}

func TestAnInlinedCommandRunsWithoutTheShellAndKeepsItsOutputAndExitCode(t *testing.T) {
	inv := invocation(t, port.Step{ID: "a", Run: []string{"engine pass"}})
	out := inlineExecutor(func(_ context.Context, c local.Call) (int, bool) {
		fmt.Fprintln(c.Log, "from the engine")
		return 0, strings.HasPrefix(c.Command, "engine")
	}).Execute(t.Context(), inv)
	if out.Status != schema.StatusPassed || out.ExitCode != 0 || !strings.Contains(readLog(t, inv), "$ engine pass\nfrom the engine\n") {
		t.Fatalf("outcome %+v log %q", out, readLog(t, inv))
	}
	inv = invocation(t, port.Step{ID: "b", Run: []string{"engine fail", "engine never"}})
	out = inlineExecutor(func(_ context.Context, c local.Call) (int, bool) {
		fmt.Fprintln(c.Log, "ran", c.Command)
		return 3, true
	}).Execute(t.Context(), inv)
	if out.Status != schema.StatusFailed || out.ExitCode != 3 || !strings.Contains(out.Reason, "exited 3") || strings.Contains(readLog(t, inv), "never") {
		t.Fatalf("outcome %+v log %q", out, readLog(t, inv))
	}
}

func TestACommandTheInlinerDeclinesGoesThroughTheShell(t *testing.T) {
	inv := invocation(t, port.Step{ID: "a", Run: []string{"echo from the shell"}})
	out := local.Executor{Environ: os.Environ(), Inline: func(context.Context, local.Call) (int, bool) { return 9, false }}.Execute(t.Context(), inv)
	if out.Status != schema.StatusPassed || !strings.Contains(readLog(t, inv), "from the shell") {
		t.Fatalf("outcome %+v log %q", out, readLog(t, inv))
	}
}

func TestAnInlinedCommandSeesTheStepEnvironmentAndDirectory(t *testing.T) {
	inv := invocation(t, port.Step{ID: "a", Run: []string{"engine"}, Env: map[string]string{"STEP_VAR": "x"}})
	var got local.Call
	inlineExecutor(func(_ context.Context, c local.Call) (int, bool) { got = c; return 0, true }).Execute(t.Context(), inv)
	if got.Dir != inv.Dir || !strings.Contains(strings.Join(got.Env, "\n"), "STEP_VAR=x") || !strings.Contains(strings.Join(got.Env, "\n"), "TMPDIR="+inv.TmpDir) {
		t.Fatalf("call %+v", got)
	}
}

func TestCancellingTheContextStopsAnInlinedCommandAsItStopsAChild(t *testing.T) {
	inv := invocation(t, port.Step{ID: "a", Run: []string{"engine wait"}})
	ctx, cancel := context.WithCancel(t.Context())
	start := time.Now()
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	out := inlineExecutor(func(ctx context.Context, _ local.Call) (int, bool) {
		<-ctx.Done()
		return 1, true
	}).Execute(ctx, inv)
	if out.Status != schema.StatusCancelled || out.ExitCode != schema.NoExit || time.Since(start) > 5*time.Second {
		t.Fatalf("outcome %+v after %s", out, time.Since(start))
	}
}

func TestTheTimeoutOfAStepStopsAnInlinedCommand(t *testing.T) {
	inv := invocation(t, port.Step{ID: "a", Run: []string{"engine wait"}, Timeout: 50 * time.Millisecond})
	out := inlineExecutor(func(ctx context.Context, _ local.Call) (int, bool) {
		<-ctx.Done()
		return 1, true
	}).Execute(t.Context(), inv)
	if out.Status != schema.StatusTimedOut {
		t.Fatalf("outcome %+v", out)
	}
}

func TestAnInlinedCommandReportsTheCPUAndTheLargestRSSThatTheBudgetsReadAsAChildDoes(t *testing.T) {
	inv := invocation(t, port.Step{ID: "a", Run: []string{"engine burn"}})
	out := inlineExecutor(func(context.Context, local.Call) (int, bool) {
		held := make([]byte, 96<<20)
		for i := range held {
			held[i] = 1
		}
		deadline := time.Now().Add(80 * time.Millisecond)
		for time.Now().Before(deadline) {
			_ = held[len(held)-1]
		}
		return 0, true
	}).Execute(t.Context(), inv)
	if out.Status != schema.StatusPassed || out.UserCPU+out.SystemCPU < 40*time.Millisecond || out.PeakRSSKiB < 64<<10 {
		t.Fatalf("outcome %+v: want at least 40ms of CPU and 64 MiB of RSS", out)
	}
}

func TestAnInlinedCommandRunsOnlyWhenNoOtherStepIsRunning(t *testing.T) {
	var inlined atomic.Int32
	e := inlineExecutor(func(context.Context, local.Call) (int, bool) { inlined.Add(1); return 0, true })
	e.Shell = "/bin/sh"
	slow := invocation(t, port.Step{ID: "slow", Run: []string{"echo up > up; while [ ! -e end ]; do sleep 0.02; done"}, Timeout: 2 * startLimit})
	done := make(chan struct{})
	go func() {
		defer close(done)
		local.Executor{Environ: os.Environ()}.Execute(t.Context(), slow)
	}()
	<-untilWritten(t, filepath.Join(slow.Dir, "up")).Done()
	out := e.Execute(t.Context(), invocation(t, port.Step{ID: "b", Run: []string{"true"}}))
	if err := os.WriteFile(filepath.Join(slow.Dir, "end"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	<-done
	if out.Status != schema.StatusPassed || inlined.Load() != 0 {
		t.Fatalf("inlined %d times while another step ran; outcome %+v", inlined.Load(), out)
	}
	e.Execute(t.Context(), invocation(t, port.Step{ID: "c", Run: []string{"true"}}))
	if inlined.Load() != 1 {
		t.Fatalf("inlined %d times when no other step ran, want 1", inlined.Load())
	}
}

func TestAnInlinedCommandGetsTheHoldOfTheTmpSlot(t *testing.T) {
	hold, err := os.CreateTemp(t.TempDir(), "hold")
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Close()
	inv := invocation(t, port.Step{ID: "a", Run: []string{"engine"}})
	inv.Hold = hold
	var got local.Call
	inlineExecutor(func(_ context.Context, c local.Call) (int, bool) { got = c; return 0, true }).Execute(t.Context(), inv)
	if got.Hold != hold {
		t.Fatalf("hold %v, want the file of the invocation", got.Hold)
	}
}

func TestAProcessAnInlinedCommandLeavesBehindIsKilledBeforeTheStepEnds(t *testing.T) {
	const marker = "300333"
	inv := invocation(t, port.Step{ID: "a", Run: []string{"engine"}})
	out := inlineExecutor(func(_ context.Context, c local.Call) (int, bool) {
		cmd := exec.Command("sh", "-c", "sleep "+marker+" &")
		cmd.Env = []string{}
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			t.Error(err)
			return 1, true
		}
		c.Group(cmd.Process.Pid)
		_ = cmd.Wait()
		return 0, true
	}).Execute(t.Context(), inv)
	entries, _ := os.ReadDir("/proc")
	for _, e := range entries {
		raw, err := os.ReadFile("/proc/" + e.Name() + "/cmdline")
		if err == nil && string(raw) == "sleep\x00"+marker+"\x00" {
			t.Fatalf("outcome %+v: the background process of the inlined step is alive", out)
		}
	}
}

func TestAnUnrelatedChildOfTheProcessSurvivesTheCleanupOfAnInlinedStep(t *testing.T) {
	const marker = "300444"
	inv := invocation(t, port.Step{ID: "a", Run: []string{"engine"}})
	unrelated := exec.Command("sleep", marker)
	unrelated.Env = []string{"PATH=" + os.Getenv("PATH")}
	out := inlineExecutor(func(context.Context, local.Call) (int, bool) {
		if err := unrelated.Start(); err != nil {
			t.Error(err)
		}
		return 0, true
	}).Execute(t.Context(), inv)
	defer func() {
		_ = unrelated.Process.Kill()
		_ = unrelated.Wait()
	}()
	if out.Status != schema.StatusPassed || unrelated.Process.Signal(syscall.Signal(0)) != nil {
		t.Fatalf("outcome %+v: a child that a concurrent job started did not survive", out)
	}
}
