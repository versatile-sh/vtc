//go:build unix

// Package local executes steps on this machine: each command through sh -c in its own process group, output to the step log, rusage from wait4.
package local

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
	"github.com/versatile-sh/shinsoku/tmpslot"
	"github.com/versatile-sh/shinsoku/tooladmit"
)

const killGrace = 2 * time.Second

// Executor implements port.Executor; Environ is the environment every step inherits, Shell the shell that runs each command
// and Self the shinsoku binary a command that writes $SHINSOKU_TOOLEXEC runs its go tools through, for tool admission.
type Executor struct {
	Environ []string
	Shell   string
	Self    string
}

// Execute runs the commands of inv.Step in order and stops at the first failure; after each command, and on timeout or
// cancellation, it kills the command's whole process group, so no background process outlives its step.
func (e Executor) Execute(ctx context.Context, inv port.Invocation) port.Outcome {
	out := port.Outcome{Status: schema.StatusPassed, ExitCode: 0}
	log, err := os.OpenFile(inv.Log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return failure(fmt.Sprintf("open log: %v", err))
	}
	defer log.Close()
	if err := os.MkdirAll(inv.TmpDir, 0o755); err != nil {
		return failure(fmt.Sprintf("create TMPDIR: %v", err))
	}
	if inv.Step.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeoutCause(ctx, inv.Step.Timeout, errTimeout)
		defer cancel()
	}
	env, admit := e.admission(inv.Step.Run, e.env(inv), log)
	if admit != nil {
		defer func() { fmt.Fprintln(log, admit.Close()) }()
	}
	for _, command := range inv.Step.Run {
		fmt.Fprintf(log, "$ %s\n", command)
		usage, code, runErr := e.run(ctx, inv, env, command, log)
		out.UserCPU += usage.user
		out.SystemCPU += usage.sys
		out.PeakRSSKiB = max(out.PeakRSSKiB, usage.rssKiB)
		out.ExitCode = code
		if ctx.Err() != nil {
			out.Status, out.Reason = interrupted(ctx, inv.Step.Timeout)
			out.ExitCode = schema.NoExit
			fmt.Fprintf(log, "shinsoku: %s\n", out.Reason)
			return out
		}
		if runErr != nil {
			out.Status, out.Reason = schema.StatusFailed, runErr.Error()
			fmt.Fprintf(log, "shinsoku: %s\n", runErr)
			return out
		}
		if code != 0 {
			out.Status, out.Reason = schema.StatusFailed, fmt.Sprintf("%q exited %d", command, code)
			return out
		}
	}
	if err := tmpslot.RemoveAll(inv.TmpDir); err != nil {
		fmt.Fprintf(log, "shinsoku: remove TMPDIR: %v\n", err)
	}
	return out
}

var errTimeout = errors.New("timeout")

type rusage struct {
	user, sys time.Duration
	rssKiB    int64
}

func (e Executor) run(ctx context.Context, inv port.Invocation, env []string, command string, log *os.File) (rusage, int, error) {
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
	err := cmd.Run()
	if cmd.ProcessState == nil {
		return rusage{}, schema.NoExit, fmt.Errorf("start %s: %w", shell, err)
	}
	if kerr := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); kerr != nil && !errors.Is(kerr, syscall.ESRCH) {
		fmt.Fprintf(log, "shinsoku: kill the process group of %q: %v\n", command, kerr)
	}
	var u rusage
	if ru, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage); ok {
		u = rusage{user: time.Duration(ru.Utime.Nano()), sys: time.Duration(ru.Stime.Nano()), rssKiB: maxRSSKiB(ru)}
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) && ctx.Err() == nil {
		return u, cmd.ProcessState.ExitCode(), err
	}
	return u, cmd.ProcessState.ExitCode(), nil
}

func (e Executor) env(inv port.Invocation) []string {
	env := slices.Clone(e.Environ)
	env = setEnv(env, "TMPDIR", inv.TmpDir)
	if inv.Results != "" {
		env = setEnv(env, "SHINSOKU_RESULTS", inv.Results)
	}
	for k, v := range inv.Step.Env {
		env = setEnv(env, k, v)
	}
	return env
}

func (e Executor) admission(run []string, env []string, log *os.File) ([]string, *tooladmit.Server) {
	env = unsetEnv(env, tooladmit.FlagEnv, tooladmit.SocketEnv)
	if !slices.ContainsFunc(run, func(c string) bool { return strings.Contains(c, "$"+tooladmit.FlagEnv) }) {
		return env, nil
	}
	if e.Self == "" || strings.ContainsAny(e.Self, " \t\n\"'\\$") || strings.Contains(lookupEnv(env, "GOFLAGS"), "-toolexec") {
		return env, nil
	}
	srv, err := tooladmit.Listen(runtime.GOMAXPROCS(0))
	if err != nil {
		fmt.Fprintf(log, "shinsoku: %v; go tools run without admission\n", err)
		return env, nil
	}
	env = setEnv(env, tooladmit.FlagEnv, "-toolexec="+e.Self)
	return setEnv(env, tooladmit.SocketEnv, srv.Socket()), srv
}

func unsetEnv(env []string, keys ...string) []string {
	return slices.DeleteFunc(env, func(kv string) bool {
		return slices.ContainsFunc(keys, func(k string) bool { return strings.HasPrefix(kv, k+"=") })
	})
}

func lookupEnv(env []string, key string) string {
	for _, kv := range slices.Backward(env) {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return v
		}
	}
	return ""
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
