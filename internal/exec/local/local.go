//go:build unix

// Package local executes steps on this machine: each command through sh -c in its own process group, output to the step log, rusage from wait4.
package local

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/versatile-sh/vtc/internal/tmpslot"
	"github.com/versatile-sh/vtc/internal/trace"
	"github.com/versatile-sh/vtc/port"
	"github.com/versatile-sh/vtc/schema"
)

const killGrace = 2 * time.Second

const closeGrace = 12 * time.Second

// Executor implements port.Executor: Environ is the environment of every step, Shell runs each command, Faster may put an
// equal one in its place and Inline may run it in this process instead.
type Executor struct {
	Environ []string
	Shell   string
	Inline  Inliner
	Faster  Faster
}

// Execute runs the commands of inv.Step in order and stops at the first failure; after each command, and on timeout or
// cancellation, it kills the command's whole process group, so no background process outlives its step.
func (e Executor) Execute(ctx context.Context, inv port.Invocation) port.Outcome {
	out := port.Outcome{Status: schema.StatusPassed, ExitCode: 0}
	active.Add(1)
	defer active.Add(-1)
	log, err := os.OpenFile(inv.Log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return failure(fmt.Sprintf("open log: %v", err))
	}
	defer log.Close()
	if !inv.InheritTmp {
		if err := os.MkdirAll(inv.TmpDir, 0o755); err != nil {
			return failure(fmt.Sprintf("create TMPDIR: %v", err))
		}
	}
	if inv.Step.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeoutCause(ctx, inv.Step.Timeout, errTimeout)
		defer cancel()
	}
	env := e.env(inv)
	for _, command := range inv.Step.Run {
		fmt.Fprintf(log, "$ %s\n", command)
		usage, code, runErr := e.run(ctx, inv, env, e.faster(inv, command, env), log)
		out.UserCPU += usage.user
		out.SystemCPU += usage.sys
		out.PeakRSSKiB = max(out.PeakRSSKiB, usage.rssKiB)
		out.ExitCode = code
		if ctx.Err() != nil {
			out.Status, out.Reason = interrupted(ctx, inv.Step.Timeout)
			out.ExitCode = schema.NoExit
			fmt.Fprintf(log, "vtc: %s\n", out.Reason)
			return out
		}
		if runErr != nil {
			out.Status, out.Reason = schema.StatusFailed, runErr.Error()
			fmt.Fprintf(log, "vtc: %s\n", runErr)
			return out
		}
		if code != 0 {
			out.Status, out.Signal, out.Reason = schema.StatusFailed, usage.signal, fmt.Sprintf("%q exited %d", command, code)
			return out
		}
	}
	if inv.Shared || inv.InheritTmp {
		return out
	}
	if err := tmpslot.RemoveAll(inv.TmpDir); err != nil {
		fmt.Fprintf(log, "vtc: remove TMPDIR: %v\n", err)
	}
	return out
}

var errTimeout = errors.New("timeout")

type rusage struct {
	user, sys time.Duration
	rssKiB    int64
	signal    int
}

func (e Executor) inline(ctx context.Context, inv port.Invocation, env []string, command string, log *os.File) (rusage, int, bool) {
	if e.Inline == nil || inv.Beside || active.Load() != 1 {
		return rusage{}, 0, false
	}
	m := startMeter()
	group, contain := containProcesses()
	defer contain()
	code, ok := e.Inline(ctx, Call{Dir: inv.Dir, Env: env, Command: command, Log: log, Results: inv.Results, Hold: inv.Hold, Group: group})
	usage := m.stop()
	return usage, code, ok
}

func (e Executor) run(ctx context.Context, inv port.Invocation, env []string, command string, log *os.File) (rusage, int, error) {
	if usage, code, ok := e.inline(ctx, inv, env, command, log); ok {
		return usage, code, nil
	}
	shell := e.Shell
	if shell == "" {
		shell = "/bin/sh"
	}
	cmd := exec.CommandContext(ctx, shell, "-c", command)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = inv.Dir, env, log, log
	if inv.Hold != nil {
		cmd.ExtraFiles = []*os.File{inv.Hold}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	dieWithGate(cmd.SysProcAttr)
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = killGrace
	if inv.Gentle {
		ended := make(chan struct{})
		defer close(ended)
		cmd.Cancel = func() error {
			go killWhen(inv.Kill, ended, cmd.Process.Pid)
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGINT)
		}
		cmd.WaitDelay = closeGrace
	}
	err := trace.Run(ctx, cmd)
	if cmd.ProcessState == nil {
		return rusage{}, schema.NoExit, fmt.Errorf("start %s: %w", shell, err)
	}
	if kerr := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); kerr != nil && !errors.Is(kerr, syscall.ESRCH) {
		fmt.Fprintf(log, "vtc: kill the process group of %q: %v\n", command, kerr)
	}
	var u rusage
	if ru, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage); ok {
		u = rusage{user: time.Duration(ru.Utime.Nano()), sys: time.Duration(ru.Stime.Nano()), rssKiB: maxRSSKiB(ru)}
	}
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		u.signal = int(ws.Signal())
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) && ctx.Err() == nil {
		return u, cmd.ProcessState.ExitCode(), err
	}
	return u, cmd.ProcessState.ExitCode(), nil
}

func killWhen(asked, ended <-chan struct{}, group int) {
	select {
	case <-asked:
		_ = syscall.Kill(-group, syscall.SIGKILL)
	case <-ended:
	}
}

func (e Executor) faster(inv port.Invocation, command string, env []string) string {
	if e.Faster == nil || inv.AsWritten {
		return command
	}
	return e.Faster(command, inv.State, env)
}

func (e Executor) env(inv port.Invocation) []string {
	env := slices.Clone(e.Environ)
	if !inv.InheritTmp {
		env = setEnv(env, "TMPDIR", inv.TmpDir)
	}
	if abs, err := filepath.Abs(inv.Dir); err == nil {
		env = setEnv(env, "PWD", abs)
	}
	if inv.Results != "" {
		env = setEnv(env, "VTC_RESULTS", inv.Results)
	}
	for k, v := range inv.Step.Env {
		env = setEnv(env, k, v)
	}
	return env
}

func setEnv(env []string, key, value string) []string {
	env = slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, key+"=") })
	return append(env, key+"="+value)
}

func interrupted(ctx context.Context, timeout time.Duration) (schema.Status, string) {
	if errors.Is(context.Cause(ctx), errTimeout) {
		return schema.StatusTimedOut, fmt.Sprintf("timed out after %s; process group killed", timeout)
	}
	return schema.StatusCancelled, "cancelled; process group killed"
}

func failure(reason string) port.Outcome {
	return port.Outcome{Status: schema.StatusFailed, ExitCode: schema.NoExit, Reason: reason}
}
