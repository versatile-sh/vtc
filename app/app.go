// Package app is the composition root of the vtc command line: flags, the registry of adapters and the exit-code contract.
package app

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/versatile-sh/vtc/internal/gitrepo"
	"github.com/versatile-sh/vtc/internal/trace"
	"github.com/versatile-sh/vtc/internal/tui/term"
	"github.com/versatile-sh/vtc/port"
)

// Exit codes: every step passed or runs agree; a step failed or runs differ; a usage or configuration error.
const (
	ExitOK    = 0
	ExitFail  = 1
	ExitUsage = 2
)

// Env is everything vtc reads from the process; tests build their own. Temp and Cache hold step temporaries and kept worktrees, Build and Probes
// replace what it reads of itself and the machine, Terminal is the --ui=tui input, Exe this binary, Hints the run hint, Profile its report and Trace the trace file.
type Env struct {
	Now      port.Clock
	Dir      string
	Environ  []string
	Groups   func(pgid int)
	CPUs     int
	Registry Registry
	Temp     string
	Cache    string
	Learn    func(ctx context.Context, dir, gate, step string)
	Build    *BuildInfo
	Probes   *Probes
	Terminal *os.File
	Stdin    io.Reader
	Exe      string
	Hints    bool
	Profile  string
	Trace    string
	Warn     io.Writer

	build   buildMark
	overlap bool
	debug   bool
}

func (env Env) temp() string {
	if env.Temp != "" {
		return env.Temp
	}
	return os.TempDir()
}

func (env Env) cache() string {
	if env.Cache != "" {
		return env.Cache
	}
	if dir, err := os.UserCacheDir(); err == nil {
		return dir
	}
	return env.temp()
}

// Main runs vtc with the real process environment and returns the exit code.
func Main(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	dir, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(stderr, "vtc:", err)
		return ExitUsage
	}
	current, legacy := LegacyEnviron(os.Environ())
	for _, w := range legacy {
		fmt.Fprintln(stderr, "vtc: warning:", w)
	}
	traced, environ := trace.Take(current)
	profile, environ := takeEnv(environ, profileVar)
	hints, _ := lookupEnv(environ, hintsVar)
	env := Env{Stdin: os.Stdin, Now: time.Now, Dir: dir, Environ: environ, CPUs: runtime.NumCPU(), Hints: hints != "0", Profile: profile, Trace: traced}
	if exe, err := os.Executable(); err == nil {
		env.Exe = exe
	}
	if term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd()) {
		env.Terminal = os.Stdin
	}
	env.Registry = DefaultRegistry(env.Environ).WithTestLevel(env.Environ)
	env.Learn = func(ctx context.Context, dir, gate, step string) { spawnLearn(ctx, env.Environ, dir, gate, step) }
	defer startProfiles(env.Environ)()
	return Run(ctx, env, args, stdout, stderr)
}

// Run dispatches one command line and returns the exit code; a leading --trace <file>, Env.Trace or VTC_TRACE turns the trace on.
func Run(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) int {
	env.Warn = stderr
	env.migrateState()
	fromEnviron, environ := trace.Take(env.Environ)
	env.Environ = environ
	flagged, args, err := traceFlag(args)
	if err != nil {
		return exitCode(err, stderr, false)
	}
	path := cmp.Or(flagged, env.Trace, fromEnviron)
	if path == "" {
		return dispatch(ctx, env, args, stdout, stderr)
	}
	rec, err := trace.Open(path, env.Now)
	if err != nil {
		return exitCode(fmt.Errorf("trace: %w", err), stderr, false)
	}
	code := dispatch(trace.With(ctx, rec), env, args, stdout, stderr)
	name := ""
	if len(args) > 0 {
		name = args[0]
	}
	if err := rec.Close(name, stderr); err != nil {
		fmt.Fprintln(stderr, "vtc: trace:", err)
	}
	return code
}

func traceFlag(args []string) (string, []string, error) {
	if len(args) == 0 {
		return "", args, nil
	}
	if v, ok := strings.CutPrefix(args[0], "--trace="); ok {
		if v == "" {
			return "", nil, badUsage("--trace takes a file")
		}
		return v, args[1:], nil
	}
	if args[0] != "--trace" {
		return "", args, nil
	}
	if len(args) < 2 || args[1] == "" {
		return "", nil, badUsage("--trace takes a file")
	}
	return args[1], args[2:], nil
}

func dispatch(ctx context.Context, env Env, args []string, stdout, stderr io.Writer) int {
	if r, ok := env.Registry.Repo.(gitrepo.Repo); ok && r.Now == nil {
		r.Now, r.Environ, r.Cache = env.Now, env.Environ, filepath.Join(env.cache(), "vtc", "githashes")
		env.Registry.Repo = r
	}
	env.Registry = env.Registry.withGoCLI(env.cache())
	if len(args) == 0 {
		fmt.Fprintln(stdout, usageText())
		return ExitOK
	}
	if args[0] == "go-test" {
		return goTestCmd(ctx, env, args[1:], stdout, stderr)
	}
	if args[0] == goTestBuiltCmd {
		return goTestBuilt(ctx, env, args[1:], stdout, stderr)
	}
	if args[0] == "learn-impact" {
		if err := learnCmd(ctx, env, args[1:], stdout, stderr); err != nil {
			fmt.Fprintln(stderr, "vtc:", err)
			return ExitFail
		}
		return ExitOK
	}
	var err error
	switch args[0] {
	case "init":
		err = initCmd(ctx, env, args[1:], stdout, stderr)
	case "run":
		err = runCmd(ctx, env, args[1:], stdout, stderr)
	case "profile":
		err = profileCmd(ctx, env, args[1:], stdout, stderr)
	case "plan":
		if hasFlag(args[1:], "shards") {
			err = ciPlanCmd(ctx, env, args[1:], stdout, stderr)
		} else {
			err = planCmd(ctx, env, args[1:], stdout, stderr)
		}
	case "playwright":
		err = playwrightCmd(ctx, env, args[1:], stdout)
	case "jest":
		err = jestCmd(ctx, env, args[1:], stdout)
	case "vitest":
		err = vitestCmd(ctx, env, args[1:], stdout)
	case "test":
		err = ciTestCmd(ctx, env, args[1:], stdout, stderr)
	case "times":
		if isTimesMerge(args[1:]) {
			err = timesCmd(env, args[1:], stdout, stderr)
		} else {
			err = timesViewCmd(env, args[1:], stdout)
		}
	case "check":
		err = ciCheckCmd(ctx, env, args[1:], stdout)
	case "deps":
		err = depsCmd(ctx, env, args[1:], stdout)
	case "ls":
		err = lsCmd(ctx, env, args[1:], stdout, stderr)
	case "verify":
		err = verifyCmd(ctx, env, args[1:], stdout, stderr)
	case "inputs":
		err = inputsCmd(ctx, env, args[1:], stdout, stderr)
	case "shadow":
		err = shadowCmd(ctx, env, args[1:], stdout, stderr)
	case "report":
		err = reportCmd(env, args[1:], stdout, stderr)
	case "compare":
		err = compareCmd(env, args[1:], stdout, stderr)
	case "version":
		err = versionCmd(ctx, env, args[1:], stdout)
	case "history":
		err = historyCmd(env, args[1:], stdout)
	case "runs":
		err = runsCmd(env, args[1:], stdout, stderr)
	case "doctor":
		err = doctorCmd(ctx, env, args[1:], stdout)
	case "cache":
		err = cacheCmd(env, args[1:], stdout)
	case "clean":
		err = cleanCmd(env, args[1:], stdout)
	case "flaky":
		err = flakyCmd(env, args[1:], stdout)
	case "ui":
		err = uiCmd(ctx, env, args[1:], stdout, stderr)
	case "insight":
		err = insightCmd(ctx, env, args[1:], stdout)
	case "explain":
		err = explainCmd(ctx, env, args[1:], stdout)
	case "schema":
		err = schemaCmd(args[1:], stdout)
	case "config":
		err = configCmd(env, args[1:], stdout)
	case "--version", "-v":
		fmt.Fprintln(stdout, "vtc", Version)
	case "help", "-h", "--help":
		err = helpCmd(args[1:], stdout)
	default:
		err = codedUsage(codeUnknownCommand, fmt.Sprintf("unknown command %q", args[0]))
	}
	var h helpError
	if errors.As(err, &h) {
		fmt.Fprint(stdout, h.Error())
		return ExitOK
	}
	return exitCode(err, stderr, wantsJSON(args))
}

func helpCmd(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		fmt.Fprintln(stdout, usageText())
		return nil
	}
	c, ok := findCommand(args[0])
	if !ok {
		return codedUsage(codeUnknownCommand, fmt.Sprintf("unknown command %q", args[0]))
	}
	return helpError{c}
}

var errFailed = errors.New("failed")

type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

func badUsage(msg string) error { return usageError{msg} }

func exitCode(err error, stderr io.Writer, asJSON bool) int {
	var u usageError
	switch {
	case err == nil:
		return ExitOK
	case errors.Is(err, errFailed):
		return ExitFail
	case errors.Is(err, flag.ErrHelp):
		return ExitUsage
	case asJSON:
		writeErrorJSON(stderr, err)
	case errors.As(err, &u):
		fmt.Fprintf(stderr, "vtc: %s\n(see vtc --help)\n", u.msg)
	default:
		fmt.Fprintln(stderr, "vtc:", err)
	}
	return ExitUsage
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
