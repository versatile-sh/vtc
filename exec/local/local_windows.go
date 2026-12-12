//go:build windows

// Package local executes steps on this machine: sh -c when sh is on PATH, otherwise cmd /c, output to the step log.
// CPU time is GetProcessTimes of that process; PeakRSSKiB stays 0 because the standard library has no peak working set.
package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/versatile-sh/shinsoku/port"
	"github.com/versatile-sh/shinsoku/schema"
	"github.com/versatile-sh/shinsoku/tmpslot"
	"github.com/versatile-sh/shinsoku/trace"
)

const killGrace = 2 * time.Second

// Executor implements port.Executor; Environ is the environment every step inherits, Shell the shell that runs each command.
type Executor struct {
	Environ []string
	Shell   string
	Inline  Inliner
}

// Execute runs the commands of inv.Step in order and stops at the first failure; on timeout or cancellation it
// kills that command's process tree with taskkill /T /F.
func (e Executor) Execute(ctx context.Context, inv port.Invocation) port.Outcome {
	out := port.Outcome{Status: schema.StatusPassed, ExitCode: 0}
	log, err := os.OpenFile(inv.Log, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return failure(fmt.Sprintf("open log: %v", err))
	}
	defer log.Close()
	if _, err := log.Seek(0, io.SeekEnd); err != nil {
		return failure(fmt.Sprintf("open log: %v", err))
	}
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
	if inv.Shared || inv.InheritTmp {
		return out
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
	cmd, shell := e.command(ctx, command)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = inv.Dir, env, log, log
	cmd.WaitDelay = killGrace
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return killTree(ctx, cmd.Process.Pid)
	}
	m := trace.Begin(ctx)
	if err := cmd.Start(); err != nil {
		m.Done(cmd, err)
		return rusage{}, schema.NoExit, fmt.Errorf("start %s: %w", shell, err)
	}
	handle, openErr := syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION, false, uint32(cmd.Process.Pid))
	err := cmd.Wait()
	m.Done(cmd, err)
	usage := cpuUsage(handle, openErr, cmd.ProcessState)
	code := schema.NoExit
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) && ctx.Err() == nil {
		return usage, code, err
	}
	return usage, code, nil
}

func (e Executor) command(ctx context.Context, line string) (*exec.Cmd, string) {
	name, args, cmdline := e.shell(line)
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine:       cmdline,
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
	}
	return cmd, name
}

func (e Executor) shell(line string) (string, []string, string) {
	if e.Shell != "" {
		return e.Shell, []string{"-c", line}, ""
	}
	if sh, err := exec.LookPath("sh"); err == nil {
		return sh, []string{"-c", line}, ""
	}
	name := "cmd"
	if found, err := exec.LookPath("cmd"); err == nil {
		name = found
	}
	return name, []string{"/c", line}, syscall.EscapeArg(name) + " /c " + line
}

func killTree(ctx context.Context, pid int) error {
	if pid <= 0 {
		return nil
	}
	return taskkill(ctx, pid)
}

func taskkill(ctx context.Context, pid int) error {
	cmd := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := trace.CombinedOutput(ctx, cmd)
	if err == nil || taskkillGone(err, out) {
		return nil
	}
	msg := strings.TrimSpace(string(out))
	if msg == "" {
		return err
	}
	return fmt.Errorf("%s: %w", msg, err)
}

func taskkillGone(err error, out []byte) bool {
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 128 {
		return true
	}
	return strings.Contains(strings.ToLower(string(out)), "not found")
}

func cpuUsage(handle syscall.Handle, openErr error, state *os.ProcessState) rusage {
	if openErr == nil && handle != 0 {
		defer syscall.CloseHandle(handle)
		var created, exited, kernel, user syscall.Filetime
		if err := syscall.GetProcessTimes(handle, &created, &exited, &kernel, &user); err == nil {
			return rusage{user: filetimeDuration(user), sys: filetimeDuration(kernel)}
		}
	}
	if state == nil {
		return rusage{}
	}
	return rusage{user: state.UserTime(), sys: state.SystemTime()}
}

func filetimeDuration(ft syscall.Filetime) time.Duration {
	ticks := int64(ft.HighDateTime)<<32 + int64(ft.LowDateTime)
	return time.Duration(ticks * 100)
}

func (e Executor) env(inv port.Invocation) []string {
	env := slices.Clone(e.Environ)
	if !inv.InheritTmp {
		env = setEnv(env, "TMPDIR", inv.TmpDir)
		env = setEnv(env, "TEMP", inv.TmpDir)
		env = setEnv(env, "TMP", inv.TmpDir)
	}
	env = excludePathConv(env)
	if inv.Results != "" {
		env = setEnv(env, "SHINSOKU_RESULTS", inv.Results)
	}
	for k, v := range inv.Step.Env {
		env = setEnv(env, k, v)
	}
	return env
}

func excludePathConv(env []string) []string {
	const extra = "TMP;TEMP;TMPDIR"
	cur := ""
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(k, "MSYS2_ENV_CONV_EXCL") {
			cur = v
		}
	}
	if cur == "" {
		return setEnv(env, "MSYS2_ENV_CONV_EXCL", extra)
	}
	upper := strings.ToUpper(cur)
	if strings.Contains(upper, "TMPDIR") && strings.Contains(upper, "TEMP") && strings.Contains(upper, "TMP") {
		return env
	}
	return setEnv(env, "MSYS2_ENV_CONV_EXCL", cur+";"+extra)
}

func setEnv(env []string, key, value string) []string {
	env = slices.DeleteFunc(env, func(kv string) bool {
		k, _, ok := strings.Cut(kv, "=")
		return ok && strings.EqualFold(k, key)
	})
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
