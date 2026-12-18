package playwright

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/versatile-sh/vtc/internal/trace"
)

type execRunner struct {
	env []string
}

// Exec runs npx or node on this machine (npx playwright as the local node_modules/.bin/playwright) and returns its output.
// Output is returned even when the program exits non-zero; any other program name is rejected.
func Exec() Runner { return execRunner{} }

// ExecEnv is Exec with environ as the environment of the program, instead of this process's.
func ExecEnv(environ []string) Runner { return execRunner{env: environ} }

func (r execRunner) WithEnv(env map[string]string) Runner {
	if r.env == nil {
		return r
	}
	out := slices.Clone(r.env)
	for _, k := range slices.Sorted(maps.Keys(env)) {
		out = slices.DeleteFunc(out, func(kv string) bool { return strings.HasPrefix(kv, k+"=") })
		out = append(out, k+"="+env[k])
	}
	return execRunner{env: out}
}

func (r execRunner) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	var cmd *exec.Cmd
	switch name {
	case "npx":
		cmd = command(ctx, dir, r.env, args)
	case "node":
		cmd = program(ctx, name, r.env, args)
	default:
		return nil, fmt.Errorf("%w: %s", ErrInvalidInput, name)
	}
	cmd.Dir, cmd.Env = dir, listedEnv(WithBins(r.env, dir), args)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := trace.Output(ctx, cmd)
	if err != nil {
		text := tail(stderr.String(), 10)
		if text == "" {
			return out, fmt.Errorf("%s: %w", name, err)
		}
		return out, fmt.Errorf("%s: %w: %s", name, err, text)
	}
	return out, nil
}

func listedEnv(environ, args []string) []string {
	if environ == nil || !slices.Contains(args, "--list") {
		return environ
	}
	out := make([]string, len(environ))
	for i, kv := range environ {
		if strings.HasPrefix(kv, "PLAYWRIGHT_JSON_OUTPUT_") {
			kv = "VTC_LISTED_" + kv
		}
		out[i] = kv
	}
	return out
}

func command(ctx context.Context, dir string, environ, args []string) *exec.Cmd {
	if len(args) > 0 && args[0] == "playwright" {
		if bin, ok := localPlaywright(dir); ok {
			cmd := exec.CommandContext(ctx, "playwright")
			cmd.Path, cmd.Err = bin, nil
			cmd.Args = append([]string{bin}, args[1:]...)
			return cmd
		}
	}
	return program(ctx, "npx", environ, args)
}

func program(ctx context.Context, name string, environ, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name)
	if path, ok := lookPath(name, environ); ok {
		cmd.Path, cmd.Err = path, nil
	}
	cmd.Args = append([]string{name}, args...)
	return cmd
}

func localPlaywright(dir string) (string, bool) {
	d, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	for {
		for _, p := range pathCandidates(filepath.Join(d, "node_modules", ".bin"), "playwright") {
			if info, err := os.Stat(p); err == nil && executable(info) {
				return p, true
			}
		}
		up := filepath.Dir(d)
		if up == d {
			return "", false
		}
		d = up
	}
}

func tail(text string, n int) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func lookPath(name string, environ []string) (string, bool) {
	var path string
	found := false
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path, found = v, true
		}
	}
	if !found {
		return "", false
	}
	for _, d := range filepath.SplitList(path) {
		for _, p := range pathCandidates(d, name) {
			info, err := os.Stat(p)
			if err == nil && executable(info) {
				return p, true
			}
		}
	}
	return "", false
}

const closeGrace = 10 * time.Second

// Execute runs argv, which must start with npx, in dir with environ, output to log, and returns the exit status, as Exec finds the program.
// When ctx ends, Playwright is interrupted, as by Ctrl-C, so it closes its browsers and its web server.
func Execute(ctx context.Context, dir string, environ, argv []string, log io.Writer) (int, error) {
	if len(argv) == 0 || argv[0] != "npx" {
		return 0, fmt.Errorf("%w: %v", ErrInvalidInput, argv)
	}
	cmd := command(ctx, dir, environ, argv[1:])
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, WithBins(environ, dir), log, log
	ownGroup(cmd)
	cmd.Cancel = func() error { return interrupt(cmd) }
	cmd.WaitDelay = closeGrace
	err := trace.Run(ctx, cmd)
	sweep(cmd)
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0, nil
	case errors.As(err, &ee):
		return ee.ExitCode(), nil
	}
	return 0, fmt.Errorf("npx: %w", err)
}

const (
	portClashMarker = "is already used, make sure that nothing is running on the port/url"
	clashPause      = 2 * time.Second
	clashPatience   = 2 * time.Minute
)

// PortClash reports whether a Playwright log says its webServer could not start because its port is taken, which
// happens when shards of one checkout run at once and the config pins a port without reuseExistingServer.
func PortClash(log []byte) bool {
	return bytes.Contains(log, []byte(portClashMarker))
}

// ExecuteWaiting is Execute that, when the run fails because another shard holds the webServer port, tries again until that shard
// finishes (at most two minutes) and writes one line to log per wait. It is the fallback for a fixed port FindFixedPortServer did not see.
func ExecuteWaiting(ctx context.Context, dir string, environ, argv []string, log io.Writer) (int, error) {
	return executeWaiting(ctx, dir, environ, argv, log, Execute, time.After)
}

func executeWaiting(ctx context.Context, dir string, environ, argv []string, log io.Writer, run func(context.Context, string, []string, []string, io.Writer) (int, error), after func(time.Duration) <-chan time.Time) (int, error) {
	for wait := 1; ; wait++ {
		var buf bytes.Buffer
		code, err := run(ctx, dir, environ, argv, &buf)
		if err != nil || code == 0 || !PortClash(buf.Bytes()) || wait > int(clashPatience/clashPause) {
			_, werr := log.Write(buf.Bytes())
			if err == nil {
				err = werr
			}
			return code, err
		}
		_, _ = fmt.Fprintf(log, "vtc: the webServer port is held by another shard, waiting (%d)\n", wait)
		select {
		case <-ctx.Done():
			_, _ = log.Write(buf.Bytes())
			return code, ctx.Err()
		case <-after(clashPause):
		}
	}
}
