// Package app is the composition root of the gate command line: flags, the registry of adapters and the exit-code contract.
package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/versatile-sh/gate-engine/port"
)

// Version is the gate version written into every report.
const Version = "0.1.0"

// Exit codes: every step passed or runs agree; a step failed or runs differ; a usage or configuration error.
const (
	ExitOK    = 0
	ExitFail  = 1
	ExitUsage = 2
)

const usage = `gate runs a project's check as parallel steps, records every step and proves parity with a serial run.

usage:
  gate init [--from mise:<task>] [--force]   write gate.yml
  gate plan [gate] [--json]                  print the steps in waves
  gate run [gate] [--jobs N] [--serial] [--fail-fast] [--only id,id] [--label text] [--json]
                                             run the steps; every run is kept under .gate/runs
  gate report [run] [--json]                 print the last or the named run
  gate compare <runA> <runB> [--json]        SAME or DIFF per step; exit 1 on any DIFF
  gate version

exit status: 0 passed or SAME, 1 a step failed or DIFF, 2 usage or configuration error`

// Env is everything gate reads from the process; tests build their own.
type Env struct {
	Now      port.Clock
	Dir      string
	Environ  []string
	CPUs     int
	Registry Registry
}

// Main runs gate with the real process environment and returns the exit code.
func Main(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	dir, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(stderr, "gate:", err)
		return ExitUsage
	}
	env := Env{Now: time.Now, Dir: dir, Environ: os.Environ(), CPUs: runtime.NumCPU()}
	env.Registry = DefaultRegistry(env.Environ)
	return Run(ctx, env, args, stdout, stderr)
}

// Run dispatches one command line and returns the exit code.
func Run(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stdout, usage)
		return ExitOK
	}
	var err error
	switch args[0] {
	case "init":
		err = initCmd(ctx, env, args[1:], stdout, stderr)
	case "plan":
		err = planCmd(env, args[1:], stdout, stderr)
	case "run":
		err = runCmd(ctx, env, args[1:], stdout, stderr)
	case "report":
		err = reportCmd(env, args[1:], stdout, stderr)
	case "compare":
		err = compareCmd(env, args[1:], stdout, stderr)
	case "version":
		fmt.Fprintln(stdout, "gate", Version)
	case "help", "-h", "--help":
		fmt.Fprintln(stdout, usage)
	default:
		err = badUsage(fmt.Sprintf("unknown command %q", args[0]))
	}
	return exitCode(err, stderr)
}

var errFailed = errors.New("failed")

type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

func badUsage(msg string) error { return usageError{msg} }

func exitCode(err error, stderr io.Writer) int {
	var u usageError
	switch {
	case err == nil:
		return ExitOK
	case errors.Is(err, errFailed):
		return ExitFail
	case errors.Is(err, flag.ErrHelp):
		return ExitUsage
	case errors.As(err, &u):
		fmt.Fprintf(stderr, "gate: %s\n\n%s\n", u.msg, usage)
		return ExitUsage
	default:
		fmt.Fprintln(stderr, "gate:", err)
		return ExitUsage
	}
}

func parseFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return positional, nil
		}
		positional = append(positional, args[0])
		args = args[1:]
	}
}

func newFlags(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("gate "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}
