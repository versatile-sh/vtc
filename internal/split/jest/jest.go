// Package jest plans, runs, checks and merges shards of a Jest suite by recorded time.
// It runs Jest as an external program, under node or through npx, and depends only on the standard library.
package jest

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/versatile-sh/vtc/internal/balance"
	"github.com/versatile-sh/vtc/internal/trace"
)

// Sep joins a test file and a test name inside a test-level unit id.
const Sep = " › "

// ErrInvalidInput reports options, a report or a listing that cannot be used.
var ErrInvalidInput = balance.ErrInvalidInput

// ErrIncomplete reports shards that miss, repeat or add a planned unit.
var ErrIncomplete = balance.ErrIncomplete

// Runner runs a program in a directory and returns its standard output.
type Runner interface {
	Run(ctx context.Context, dir, name string, args ...string) ([]byte, error)
}

type execRunner struct{}

// Exec runs npx on this machine and returns its standard output.
// Output is returned even when npx exits non-zero; any other program name is rejected.
func Exec() Runner { return execRunner{} }

func (execRunner) Run(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	if name != "npx" {
		return nil, fmt.Errorf("%w: %s", ErrInvalidInput, name)
	}
	cmd := ExecCommand(ctx, dir, append([]string{name}, args...))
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

var reserved = []string{
	"--shard", "--json", "--outputFile", "--listTests", "--runTestsByPath",
	"--testNamePattern", "-t", "--findRelatedTests", "--onlyChanged", "-o", "--changedSince",
}

func checkArgs(args []string) error {
	for _, arg := range args {
		name, _, _ := strings.Cut(arg, "=")
		switch {
		case !strings.HasPrefix(arg, "-"):
			return fmt.Errorf("%w: %q is not a flag; pass flags only, as --flag=value", ErrInvalidInput, arg)
		case strings.ContainsAny(arg, "\r\n"):
			return fmt.Errorf("%w: line break in a flag", ErrInvalidInput)
		}
		for _, r := range reserved {
			if name == r {
				return fmt.Errorf("%w: shinsoku sets %s itself", ErrInvalidInput, r)
			}
		}
	}
	return nil
}
