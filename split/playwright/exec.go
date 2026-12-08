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

	"github.com/versatile-sh/shinsoku/trace"
)

type execRunner struct {
	env []string
}

// Exec runs npx on this machine and returns its standard output.
// Output is returned even when npx exits non-zero; any other program name is rejected.
func Exec() Runner { return execRunner{} }

// ExecEnv is Exec with environ as the environment of npx, instead of this process's.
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
	if name != "npx" {
		return nil, fmt.Errorf("%w: %s", ErrInvalidInput, name)
	}
	cmd := exec.CommandContext(ctx, "npx")
	if path, ok := lookPath(name, r.env); ok {
		cmd.Path, cmd.Err = path, nil
	}
	cmd.Args = append([]string{"npx"}, args...)
	cmd.Dir, cmd.Env = dir, r.env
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

// Execute runs argv, which must start with npx, in dir with environ and writes its output to log.
// It returns the exit status; a program that cannot start is an error, a failing one is not.
func Execute(ctx context.Context, dir string, environ, argv []string, log io.Writer) (int, error) {
	if len(argv) == 0 || argv[0] != "npx" {
		return 0, fmt.Errorf("%w: %v", ErrInvalidInput, argv)
	}
	cmd := exec.CommandContext(ctx, "npx")
	if path, ok := lookPath("npx", environ); ok {
		cmd.Path, cmd.Err = path, nil
	}
	cmd.Args = argv
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, environ, log, log
	err := trace.Run(ctx, cmd)
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0, nil
	case errors.As(err, &ee):
		return ee.ExitCode(), nil
	}
	return 0, fmt.Errorf("npx: %w", err)
}
